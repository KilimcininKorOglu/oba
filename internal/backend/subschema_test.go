package backend

import (
	"maps"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func only(dn string, f *filter.Filter) SearchRequest {
	return SearchRequest{BaseDN: dn, Scope: storage.ScopeBase, Filter: f}
}

// RFC 4512, 4.4: a client reads subschemaSubentry of an entry and then searches
// that entry with (objectClass=subschema).
func TestClientFindsTheSchema(t *testing.T) {
	b := newDirectory(t)
	testutil.NoError(t, b.AddDefinitions(t.Context(), []byte(employeeDefinitions)))
	root := b.As(testRootDN)

	alice := testutil.Must(root.Get(testAliceDN))(t)
	dn := alice.GetFirstAttribute("subschemaSubentry")
	for _, name := range []string{dn, "CN=Subschema", "2.5.4.3 = subschema"} {
		if got := foundDNs(t, root, only(name, equality("objectClass", "subschema"))); !slices.Equal(got, []string{"cn=subschema"}) {
			t.Errorf("search of %q found %q", name, got)
		}
	}
	entry := testutil.Must(root.Get(dn))(t)
	for name, oid := range map[string]string{"attributeTypes": "1.3.6.1.4.1.99999.1.1", "objectClasses": "1.3.6.1.4.1.99999.2.1", "ldapSyntaxes": "1.3.6.1.4.1.1466.115.121.1.15"} {
		testutil.Equal(t, name+" has "+oid, testutil.Must(root.Compare(dn, name, oid))(t), true)
	}
	// The entry follows the schema that it shows (RFC 4512, 2.4 and RFC 3672, 2.4).
	types := b.attributeTypes()
	classes := testutil.Must(types.Classes(entry.GetAttribute("objectClass")))(t)
	testutil.Equal(t, "structural class", classes.Structural.CanonicalName(), "subentry")
	for name, values := range entry.Attributes {
		for _, value := range values {
			if !types.HasSyntax(types.GetAttributeType(name), []byte(value)) {
				t.Errorf("%s has the wrong value %q", name, value)
			}
		}
	}
	// RFC 4512, 3.4: the definitions are operational, so a client must ask for them.
	if got := namesOf(b.Select("*").Of(entry)); !slices.Equal(got, []string{"cn", "objectClass"}) {
		t.Errorf("user attributes = %q, want cn and objectClass", got)
	}
}

// RFC 3672, 3: a subentry is no part of the tree of entries.
func TestSchemaIsFoundOnlyByItsName(t *testing.T) {
	root := newDirectory(t).As(testRootDN)
	for name, req := range map[string]SearchRequest{
		"another filter":  only(SubschemaDN, equality("objectClass", "person")),
		"below it":        {BaseDN: SubschemaDN, Scope: storage.ScopeOneLevel},
		"its subtree":     subtree(SubschemaDN, nil),
		"whole directory": subtree("", equality("objectClass", "subschema")),
	} {
		if got := foundDNs(t, root, req); len(got) != 0 {
			t.Errorf("%s found %q", name, got)
		}
	}
	testutil.Equal(t, "it exists", testutil.Must(root.Exists(SubschemaDN))(t), true)
	// Each entry has the attribute, also for a filter and a compare.
	if got := foundDNs(t, root, only(testAliceDN, equality("subschemaSubentry", "CN=Subschema"))); len(got) != 1 {
		t.Errorf("a filter for subschemaSubentry found %q, want alice", got)
	}
	testutil.Equal(t, "compare", testutil.Must(root.Compare(testAliceDN, "subschemaSubentry", "cn=subschema"))(t), true)
}

// docs/ldap-design.md: every login reads the schema, and an anonymous client needs
// a rule. A closed account has no access.
func TestWhoReadsTheSchema(t *testing.T) {
	b := newSecuredDirectory(t)
	reads := func(user string) bool {
		return len(foundDNs(t, b.As(user), only(SubschemaDN, nil))) == 1
	}
	testutil.Equal(t, "alice reads", reads(testAliceDN), true)
	testutil.Equal(t, "anonymous reads", reads(""), false)
	testutil.NoError(t, b.Modify(testBobDN, []Modification{change(ModAdd, "obaDisabled", "TRUE")}))
	testutil.Equal(t, "bob with a closed account reads", reads(testBobDN), false)

	b = newSecuredDirectory(t, acl.NewACL(SubschemaDN, "anonymous", acl.Read|acl.Search))
	testutil.Equal(t, "anonymous reads with a rule", reads(""), true)
}

func TestNobodyChangesTheSchemaEntry(t *testing.T) {
	b := newDirectory(t)
	before := testutil.Must(b.As(testRootDN).Get(SubschemaDN))(t)
	checkUnchanged(t, b, func() {
		for _, user := range []string{testRootDN, testAliceDN} {
			s := b.As(user)
			for name, err := range map[string]error{
				"add":    s.Add(device("CN=Subschema")),
				"modify": s.Modify(SubschemaDN, []Modification{change(ModAdd, "attributeTypes", "( 1.2.3 NAME 'x' )")}),
				"delete": s.Delete(SubschemaDN),
				"rename": s.ModifyDN(&ModifyDNRequest{DN: SubschemaDN, NewRDN: "cn=other"}),
				"unlock": s.UnlockAccount(SubschemaDN),
			} {
				checkResult(t, user+": "+name, err, ldap.ResultUnwillingToPerform, "subschema")
			}
		}
	})
	after := testutil.Must(b.As(testRootDN).Get(SubschemaDN))(t)
	if !maps.EqualFunc(before.Attributes, after.Attributes, slices.Equal[[]string]) {
		t.Error("the schema entry changed")
	}
}

// The base entry can have a name with one part, like the schema entry.
func TestNoEntryTakesTheNameOfTheSchema(t *testing.T) {
	b := newEmptyStore(t).backend(config.DefaultConfig())
	testutil.NoError(t, b.CreateBaseEntries(t.Context(), "o=company"))
	checkUnchanged(t, b, func() {
		err := b.ModifyDN(&ModifyDNRequest{DN: "o=company", NewRDN: "CN=Subschema"})
		checkResult(t, "rename", err, ldap.ResultUnwillingToPerform, "subschema")
	})
}
