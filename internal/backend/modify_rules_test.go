package backend

import (
	"errors"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func change(kind ModificationType, attribute string, values ...string) Modification {
	return Modification{Type: kind, Attribute: attribute, Values: values}
}

// RFC 4511, 4.6 and appendix A.2. The equality of values comes from RFC 4519: the
// case of a mail or a uid does not count.
func TestModifyRefusesWhatTheEntryCannotTake(t *testing.T) {
	for name, tt := range map[string]struct {
		changes []Modification
		want    error
	}{
		"delete a missing attribute":  {[]Modification{change(ModDelete, "title")}, ErrNoSuchAttribute},
		"delete a missing value":      {[]Modification{change(ModDelete, "mail", "none@example.com")}, ErrNoSuchAttribute},
		"delete one of two values":    {[]Modification{change(ModDelete, "mail", "a@example.com", "none@example.com")}, ErrNoSuchAttribute},
		"delete a wrong password":     {[]Modification{change(ModDelete, "userPassword", "wrong")}, ErrNoSuchAttribute},
		"add an existing value":       {[]Modification{change(ModAdd, "mail", "A@Example.com")}, ErrValueExists},
		"add a value twice":           {[]Modification{change(ModAdd, "title", "Boss", "boss")}, ErrValueExists},
		"replace with equal values":   {[]Modification{change(ModReplace, "title", "Boss", "boss  ")}, ErrValueExists},
		"delete the naming attribute": {[]Modification{change(ModDelete, "uid")}, ErrNotAllowedOnRDN},
		"delete the naming value":     {[]Modification{change(ModAdd, "uid", "al"), change(ModDelete, "UID", "ALICE")}, ErrNotAllowedOnRDN},
		"replace the naming value":    {[]Modification{change(ModReplace, "uid", "al")}, ErrNotAllowedOnRDN},
		"a good change before a bad":  {[]Modification{change(ModAdd, "title", "Boss"), change(ModDelete, "l")}, ErrNoSuchAttribute},
	} {
		t.Run(name, func(t *testing.T) {
			b := newDirectory(t)
			testutil.NoError(t, b.Modify(testAliceDN, []Modification{change(ModReplace, "mail", "a@example.com", "b@example.com")}))
			checkUnchanged(t, b, func() {
				if err := b.Modify(testAliceDN, tt.changes); !errors.Is(err, tt.want) {
					t.Errorf("Modify() = %v, want %v", err, tt.want)
				}
			})
		})
	}
}

// RFC 4512, 2.5.1: without an equality rule, single values cannot be added or
// deleted. The whole attribute can.
func TestAttributesWithoutAnEqualityRule(t *testing.T) {
	b := newDirectory(t)
	root := b.As(testRootDN)
	testutil.NoError(t, b.Modify(testAliceDN, []Modification{change(ModAdd, "jpegPhoto", "\xff\x01", "\xff\x02")}))
	checkUnchanged(t, b, func() {
		for name, refused := range map[string]Modification{
			"add":    change(ModAdd, "jpegPhoto", "\xff\x03"),
			"delete": change(ModDelete, "jpegPhoto", "\xff\x01"),
		} {
			err := root.Modify(testAliceDN, []Modification{refused})
			code, _ := LDAPResult(err)
			testutil.Equal(t, name, code, ldap.ResultInappropriateMatching)
		}
		for attribute, want := range map[string]ldap.ResultCode{
			"jpegPhoto": ldap.ResultInappropriateMatching, "uid": ldap.ResultSuccess, "createTimestamp": ldap.ResultInvalidAttributeSyntax,
		} {
			_, err := root.Compare(testAliceDN, attribute, "abc")
			code, _ := LDAPResult(err)
			testutil.Equal(t, "compare of "+attribute, code, want)
		}
	})
	testutil.NoError(t, b.Modify(testAliceDN, []Modification{change(ModReplace, "jpegPhoto", "\xff\x03")}))
	testutil.NoError(t, b.Modify(testAliceDN, []Modification{change(ModDelete, "jpegPhoto")}))
	testutil.Equal(t, "jpegPhoto", testutil.Must(b.getEntry(testAliceDN))(t).HasAttribute("jpegphoto"), false)
}

func TestModifyAppliesTheChangesInOrder(t *testing.T) {
	photoA, photoB := "\xff\xfe\x01", "\xff\xfd\x01"
	for name, tt := range map[string]struct {
		attribute string
		changes   []Modification
		want      []string
	}{
		"replace of a missing attribute without values": {"title", []Modification{change(ModReplace, "title")}, nil},
		"delete by an equal value": {"mail", []Modification{
			change(ModReplace, "mail", "a@example.com", "b@example.com"), change(ModDelete, "mail", "A@EXAMPLE.COM"),
		}, []string{"b@example.com"}},
		"delete of the last value": {"title", []Modification{change(ModAdd, "title", "Boss"), change(ModDelete, "title", "Boss")}, nil},
		"the name comes back":      {"uid", []Modification{change(ModDelete, "uid"), change(ModAdd, "uid", "Alice")}, []string{"Alice"}},
		"a name in another spelling": {"seeAlso", []Modification{
			change(ModAdd, "seeAlso", "cn=A, dc=example"), change(ModDelete, "seeAlso", "CN=a,dc=example"),
		}, nil},
		"a phone number without its spaces": {"telephoneNumber", []Modification{
			change(ModAdd, "telephoneNumber", "+90 555-01"), change(ModDelete, "telephoneNumber", "+9055501"),
		}, nil},
		"binary values that are no text": {"jpegPhoto", []Modification{change(ModAdd, "jpegPhoto", photoA, photoB)}, []string{photoA, photoB}},
		"a value that no rule can compare": {"description", []Modification{
			change(ModAdd, "description", "a\ufffd", "b"), change(ModDelete, "description", "a\ufffd"),
		}, []string{"b"}},
		"a value with the sign of the lira": {"description", []Modification{
			change(ModAdd, "description", "Limit 5000 ₺"), change(ModDelete, "description", "limit  5000 ₺"),
		}, nil},
		// RFC 2079: the rule of labeledURI is caseExactMatch.
		"the case of an exact rule": {"labeledURI", []Modification{change(ModAdd, "labeledURI", "AAAA", "aaaa")}, []string{"AAAA", "aaaa"}},
	} {
		t.Run(name, func(t *testing.T) {
			b := newDirectory(t)
			testutil.NoError(t, b.Modify(testAliceDN, tt.changes))
			got := testutil.Must(b.getEntry(testAliceDN))(t).GetAttribute(tt.attribute)
			if !slices.Equal(got, tt.want) {
				t.Errorf("%s = %q, want %q", tt.attribute, got, tt.want)
			}
		})
	}
}
