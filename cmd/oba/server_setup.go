package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/raft"
	"github.com/KilimcininKorOglu/oba/internal/rest"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// raftLoggerAdapter adapts logging.Logger to raft.Logger interface.
type raftLoggerAdapter struct {
	logger logging.Logger
}

func (a *raftLoggerAdapter) Debug(msg string, args ...any) {
	a.logger.Debug(msg, args...)
}

func (a *raftLoggerAdapter) Info(msg string, args ...any) {
	a.logger.Info(msg, args...)
}

func (a *raftLoggerAdapter) Warn(msg string, args ...any) {
	a.logger.Warn(msg, args...)
}

func (a *raftLoggerAdapter) Error(msg string, args ...any) {
	a.logger.Error(msg, args...)
}

// NewServer creates a new LDAP server with the given configuration. On an error
// it closes everything it has opened.
func NewServer(cfg *config.Config) (*LDAPServer, error) {
	s := &LDAPServer{
		config:         cfg,
		logger:         newServerLogger(cfg),
		maxConnections: cfg.Server.MaxConnections,
		readTimeout:    cfg.Server.ReadTimeout,
		writeTimeout:   cfg.Server.WriteTimeout,
	}
	s.ctx, s.cancel = context.WithCancel(context.Background())

	for _, setup := range []func() error{
		s.setupStorage,
		s.setupTLS,
		s.setupACL,
		s.setupREST,
		s.setupCluster,
	} {
		if err := setup(); err != nil {
			return nil, errors.Join(err, s.discard())
		}
	}
	return s, nil
}

// newServerLogger creates the logger and, when it is enabled, its log store. A
// server without a log store still runs.
func newServerLogger(cfg *config.Config) logging.Logger {
	logger := logging.New(logging.Config{
		Level:  cfg.Logging.Level,
		Format: cfg.Logging.Format,
		Output: cfg.Logging.Output,
	})

	storeCfg := cfg.Logging.Store
	if !storeCfg.Enabled || storeCfg.DBPath == "" {
		return logger
	}
	logStore, err := logging.NewLogStore(logging.LogStoreConfig{
		Enabled:    true,
		DBPath:     storeCfg.DBPath,
		MaxEntries: storeCfg.MaxEntries,
		MaxAge:     storeCfg.MaxAge,
		ArchiveDir: storeCfg.ArchiveDir,
		Compress:   storeCfg.Compress,
		RetainDays: storeCfg.RetainDays,
	})
	if err != nil {
		logger.Warn("failed to create log store", "error", err)
		return logger
	}

	// Enable cluster mode buffering BEFORE setting store on logger
	// This ensures all subsequent logs are buffered
	if cfg.Cluster.Enabled {
		logStore.EnableClusterMode()
	}
	logger.SetStore(logStore)
	logger.WithSource("system").Info("log store enabled",
		"path", storeCfg.DBPath, "archiveDir", storeCfg.ArchiveDir)
	return logger
}

// setupStorage opens the database and connects the backend and the LDAP
// handlers to it.
func (s *LDAPServer) setupStorage() error {
	opts := storage.DefaultEngineOptions().
		WithPageSize(s.config.Storage.PageSize).
		WithCheckpointInterval(s.config.Storage.CheckpointInterval).
		WithCreateIfNotExists(true).
		WithSyncOnWrite(true)

	if encryption := s.config.Security.Encryption; encryption.Enabled && encryption.KeyFile != "" {
		opts = opts.WithEncryptionKeyFile(encryption.KeyFile)
		s.logger.WithSource("system").Info("encryption enabled", "keyFile", encryption.KeyFile)
	}

	db, err := engine.Open(s.config.Storage.DataDir, opts)
	if err != nil {
		return fmt.Errorf("failed to open storage engine: %w", err)
	}
	s.engine = db
	s.backend = backend.NewBackend(db, s.config)
	if !s.config.Cluster.Enabled { // The leader creates them in a cluster.
		if err := s.backend.CreateBaseEntries(s.config.Directory.BaseDN); err != nil {
			return err
		}
	}
	s.persistentSearchHandler = server.NewPersistentSearchHandler(persistentSearchView{s.backend})
	s.handler = server.NewHandler()
	setupHandlers(s.handler, s.backend, s.config.Directory.BaseDN)
	return nil
}

