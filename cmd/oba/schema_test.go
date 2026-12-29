package main

import (
	"cmp"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ber"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const exampleSchemaFile = "../../schema.example.ldif"

func (c *ldapClient) addWithReason(dn string, attributes map[string][]string) (ldap.ResultCode, string) {
	c.t.Helper()
	request := &ldap.AddRequest{Entry: dn}
	for name, values := range attributes {
		attribute := ldap.Attribute{Type: name}
		for _, value := range values {
			attribute.Values = append(attribute.Values, []byte(value))
		}
		request.Attributes = append(request.Attributes, attribute)
	}
	c.send(ldap.ApplicationAddRequest, testutil.Must(request.Encode())(c.t))
	d := ber.NewBERDecoder(c.receive().Operation.Data)
	code := testutil.Must(d.ReadEnumerated())(c.t)
	testutil.Must(d.ReadOctetString())(c.t) // The matched DN
	return ldap.ResultCode(code), string(testutil.Must(d.ReadOctetString())(c.t))
}

func employee(uid string) map[string][]string {
	return map[string][]string{
		"objectClass": {"inetOrgPerson", "companyEmployee"},
		"uid":         {uid}, "cn": {uid}, "sn": {"Smith"}, "sicilNo": {"4711"},
	}
}

// docs/ldap-design.md: one server has the schema file, and all servers follow it.
// A refusal has the same code and reason on each server.
func TestSchemaHoldsOnEachServer(t *testing.T) {
	c := newServerCluster(t, 3)
	c.configs[2].Directory.SchemaFile = exampleSchemaFile
	c.start(1, 2, 3)
	c.leader()
	for id, s := range c.servers {
		waitFor(t, fmt.Sprintf("server %d knows sicilNo", id), func() bool {
			return s.hasBaseEntries() && s.store.Data().Schema().GetAttributeType("sicilNo") != nil
		})
		root := c.root(id)
		dn := fmt.Sprintf("uid=employee%d,%s", id, usersDN)
		code, reason := root.addWithReason(dn, employee(fmt.Sprintf("employee%d", id)))
		testutil.Equal(t, fmt.Sprintf("server %d: add with sicilNo (%s)", id, reason), code, ldap.ResultSuccess)

		before := entriesOf(t, s.LDAPServer)
		for name, tt := range map[string]struct {
			attribute string
			values    []string
			want      ldap.ResultCode
		}{
			"telephone number abc": {"telephoneNumber", []string{"abc"}, ldap.ResultInvalidAttributeSyntax},
			"no surname":           {"sn", nil, ldap.ResultObjectClassViolation},
			"misspelled name":      {"telefonNumber", []string{"1"}, ldap.ResultUndefinedAttributeType},
			"two personnel":        {"sicilNo", []string{"1", "2"}, ldap.ResultConstraintViolation},
		} {
			wrong := maps.Clone(employee("wrong"))
			delete(wrong, tt.attribute)
			if tt.values != nil {
				wrong[tt.attribute] = tt.values
			}
			code, reason := root.addWithReason("uid=wrong,"+usersDN, wrong)
			testutil.Equal(t, fmt.Sprintf("server %d: %s", id, name), code, tt.want)
			if !strings.Contains(strings.ToLower(reason), strings.ToLower(tt.attribute)) {
				t.Errorf("server %d: %s: the reason %q does not name %s", id, name, reason, tt.attribute)
			}
		}
		if after := entriesOf(t, s.LDAPServer); !reflect.DeepEqual(after, before) {
			t.Errorf("server %d: a refused entry changed the directory", id)
		}
	}
	c.checkEqual()

	// HAProxy sends a client to any server, so all show the same schema.
	want := publishedEntry(c.root(1))
	if !slices.ContainsFunc(want.attributes["attributeTypes"], func(text string) bool { return strings.Contains(text, "'sicilNo'") }) {
		t.Error("the schema entry does not have sicilNo")
	}
	for _, id := range []uint64{2, 3} {
		if got := publishedEntry(c.root(id)); !reflect.DeepEqual(got, want) {
			t.Errorf("server %d shows another schema than server 1", id)
		}
	}
}

// publishedEntry returns the schema entry with all attributes (RFC 4512, 4.4).
func publishedEntry(c *ldapClient) foundEntry {
	c.t.Helper()
	entries, code := c.search(searchOptions{
		base: "cn=subschema", baseOnly: true, equal: [2]string{"objectClass", "subschema"}, attributes: []string{"*", "+"},
	})
	testutil.Equal(c.t, "search of the schema", code, ldap.ResultSuccess)
	testutil.Equal(c.t, "found entries", len(entries), 1)
	return entries["cn=subschema"]
}

// A search that finds nothing at an entry that exists is a success (RFC 4511, 4.5.3).
func TestSchemaEntryOverLDAP(t *testing.T) {
	srv := newDirectoryServer(t, nil)
	alice := connectAs(t, srv, aliceDN, userSecret)
	publishedEntry(alice)
	entries, code := alice.search(searchOptions{base: "cn=subschema", baseOnly: true, equal: [2]string{"objectClass", "person"}})
	testutil.Equal(t, "search of a person", code, ldap.ResultSuccess)
	testutil.Equal(t, "found persons", len(entries), 0)
	entries, code = connect(t, srv).search(searchOptions{base: "cn=subschema", baseOnly: true})
	testutil.Equal(t, "anonymous search", code, ldap.ResultNoSuchObject)
	testutil.Equal(t, "found by an anonymous client", len(entries), 0)
}

// The definitions stay when the file is gone. A file that the server cannot read
// stops the start, and one that contradicts the stored schema does not.
func TestSchemaFileOfASingleServer(t *testing.T) {
	dir, cfg := t.TempDir(), directoryConfig()
	start := func(file string) (*LDAPServer, error) {
		cfg.Directory.SchemaFile = file
		return newOfflineServer(cfg, dir)
	}
	write := func(text string) string {
		file := filepath.Join(t.TempDir(), "schema.ldif")
		testutil.NoError(t, os.WriteFile(file, []byte(text), 0o600))
		return file
	}
	example := string(testutil.Must(os.ReadFile(exampleSchemaFile))(t))
	var modified string
	for _, file := range []string{exampleSchemaFile, "", write(strings.Replace(example, " SINGLE-VALUE", "", 1))} {
		srv := testutil.Must(start(file))(t)
		present := srv.store.Data().Schema().Modified()
		if modified = cmp.Or(modified, present); present != modified {
			t.Errorf("the time of the last change = %s after a restart, want %s", present, modified)
		}
		at := srv.store.Data().Schema().GetAttributeType("sicilNo")
		testutil.Equal(t, "sicilNo with a single value, file "+file, at != nil && at.SingleValue, true)
		testutil.NoError(t, srv.discard())
	}
	for _, file := range []string{filepath.Join(dir, "missing.ldif"), write("attributeTypes: ( broken\n")} {
		if srv, err := start(file); err == nil {
			testutil.NoError(t, srv.discard())
			t.Errorf("the server starts with %s", file)
		}
	}
}

func TestSchemaFileFromConfigurationAndEnvironment(t *testing.T) {
	file := filepath.Join(t.TempDir(), "config.yaml")
	testutil.NoError(t, os.WriteFile(file, []byte("directory:\n  schemaFile: \"/etc/oba/schema.ldif\"\n"), 0o600))
	cfg := testutil.Must(config.LoadConfig(file))(t)
	testutil.Equal(t, "file", cfg.Directory.SchemaFile, "/etc/oba/schema.ldif")
	t.Setenv("OBA_DIRECTORY_SCHEMA_FILE", "/run/schema.ldif")
	testutil.Equal(t, "environment", testutil.Must(effectiveConfig(file))(t).Directory.SchemaFile, "/run/schema.ldif")
}
