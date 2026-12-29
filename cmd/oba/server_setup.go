package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/rest"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// NewServer creates an LDAP server whose configuration comes from no file.
func NewServer(cfg *config.Config) (*LDAPServer, error) {
	return newServer(cfg, "", func() (*config.Config, error) { return cfg, nil })
}

// newServer creates an LDAP server. Load reads the configuration cfg again from
// configFile and must keep the overrides of the command line. On an error
// newServer closes everything it has opened.
func newServer(cfg *config.Config, configFile string, load func() (*config.Config, error)) (*LDAPServer, error) {
	s := &LDAPServer{
		config:        cfg,
		configManager: config.NewConfigManager(cfg, configFile),
		logger:        newServerLogger(cfg),
		changed:       make(chan struct{}, 1),
	}
	s.configManager.SetLoader(load)
	s.ctx, s.cancel = context.WithCancel(context.Background())

	for _, setup := range []func() error{
		s.setupStorage,
		s.setupSettings,
		s.setupDirectory,
		s.setupTLS,
		s.setupACL,
		s.setupREST,
	} {
		if err := setup(); err != nil {
			return nil, errors.Join(err, s.discard())
		}
	}
	s.configManager.SetOnUpdate(s.handleConfigReload)
	s.store.AcceptRequests()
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

	logger.SetStore(logStore)
	logger.WithSource("system").Info("log store enabled",
		"path", storeCfg.DBPath, "archiveDir", storeCfg.ArchiveDir)
	return logger
}

// logRetentionInterval is the time between two checks for old log entries and
// archives.
const logRetentionInterval = time.Hour

// applyLogRetention removes old log entries and archives of this server, at the
// start and then at each interval.
func (s *LDAPServer) applyLogRetention() {
	store := s.logger.GetStore()
	if store == nil {
		return
	}
	ticker := time.NewTicker(logRetentionInterval)
	defer ticker.Stop()
	for {
		if err := store.ApplyRetention(time.Now()); err != nil {
			s.logger.WithSource("system").Error("old logs not removed", "error", err)
		}
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

// setupStorage opens the database and its replicated log.
func (s *LDAPServer) setupStorage() error {
	opts := storageOptions(s.config)
	if opts.EncryptionKeyFile != "" {
		s.logger.WithSource("system").Info("encryption enabled", "keyFile", opts.EncryptionKeyFile)
	}

	db, err := engine.Open(s.config.Storage.DataDir, opts)
	if err != nil {
		return fmt.Errorf("failed to open storage engine: %w", err)
	}
	s.engine = db

	s.feed = backend.NewChangeFeed()
	s.feed.OnValue = func(string) { s.valuesChanged() }
	s.feed.OnReplace = s.valuesChanged
	if s.store, err = s.openStore(db); err != nil {
		return fmt.Errorf("failed to open the replicated log: %w", err)
	}
	s.store.Answer(logsKind, func(_ context.Context, question []byte) ([]byte, error) {
		return logging.AnswerQuestion(s.logger.GetStore(), question)
	})
	return nil
}

// valuesChanged wakes followValues and never blocks.
func (s *LDAPServer) valuesChanged() {
	select {
	case s.changed <- struct{}{}:
	default: // A wake-up that waits already covers this change.
	}
}

// followValues applies the settings and access rules that a command stored.
func (s *LDAPServer) followValues() {
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-s.changed:
			if err := errors.Join(s.configManager.Refresh(), s.aclManager.Refresh()); err != nil {
				s.logger.WithSource("system").Error("changed settings not applied", "error", err)
			}
			s.feed.Wake() // Other rules can show other entries.
		}
	}
}

// setupSettings makes the stored settings part of the configuration, before
// anything reads a setting that the API can change.
func (s *LDAPServer) setupSettings() error {
	if err := s.configManager.Attach(storedValue{s.store, settingsValue}); err != nil {
		return fmt.Errorf("failed to load the stored settings: %w", err)
	}
	s.config = s.configManager.GetConfig()
	s.logger.SetLevel(logging.ParseLevel(s.config.Logging.Level))
	s.logger.SetFormat(logging.ParseFormat(s.config.Logging.Format))
	s.maxConnections = s.config.Server.MaxConnections
	s.readTimeout = s.config.Server.ReadTimeout
	s.writeTimeout = s.config.Server.WriteTimeout
	return s.setupConfigWatcher()
}

// setupConfigWatcher prepares the watch of the config file, if there is one. A
// server that cannot watch its file still runs.
func (s *LDAPServer) setupConfigWatcher() error {
	file := s.configManager.GetConfigFile()
	if file == "" {
		return nil
	}
	watcher, err := config.NewConfigWatcher(&config.WatcherConfig{
		FilePath: file,
		OnChange: s.configManager.ReloadEdits,
		OnError: func(err error) {
			s.logger.WithSource("config").Error("config reload failed", "error", err)
		},
	})
	if err != nil {
		s.logger.WithSource("system").Warn("failed to create config watcher", "error", err)
		return nil
	}
	s.configWatcher = watcher
	return nil
}

