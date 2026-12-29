package acl

import (
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	aliceDN  = "uid=alice,ou=users,dc=example,dc=com"
	bobDN    = "uid=bob,ou=users,dc=example,dc=com"
	adminDN  = "uid=admin,dc=example,dc=com"
	usersDN  = "ou=users,dc=example,dc=com"
	groupsDN = "ou=groups,dc=example,dc=com"
	baseDN   = "dc=example,dc=com"
)

func keyOf(t *testing.T, types *schema.Schema, dn string) schema.Key {
	t.Helper()
	return testutil.Must(types.ParseDN(dn))(t).Key()
}

// accessOf returns the access of the user to the target with the rules and the
// default policy deny.
func accessOf(t *testing.T, user, target string, rules ...*ACL) Access {
	t.Helper()
	config := NewConfig()
	config.Rules = rules
	types := schema.Default()
	return NewEvaluator(config).AccessTo(types, keyOf(t, types, user), keyOf(t, types, target))
}

func TestDefaultPolicy(t *testing.T) {
	types := schema.Default()
	for policy, want := range map[string]bool{"allow": true, "deny": false} {
		config := NewConfig()
		config.SetDefaultPolicy(policy)
		access := NewEvaluator(config).AccessTo(types, keyOf(t, types, aliceDN), keyOf(t, types, usersDN))
		testutil.Equal(t, "entry with the policy "+policy, access.Allows(Read), want)
		testutil.Equal(t, "attribute with the policy "+policy, access.AllowsAttribute(Read, "mail"), want)
	}
	testutil.Equal(t, "without a configuration",
		NewEvaluator(nil).AccessTo(types, keyOf(t, types, aliceDN), keyOf(t, types, usersDN)).Allows(Read), false)
}

func TestFirstMatchWins(t *testing.T) {
	rules := []*ACL{NewACL("*", "anonymous", All).WithDeny(true), NewACL("*", "*", Read)}
	testutil.Equal(t, "anonymous", accessOf(t, "", usersDN, rules...).Allows(Read), false)
	testutil.Equal(t, "a user", accessOf(t, aliceDN, usersDN, rules...).Allows(Read), true)
}

func TestSubjects(t *testing.T) {
	services := "cn=*,ou=services,dc=example,dc=com" // From acl.example.yaml
	tests := []struct {
		subject, user, target string
		want                  bool
	}{
		{"anonymous", "", usersDN, true},
		{"anonymous", aliceDN, usersDN, false},
		{"Authenticated", aliceDN, usersDN, true},
		{"authenticated", "", usersDN, false},
		{"self", aliceDN, aliceDN, true},
		{"self", aliceDN, bobDN, false},
		{"self", "", aliceDN, false},
		{"self", "", "", false},
		{"*", aliceDN, usersDN, true},
		{"*", "", usersDN, true},
		{adminDN, adminDN, usersDN, true},
		{adminDN, aliceDN, usersDN, false},
		{adminDN, "uid=x," + adminDN, usersDN, false},
		{adminDN, "", usersDN, false},
		{services, "cn=backup,ou=services,dc=example,dc=com", aliceDN, true},
		{services, "CN=Backup, OU=Services, DC=Example, DC=Com", aliceDN, true},
		{services, "uid=backup,ou=services,dc=example,dc=com", aliceDN, false},
		{services, "cn=a,cn=backup,ou=services,dc=example,dc=com", aliceDN, false},
		{services, "ou=services,dc=example,dc=com", aliceDN, false},
		{services, aliceDN, aliceDN, false},
		{services, "", aliceDN, false},
	}
	for _, tt := range tests {
		t.Run(tt.subject+" for "+tt.user+" on "+tt.target, func(t *testing.T) {
			testutil.Equal(t, "access", accessOf(t, tt.user, tt.target, NewACL("*", tt.subject, Read)).Allows(Read), tt.want)
		})
	}
}

func TestTargets(t *testing.T) {
	tests := []struct {
		pattern string
		scope   Scope
		target  string
		want    bool
	}{
		{"*", ScopeSubtree, aliceDN, true},
		{"*", ScopeSubtree, "dc=com", true},
		{usersDN, ScopeBase, usersDN, true},
		{usersDN, ScopeBase, aliceDN, false},
		{usersDN, ScopeBase, baseDN, false},
		{usersDN, ScopeOne, aliceDN, true},
		{usersDN, ScopeOne, usersDN, false},
		{baseDN, ScopeOne, usersDN, true},
		{baseDN, ScopeOne, aliceDN, false},
		{groupsDN, ScopeOne, aliceDN, false},
		{baseDN, ScopeOne, "dc=com", false},
		{usersDN, ScopeSubtree, usersDN, true},
		{usersDN, ScopeSubtree, aliceDN, true},
		{baseDN, ScopeSubtree, aliceDN, true},
		{groupsDN, ScopeSubtree, aliceDN, false},
		{usersDN, ScopeSubtree, baseDN, false},
		{"uid=*," + usersDN, ScopeBase, aliceDN, true},
		{"UID=*,OU=Users,DC=Example,DC=Com", ScopeBase, bobDN, true},
		{"uid=*," + usersDN, ScopeBase, "cn=alice," + usersDN, false},
		{"*," + usersDN, ScopeBase, "cn=alice," + usersDN, true},
		{"uid=*," + baseDN, ScopeBase, aliceDN, false},
		{"*," + baseDN, ScopeSubtree, aliceDN, true},
	}
	for _, tt := range tests {
		t.Run(tt.pattern+" "+tt.scope.String()+" on "+tt.target, func(t *testing.T) {
			rule := NewACL(tt.pattern, "*", Read).WithScope(tt.scope)
			testutil.Equal(t, "access", accessOf(t, adminDN, tt.target, rule).Allows(Read), tt.want)
		})
	}
}

