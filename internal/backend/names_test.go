package backend

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// namesOf returns the names of the selected attributes.
func namesOf(attributes []Attribute) []string {
	names := make([]string, len(attributes))
	for i, attribute := range attributes {
		names[i] = attribute.Name
	}
	return names
}

func equality(attribute, value string) *filter.Filter {
	return filter.NewEqualityFilter(attribute, []byte(value))
}

// RFC 4512, 2.5 and RFC 4519: "2.5.4.3", "commonName" and "cn" are one attribute.
func TestOneAttributeHasManyNames(t *testing.T) {
	b := newDirectory(t)
	user := NewEntry(testCarolDN)
	user.Attributes = map[string][]string{
		"2.5.4.0": {"inetOrgPerson"}, "commonName": {"Carol"}, "2.5.4.3": {"Caroline"}, "SURNAME": {"Smith"}, "userid": {"carol"},
	}
	testutil.NoError(t, b.Add(user))
	checkValues(t, b, testCarolDN, "cn", "Carol", "Caroline")
	checkValues(t, b, testCarolDN, "sn", "Smith")
	checkValues(t, b, testCarolDN, "uid", "carol")

	testutil.NoError(t, b.Modify(testCarolDN, []Modification{
		change(ModDelete, "2.5.4.3", "Caroline"), change(ModAdd, "COMMONNAME", "Caro"), change(ModReplace, "2.5.4.4", "Jones"),
	}))
	checkValues(t, b, testCarolDN, "cn", "Carol", "Caro")
	checkValues(t, b, testCarolDN, "sn", "Jones")

	root := b.As(testRootDN)
	for _, name := range []string{"cn", "CN", "commonName", "2.5.4.3"} {
		if got := foundDNs(t, root, subtree(testBaseDN, equality(name, "caro"))); !slices.Equal(got, []string{testCarolDN}) {
			t.Errorf("a search for %s finds %q", name, got)
		}
		testutil.Equal(t, "compare "+name, testutil.Must(root.Compare(testCarolDN, name, "Caro"))(t), true)
	}
}

// RFC 4511, 4.7 and 4.1.7: the values of one attribute are a set, whatever name
// the client uses. RFC 4511, A.2: an unknown attribute has its own result code.
func TestWritesRefuseWrongNames(t *testing.T) {
	twice := newUser(testCarolDN, "carol")
	twice.SetAttribute("2.5.4.3", "CAROL")
	unknown := newUser(testCarolDN, "carol")
	unknown.SetAttribute("telefonNumber", "1")
	b := newDirectory(t)
	modify := func(changes ...Modification) error { return b.Modify(testAliceDN, changes) }
	checkUnchanged(t, b, func() {
		for name, tt := range map[string]struct{ err, want error }{
			"add with two names of one value":  {b.Add(twice), ErrValueExists},
			"add with an unknown attribute":    {b.Add(unknown), ErrUndefinedAttribute},
			"add with an unknown naming type":  {b.Add(device("box=1," + testBaseDN)), ErrInvalidDN},
			"add with an option in the name":   {b.Add(device("cn;lang-tr=1," + testBaseDN)), ErrInvalidDN},
			"change of an unknown attribute":   {modify(change(ModReplace, "telefonNumber", "1")), ErrUndefinedAttribute},
			"delete of an unknown attribute":   {modify(change(ModDelete, "telefonNumber")), ErrUndefinedAttribute},
			"change with an unknown option":    {modify(change(ModAdd, "cn;tr", "Alice")), ErrUndefinedAttribute},
			"change of a language range":       {modify(change(ModAdd, "cn;lang-tr-", "Alice")), ErrUndefinedAttribute},
			"delete of the name by its OID":    {modify(change(ModDelete, "0.9.2342.19200300.100.1.1")), ErrNotAllowedOnRDN},
			"rename to an unknown naming type": {b.ModifyDN(&ModifyDNRequest{DN: testAliceDN, NewRDN: "box=1"}), ErrInvalidDN},
		} {
			if !errors.Is(tt.err, tt.want) {
				t.Errorf("%s = %v, want %v", name, tt.err, tt.want)
			}
		}
		_, err := b.As(testRootDN).Compare(testAliceDN, "telefonNumber", "1")
		if !errors.Is(err, ErrUndefinedAttribute) {
			t.Errorf("compare = %v, want %v", err, ErrUndefinedAttribute)
		}
	})
	code, _ := LDAPResult(modify(change(ModDelete, "telefonNumber")))
	testutil.Equal(t, "result code", code, ldap.ResultUndefinedAttributeType)
}

