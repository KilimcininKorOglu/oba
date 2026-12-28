package main

import (
	"cmp"
	"context"
	"fmt"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/peer"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

const (
	// leaderCheckInterval is the time between two looks if this server leads.
	leaderCheckInterval = 100 * time.Millisecond

	// logsKind is the kind of the questions about the logs of a server.
	logsKind = "logs"
)

// openStore opens the replicated log of the database. Only the configuration
// decides if the server has a cluster port.
func (s *LDAPServer) openStore(db *engine.ObaDB) (*replica.Store, error) {
	logger, dir := s.logger.WithSource("cluster"), s.config.Storage.DataDir
	if !s.config.Cluster.Enabled {
		return replica.OpenSingle(db, s.feed, dir, logger)
	}
	cluster, err := replicaConfig(&s.config.Cluster)
	if err != nil {
		return nil, err
	}
	logger.Info("cluster port open", "listen", cluster.Listen, "address", cluster.Address, "id", cluster.Credentials.Node)
	return replica.OpenCluster(db, s.feed, dir, logger, cluster)
}

// replicaConfig reads the certificate, which names this server, and finds the
// address and the first members that belong to it.
func replicaConfig(cfg *config.ClusterConfig) (replica.ClusterConfig, error) {
	credentials, err := peer.LoadCredentials(peer.Files{CA: cfg.CACert, Cert: cfg.Cert, Key: cfg.Key})
	if err != nil {
		return replica.ClusterConfig{}, err
	}
	var members consensus.Members
	for _, p := range cfg.Peers {
		members = append(members, consensus.Member{ID: p.ID, Addr: p.Addr})
	}
	if len(members) == 0 {
		members = consensus.Members{{ID: credentials.Node, Addr: cfg.Address}}
	}
	self, exists := members.Find(credentials.Node)
	if !exists {
		return replica.ClusterConfig{}, fmt.Errorf("the certificate is of server %d, which cluster.peers does not name", credentials.Node)
	}
	return replica.ClusterConfig{
		Listen: cfg.Listen, Address: cmp.Or(cfg.Address, self.Addr), Credentials: credentials,
		Members: members, Join: cfg.Join,
		Heartbeat: replica.DefaultHeartbeat, SnapshotInterval: cfg.SnapshotInterval,
	}, nil
}

// logCollector reads the logs of all servers. Each server keeps its own.
func (s *LDAPServer) logCollector() *logging.Collector {
	return logging.NewCollector(func(ctx context.Context, question []byte) []logging.Reply {
		var replies []logging.Reply
		for _, reply := range s.store.Ask(ctx, logsKind, question) {
			replies = append(replies, logging.Reply(reply))
		}
		return replies
	})
}

// followLeadership does the work of a leader each time this server becomes one.
// A server starts without a leader, so nothing of it can be a part of the start.
func (s *LDAPServer) followLeadership() {
	ticker := time.NewTicker(leaderCheckInterval)
	defer ticker.Stop()
	var done uint64 // The last term of this server as a leader
	for {
		if status := s.store.Status(); status.Ready && status.Term != done {
			done = status.Term
			s.lead()
		}
		select {
		case <-ticker.C:
		case <-s.ctx.Done():
			return
		}
	}
}

// lead completes the data. When this server loses the leadership, the next leader
// does the rest.
func (s *LDAPServer) lead() {
	logger := s.logger.WithSource("system")
	if err := s.backend.CreateBaseEntries(s.ctx, s.config.Directory.BaseDN); err != nil && s.ctx.Err() == nil {
		logger.Error("base entries not created", "error", err)
	}
	if err := createTokenKey(s.store); err != nil && s.ctx.Err() == nil {
		logger.Error("key for the REST tokens not created, the next leader creates it", "error", err)
	}
	count, err := s.backend.HashStoredPasswords(s.ctx)
	if count > 0 {
		logger.Info("stored plain text passwords hashed", "entries", count)
	}
	if err != nil && s.ctx.Err() == nil {
		logger.Error("plain text passwords are left, the next leader hashes them", "error", err)
	}
}
