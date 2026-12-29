package config

import (
	"errors"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func namesConfig(baseDN, rootDN, target, subject string) *Config {
	config := DefaultConfig()
	config.Directory.BaseDN, config.Directory.RootDN = baseDN, rootDN
	config.ACL = ACLConfig{DefaultPolicy: "deny", Rules: []ACLRuleConfig{
		{Target: target, Subject: subject, Scope: "subtree", Rights: []string{"read"}},
	}}
	return config
}

// RFC 4514: a name with a wrong form is refused before the server starts, because
// a rule or a root account with such a name would have no effect.
func TestInvalidNamesAreRefused(t *testing.T) {
	const base, root = "dc=example,dc=com", "cn=admin,dc=example,dc=com"
	for name, config := range map[string]*Config{
		"plain":     namesConfig(base, root, "*", "authenticated"),
		"spellings": namesConfig("DC = example , 0.9.2342.19200300.100.1.25=com", `CN=Smith\2C Ann,dc=com`, "uid=*, ou=Users,dc=com", "SELF"),
		"escapes":   namesConfig(`o=A\, B`, "cn=#0C024869", `cn=a\,b,*,dc=com`, "Anonymous"),
	} {
		testutil.Equal(t, "errors of "+name, len(ValidateConfig(config)), 0)
	}
	for _, wrong := range []string{"admin", "dc=example,,dc=com", "dc=example,", `cn=a\`, `cn="a"`, "cn=a;b", "=a"} {
		for field, config := range map[string]*Config{
			"directory.baseDN":     namesConfig(wrong, root, "*", "self"),
			"directory.rootDN":     namesConfig(base, wrong, "*", "self"),
			"acl.rules[0].target":  namesConfig(base, root, wrong, "self"),
			"acl.rules[0].subject": namesConfig(base, root, "*", wrong),
		} {
			errs := ValidateConfig(config)
			var invalid ValidationError
			if len(errs) != 1 || !errors.As(errs[0], &invalid) || invalid.Field != field {
				t.Errorf("errors of %s %q = %v, want one for this field", field, wrong, errs)
			}
		}
	}
}