// RFC 3866, 2.4 and 3.1: a change names one attribute exactly, and a search
// finds the attribute with every option and all its subtypes.
func TestOptionsMakeSubtypes(t *testing.T) {
	b := newDirectory(t)
	testutil.NoError(t, b.Modify(testAliceDN, []Modification{
		change(ModAdd, "cn;LANG-TR", "Alis"), change(ModAdd, "sn;lang-en-US;x-old", "Liddell"), change(ModAdd, "title;lang-tr", "Müdür"),
	}))
	root := b.As(testRootDN)
	for _, tt := range []struct {
		name, value string
		found       bool
	}{
		{"cn", "alis", true},
		{"cn;lang-tr", "alis", true},
		{"2.5.4.3;lang-", "alis", true},
		{"name", "alis", true},
		{"name", "müdür", true}, // title is a subtype of name (RFC 4519, 2.38)
		{"title", "müdür", true},
		{"cn;lang-en", "alis", false},
		{"cn;lang-tr", "alice", false},
		{"name;lang-en-", "liddell", true},
		{"name;lang-en-", "alice", false},
		{"cn;unknown", "alis", false},
	} {
		got := foundDNs(t, root, subtree(testBaseDN, equality(tt.name, tt.value)))
		testutil.Equal(t, tt.name+"="+tt.value, slices.Contains(got, testAliceDN), tt.found)
	}
	testutil.Equal(t, "compare a subtype", testutil.Must(root.Compare(testAliceDN, "name;lang-tr", "Alis"))(t), true)
	if _, err := root.Compare(testAliceDN, "cn;lang-de", "Alis"); !errors.Is(err, ErrNoSuchAttribute) {
		t.Errorf("compare a missing option = %v, want %v", err, ErrNoSuchAttribute)
	}

	testutil.NoError(t, b.Modify(testAliceDN, []Modification{change(ModDelete, "cn")}))
	checkValues(t, b, testAliceDN, "cn")
	checkValues(t, b, testAliceDN, "cn;lang-tr", "Alis")
}

// RFC 4511, 4.5.1.8, RFC 3673 and RFC 3866, 3.2.
func TestSelectReturnsStandardNames(t *testing.T) {
	b := newDirectory(t)
	testutil.NoError(t, b.Modify(testAliceDN, []Modification{
		change(ModAdd, "givenname", "Alice"), change(ModAdd, "cn;lang-tr", "Alis"), change(ModAdd, "sn;lang-en-us", "Liddell"),
		change(ModAdd, "userCertificate", "\x30\x00"), change(ModAdd, "OBADISABLED", "FALSE"),
	}))
	entry := testutil.Must(b.As(testRootDN).Get(testAliceDN))(t)
	user := []string{"cn", "cn;lang-tr", "givenName", "objectClass", "sn", "sn;lang-en-us", "uid", "userCertificate;binary"}
	operational := []string{"createTimestamp", "creatorsName", "entryDN", "entryUUID", "modifiersName", "modifyTimestamp", "obaChangeIndex", "obaDisabled", "pwdChangedTime", "structuralObjectClass", "subschemaSubentry"}
	all := slices.Sorted(slices.Values(append(slices.Clone(user), operational...)))
	for name, tt := range map[string]struct{ requested, want []string }{
		"no list":            {nil, user},
		"star":               {[]string{"*"}, user},
		"plus":               {[]string{"+"}, operational},
		"both":               {[]string{"*", "+"}, all},
		"none":               {[]string{"1.1"}, nil},
		"none and one":       {[]string{"1.1", "UID"}, []string{"uid"}},
		"star and one":       {[]string{"*", "entryuuid"}, append(slices.Clone(user), "entryUUID")},
		"unknown":            {[]string{"telefonNumber", "cn;tr"}, nil},
		"by OID, twice":      {[]string{"2.5.4.42", "givenName"}, []string{"givenName"}},
		"one with options":   {[]string{"commonName"}, []string{"cn", "cn;lang-tr"}},
		"one option":         {[]string{"cn;lang-tr"}, []string{"cn;lang-tr"}},
		"supertype":          {[]string{"name"}, []string{"cn", "cn;lang-tr", "givenName", "sn", "sn;lang-en-us"}},
		"language range":     {[]string{"name;lang-en-"}, []string{"sn;lang-en-us"}},
		"certificate":        {[]string{"usercertificate"}, []string{"userCertificate;binary"}},
		"certificate binary": {[]string{"userCertificate;binary"}, []string{"userCertificate;binary"}},
	} {
		got := namesOf(b.Select(tt.requested...).Of(entry))
		if slices.Sort(got); !slices.Equal(got, slices.Sorted(slices.Values(tt.want))) {
			t.Errorf("%s: selected %q, want %q", name, got, tt.want)
		}
	}
	if got := b.Select("cn;lang-tr").Of(entry); len(got) != 1 || !slices.Equal(got[0].Values, []string{"Alis"}) {
		t.Errorf("selected %v, want the value Alis", got)
	}
}