// setupTLS loads the certificate, if there is one. Each handshake asks for the
// certificate, because ReloadTLSCert replaces it while the server runs.
func (s *LDAPServer) setupTLS() error {
	certFile, keyFile := s.config.Server.TLSCert, s.config.Server.TLSKey
	if certFile == "" || keyFile == "" {
		return nil
	}
	tlsConfig, err := server.LoadTLSConfig(server.NewTLSConfig().WithCertFile(certFile, keyFile))
	if err != nil {
		return fmt.Errorf("failed to load TLS config: %w", err)
	}
	s.tlsCert.Store(&tlsConfig.Certificates[0])
	tlsConfig.Certificates = nil
	tlsConfig.GetCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return s.tlsCert.Load(), nil }
	s.tlsConfig = tlsConfig
	return nil
}

// setupACL loads the ACL and makes the backend obey it. Without rules the
// default policy decides, so a server never runs without access control.
func (s *LDAPServer) setupACL() error {
	if err := s.loadACL(); err != nil {
		return err
	}
	s.backend.SetAccessPolicy(s.aclManager)
	return nil
}

// loadACL loads the ACL from its file or from the config file. Only the ACL file
// supports hot reload.
func (s *LDAPServer) loadACL() error {
	sysLogger := s.logger.WithSource("system")

	if s.config.ACLFile == "" {
		embedded, err := convertACLConfig(&s.config.ACL)
		if err != nil {
			return fmt.Errorf("failed to load ACL rules: %w", err)
		}
		s.aclManager, err = acl.NewManager(&acl.ManagerConfig{EmbeddedConfig: embedded, Logger: sysLogger})
		if err != nil {
			return fmt.Errorf("failed to create ACL manager: %w", err)
		}
		sysLogger.Info("ACL loaded from config", "rules", len(s.config.ACL.Rules))
		return nil
	}

	var err error
	s.aclManager, err = acl.NewManager(&acl.ManagerConfig{FilePath: s.config.ACLFile, Logger: sysLogger})
	if err != nil {
		return fmt.Errorf("failed to load ACL file: %w", err)
	}
	sysLogger.Info("ACL loaded from file", "file", s.config.ACLFile)

	s.aclWatcher, err = acl.NewFileWatcher(&acl.WatcherConfig{
		FilePath: s.config.ACLFile,
		Manager:  s.aclManager,
		Logger:   sysLogger,
	})
	if err != nil {
		return fmt.Errorf("failed to create ACL watcher: %w", err)
	}
	return nil
}

// convertACLConfig converts config.ACLConfig to acl.Config.
func convertACLConfig(cfg *config.ACLConfig) (*acl.Config, error) {
	aclConfig := acl.NewConfig()
	aclConfig.SetDefaultPolicy(strings.ToLower(cfg.DefaultPolicy))

	for i, rule := range cfg.Rules {
		rights, err := acl.ParseRights(rule.Rights)
		if err != nil {
			return nil, fmt.Errorf("rule %d: %w", i, err)
		}
		scope, err := acl.ParseScope(rule.Scope)
		if err != nil {
			return nil, fmt.Errorf("rule %d: %w", i, err)
		}
		aclRule := acl.NewACL(rule.Target, rule.Subject, rights).WithScope(scope).WithDeny(rule.Deny)
		if len(rule.Attributes) > 0 {
			aclRule.WithAttributes(rule.Attributes...)
		}
		aclConfig.AddRule(aclRule)
	}

	return aclConfig, nil
}

