package acl

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	aliceDN = "uid=alice,ou=users,dc=example,dc=com"
	usersDN = "ou=users,dc=example,dc=com"
)

func evaluatorOf(rules ...*ACL) *Evaluator {
	config := NewConfig()
	config.Rules = rules
	return NewEvaluator(config)
}

// acl.example.yaml documents "cn=*,ou=services,dc=example,dc=com" as a subject.
func TestSubjectWildcard(t *testing.T) {
	e := evaluatorOf(NewACL("dc=example,dc=com", "cn=*,ou=services,dc=example,dc=com", Read))
	for bindDN, want := range map[string]bool{
		"cn=backup,ou=services,dc=example,dc=com":      true,
		"CN=Backup, OU=Services, DC=Example, DC=Com":   true,
		"uid=backup,ou=services,dc=example,dc=com":     false,
		"cn=a,cn=backup,ou=services,dc=example,dc=com": false,
		"ou=services,dc=example,dc=com":                false,
		aliceDN:                                        false,
		"":                                             false,
	} {
		testutil.Equal(t, "bind DN "+bindDN, e.CanRead(bindDN, aliceDN), want)
	}
}

// Spaces around the parts of a DN have no meaning, and an escaped comma belongs
// to the value (RFC 4514).
func TestDNsAreComparedByTheirParts(t *testing.T) {
	admins := "ou=admins,dc=example,dc=com"
	tests := []struct {
		name     string
		rule     *ACL
		bindDN   string
		targetDN string
		want     bool
	}{
		{"target with spaces", NewACL(usersDN, "*", Read), "", "uid=alice, ou=users , dc = example,dc=com", true},
		{"rule with spaces", NewACL("ou=users, dc=example, dc=com", "*", Read), "", aliceDN, true},
		{"self with spaces", NewACL(usersDN, "self", Read), "uid=alice, ou=users, dc=example, dc=com", aliceDN, true},
		{"subject with spaces", NewACL("*", aliceDN, Read), "UID=alice, ou=users,dc=example,dc=com", admins, true},
		{"escaped comma in the target", NewACL(admins, "*", Read), "", `cn=x\,ou=admins,dc=example,dc=com`, false},
		{"escaped comma one level", NewACL("dc=example,dc=com", "*", Read).WithScope(ScopeOne), "", `cn=x\,ou=admins,dc=example,dc=com`, true},
		{"suffix without a separator", NewACL("dc=example,dc=com", "*", Read).WithScope(ScopeOne), "", "xdc=example,dc=com", false},
		{"base scope excludes a child", NewACL(usersDN, "*", Read).WithScope(ScopeBase), "", aliceDN, false},
		{"one scope excludes the base", NewACL(usersDN, "*", Read).WithScope(ScopeOne), "", usersDN, false},
		{"anonymous is not self", NewACL("*", "self", Read), "", "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testutil.Equal(t, "access", evaluatorOf(tt.rule).CanRead(tt.bindDN, tt.targetDN), tt.want)
		})
	}
}
