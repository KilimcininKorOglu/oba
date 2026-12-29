package backend

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const employeeDefinitions = `attributeTypes: ( 1.3.6.1.4.1.99999.1.1 NAME 'sicilNo' EQUALITY caseIgnoreMatch SYNTAX 1.3.6.1.4.1.1466.115.121.1.15 SINGLE-VALUE )
objectClasses: ( 1.3.6.1.4.1.99999.2.1 NAME 'companyEmployee' SUP top AUXILIARY MAY sicilNo )
`

// checkResult checks the result code and that the message names the cause.
func checkResult(t *testing.T, what string, err error, code ldap.ResultCode, cause string) {
	t.Helper()
	got, message := LDAPResult(err)
	testutil.Equal(t, what, got, code)
	if !strings.Contains(strings.ToLower(message), strings.ToLower(cause)) {
		t.Errorf("%s: the message %q does not name %s", what, message, cause)
	}
}

// RFC 4512, 2.4 and 2.5, RFC 4519 and RFC 4511, appendix A.
func TestAddChecksTheSchema(t *testing.T) {
	b := newDirectory(t)
	checkUnchanged(t, b, func() {
		for name, tt := range map[string]struct {
			attribute string
			values    []string
			code      ldap.ResultCode
			cause     string
		}{
			"letters in a telephone number": {"telephoneNumber", []string{"abc"}, ldap.ResultInvalidAttributeSyntax, "telephoneNumber"},
			"no surname":                    {"sn", nil, ldap.ResultObjectClassViolation, "sn"},
			"misspelled attribute":          {"telefonNumber", []string{"1"}, ldap.ResultUndefinedAttributeType, "telefonNumber"},
			"attribute of another class":    {"macAddress", []string{"00:00:5e:00:53:01"}, ldap.ResultObjectClassViolation, "macAddress"},
			"no class":                      {"objectClass", nil, ldap.ResultObjectClassViolation, "class"},
			"unknown class":                 {"objectClass", []string{"inetOrgPerson", "calisan"}, ldap.ResultObjectClassViolation, "calisan"},
			"only an auxiliary class":       {"objectClass", []string{"posixAccount"}, ldap.ResultObjectClassViolation, "structural"},
			"two structural classes":        {"objectClass", []string{"inetOrgPerson", "device"}, ldap.ResultObjectClassViolation, "device"},
			"two values of a single one":    {"preferredLanguage", []string{"tr", "en"}, ldap.ResultConstraintViolation, "preferredLanguage"},
		} {
			user := newUser(testCarolDN, "carol")
			user.DeleteAttribute(tt.attribute)
			if tt.values != nil {
				user.SetAttribute(tt.attribute, tt.values...)
			}
			checkResult(t, name, b.As(testRootDN).Add(user), tt.code, tt.cause)
		}
	})
}

func TestModifyChecksTheSchema(t *testing.T) {
	b := newDirectory(t)
	root := b.As(testRootDN)
	checkUnchanged(t, b, func() {
		for name, tt := range map[string]struct {
			change Modification
			code   ldap.ResultCode
			cause  string
		}{
			"wrong value":            {change(ModReplace, "telephoneNumber", "abc"), ldap.ResultInvalidAttributeSyntax, "telephoneNumber"},
			"required attribute":     {change(ModDelete, "sn"), ldap.ResultObjectClassViolation, "sn"},
			"attribute not allowed":  {change(ModAdd, "macAddress", "00:00:5e:00:53:01"), ldap.ResultObjectClassViolation, "macAddress"},
			"other structural class": {change(ModReplace, "objectClass", "person"), ldap.ResultObjectClassModsProhibited, "inetOrgPerson"},
			"second structural":      {change(ModAdd, "objectClass", "groupOfNames"), ldap.ResultObjectClassViolation, "groupOfNames"},
			"structuralObjectClass":  {change(ModReplace, "structuralObjectClass", "device"), ldap.ResultConstraintViolation, "structuralObjectClass"},
		} {
			checkResult(t, name, root.Modify(testAliceDN, []Modification{tt.change}), tt.code, tt.cause)
		}
	})
	// The changes of one request are checked together.
	testutil.NoError(t, root.Modify(testAliceDN, []Modification{change(ModDelete, "sn"), change(ModAdd, "sn", "Smith")}))
}

