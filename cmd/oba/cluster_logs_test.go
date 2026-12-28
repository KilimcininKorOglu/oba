package main

import (
	"context"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// storeLogs makes a node store its logs.
func storeLogs(nodeDir string, cfg *config.Config) {
	cfg.Logging.Level = "info"
	cfg.Logging.Store.Enabled = true
	cfg.Logging.Store.DBPath = filepath.Join(nodeDir, "log")
	cfg.Logging.Store.MaxEntries = 100000
}

func threePeers(t *testing.T) []config.PeerConfig {
	t.Helper()
	var peers []config.PeerConfig
	for id := range 3 {
		peers = append(peers, config.PeerConfig{ID: uint64(id) + 1, Addr: freeAddr(t)})
	}
	return peers
}

// logCount returns how many stored log entries of a node have the message.
func logCount(t *testing.T, srv *LDAPServer, message string) int {
	t.Helper()
	_, count, err := srv.logger.GetStore().Query(logging.QueryOptions{Search: message, Limit: 10})
	testutil.NoError(t, err)
	return count
}

// checkSharedLogs lets each server log count messages and waits until every
// server holds each of them once.
func checkSharedLogs(t *testing.T, servers []*LDAPServer, topic string, count int) {
	t.Helper()
	var messages []string
	for _, srv := range servers {
		for i := range count {
			message := fmt.Sprintf("%s %d of node %d;", topic, i, srv.config.Cluster.NodeID)
			srv.logger.WithSource("system").Info(message)
			messages = append(messages, message)
		}
	}
	for _, message := range messages {
		for _, srv := range servers {
			waitFor(t, fmt.Sprintf("node %d holds %q", srv.config.Cluster.NodeID, message), func() bool {
				return logCount(t, srv, message) == 1
			})
		}
	}
}

// An administrator reads the logs of all nodes on any node, whatever ports the
// nodes use, and also after another node took over the lead.
func TestClusterSharesLogs(t *testing.T) {
	servers := startCluster(t, t.TempDir(), threePeers(t), storeLogs)
	t.Cleanup(func() { stopCluster(t, servers) })
	checkSharedLogs(t, servers, "first", 5)

	var rest []*LDAPServer
	for _, srv := range servers {
		if !srv.clusterBackend.IsLeader() {
			rest = append(rest, srv)
			continue
		}
		testutil.NoError(t, srv.Stop(context.Background()))
	}
	servers = rest
	testutil.Equal(t, "servers without the leader", len(rest), 2)
	waitFor(t, "a new leader", func() bool {
		return rest[0].clusterBackend.LeaderReady() || rest[1].clusterBackend.LeaderReady()
	})
	checkSharedLogs(t, rest, "after the change of the leader", 5)
}
