package filter

import (
	"errors"
	"reflect"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// The examples of RFC 4515, 4 and the forms that its grammar does not allow.
func TestParseExtensibleFilters(t *testing.T) {
	for input, want := range map[string]*Filter{
		"(cn:caseExactMatch:=Fred Flintstone)": {Type: FilterExtensibleMatch, Attribute: "cn", Rule: "caseExactMatch", Value: []byte("Fred Flintstone")},
		"(cn:=Betty Rubble)":                   NewEqualityFilter("cn", []byte("Betty Rubble")),
		"(sn:dn:2.4.6.8.10:=Barney Rubble)":    {Type: FilterExtensibleMatch, Attribute: "sn", Rule: "2.4.6.8.10", DNAttributes: true, Value: []byte("Barney Rubble")},
		"(o:dn:=Ace Industry)":                 {Type: FilterExtensibleMatch, Attribute: "o", DNAttributes: true, Value: []byte("Ace Industry")},
		"(:1.2.3:=Wilma Flintstone)":           {Type: FilterExtensibleMatch, Rule: "1.2.3", Value: []byte("Wilma Flintstone")},
		"(:DN:2.4.6.8.10:=Dino)":               {Type: FilterExtensibleMatch, Rule: "2.4.6.8.10", DNAttributes: true, Value: []byte("Dino")},
		`(cn:=a:=b\2a)`:                        NewEqualityFilter("cn", []byte("a:=b*")),
	} {
		if got := testutil.Must(Parse(input))(t); !reflect.DeepEqual(got, want) {
			t.Errorf("Parse(%q) = %+v, want %+v", input, got, want)
		}
	}
	for input, want := range map[string]error{
		"(:=a)":                       ErrMissingAttribute,
		"(:dn:=a)":                    ErrMissingAttribute,
		"(cn::=a)":                    ErrInvalidFilter,
		"(cn:dn::=a)":                 ErrInvalidFilter,
		"(cn:caseExactMatch:dn:=a)":   ErrInvalidFilter,
		"(cn:caseExactMatch:=a*)":     ErrInvalidFilter,
		`(cn:caseExactMatch:=a\zz)`:   ErrInvalidFilter,
		"(cn:dn:caseExactMatch:x:=a)": ErrInvalidFilter,
	} {
		if got, err := Parse(input); !errors.Is(err, want) {
			t.Errorf("Parse(%q) = %+v, %v, want the error %v", input, got, err, want)
		}
	}
}

// RFC 4511, 4.5.1.7.7. The negation tells false from undefined.
func TestExtensibleMatch(t *testing.T) {
	entry := createTestEntry("uid=Alice+cn=Al,ou=Sales,dc=example,dc=com", map[string][]string{
		"uid": {"Alice"}, "cn": {"Alice Smith", "Al"}, "cn;lang-tr": {"Ayla"}, "sn": {"Smith"}, "description": {`a*b\c`},
		"uidNumber": {"1000"}, "telephoneNumber": {"+1 555 0100"}, "manager": {"uid=bob,dc=example,dc=com"}, "jpegPhoto": {"\xff\xd8"},
	})
	yes, no, undefined := isTrue, isFalse, isUndefined
	for text, want := range map[string]result{
		// A rule in place of the one of the type, by its name in any case or its OID.
		"(cn:caseExactMatch:=Alice Smith)": yes,
		"(cn:caseExactMatch:=alice smith)": no,
		"(cn:CASEEXACTMATCH:=Al)":          yes,
		"(cn:2.5.13.5:=al)":                no,
		"(cn:2.5.13.2:=al)":                yes,

		// Subtypes and options count as in each other filter.
		"(name:caseExactMatch:=Smith)":  yes,
		"(name:caseExactMatch:=smith)":  no,
		"(cn:caseExactMatch:=Ayla)":     yes,
		"(mail:caseIgnoreIA5Match:=a)":  no,
		`(jpegPhoto:2.5.13.17:=\ff\d8)`: yes,

		// Only a rule: each attribute that it suits.
		"(:caseExactMatch:=Smith)":                               yes,
		"(:caseExactMatch:=smith)":                               no,
		"(:integerMatch:=1000)":                                  yes,
		"(:distinguishedNameMatch:=UID=Bob, dc=example, dc=com)": yes,
		"(:distinguishedNameMatch:=uid=carol,dc=example,dc=com)": no,
		"(:caseExactMatch:=Sales)":                               no,

		// The names of the entry and of those above it.
		"(ou:=sales)":                   no,
		"(ou:dn:=sales)":                yes,
		"(ou:dn:caseExactMatch:=sales)": no,
		"(ou:dn:caseExactMatch:=Sales)": yes,
		"(:dn:caseExactMatch:=Sales)":   yes,
		"(dc:dn:=com)":                  yes,
		"(ou:dn:=marketing)":            no,

		// An ordering rule finds the smaller values (RFC 4517, 4.2.28).
		"(uidNumber:integerOrderingMatch:=1001)": yes,
		"(uidNumber:integerOrderingMatch:=1000)": no,
		"(sn:caseIgnoreOrderingMatch:=t)":        yes,

		// A substring rule reads its own syntax (RFC 4517, 3.3.30).
		`(cn:caseExactSubstringsMatch:=Al\2aSm\2ath)`:        yes,
		`(cn:caseExactSubstringsMatch:=Al\2aSm\2at)`:         no,
		`(cn:caseExactSubstringsMatch:=al\2a)`:               no,
		`(description:caseExactSubstringsMatch:=a\5c2Ab\2a)`: yes,
		`(description:caseExactSubstringsMatch:=\2a\5c5Cc)`:  yes,
		`(telephoneNumber:2.5.13.21:=\2a5550\2a)`:            yes,
		"(cn:caseExactSubstringsMatch:=Alice)":               undefined,
		`(cn:caseExactSubstringsMatch:=a\2a\2ab)`:            undefined,

		// Undefined: the rule is unknown or unsuitable, or the value is wrong.
		"(cn:1.2.3:=a)":                    undefined,
		"(:1.2.3:=a)":                      undefined,
		"(cn:wordMatch:=Alice)":            undefined,
		"(cn:integerMatch:=1)":             undefined,
		"(uidNumber:caseExactMatch:=1000)": undefined,
		"(uidNumber:integerMatch:=abc)":    undefined,
		"(:integerMatch:=abc)":             undefined,
		"(shoeSize:caseExactMatch:=a)":     undefined,
		"(jpegPhoto:dn:=a)":                undefined,
	} {
		f := testutil.Must(Parse(text))(t)
		e := NewEvaluator(nil)
		testutil.Equal(t, text, e.Evaluate(f, entry), want == isTrue)
		testutil.Equal(t, "not "+text, e.Evaluate(NewNotFilter(f), entry), want == isFalse)
	}
}