// RFC 4512, 2.4.1 and 3.3: the superiors belong to the entry too, and the server
// names the structural class.
func TestServerCompletesTheClasses(t *testing.T) {
	b := newDirectory(t)
	classes := testutil.Must(b.getEntry(testAliceDN))(t).GetAttribute("objectclass")
	for _, want := range []string{"top", "person", "organizationalPerson", "inetOrgPerson"} {
		if !slices.Contains(classes, want) {
			t.Errorf("classes = %q without %s", classes, want)
		}
	}
	checkValues(t, b, testAliceDN, "structuralobjectclass", "inetOrgPerson")
}

// Another name of a class does not get around the place of users and groups.
func TestPlacementHoldsForEveryNameOfAClass(t *testing.T) {
	b := newDirectory(t)
	checkUnchanged(t, b, func() {
		for _, class := range []string{"2.16.840.1.113730.3.2.2", "2.5.6.6", "INETORGPERSON", "organizationalPerson"} {
			user := NewEntry("cn=mallory,dc=example,dc=com")
			user.SetAttribute("objectClass", class)
			user.SetAttribute("sn", "M")
			if err := b.Add(user); !errors.Is(err, ErrInvalidPlacement) {
				t.Errorf("class %s outside ou=users = %v, want %v", class, err, ErrInvalidPlacement)
			}
		}
	})
}

// A rename adds and removes values, so it can break the rules too.
func TestRenameChecksTheSchema(t *testing.T) {
	b := newDirectory(t)
	checkUnchanged(t, b, func() {
		rename := func(rdn string) error {
			return b.As(testRootDN).ModifyDN(&ModifyDNRequest{DN: testAliceDN, NewRDN: rdn})
		}
		checkResult(t, "attribute not allowed", rename("macAddress=00:00:5e:00:53:01"), ldap.ResultObjectClassViolation, "macAddress")
		checkResult(t, "wrong value", rename("telephoneNumber=abc"), ldap.ResultInvalidAttributeSyntax, "telephoneNumber")
	})
}

func TestOwnDefinitionsTakeEffectAtOnce(t *testing.T) {
	b := newDirectory(t)
	root := b.As(testRootDN)
	employee := []Modification{change(ModAdd, "objectClass", "companyEmployee"), change(ModAdd, "sicilno", "A 4711")}
	checkResult(t, "before the definition", root.Modify(testAliceDN, employee), ldap.ResultUndefinedAttributeType, "sicilno")

	testutil.NoError(t, b.AddDefinitions(t.Context(), []byte(employeeDefinitions)))
	testutil.NoError(t, b.AddDefinitions(t.Context(), []byte(employeeDefinitions))) // Each server sends its file.
	testutil.NoError(t, root.Modify(testAliceDN, employee))
	entry := testutil.Must(root.Get(testAliceDN))(t)
	if got := b.Select("sicilNo").Of(entry); len(got) != 1 || got[0].Name != "sicilNo" || !slices.Equal(got[0].Values, []string{"A 4711"}) {
		t.Errorf("selected %v, want sicilNo", got)
	}
	if got := foundDNs(t, root, subtree(testBaseDN, equality("sicilNo", "a  4711"))); !slices.Equal(got, []string{testAliceDN}) {
		t.Errorf("found %q", got)
	}

	other := strings.Replace(employeeDefinitions, " SINGLE-VALUE", "", 1)
	if err := b.AddDefinitions(t.Context(), []byte(other)); !errors.Is(err, schema.ErrDefinition) || !strings.Contains(err.Error(), "1.3.6.1.4.1.99999.1.1") {
		t.Errorf("another definition = %v, want %v with the OID", err, schema.ErrDefinition)
	}
	checkResult(t, "second value", root.Modify(testAliceDN, []Modification{change(ModAdd, "sicilNo", "2")}), ldap.ResultConstraintViolation, "sicilNo")
}

// The server creates its first entries itself, and they follow the schema for
// each kind of base DN.
func TestBaseEntriesFollowTheSchema(t *testing.T) {
	for _, base := range []string{"dc=example,dc=com", "o=Example", "ou=team,o=example", "c=TR", "l=Ankara", "st=Ankara", "cn=directory"} {
		b := newEmptyStore(t).backend(nil)
		testutil.NoError(t, b.CreateBaseEntries(t.Context(), base))
		entry := testutil.Must(b.getEntry(base))(t)
		testutil.NoError(t, b.checkEntry(entry))
	}
}
