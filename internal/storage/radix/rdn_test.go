package radix

import (
	"slices"
	"testing"
)

// The examples come from RFC 4514, 2.4 and 4.
func TestParseRDN(t *testing.T) {
	for rdn, want := range map[string][]AttributeValue{
		"UID=jsmith":                   {{"uid", "jsmith"}},
		"OU=Sales+CN=J.  Smith":        {{"ou", "Sales"}, {"cn", "J.  Smith"}},
		`CN=James \"Jim\" Smith\, III`: {{"cn", `James "Jim" Smith, III`}},
		`CN=Before\0dAfter`:            {{"cn", "Before\rAfter"}},
		`CN=Lu\C4\8Di\C4\87`:           {{"cn", "Lučić"}},
		`cn=C\+\+ team`:                {{"cn", "C++ team"}},
		`cn=back\\slash`:               {{"cn", `back\slash`}},
		`cn=a=b`:                       {{"cn", "a=b"}},
		`cn=x+`:                        nil,
		"cn":                           nil,
		`cn=x\`:                        nil,
		"":                             nil,
		"=x":                           nil,
	} {
		got, err := ParseRDN(rdn)
		if (err != nil) != (want == nil) || !slices.Equal(got, want) {
			t.Errorf("ParseRDN(%q) = %q, %v, want %q", rdn, got, err, want)
		}
	}
}
