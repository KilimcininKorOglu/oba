package acl

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/raft"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// TestReplicatedRuleWithoutScopeCoversSubtree proves that a rule without a scope
// has the documented default in cluster mode too. With the base scope a deny rule
// protects one entry only.
func TestReplicatedRuleWithoutScopeCoversSubtree(t *testing.T) {
	rule := &raft.ACLRuleData{Target: "ou=secret,dc=example,dc=com", Subject: "*", Rights: []string{"read"}, Deny: true}
	manager := testutil.Must(NewManager(nil))(t)

	testutil.NoError(t, manager.AddRuleFromRaft(rule, -1))
	testutil.Equal(t, "scope of an added rule", manager.GetConfig().Rules[0].Scope, ScopeSubtree)

	testutil.NoError(t, manager.UpdateRuleFromRaft(rule, 0))
	testutil.Equal(t, "scope of an updated rule", manager.GetConfig().Rules[0].Scope, ScopeSubtree)
}

func TestIncompleteReplicatedRuleIsRefused(t *testing.T) {
	rules := map[string]*raft.ACLRuleData{
		"no rule":    nil,
		"no target":  {Subject: "*", Rights: []string{"read"}},
		"no subject": {Target: "*", Rights: []string{"read"}},
		"no rights":  {Target: "*", Subject: "*"},
		"bad right":  {Target: "*", Subject: "*", Rights: []string{"fly"}},
		"bad scope":  {Target: "*", Subject: "*", Rights: []string{"read"}, Scope: "galaxy"},
	}
	for name, rule := range rules {
		t.Run(name, func(t *testing.T) {
			stored := NewACL("dc=example,dc=com", "self", Write)
			config := NewConfig()
			config.AddRule(stored)
			manager := testutil.Must(NewManager(&ManagerConfig{EmbeddedConfig: config}))(t)

			if err := manager.AddRuleFromRaft(rule, -1); err == nil {
				t.Error("AddRuleFromRaft() = nil, want an error")
			}
			if err := manager.UpdateRuleFromRaft(rule, 0); err == nil {
				t.Error("UpdateRuleFromRaft() = nil, want an error")
			}
			testutil.Equal(t, "rule count", len(manager.GetConfig().Rules), 1)
			testutil.Equal(t, "stored rule", manager.GetConfig().Rules[0], stored)
		})
	}
}
