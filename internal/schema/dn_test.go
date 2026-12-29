package schema

import (
	"errors"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func mustParse(t *testing.T, dn string) DN {
	t.Helper()
	return testutil.Must(Default().ParseDN(dn))(t)
}

// The examples of RFC 4514, 4, with the value that each names.
func TestExamplesOfRFC4514(t *testing.T) {
	for text, want := range map[string]NameValue{
		"UID=jsmith,DC=example,DC=net":                    {"uid", "jsmith"},
		"OU=Sales+CN=J.  Smith,DC=example,DC=net":         {"ou", "Sales"},
		`CN=James \"Jim\" Smith\, III,DC=example,DC=net`:  {"cn", `James "Jim" Smith, III`},
		`CN=Before\0dAfter,DC=example,DC=net`:             {"cn", "Before\rAfter"},
		`CN=Lu\C4\8Di\C4\87`:                              {"cn", "Lučić"},
		`CN=\23x\=\<\>\;\5c\20,DC=example,DC=net`:         {"cn", `#x=<>;\ `},
		"cn=#0C024869,dc=example,dc=net":                  {"cn", "Hi"},
		"2.5.4.3=Hi , 0.9.2342.19200300.100.1.25=example": {"cn", "Hi"},
		`cn=\ Hi\ ,dc=example,dc=net`:                     {"cn", " Hi "},
		"cn=a=b,dc=net":                                   {"cn", "a=b"},
	} {
		testutil.Equal(t, text, mustParse(t, text).Name().Values[0], want)
	}
	// The type of this example is unknown, so its form is right but no entry has it.
	const unknown = "1.3.6.1.4.1.1466.0=#04024869"
	testutil.NoError(t, CheckDN(unknown))
	if _, err := Default().ParseDN(unknown); !errors.Is(err, ErrUnknownName) || !errors.Is(err, ErrDN) {
		t.Errorf("unknown type: error = %v, want %v", err, ErrUnknownName)
	}
}

// RFC 4517, 4.2.15: two DNs are equal when their names have the same values by
// the equality rule of each type, in any order inside one name.
func TestKeysOfEqualNames(t *testing.T) {
	groups := [][]string{
		{`cn=Smith\, Ann,dc=c`, `CN=smith\2c ann,dc=c`, `2.5.4.3= Smith\2C  Ann , DC=C`, `commonName=\20smith\, ann\20,dc=c`, `cn=#0C0A536D6974682C20416E6E,dc=c`},
		{"cn=a+uid=b,dc=c", "UID=B + CN=A,dc=c", "userid=b+cn=a,dc=c"},
		{"cn=a,uid=b,dc=c"},
		{`cn=a\+uid\=b,dc=c`, "cn=a\\2buid=b,dc=c"},
		{`cn=a\,dc\=c`, `cn=a\2cdc=c`},
		{"cn=a,dc=c"},
		{"uid=a,dc=c"},
		{"cn=\u0130,dc=c", `cn=\C4\B0,dc=c`},
		{"cn=i,dc=c"},
		{"uidNumber=10,dc=c"},
		{"uidNumber=100,dc=c"},
		{`cn=\2a,dc=c`, "cn=*,dc=c"},
		{"", "  "},
	}
	seen := make(map[Key]string)
	for _, group := range groups {
		key := mustParse(t, group[0]).Key()
		if other, known := seen[key]; known {
			t.Errorf("%q and %q have the same key", group[0], other)
		}
		seen[key] = group[0]
		for _, dn := range group {
			testutil.Equal(t, "key of "+dn, mustParse(t, dn).Key(), key)
		}
	}
}

func TestInvalidNames(t *testing.T) {
	for _, dn := range []string{
		"cn", "=a", "cn=a,", ",cn=a", "cn=a,,dc=b", "cn=a+", "+cn=a", `cn=a\`, `cn=a\g`, `cn=a\4`, `cn="a"`, "cn=a;b", "cn=<a>",
		"cn=#", "cn=#0", "cn=#zz", "cn=#0C05", "cn=\xff", `cn=\ff`, "cn=a\x00b", "cn;lang-tr=a", "c n=a", "1cn=a", "2.05.4=a", "OID.2.5.4.3=a",
		"cn=a+commonName=b", "uidNumber=x",
	} {
		if name, err := Default().ParseDN(dn); !errors.Is(err, ErrDN) {
			t.Errorf("ParseDN(%q) = %q, %v, want %v", dn, name, err, ErrDN)
		}
	}
}

// docs/ldap-design.md: the written name stays, only the spaces around types and
// values go.
func TestWrittenNameStays(t *testing.T) {
	dn := mustParse(t, ` CN = Smith\2C  Ann\  + UID=1 , OU=Users,dc=Example`)
	testutil.Equal(t, "written", dn.String(), `CN=Smith\2C  Ann\ +UID=1,OU=Users,dc=Example`)
	testutil.Equal(t, "depth", dn.Depth(), 3)
	testutil.Equal(t, "parent", dn.Above(1).String(), "OU=Users,dc=Example")
	testutil.Equal(t, "above the top", dn.Above(9).Depth(), 0)
	testutil.Equal(t, "moved", dn.Lowest(1).Below(mustParse(t, "DC=New")).String(), `CN=Smith\2C  Ann\ +UID=1,DC=New`)
	testutil.Equal(t, "key of the parent", dn.Key().Parent(), dn.Above(1).Key())
	testutil.Equal(t, "levels of the key", len(dn.Key().Names()), 3)
}

// A comma in a value makes no level, so such an entry is not below the base.
func TestKeyTellsWhatIsBelow(t *testing.T) {
	base := mustParse(t, "OU=b,dc=c").Key()
	for dn, want := range map[string]bool{
		"ou=B, dc=c": true, "cn=a,ou=b,dc=c": true, "cn=x,cn=a,ou=b,dc=c": true,
		`cn=a\,ou=b,dc=c`: false, "ou=ab,dc=c": false, "dc=c": false, "": false,
	} {
		testutil.Equal(t, dn+" is within", mustParse(t, dn).Key().IsWithin(base), want)
		testutil.Equal(t, dn+" is within the root", mustParse(t, dn).Key().IsWithin(""), true)
	}
}