// A rule can use any name of a type, and a client cannot get around it with
// another name or an option.
func TestRulesHoldForEveryName(t *testing.T) {
	rule := func(right acl.Right, attributes ...string) *acl.ACL {
		return acl.NewACL(testUsersDN, testBobDN, right).WithAttributes(attributes...)
	}
	b := newSecuredDirectory(t,
		rule(acl.All, "surname").WithDeny(true), rule(acl.All, "2.5.4.3", "sn", "mail"),
		acl.NewACL(testUsersDN, "self", acl.All), acl.NewACL(testUsersDN, testAliceDN, acl.Search|acl.Read))
	testutil.NoError(t, b.Modify(testAliceDN, []Modification{change(ModAdd, "sn;lang-tr", "Gizli"), change(ModAdd, "cn;lang-tr", "Alis")}))
	bob := b.As(testBobDN)

	entry := testutil.Must(bob.Get(testAliceDN))(t)
	if got := namesOf(b.Select("*").Of(entry)); !slices.Equal(got, []string{"cn", "cn;lang-tr"}) {
		t.Errorf("bob reads %q, want only cn", got)
	}
	for _, name := range []string{"sn", "surname", "2.5.4.4", "sn;lang-tr", "name"} {
		if got := foundDNs(t, bob, subtree(testUsersDN, equality(name, "gizli"))); len(got) != 0 {
			t.Errorf("bob finds the hidden value by %s", name)
		}
	}

	checkUnchanged(t, b, func() {
		for _, name := range []string{"sn", "surname", "2.5.4.4", "2.5.4.4;x-a"} {
			checkRefused(t, "change of "+name, bob.Modify(testAliceDN, []Modification{change(ModReplace, name, "Changed")}))
			_, err := bob.Compare(testAliceDN, name, "Gizli")
			checkRefused(t, "compare of "+name, err)
		}
		// The state of an account is not in the rights of its owner.
		for _, name := range []string{"obaDisabled", "OBADISABLED;x-a", "pwdAccountLockedTime", "1.3.6.1.4.1.42.2.27.8.1.17"} {
			checkRefused(t, "own "+name, b.As(testAliceDN).Modify(testAliceDN, []Modification{change(ModReplace, name, "FALSE")}))
		}
	})
	testutil.NoError(t, bob.Modify(testAliceDN, []Modification{change(ModReplace, "commonName", "Changed")}))
	checkValues(t, b, testAliceDN, "cn", "Changed")
}

