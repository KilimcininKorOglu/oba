package schema

import (
	"errors"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/ldap-design.md, Names of Entries: a star stands for one whole name or for
// one whole value, and an escaped star is a plain character.
func TestPatternsOfNames(t *testing.T) {
	for _, tt := range []struct {
		pattern, dn string
		levels      int
		matches     bool
	}{
		{"uid=*,ou=users,dc=c", "UID=ann, OU=Users,DC=c", 0, true},
		{"uid=*,ou=users,dc=c", "cn=x,uid=ann,ou=users,dc=c", 1, true},
		{"uid=*,ou=users,dc=c", "cn=ann,ou=users,dc=c", 0, false},
		{"uid=*,ou=users,dc=c", "ou=users,dc=c", 0, false},
		{"uid=*,ou=users,dc=c", `uid=a\,ou=users,dc=c`, 0, false},
		{"userid=*,ou=users,dc=c", "uid=ann,ou=users,dc=c", 0, true},
		{"*,dc=c", "cn=a+uid=b,dc=c", 0, true},
		{"*,dc=c", "dc=c", 0, false},
		{"*", "dc=c", 0, true},
		{"*", "cn=a,dc=c", 1, true},
		{"cn=*+uid=b,dc=c", "uid=B+cn=a,dc=c", 0, true},
		{"cn=*+uid=b,dc=c", "cn=a,dc=c", 0, false},
		{"cn=*,dc=c", "cn=a+uid=b,dc=c", 0, false},
		{`cn=\2a,dc=c`, "cn=*,dc=c", 0, true},
		{`cn=\2a,dc=c`, "cn=a,dc=c", 0, false},
		{"cn=a*,dc=c", "cn=ab,dc=c", 0, false},
		{"", "dc=c", 1, true},
	} {
		pattern := testutil.Must(Default().ParsePattern(tt.pattern))(t)
		levels, matches := pattern.Levels(mustParse(t, tt.dn).Key())
		if levels = max(levels, 0); matches != tt.matches || matches && levels != tt.levels {
			t.Errorf("%q against %q = %d, %t, want %d, %t", tt.pattern, tt.dn, levels, matches, tt.levels, tt.matches)
		}
	}
}

func TestInvalidPatterns(t *testing.T) {
	for _, pattern := range []string{"uid=*,,dc=c", "*,", "uid", "*+cn=a", `cn=a\`, "=*"} {
		testutil.Equal(t, "form of "+pattern, errors.Is(CheckPattern(pattern), ErrDN), true)
		_, err := Default().ParsePattern(pattern)
		testutil.Equal(t, "pattern "+pattern, errors.Is(err, ErrDN) && !errors.Is(err, ErrUnknownName), true)
	}
	for _, pattern := range []string{"nosuchtype=*,dc=c", "uidNumber=x,dc=c"} {
		testutil.NoError(t, CheckPattern(pattern))
		_, err := Default().ParsePattern(pattern)
		testutil.Equal(t, "pattern "+pattern, errors.Is(err, ErrUnknownName), true)
	}
}
