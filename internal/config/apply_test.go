package config

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// TestParseConfigReadsListsAndObjects reads the forms that config.example.yaml
// documents for lists of objects, inline arrays and list items.
func TestParseConfigReadsListsAndObjects(t *testing.T) {
	config := testutil.Must(ParseConfig([]byte(`
acl:
  rules:
    - target: "*"
      subject: "authenticated"
      rights: ["read", "search"]
    - target: "ou=users,dc=example,dc=com"
      subject: "self"
      rights:
        - write
      attributes:
        - mail
        - cn
rest:
  corsOrigins:
    - https://example.com
cluster:
  enabled: true
  nodeID: 2
  raftAddr: ":4445"
  electionTimeout: 250ms
  snapshotInterval: 500
  peers:
    - id: 1
      addr: "node1:4445"
    - id: 2
      addr: "node2:4445"
logging:
  store:
    enabled: yes
    maxEntries: 100
    maxAge: 30d
`)))(t)

	wantRules := []ACLRuleConfig{
		{Target: "*", Subject: "authenticated", Rights: []string{"read", "search"}},
		{Target: "ou=users,dc=example,dc=com", Subject: "self", Rights: []string{"write"}, Attributes: []string{"mail", "cn"}},
	}
	if !reflect.DeepEqual(config.ACL.Rules, wantRules) {
		t.Errorf("rules = %+v, want %+v", config.ACL.Rules, wantRules)
	}
	wantPeers := []PeerConfig{{ID: 1, Addr: "node1:4445"}, {ID: 2, Addr: "node2:4445"}}
	if !reflect.DeepEqual(config.Cluster.Peers, wantPeers) {
		t.Errorf("peers = %+v, want %+v", config.Cluster.Peers, wantPeers)
	}
	testutil.Equal(t, "cluster.enabled", config.Cluster.Enabled, true)
	testutil.Equal(t, "cluster.nodeID", config.Cluster.NodeID, 2)
	testutil.Equal(t, "cluster.electionTimeout", config.Cluster.ElectionTimeout, 250*time.Millisecond)
	testutil.Equal(t, "cluster.snapshotInterval", config.Cluster.SnapshotInterval, 500)
	testutil.Equal(t, "logging.store.enabled", config.Logging.Store.Enabled, true)
	testutil.Equal(t, "logging.store.maxEntries", config.Logging.Store.MaxEntries, 100)
	testutil.Equal(t, "logging.store.maxAge", config.Logging.Store.MaxAge, 30*24*time.Hour)
}

func TestParseConfigRefusesInvalidPeerID(t *testing.T) {
	for _, id := range []string{"", "-1", "one"} {
		_, err := ParseConfig([]byte("cluster:\n  peers:\n    - id: " + id + "\n      addr: \"node1:4445\"\n"))
		if !errors.Is(err, ErrInvalidNumber) {
			t.Errorf("peer ID %q: error = %v, want ErrInvalidNumber", id, err)
		}
	}
}
