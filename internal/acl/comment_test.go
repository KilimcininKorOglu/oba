package acl

import (
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// YAML 1.2, 6.6: a comment can follow a value on its line and is no part of it.
func TestCommentAfterRuleValueIsIgnored(t *testing.T) {
	t.Setenv("OBA_TEST_TARGET", "ou=a #1,dc=example,dc=com")
	config := testutil.Must(ParseACLYAML([]byte(`
version: 1 # version
defaultPolicy: "allow" # policy
rules: # list
  - target: "ou=users,dc=example,dc=com" # target
    subject: "*" # subject
    scope: base # scope
    rights: [read, search] # inline list
    attributes: # list
      - mail # item
    deny: true # switch
  - target: ${OBA_TEST_TARGET} # from the environment
    subject: "cn=b #2,dc=example,dc=com"
    rights: ["read"]
`)))(t)

	testutil.Equal(t, "policy", config.DefaultPolicy, "allow")
	testutil.Equal(t, "rules", len(config.Rules), 2)
	deny, other := config.Rules[0], config.Rules[1]
	testutil.Equal(t, "target", deny.Target, "ou=users,dc=example,dc=com")
	testutil.Equal(t, "subject", deny.Subject, "*")
	testutil.Equal(t, "scope", deny.Scope, ScopeBase)
	testutil.Equal(t, "rights", deny.Rights, Read|Search)
	testutil.Equal(t, "deny", deny.Deny, true)
	if !slices.Equal(deny.Attributes, []string{"mail"}) {
		t.Errorf("attributes = %q, want mail", deny.Attributes)
	}
	testutil.Equal(t, "target with a #", other.Target, "ou=a #1,dc=example,dc=com")
	testutil.Equal(t, "subject with a #", other.Subject, "cn=b #2,dc=example,dc=com")
}

// A denial for "mail # note" would protect no attribute.
func TestCommentAfterAttributeKeepsDenial(t *testing.T) {
	config := testutil.Must(ParseACLYAML([]byte("rules:\n  - target: \"dc=example,dc=com\"\n    subject: \"*\"\n    rights: [read]\n    attributes:\n      - mail # note\n    deny: true\n")))(t)
	testutil.Equal(t, "attribute", config.Rules[0].Attributes[0], "mail")
}