// setupREST creates the REST server, if it is enabled.
func (s *LDAPServer) setupREST() error {
	cfg := s.config.REST
	if !cfg.Enabled {
		return nil
	}
	s.restServer = rest.NewServer(&rest.ServerConfig{
		Address:        cfg.Address,
		TLSAddress:     cfg.TLSAddress,
		TLSConfig:      s.tlsConfig,
		JWTSecret:      cfg.JWTSecret,
		InternalSecret: cfg.InternalSecret,
		TokenTTL:       cfg.TokenTTL,
		RateLimit:      cfg.RateLimit,
		CORSOrigins:    cfg.CORSOrigins,
		AdminDNs:       []string{s.config.Directory.RootDN},
		ReadTimeout:    30 * time.Second,
		WriteTimeout:   30 * time.Second,
		IdleTimeout:    120 * time.Second,
	}, s.backend, s.logger)

	s.restServer.SetACLManager(s.aclManager)
	s.restServer.SetLogger(s.logger)

	s.logger.WithSource("system").Info("REST API enabled", "address", cfg.Address)
	return nil
}

// completeACL stores the complete rules in the Raft log when the log holds only
// the single changes of an older version. The next leader repeats a failed try.
func (s *LDAPServer) completeACL() {
	if s.aclManager == nil || !s.aclManager.HasSingleChanges() {
		return
	}
	unchanged := func(*acl.Config) error { return nil }
	err := s.clusterBackend.ProposeACL(func() (*raft.ACLCommand, error) { return s.aclManager.Proposal(unchanged) })
	if err != nil {
		s.logger.WithSource("system").Error("complete ACL rules not stored", "error", err)
	}
}

// setupCluster creates the Raft node, if cluster mode is enabled, and sends all
// writes of the backend and the log store through it.
func (s *LDAPServer) setupCluster() error {
	cfg := s.config.Cluster
	if !cfg.Enabled {
		return nil
	}
	sysLogger := s.logger.WithSource("system")
	sysLogger.Info("cluster mode enabled", "nodeID", cfg.NodeID, "raftAddr", cfg.RaftAddr)

	clusterBackend, err := raft.NewClusterBackend(&raft.ClusterBackendConfig{
		Engine:        s.engine,
		ClusterConfig: &s.config.Cluster,
		OnLeading: func() {
			sysLogger.Info("this node became the leader")
			// If the leadership is lost meanwhile, the next leader does this.
			if err := s.backend.CreateBaseEntries(s.config.Directory.BaseDN); err != nil {
				sysLogger.Error("base entries not created", "error", err)
			}
			s.completeACL()
			s.hashStoredPasswords()
		},
	})
	if err != nil {
		return fmt.Errorf("failed to create cluster backend: %w", err)
	}
	s.clusterBackend = clusterBackend

	// Set logger for Raft debugging - use a separate logger without LogStore
	// to avoid deadlock (Raft logging -> LogStore.Write -> Propose -> waits for runLeader)
	raftLogger := logging.New(logging.Config{
		Level:  s.config.Logging.Level,
		Format: s.config.Logging.Format,
		Output: "stdout",
	})
	clusterBackend.SetLogger(&raftLoggerAdapter{logger: raftLogger.WithSource("raft")})

	if s.restServer != nil {
		s.restServer.SetClusterBackend(clusterBackend)
	}
	s.backend.SetClusterWriter(clusterBackend)

	// Note: Raft's own logs (source="raft") are excluded to prevent infinite loop
	if logStore := s.logger.GetStore(); logStore != nil {
		logStore.SetClusterWriter(clusterBackend)
		clusterBackend.SetLogReceiver(logStore.ReceiveForwarded)
		clusterBackend.SetOnLogStored(logStore.EntryStored)
		// Set log engine on cluster backend for multi-database replication
		clusterBackend.SetLogEngine(logStore.Engine())
		sysLogger.Info("log store cluster replication enabled")
	}

	// Note: Config and ACL appliers are set in setConfigFile

	sysLogger.Info("cluster backend created", "peers", len(cfg.Peers))
	return nil
}
