package main

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const testLogLimit = 50

// shortHistory makes a node take snapshots often and keep few log lines.
func shortHistory(nodeDir string, cfg *config.Config) {
	storeLogs(nodeDir, cfg)
	cfg.Logging.Store.MaxEntries = testLogLimit
	cfg.Logging.Store.ArchiveDir = filepath.Join(nodeDir, "archive")
	cfg.Cluster.SnapshotInterval = 30
}

// addUsers adds the users from up to, but not with, to and returns their DNs.
func addUsers(t *testing.T, servers []*LDAPServer, from, to int) []string {
	t.Helper()
	var dns []string
	for i := from; i < to; i++ {
		uid := "user" + strconv.Itoa(i)
		addClusterUser(t, servers, uid)
		dns = append(dns, "uid="+uid+","+clusterUsers)
	}
	return dns
}

func (c *restCluster) hasSnapshot(srv *LDAPServer) bool {
	_, err := os.Stat(filepath.Join(srv.config.Cluster.DataDir, "snapshot.dat"))
	return err == nil
}

// A new machine that replaces a node, and a restart of all nodes, must give the
// same directory, rules and settings, although the Raft log no longer holds the
// commands that made them.
func TestClusterRebuildsNodesFromSnapshot(t *testing.T) {
	c := &restCluster{t: t, dir: t.TempDir(), peers: threePeers(t)}
	c.servers = startCluster(t, c.dir, c.peers, shortHistory)
	t.Cleanup(func() { stopCluster(t, c.servers) })
	sameEntries(t, c.servers, clusterBaseDNs)
	for _, tt := range []struct{ method, path, body string }{
		{http.MethodPost, "/acl/rules", `{"rule":` + fmt.Sprintf(clusterRule, "self") + `}`},
		{http.MethodPatch, "/config/logging", `{"format":"text"}`},
	} {
		status, body := c.send(c.leader(), tt.method, tt.path, tt.body)
		testutil.Equal(t, tt.path+": "+body, status/100, 2)
	}
	dns := append(addUsers(t, c.servers, 0, 20), clusterBaseDNs...)
	settings := c.waitForSettings()
	for _, want := range []string{`"subject":"self"`, `"format":"text"`} {
		testutil.Equal(t, "settings hold "+want, strings.Contains(settings, want), true)
	}

	lost := 0
	for c.servers[lost] == c.leader() {
		lost++
	}
	peer := c.peers[lost]
	testutil.NoError(t, c.servers[lost].Stop(context.Background()))
	testutil.NoError(t, os.RemoveAll(filepath.Join(c.dir, strconv.FormatUint(peer.ID, 10))))
	rest := append(append([]*LDAPServer{}, c.servers[:lost]...), c.servers[lost+1:]...)
	dns = append(dns, addUsers(t, rest, 20, 25)...)
	for _, srv := range rest {
		waitFor(t, "a snapshot on each running node", func() bool { return c.hasSnapshot(srv) })
	}

	c.servers[lost] = startNode(t, c.dir, peer, c.peers, shortHistory)
	ids := sameEntries(t, c.servers, dns)
	testutil.Equal(t, "settings of the new node", c.waitForSettings(), settings)

	stopCluster(t, c.servers)
	c.servers = startCluster(t, c.dir, c.peers, shortHistory)
	for dn, id := range sameEntries(t, c.servers, dns) {
		testutil.Equal(t, "ID of "+dn+" after the restart", id, ids[dn])
	}
	waitFor(t, "the settings come back", func() bool { return c.settings(c.leader()) == settings })
	testutil.Equal(t, "settings after the restart", c.waitForSettings(), settings)
}

// The limit of the log store holds on every node of a cluster. Each node keeps
// the older lines in its own archive, once, also after a restart.
func TestClusterArchivesOldLogs(t *testing.T) {
	dir, peers := t.TempDir(), threePeers(t)
	servers := startCluster(t, dir, peers, shortHistory)
	t.Cleanup(func() { stopCluster(t, servers) })
	checkSharedLogs(t, servers[:1], "oldest", 1)
	for i := range 4 * testLogLimit {
		servers[0].logger.WithSource("system").Info(fmt.Sprintf("line %d;", i))
	}
	check := func(when string) {
		t.Helper()
		for _, srv := range servers {
			node := fmt.Sprintf("node %d %s", srv.config.Cluster.NodeID, when)
			waitFor(t, node+" keeps the limit", func() bool { return logCount(t, srv, "") < 2*testLogLimit })
			for _, message := range []string{"oldest 0 of node 1;", "line 0;", "line 199;"} {
				waitFor(t, node+" has once "+message, func() bool {
					_, count, err := srv.logger.GetStore().Query(logging.QueryOptions{Search: message, IncludeArchive: true})
					testutil.NoError(t, err)
					return count == 1
				})
			}
			testutil.Equal(t, node+": oldest line in the store", logCount(t, srv, "oldest 0 of node 1;"), 0)
		}
	}
	check("before the restart")
	stopCluster(t, servers)
	servers = startCluster(t, dir, peers, shortHistory)
	checkSharedLogs(t, servers, "after the restart", 1)
	check("after the restart")
}
