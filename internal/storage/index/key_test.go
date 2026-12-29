package index

import (
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/ldap-design.md: an index gives the same result as a scan. Two values that
// a filter takes as equal have one key, and a value that starts with a text has a
// key that starts with the one of the text.
func TestCandidatesFollowTheMatchingRules(t *testing.T) {
	pm, cleanup := createTestPageManager(t)
	defer cleanup()
	im := testutil.Must(NewIndexManager(pm))(t)
	long := strings.Repeat("Uzun", MaxIndexedSize)
	for _, attribute := range []string{"telephonenumber", "labeleduri", "member", "customattr"} {
		testutil.NoError(t, im.CreateIndex(attribute, IndexEquality))
	}
	for dn, attributes := range map[string]map[string]string{
		"a": {"cn": "Alice  Smith", "telephonenumber": "+90 555-01", "labeleduri": "http://A", "member": "CN=A, dc=x", "objectclass": "person", "customattr": "Raw"},
		"b": {"cn": "\ufffd", "telephonenumber": "- -", "member": "no name"},
		"c": {"cn": long + "c"},
		"d": {"cn": long + "d"},
	} {
		entry := NewEntry(dn)
		for name, value := range attributes {
			entry.SetAttribute(name, [][]byte{[]byte(value)})
		}
		testutil.NoError(t, im.UpdateIndexes(nil, entry))
	}

	for _, tt := range []struct {
		attribute, value string
		prefix           bool
		want             []string
		known            bool
	}{
		{"cn", "alice smith", false, []string{"a"}, true},
		{"cn", "ALICE", true, []string{"a"}, true},
		{"cn", "alice ", true, []string{"a"}, true},
		{"cn", "alices", true, nil, true},
		{"cn", "", true, nil, false},
		{"cn", "\ufffd", false, nil, true},
		{"cn", long + "c", false, []string{"c", "d"}, true},
		{"cn", long, true, []string{"c", "d"}, true},
		{"telephoneNumber", "+9055501", false, []string{"a"}, true},
		{"telephoneNumber", "+90-5", true, []string{"a"}, true},
		{"telephoneNumber", "--", false, nil, false}, // Entry b matches, but its form is empty.
		{"labeledURI", "http://A", false, []string{"a"}, true},
		{"labeledURI", "http://a", false, nil, true},
		{"member", "commonName=a,dc=X", false, []string{"a"}, true},
		{"member", "cn=", true, nil, false}, // The type has no substring rule.
		{"objectClass", "2.5.6.6", false, []string{"a"}, true},
		{"objectClass", "unknownClass", false, nil, true},
		{"customattr", "Raw", false, []string{"a"}, true},
		{"customattr", "raw", false, nil, true},
	} {
		found, known, err := im.Candidates(tt.attribute, []byte(tt.value), tt.prefix, 10)
		testutil.NoError(t, err)
		slices.Sort(found)
		name := tt.attribute + "=" + tt.value[:min(len(tt.value), 20)]
		testutil.Equal(t, name+" is known", known, tt.known)
		if !slices.Equal(found, tt.want) {
			t.Errorf("%s finds %q, want %q", name, found, tt.want)
		}
	}
}

func TestKeysAreNotLongerThanAPageAllows(t *testing.T) {
	im := &IndexManager{schema: schema.Default()}
	testutil.Equal(t, "length of the key", len(im.key("cn", []byte(strings.Repeat("a", 2*MaxIndexedSize)))), MaxIndexedSize)
}
