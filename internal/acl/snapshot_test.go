package acl

import (
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/raft"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// Until the first change in the cluster the ACL file of each node applies. A
// snapshot must not change that, and after a change it must carry the rules.
func TestSnapshotHoldsOnlyRulesOfTheCluster(t *testing.T) {
	config := NewConfig()
	config.AddRule(NewACL("dc=example,dc=com", "self", Write))
	source := testutil.Must(NewManager(&ManagerConfig{EmbeddedConfig: config}))(t)
	testutil.Equal(t, "size of the snapshot without a change", len(testutil.Must(source.GetACLSnapshot())(t)), 0)

	rule := &raft.ACLRuleData{Target: "ou=secret,dc=example,dc=com", Subject: "*", Rights: []string{"read"}, Deny: true}
	testutil.NoError(t, source.AddRuleFromRaft(rule, -1))
	target := testutil.Must(NewManager(nil))(t)
	testutil.NoError(t, target.RestoreACLSnapshot(testutil.Must(source.GetACLSnapshot())(t)))
	testutil.Equal(t, "restored rules", len(target.GetConfig().Rules), 2)
	testutil.Equal(t, "leader still has to store the complete rules", target.HasSingleChanges(), true)

	complete := testutil.Must(source.Proposal(RemoveRule(0)))(t)
	testutil.NoError(t, source.ApplyFullConfigFromRaft(complete.Rules, complete.DefaultPolicy))
	testutil.NoError(t, target.RestoreACLSnapshot(testutil.Must(source.GetACLSnapshot())(t)))
	testutil.Equal(t, "rules after a complete change", len(target.GetConfig().Rules), 1)
	testutil.Equal(t, "single changes after a complete change", target.HasSingleChanges(), false)
}