// RFC 4514: one name has many spellings. A deny rule must hold for all of them.
func TestDenyHoldsForEverySpelling(t *testing.T) {
	tests := []struct{ rule, target string }{
		{usersDN, "uid=alice, OU = Users ,dc=Example,dc=com"},
		{" ou = users , dc=example, dc=com", aliceDN},
		{usersDN, "uid=alice,2.5.4.11=users,0.9.2342.19200300.100.1.25=example,dc=com"},
		{"organizationalUnitName=users,dc=example,dc=com", aliceDN},
		{`cn=Smith\, Ann,` + baseDN, `cn=smith\2C ann,` + baseDN},
		{`cn=Smith\2c Ann,` + baseDN, `cn=Smith\, Ann,` + baseDN},
		{"cn=Ann+uid=1," + baseDN, "UID=1+CN=ann," + baseDN},
		{"cn=ann," + baseDN, "cn=#0C03416E6E," + baseDN},
		{"cn=ann  smith," + baseDN, `cn=\ Ann Smith\ ,` + baseDN},
		{`cn=\2a,` + baseDN, "cn=*," + baseDN},
		{"cn=*+uid=1," + baseDN, "uid=1+cn=ann," + baseDN},
	}
	for _, tt := range tests {
		t.Run(tt.rule+" on "+tt.target, func(t *testing.T) {
			deny, allow := NewACL(tt.rule, "*", Read).WithDeny(true), NewACL("*", "*", Read)
			testutil.Equal(t, "access", accessOf(t, bobDN, tt.target, deny, allow).Allows(Read), false)
		})
	}
	if !accessOf(t, "UID=Alice, OU=Users,dc=example,dc=com", "userid=ALICE,ou=users,dc=example,dc=com", NewACL("*", "self", Read)).Allows(Read) {
		t.Error("a user in another spelling is not self")
	}
}

// An escaped separator belongs to the value, so such a name is another entry.
func TestRuleDoesNotHoldForASimilarName(t *testing.T) {
	admins := "ou=admins,dc=example,dc=com"
	tests := []struct {
		rule   *ACL
		target string
	}{
		{NewACL(admins, "*", Read), `cn=x\,ou=admins,dc=example,dc=com`},
		{NewACL(admins, "*", Read), `cn=x\2cou\3dadmins,dc=example,dc=com`},
		{NewACL(`cn=\2a,`+baseDN, "*", Read), "cn=ann," + baseDN},
		{NewACL("cn=*,"+baseDN, "*", Read), "cn=ann+uid=1," + baseDN},
		{NewACL(baseDN, "*", Read), `cn=a\,dc=example,dc=com`},
	}
	for _, tt := range tests {
		t.Run(tt.rule.Target+" on "+tt.target, func(t *testing.T) {
			testutil.Equal(t, "access", accessOf(t, bobDN, tt.target, tt.rule).Allows(Read), false)
		})
	}
	oneLevel := NewACL(baseDN, "*", Read).WithScope(ScopeOne)
	testutil.Equal(t, "one level below the base", accessOf(t, bobDN, `cn=x\,ou=admins,dc=example,dc=com`, oneLevel).Allows(Read), true)
}

func TestRights(t *testing.T) {
	access := accessOf(t, aliceDN, usersDN, NewACL("*", "*", Read|Search))
	for right, want := range map[Right]bool{Read: true, Search: true, Write: false, Add: false, Delete: false, Compare: false} {
		testutil.Equal(t, right.String(), access.Allows(right), want)
	}
}