// RFC 4517, 4.2: a search and a compare find a value by the rule of its attribute,
// with an index and without one.
func TestSearchesFollowTheMatchingRules(t *testing.T) {
	b := newDirectory(t)
	user := newUser(testCarolDN, "carol")
	for name, value := range map[string]string{
		"cn": "Carol  Jones", "description": "Limit 5000 ₺ 😀", "telephoneNumber": "+90 555-01 02", "labeledURI": "http://example.com/A",
		"seeAlso": "UID=Alice, OU=users,dc=example,dc=com",
	} {
		user.SetAttribute(name, value)
	}
	user.Attributes["objectclass"] = append(user.Attributes["objectclass"], "posixAccount")
	user.SetAttribute("uidNumber", "1000")
	user.SetAttribute("gidNumber", "1000")
	user.SetAttribute("homeDirectory", "/home/carol")
	testutil.NoError(t, b.Add(user))
	created := testutil.Must(b.getEntry(testCarolDN))(t).GetAttribute("createtimestamp")
	testutil.Equal(t, "times", len(created), 1)

	root := b.As(testRootDN)
	for _, tt := range []struct {
		attribute, value string
		equal            bool
	}{
		{"cn", " carol jones ", true},
		{"cn", "caroljones", false},
		{"description", "limit  5000 ₺ 😀", true},
		{"description", "limit 5000 €", false},
		{"telephoneNumber", "+905550102", true},
		{"labeledURI", "http://example.com/A", true},
		{"labeledURI", "http://example.com/a", false},
		{"seeAlso", "userid=alice,2.5.4.11=Users,dc=example,dc=com", true},
		{"objectClass", "1.3.6.1.1.1.2.0", true},
		{"createTimestamp", strings.TrimSuffix(created[0], "Z") + "+0000", true},
	} {
		found := slices.Contains(foundDNs(t, root, subtree(testBaseDN, equality(tt.attribute, tt.value))), testCarolDN)
		testutil.Equal(t, tt.attribute+"="+tt.value, found, tt.equal)
		testutil.Equal(t, "compare "+tt.attribute+" with "+tt.value, testutil.Must(root.Compare(testCarolDN, tt.attribute, tt.value))(t), tt.equal)
	}
	for f, want := range map[*filter.Filter]bool{
		filter.NewGreaterOrEqualFilter("uidNumber", []byte("999")):                                      true,
		filter.NewLessOrEqualFilter("uidNumber", []byte("999")):                                         false,
		filter.NewGreaterOrEqualFilter("createTimestamp", []byte("20200101000000Z")):                    true,
		filter.NewNotFilter(equality("uidNumber", "abc")):                                               false,
		filter.NewNotFilter(equality("uidNumber", "7")):                                                 true,
		filter.NewApproxMatchFilter("cn", []byte("CAROL JONES")):                                        true,
		filter.NewSubstringFilter(&filter.SubstringFilter{Attribute: "cn", Initial: []byte("carol j")}): true,
	} {
		found := slices.Contains(foundDNs(t, root, subtree(testBaseDN, f)), testCarolDN)
		testutil.Equal(t, fmt.Sprintf("%v %s", f.Type, f.Attribute), found, want)
	}
}

// docs/ldap-design.md: no other name or spelling of a uid gets around the rule
// that a uid belongs to one user.
func TestUIDIsUniqueUnderEveryName(t *testing.T) {
	b := newDirectory(t)
	testutil.NoError(t, b.Add(newUser("cn=spaced,"+testUsersDN, "ali veli")))
	checkUnchanged(t, b, func() {
		if err := b.Add(newUser("cn=double,"+testUsersDN, "Ali  Veli ")); !errors.Is(err, engine.ErrUIDNotUnique) {
			t.Errorf("add with more spaces = %v, want %v", err, engine.ErrUIDNotUnique)
		}
		for _, name := range []string{"uid", "userid", "0.9.2342.19200300.100.1.1", "uid;x-a", "userid;lang-tr"} {
			user := NewEntry("cn=mallory," + testUsersDN)
			user.Attributes = map[string][]string{"objectClass": {"inetOrgPerson"}, "sn": {"M"}, name: {"alice"}}
			if err := b.Add(user); !errors.Is(err, engine.ErrUIDNotUnique) {
				t.Errorf("add with %s = %v, want %v", name, err, engine.ErrUIDNotUnique)
			}
		}
	})
}
