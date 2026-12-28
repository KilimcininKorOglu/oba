package main

import (
	"context"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const presetHash = "{SHA256}pmWkWSBCL51Bfkhn79xPuKBKHz//H6B+mY6G9/eieuM=" // Password: 123

// oldUser returns a user as a version without hashing stored it.
func oldUser(dn string, passwords ...string) *storage.Entry {
	entry := storage.NewEntry(dn)
	entry.SetStringAttribute("objectclass", "inetOrgPerson")
	entry.SetStringAttribute("sn", "Smith")
	entry.SetStringAttribute("modifytimestamp", "20240101000000Z")
	values := make([][]byte, len(passwords))
	for i, password := range passwords {
		values[i] = []byte(password)
	}
	entry.SetAttribute("userpassword", values)
	return entry
}

func storedAttribute(t *testing.T, srv *LDAPServer, dn, name string) []string {
	t.Helper()
	entry := testutil.Must(srv.backend.GetEntry(dn))(t)
	if entry == nil {
		return nil
	}
	return toStrings(entry.GetAttribute(name))
}

func checkHashedUsers(t *testing.T, srv *LDAPServer) {
	t.Helper()
	waitFor(t, "all passwords are hashes", func() bool {
		return !slices.ContainsFunc(
			slices.Concat(storedAttribute(t, srv, aliceDN, "userpassword"), storedAttribute(t, srv, bobDN, "userpassword")),
			func(value string) bool { return strings.Contains(value, "secret") })
	})
	testutil.NoError(t, srv.backend.Bind(aliceDN, "Alice-secret-1"))
	testutil.NoError(t, srv.backend.Bind(aliceDN, "Second-secret-2"))
	testutil.NoError(t, srv.backend.Bind(bobDN, "Bob-secret-1"))
	testutil.NoError(t, srv.backend.Bind(carolDN, "123"))
	if err := srv.backend.Bind(aliceDN, "wrong"); err == nil {
		t.Error("a wrong password logs in")
	}
	if got := storedAttribute(t, srv, carolDN, "userpassword"); !slices.Equal(got, []string{presetHash}) {
		t.Errorf("password of carol = %v, want the old hash", got)
	}
	// No user changed the entry.
	if got := storedAttribute(t, srv, aliceDN, "modifytimestamp"); !slices.Equal(got, []string{"20240101000000Z"}) {
		t.Errorf("modifyTimestamp = %v, want the old value", got)
	}
}

func oldUsers() []*storage.Entry {
	return []*storage.Entry{
		oldUser(aliceDN, "Alice-secret-1", "Second-secret-2"),
		oldUser(bobDN, "{CLEARTEXT}Bob-secret-1"),
		oldUser(carolDN, presetHash),
	}
}

func TestStartHashesStoredPasswords(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Directory.BaseDN = "dc=example,dc=com"
	srv := testutil.Must(newOfflineServer(cfg, t.TempDir()))(t)
	for _, user := range oldUsers() {
		txn := testutil.Must(srv.engine.Begin())(t)
		testutil.NoError(t, srv.engine.Put(txn, user))
		testutil.NoError(t, srv.engine.Commit(txn))
	}

	testutil.NoError(t, srv.Start())
	checkHashedUsers(t, srv)
	testutil.NoError(t, srv.Stop(context.Background()))
}

// In a cluster the leader hashes the passwords through Raft, so all nodes store
// the same hash.
func TestClusterHashesStoredPasswords(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "cluster")
	peers := []config.PeerConfig{{ID: 1, Addr: freeAddr(t)}, {ID: 2, Addr: freeAddr(t)}, {ID: 3, Addr: freeAddr(t)}}
	servers := startCluster(t, dir, peers)
	sameEntries(t, servers, clusterBaseDNs)
	leader := servers[slices.IndexFunc(servers, func(s *LDAPServer) bool { return s.clusterBackend.IsLeader() })]
	for _, user := range oldUsers() {
		testutil.NoError(t, leader.clusterBackend.Put(user))
	}
	stopCluster(t, servers)

	servers = startCluster(t, dir, peers)
	for _, srv := range servers {
		waitFor(t, "the node has all users", func() bool { return storedAttribute(t, srv, carolDN, "sn") != nil })
		checkHashedUsers(t, srv)
	}
	want := storedAttribute(t, servers[0], aliceDN, "userpassword")
	for _, srv := range servers[1:] {
		if got := storedAttribute(t, srv, aliceDN, "userpassword"); !slices.Equal(got, want) {
			t.Errorf("the nodes store different hashes: %v and %v", got, want)
		}
	}
	stopCluster(t, servers)
}