// Attribute names are case insensitive (RFC 4512, 2.5), and an option belongs to
// the attribute it follows.
func TestRuleAttributes(t *testing.T) {
	allowed := accessOf(t, aliceDN, bobDN, NewACL("*", "*", Read).WithAttributes("cn", "mail"))
	for attr, want := range map[string]bool{"cn": true, "mail": true, "userPassword": false, "telephoneNumber": false} {
		testutil.Equal(t, "allowed "+attr, allowed.AllowsAttribute(Read, attr), want)
	}

	denied := accessOf(t, aliceDN, aliceDN,
		NewACL(usersDN, "*", Read|Search).WithAttributes("userPassword").WithDeny(true),
		NewACL(usersDN, "*", Read|Search))
	for attr, want := range map[string]bool{"userpassword": false, "USERPASSWORD": false, "userPassword;x-test": false, "mail": true} {
		testutil.Equal(t, "not denied "+attr, denied.AllowsAttribute(Read, attr), want)
	}
	// A rule that denies one attribute leaves the rest of the entry accessible.
	testutil.Equal(t, "read entry", denied.Allows(Read), true)
	testutil.Equal(t, "search entry", denied.Allows(Search), true)
}

func TestRulesTogether(t *testing.T) {
	const secretDN, infoDN = "cn=secret,ou=sensitive,dc=example,dc=com", "cn=info,ou=public,dc=example,dc=com"
	rules := []*ACL{
		NewACL("ou=sensitive,dc=example,dc=com", "anonymous", All).WithDeny(true),
		NewACL("*", adminDN, All),
		NewACL(usersDN, "authenticated", Read|Search),
		NewACL(usersDN, "self", Write),
		NewACL("ou=public,dc=example,dc=com", "*", Read),
	}
	tests := []struct {
		user, target string
		right        Right
		want         bool
	}{
		{"", secretDN, Read, false},
		{"", infoDN, Read, true},
		{"", aliceDN, Read, false},
		{adminDN, secretDN, Write, true},
		{adminDN, aliceDN, Delete, true},
		{aliceDN, bobDN, Read, true},
		{aliceDN, usersDN, Search, true},
		{aliceDN, bobDN, Write, false},
		{aliceDN, aliceDN, Write, true},
		{aliceDN, aliceDN, Delete, false},
		{aliceDN, infoDN, Read, true},
	}
	for _, tt := range tests {
		t.Run(tt.user+" "+tt.right.String()+" "+tt.target, func(t *testing.T) {
			testutil.Equal(t, "access", accessOf(t, tt.user, tt.target, rules...).Allows(tt.right), tt.want)
		})
	}
}

// docs/ldap-design.md: a rule with an unknown type matches nothing, the server
// logs a warning, and the rule works as soon as the schema has the type.
func TestRuleWithAnUnknownType(t *testing.T) {
	var output bytes.Buffer
	logger := logging.NewDefault()
	logger.SetOutput(&output)
	config := NewConfig()
	config.Rules = []*ACL{NewACL("badge=*,"+usersDN, "*", All).WithDeny(true), NewACL("*", "*", Read)}
	m := testutil.Must(NewManager(&ManagerConfig{EmbeddedConfig: config, Logger: logger}))(t)

	before := schema.Default()
	for range 3 {
		testutil.Equal(t, "another entry", m.AccessTo(before, "", keyOf(t, before, aliceDN)).Allows(Read), true)
	}
	testutil.Equal(t, "warnings", strings.Count(output.String(), "ACL rule has no effect"), 1)

	own := testutil.Must(schema.Merge(nil, []byte("attributeTypes: ( 1.3.6.1.4.1.99999.1.2 NAME 'badge' "+
		"EQUALITY caseIgnoreMatch SYNTAX 1.3.6.1.4.1.1466.115.121.1.15 )\n"), time.Now()))(t)
	after := testutil.Must(schema.WithDefinitions(own))(t)
	testutil.Equal(t, "the denied entry", m.AccessTo(after, "", keyOf(t, after, "badge=7,"+usersDN)).Allows(Read), false)
	testutil.Equal(t, "another entry", m.AccessTo(after, "", keyOf(t, after, aliceDN)).Allows(Read), true)
}

// A rule that no entry can match would look like protection.
func TestRuleWithAWrongNameIsRefused(t *testing.T) {
	for _, name := range []string{"users", "=x,dc=com", "ou=users,,dc=com", `cn=a\`, `cn=a"b,dc=com`, "cn=a;b", "everyone", "cn=#zz"} {
		for part, rule := range map[string]*ACL{"target": NewACL(name, "*", Read), "subject": NewACL("*", name, Read)} {
			if err := ValidateRule(rule); !errors.Is(err, ErrInvalidName) {
				t.Errorf("%s %q: error = %v, want %v", part, name, err, ErrInvalidName)
			}
			config := NewConfig()
			config.AddRule(rule)
			testutil.Equal(t, part+" "+name+" in a configuration", len(ValidateConfig(config)), 1)
			if _, err := ParseACLYAML([]byte(configToYAML(config))); !errors.Is(err, ErrInvalidName) && !errors.Is(err, ErrInvalidYAML) {
				t.Errorf("%s %q in a file: error = %v, want %v", part, name, err, ErrInvalidName)
			}
		}
	}
	testutil.Equal(t, "rule for a type of the operator", ValidateRule(NewACL("badge=*,dc=com", "SELF", Read)), nil)
}
