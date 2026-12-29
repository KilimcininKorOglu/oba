package schema

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 4512, 2.5: a type has several names and an OID, and neither the case nor
// the order of the options counts. RFC 4519 names the types.
func TestDescribeFindsOneNameForEachAttribute(t *testing.T) {
	s := LoadDefaultSchema()
	for text, want := range map[string]string{
		"cn":                               "cn",
		"CommonName":                       "cn",
		"2.5.4.3":                          "cn",
		"GIVENNAME":                        "givenName",
		"objectclass":                      "objectClass",
		"cn;LANG-TR":                       "cn;lang-tr",
		"2.5.4.3;x-b;lang-tr;x-a":          "cn;lang-tr;x-a;x-b",
		"cn;x-a;X-A":                       "cn;x-a",
		"userCertificate":                  "userCertificate;binary", // RFC 4523, 2
		"usercertificate;BINARY":           "userCertificate;binary",
		"certificateRevocationList;binary": "certificateRevocationList;binary",
	} {
		description, known := s.Describe(text)
		if !known {
			t.Errorf("%s is not recognized", text)
			continue
		}
		testutil.Equal(t, text, description.String(), want)
	}
	plain, _ := s.Describe("userCertificate")
	binary, _ := s.Describe("userCertificate;binary")
	testutil.Equal(t, "stored name of a certificate", binary.Key(), plain.Key())
}

// RFC 4512, 2.5.1 and 2.5.2: an unknown type or option makes the description
// unknown. RFC 3866, 2.1 sets the form of a language tag.
func TestDescribeRefusesUnknownDescriptions(t *testing.T) {
	s := LoadDefaultSchema()
	for _, text := range []string{
		"", ";lang-tr", "telefonNumber", "1.1", "*", "+", "2.5.4", " cn",
		"cn;", "cn;;lang-tr", "cn;tr", "cn;x-", "cn;x-a b", "cn;x-ğ", "cn;binary",
		"cn;lang-1", "cn;lang-en--us", "cn;lang-abcdefghi", "cn;lang--", "cn;lang-t_r",
	} {
		if description, known := s.Describe(text); known {
			t.Errorf("%q is recognized as %s", text, description)
		}
	}
}

// The attribute lists come from the examples of RFC 3866, 2.2, 3.1 and 3.2, and
// from RFC 4512, 2.5.2.1.
func TestCoversSubtypesAndOptions(t *testing.T) {
	s := LoadDefaultSchema()
	for _, tt := range []struct {
		wanted, attribute string
		want              bool
	}{
		{"name", "cn", true},
		{"name", "sn;lang-en", true},
		{"cn", "name", false},
		{"cn", "sn", false},
		{"cn", "cn;lang-tr", true},
		{"cn;lang-tr", "cn", false},
		{"cn;lang-en", "cn;lang-en-us", false},
		{"cn;x-a", "cn;lang-tr;x-a", true},
		{"cn;lang-tr;x-a", "cn;x-a", false},
		{"name;lang-en-", "objectClass", false},
		{"name;lang-en-", "name;lang-en-US", true},
		{"name;lang-en-", "CN;lang-en-US;x-foobar", true},
		{"name;lang-en-", "CN;lang-en;x-foobar", true},
		{"name;lang-en-", "CN;x-foobar", false},
		{"name;lang-en-", "name", false},
		{"name;lang-en-", "SN;lang-en-GB;lang-en-US", true},
		{"name;lang-en-", "name;lang-fr", false},
		{"cn;lang-en-", "cn;lang-eng", false},
		{"cn;lang-", "cn;lang-de", true},
		{"cn;lang-", "cn;x-a", false},
		{"sn;lang-de-;lang-gem-", "sn;lang-de;lang-gem-x", true},
		{"sn;lang-de-;lang-gem-", "sn;lang-de", false},
	} {
		wanted, wantedKnown := s.Describe(tt.wanted)
		attribute, known := s.Describe(tt.attribute)
		if !wantedKnown || !known {
			t.Errorf("%s or %s is not recognized", tt.wanted, tt.attribute)
			continue
		}
		testutil.Equal(t, tt.wanted+" covers "+tt.attribute, s.Covers(wanted, attribute), tt.want)
	}
}
