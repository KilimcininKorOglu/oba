package main

import (
	"context"
	"errors"
	"maps"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/raft"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const clusterUsers = "ou=users,dc=example,dc=com"

var clusterBaseDNs = []string{"dc=example,dc=com", clusterUsers, "ou=groups,dc=example,dc=com"}

var lastPort atomic.Uint32

// freeAddr returns a local address that no one listens on, each time another
// one. The ports are below the range from which the system takes the ports of
// outgoing connections. Otherwise a connection could take the port before the
// server starts, or while it restarts.
func freeAddr(t *testing.T) string {
	t.Helper()
	const first, count = 20000, 12000
	for range count {
		port := first + (uint32(os.Getpid())+lastPort.Add(1))%count
		addr := net.JoinHostPort("127.0.0.1", strconv.FormatUint(uint64(port), 10))
		listener, err := net.Listen("tcp", addr)
		if errors.Is(err, syscall.EADDRINUSE) {
			continue
		}
		testutil.NoError(t, err)
		testutil.NoError(t, listener.Close())
		return addr
	}
	t.Fatal("no free port")
	return ""
}

const clusterACL = `defaultPolicy: deny
rules:
  - target: "ou=users,dc=example,dc=com"
    subject: "authenticated"
    rights: [read]
`

// aclFileIn returns the ACL file of a node. It writes one at the first start.
func aclFileIn(t *testing.T, nodeDir string) string {
	t.Helper()
	path := filepath.Join(nodeDir, "acl.yaml")
	_, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		testutil.NoError(t, os.MkdirAll(nodeDir, 0o700))
		err = os.WriteFile(path, []byte(clusterACL), 0o600)
	}
	testutil.NoError(t, err)
	return path
}

// startCluster starts one server for each peer, with its data below dir. Each
// change edits the configuration of every node.
func startCluster(t *testing.T, dir string, peers []config.PeerConfig, changes ...func(nodeDir string, cfg *config.Config)) []*LDAPServer {
	t.Helper()
	var servers []*LDAPServer
	for _, peer := range peers {
		servers = append(servers, startNode(t, dir, peer, peers, changes...))
	}
	return servers
}

// startNode starts the server of one peer.
func startNode(t *testing.T, dir string, peer config.PeerConfig, peers []config.PeerConfig, changes ...func(nodeDir string, cfg *config.Config)) *LDAPServer {
	t.Helper()
	nodeDir := filepath.Join(dir, strconv.FormatUint(peer.ID, 10))
	cfg := config.DefaultConfig()
	cfg.ACLFile = aclFileIn(t, nodeDir)
	cfg.Directory = config.DirectoryConfig{BaseDN: "dc=example,dc=com", RootDN: rootDN, RootPassword: rootPW}
	cfg.REST.Enabled = true
	cfg.REST.Address = freeAddr(t)
	cfg.Cluster = config.ClusterConfig{
		Enabled:  true,
		NodeID:   peer.ID,
		RaftAddr: peer.Addr,
		DataDir:  filepath.Join(nodeDir, "raft"),
		Peers:    peers,
		// A busy test machine must not cause an election.
		ElectionTimeout:  time.Second,
		HeartbeatTimeout: 100 * time.Millisecond,
	}
	for _, change := range changes {
		change(nodeDir, cfg)
	}
	srv, err := newOfflineServer(cfg, filepath.Join(nodeDir, "data"))
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	srv.setConfigFile(&serveOptions{configFile: filepath.Join(nodeDir, "config.yaml")}) // The settings replicate only with a file.
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}
	return srv
}

func stopCluster(t *testing.T, servers []*LDAPServer) {
	t.Helper()
	for _, srv := range servers {
		if err := srv.Stop(context.Background()); err != nil {
			t.Fatalf("Stop: %v", err)
		}
	}
}

// waitFor fails the test when ok does not become true.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

// entryIDs returns the entryUUID of each DN that a search on srv finds.
func entryIDs(srv *LDAPServer, dns []string) map[string]string {
	ids := make(map[string]string)
	for _, dn := range dns {
		iter := srv.engine.SearchByDN(nil, dn, storage.ScopeBase)
		for iter.Next() {
			for _, id := range iter.Entry().GetAttribute("entryuuid") {
				ids[dn] = string(id)
			}
		}
		iter.Close()
	}
	return ids
}

// sameEntries waits until all servers hold the same entry for each DN, and
// returns the entry IDs.
func sameEntries(t *testing.T, servers []*LDAPServer, dns []string) map[string]string {
	t.Helper()
	var ids map[string]string
	waitFor(t, "all nodes hold the same entries", func() bool {
		ids = entryIDs(servers[0], dns)
		for _, srv := range servers[1:] {
			if !maps.Equal(ids, entryIDs(srv, dns)) {
				return false
			}
		}
		return len(ids) == len(dns)
	})
	return ids
}

// addClusterUser adds a user through the leader. Like a client, it tries again
// when the leader changes. An add that a leader change interrupted can still be
// stored, so the entry can exist on a later try.
func addClusterUser(t *testing.T, servers []*LDAPServer, uid string) {
	t.Helper()
	entry := backend.NewEntry("uid=" + uid + "," + clusterUsers)
	entry.SetAttribute("objectClass", "inetOrgPerson", "organizationalPerson", "person", "top")
	entry.SetAttribute("uid", uid)
	entry.SetAttribute("cn", uid)
	entry.SetAttribute("sn", uid)
	interrupted := false
	waitFor(t, "a leader stores uid="+uid, func() bool {
		for _, srv := range servers {
			if !srv.clusterBackend.IsLeader() {
				continue
			}
			err := srv.backend.Add(entry)
			if err == nil || interrupted && errors.Is(err, backend.ErrEntryExists) {
				return true
			}
			if !errors.Is(err, raft.ErrNotLeader) {
				t.Fatalf("add %s: %v", uid, err)
			}
			interrupted = true
		}
		return false
	})
}

// Every node of a cluster must find the base entries, as the same entries on
// all nodes and after each restart, and clients must be able to add below them.
func TestClusterSharesBaseEntries(t *testing.T) {
	for name, size := range map[string]int{"one node": 1, "three nodes": 3} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			var peers []config.PeerConfig
			for id := range size {
				peers = append(peers, config.PeerConfig{ID: uint64(id) + 1, Addr: freeAddr(t)})
			}

			servers := startCluster(t, dir, peers)
			first := sameEntries(t, servers, clusterBaseDNs)
			addClusterUser(t, servers, "first")
			sameEntries(t, servers, []string{"uid=first," + clusterUsers})
			stopCluster(t, servers)

			servers = startCluster(t, dir, peers)
			if second := sameEntries(t, servers, clusterBaseDNs); !maps.Equal(first, second) {
				t.Errorf("the restart changed the base entries from %v to %v", first, second)
			}
			addClusterUser(t, servers, "second")
			sameEntries(t, servers, []string{"uid=first," + clusterUsers, "uid=second," + clusterUsers})
			stopCluster(t, servers)
		})
	}
}