// setupDirectory connects the backend and the LDAP handlers to the database.
func (s *LDAPServer) setupDirectory() error {
	s.backend = backend.NewBackend(s.store, s.feed, s.config)
	if err := s.setupSchemaFile(); err != nil {
		return err
	}
	if s.store.SoleServer() != 0 { // A cluster needs a leader first, see startServices and lead.
		s.addDefinitions(s.definitions)
		if err := s.backend.CreateBaseEntries(s.ctx, s.config.Directory.BaseDN); err != nil {
			return err
		}
	}
	s.persistentSearchHandler = server.NewPersistentSearchHandler(persistentSearchView{s.backend})
	s.handler = server.NewHandler()
	return setupHandlers(s.handler, s.backend, s.config)
}

// setupTLS loads the certificate, if there is one. Each handshake asks for the
// present files, because loadTLS replaces them while the server runs. A server
// with a certificate offers StartTLS too. Only LDAP asks for the certificate of a
// client, because a browser would ask its user for one.
func (s *LDAPServer) setupTLS() error {
	if s.config.Server.TLSCert == "" || s.config.Server.TLSKey == "" {
		if !s.config.Security.AllowPlaintextBind {
			s.logger.WithSource("system").Warn("no TLS certificate: LDAP refuses every login with a password",
				"settings", "server.tlsCert, server.tlsKey, security.allowPlaintextBind")
		}
		return nil
	}
	if err := s.loadTLS(&s.config.Server); err != nil {
		return err
	}
	s.ldapTLS = &tls.Config{
		MinVersion:         tls.VersionTLS12,
		GetConfigForClient: func(*tls.ClientHelloInfo) (*tls.Config, error) { return s.presentTLS.Load(), nil },
	}
	s.restTLS = s.presentTLS.Load().Clone()
	s.restTLS.ClientAuth, s.restTLS.ClientCAs, s.restTLS.Certificates = tls.NoClientCert, nil, nil
	s.restTLS.GetCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
		return &s.presentTLS.Load().Certificates[0], nil
	}
	return s.handler.Extended().Register(server.NewStartTLSHandler(s.ldapTLS))
}

// loadTLS makes new connections use the certificate, the key and the client CA of
// the configuration. After an error the old ones stay.
func (s *LDAPServer) loadTLS(cfg *config.ServerConfig) error {
	files := server.NewTLSConfig().WithCertFile(cfg.TLSCert, cfg.TLSKey)
	if cfg.TLSClientCA != "" {
		// The path comes from the configuration of the operator.
		authority, err := os.ReadFile(cfg.TLSClientCA) // #nosec G304
		if err != nil {
			return fmt.Errorf("failed to read the client CA: %w", err)
		}
		if len(authority) == 0 {
			return fmt.Errorf("client CA %s: %w", cfg.TLSClientCA, server.ErrInvalidClientCAPEM)
		}
		files.WithClientCAPEM(authority).WithClientAuth(tls.VerifyClientCertIfGiven)
	}
	loaded, err := server.LoadTLSConfig(files)
	if err != nil {
		return fmt.Errorf("failed to load TLS config: %w", err)
	}
	s.presentTLS.Store(loaded)
	return nil
}

// setupACL loads the ACL and makes the backend obey it. Without rules the
// default policy decides, so a server never runs without access control.
func (s *LDAPServer) setupACL() error {
	if err := s.loadACL(); err != nil {
		return err
	}
	if err := s.aclManager.Attach(storedValue{s.store, aclValue}); err != nil {
		return fmt.Errorf("failed to load the stored ACL rules: %w", err)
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

// tokenKey returns the key for the tokens of the REST API: the configured one, or
// else the one that all servers share, see createTokenKey.
func (s *LDAPServer) tokenKey(configured string) rest.TokenKey {
	if configured != "" {
		return rest.FixedTokenKey(configured)
	}
	return storedValue{s.store, tokenKeyValue}.Value
}

// setupREST creates the REST server, if it is enabled.
func (s *LDAPServer) setupREST() error {
	cfg := s.config.REST
	if !cfg.Enabled {
		return nil
	}
	s.restServer = rest.NewServer(&rest.ServerConfig{
		Address:      cfg.Address,
		TLSAddress:   cfg.TLSAddress,
		TLSConfig:    s.restTLS,
		TokenKey:     s.tokenKey(cfg.JWTSecret),
		TokenTTL:     cfg.TokenTTL,
		RateLimit:    cfg.RateLimit,
		CORSOrigins:  cfg.CORSOrigins,
		AdminDNs:     []string{s.config.Directory.RootDN},
		ReadTimeout:  30 * time.Second,
		WriteTimeout: 30 * time.Second,
		IdleTimeout:  120 * time.Second,
	}, s.backend, s.logger)

	s.restServer.SetACLManager(s.aclManager)
	s.restServer.SetConfigManager(s.configManager)
	s.restServer.SetCluster(s.store)
	s.restServer.SetLogger(s.logger)
	s.restServer.SetLogCollector(s.logCollector())

	s.logger.WithSource("system").Info("REST API enabled", "address", cfg.Address)
	return nil
}
