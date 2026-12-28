package main

import (
	"context"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

func startSingleNodeCluster(t *testing.T, dataDir, raftDir string) *LDAPServer {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Directory.BaseDN = "dc=example,dc=com"
	cfg.Cluster = config.ClusterConfig{
		Enabled:  true,
		NodeID:   1,
		RaftAddr: "127.0.0.1:0",
		DataDir:  raftDir,
		Peers:    []config.PeerConfig{{ID: 1, Addr: "127.0.0.1:0"}},
	}
	srv, err := newOfflineServer(cfg, dataDir)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return srv
}

func addClusterUser(t *testing.T, srv *LDAPServer, uid string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !srv.clusterBackend.IsLeader(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the node did not become the leader")
		}
	}
	entry := backend.NewEntry("uid=" + uid + ",ou=users,dc=example,dc=com")
	entry.SetAttribute("objectClass", "inetOrgPerson", "organizationalPerson", "person", "top")
	entry.SetAttribute("uid", uid)
	entry.SetAttribute("cn", uid)
	entry.SetAttribute("sn", uid)
	if err := srv.backend.Add(entry); err != nil {
		t.Fatalf("add %s below ou=users: %v", uid, err)
	}
}

// A cluster node resets its database at each start. The base entries are not in
// the Raft log, but clients must find them and must be able to add below them.
func TestClusterStartKeepsBaseEntries(t *testing.T) {
	dataDir, raftDir := t.TempDir(), t.TempDir()
	for _, uid := range []string{"first", "second"} {
		srv := startSingleNodeCluster(t, dataDir, raftDir)
		addClusterUser(t, srv, uid)
		for _, dn := range []string{"dc=example,dc=com", "ou=users,dc=example,dc=com", "ou=groups,dc=example,dc=com"} {
			iter := srv.engine.SearchByDN(nil, dn, storage.ScopeBase)
			if !iter.Next() {
				t.Errorf("a search does not find %s", dn)
			}
			iter.Close()
		}
		if err := srv.Stop(context.Background()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	}
}
