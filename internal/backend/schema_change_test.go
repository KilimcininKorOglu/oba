package backend

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	sicilNoOID  = "1.3.6.1.4.1.99999.1.1"
	employeeOID = "1.3.6.1.4.1.99999.2.1"
)

// docs/ldap-design.md, "Removing a Definition": an entry needs a definition when it has
// the attribute or the class, or when a value names it.
func TestDefinitionInUseStays(t *testing.T) {
	class := change(ModAdd, "objectClass", "companyEmployee")
	for name, tt := range map[string]struct {
		oid     string
		changes []Modification
	}{
		"value":             {sicilNoOID, []Modification{class, change(ModAdd, "sicilNo", "4711")}},
		"value with option": {sicilNoOID, []Modification{class, change(ModAdd, "sicilNo;lang-tr", "4711")}},
		"class":             {employeeOID, []Modification{class}},
		"name in a DN":      {sicilNoOID, []Modification{change(ModAdd, "manager", "sicilNo=4711,"+testUsersDN)}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newDirectory(t)
			root := b.As(testRootDN)
			testutil.NoError(t, b.AddDefinitions(t.Context(), []byte(employeeDefinitions)))
			testutil.NoError(t, root.Modify(testAliceDN, tt.changes))
			before := root.Schema()
			checkUnchanged(t, b, func() {
				err := root.RemoveDefinition(t.Context(), tt.oid)
				if !errors.Is(err, schema.ErrInUse) || !strings.HasSuffix(err.Error(), ": 1") {
					t.Errorf("error = %v, want %v with the number of entries", err, schema.ErrInUse)
				}
			})
			testutil.Equal(t, "the schema is the same", root.Schema() == before, true)

			testutil.NoError(t, root.Delete(testAliceDN))
			testutil.NoError(t, root.RemoveDefinition(t.Context(), tt.oid))
			testutil.Equal(t, "the definition is gone", root.Schema().GetAttributeType("sicilNo") == nil || root.Schema().GetObjectClass("companyEmployee") == nil, true)
			checkError(t, "second removal", root.RemoveDefinition(t.Context(), tt.oid), schema.ErrNoOwnDefinition)
		})
	}
}

// Every right on every entry is not the right to change the schema.
func TestOnlyTheAdministratorChangesTheSchema(t *testing.T) {
	b := newSecuredDirectory(t, acl.NewACL("*", "*", acl.All))
	testutil.NoError(t, b.AddDefinitions(t.Context(), []byte(employeeDefinitions)))
	before := b.As(testRootDN).Schema()
	for _, user := range []string{"", testAliceDN} {
		checkError(t, "add", b.As(user).AddField(t.Context(), schema.Field{Name: "kat", Type: "number", Class: "place"}), ErrInsufficientAccess)
		checkError(t, "remove", b.As(user).RemoveDefinition(t.Context(), sicilNoOID), ErrInsufficientAccess)
	}
	testutil.Equal(t, "the schema is the same", b.As(testRootDN).Schema() == before, true)
}

// A name that comes back with another type must compare its values by the new type.
func TestNameComesBackWithAnotherType(t *testing.T) {
	b := newDirectory(t)
	root := b.As(testRootDN)
	add := func(kind string) {
		testutil.NoError(t, root.AddField(t.Context(), schema.Field{Name: "kat", Type: kind, SingleValue: true, Class: "place"}))
	}
	add("number")
	testutil.NoError(t, root.Modify(testAliceDN, []Modification{change(ModAdd, "objectClass", "place"), change(ModAdd, "kat", "7")}))
	testutil.NoError(t, root.Modify(testAliceDN, []Modification{change(ModDelete, "kat")}))
	testutil.NoError(t, root.RemoveDefinition(t.Context(), root.Schema().GetAttributeType("kat").OID))
	checkError(t, "write without the definition", root.Modify(testAliceDN, []Modification{change(ModAdd, "kat", "7")}), ErrUndefinedAttribute)

	add("text")
	testutil.NoError(t, root.Modify(testAliceDN, []Modification{change(ModAdd, "kat", "Zemin Kat")}))
	for _, f := range []*filter.Filter{equality("kat", "zemin  kat"), filter.NewSubstringFilter(&filter.SubstringFilter{Attribute: "kat", Any: [][]byte{[]byte("MIN")}})} {
		if got := foundDNs(t, root, subtree(testBaseDN, f)); !slices.Equal(got, []string{testAliceDN}) {
			t.Errorf("found %q, want alice", got)
		}
	}
}
