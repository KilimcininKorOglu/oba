package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/rest"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// Server errors.
var (
	ErrServerAlreadyRunning = errors.New("server is already running")
	ErrServerNotRunning     = errors.New("server is not running")
	ErrListenerFailed       = errors.New("failed to create listener")
)

// LDAPServer represents the LDAP server instance.
type LDAPServer struct {
	config                  *config.Config
	configManager           *config.ConfigManager
	logger                  logging.Logger
	handler                 *server.Handler
	backend                 *backend.ObaBackend
	engine                  storage.StorageEngine
	store                   *replica.Store // the only writer of engine
	feed                    *backend.ChangeFeed
	changed                 chan struct{} // wakes followValues
	listener                net.Listener
	tlsListener             net.Listener
	tlsConfig               *tls.Config
	tlsCert                 atomic.Pointer[tls.Certificate] // used by tlsConfig
	persistentSearchHandler *server.PersistentSearchHandler
	restServer              *rest.Server
	aclManager              *acl.Manager
	aclWatcher              *acl.FileWatcher
	configWatcher           *config.ConfigWatcher
	pidFile                 string
	running                 bool
	mu                      sync.Mutex
	wg                      sync.WaitGroup
	workers                 sync.WaitGroup // run until Stop, so Start does not wait for them
	ctx                     context.Context
	cancel                  context.CancelFunc

	// Hot-reloadable settings
	maxConnections int
	readTimeout    time.Duration
	writeTimeout   time.Duration
	settingsMu     sync.RWMutex
}

// Start starts the LDAP server and blocks until it stops. When a part of the
// server fails to start, Start closes the LDAP listeners. The caller can still
// call Stop to release the rest.
func (s *LDAPServer) Start() error {
	s.mu.Lock()
	if s.running {
		s.mu.Unlock()
		return ErrServerAlreadyRunning
	}
	s.running = true
	s.mu.Unlock()

	if err := s.startServices(); err != nil {
		return errors.Join(err, s.closeListeners())
	}

	// Wait for all connections to finish
	s.wg.Wait()
	return nil
}

// startServices starts the listeners, the REST server and the file watchers.
func (s *LDAPServer) startServices() error {
	s.workers.Go(s.followValues)

	if err := s.startListeners(); err != nil {
		return fmt.Errorf("%w: %w", ErrListenerFailed, err)
	}

	if s.restServer != nil {
		if err := s.restServer.Start(); err != nil {
			return fmt.Errorf("failed to start REST server: %w", err)
		}
	}

	if s.aclWatcher != nil {
		s.aclWatcher.Start()
	}
	if s.configWatcher != nil {
		s.configWatcher.Start()
		s.logger.WithSource("system").Info("config file watcher started", "file", s.configManager.GetConfigFile())
	}
	s.wg.Go(s.hashStoredPasswords)
	return nil
}

// hashStoredPasswords hashes the passwords that an earlier version stored in
// plain text, while the server answers clients. It ends when the server stops.
func (s *LDAPServer) hashStoredPasswords() {
	logger := s.logger.WithSource("system")
	count, err := s.backend.HashStoredPasswords(s.ctx)
	if count > 0 {
		logger.Info("stored plain text passwords hashed", "entries", count)
	}
	if err != nil && s.ctx.Err() == nil {
		logger.Error("plain text passwords are left, the next start hashes them", "error", err)
	}
}

// startListeners starts the LDAP listener and, with a certificate, the LDAPS
// listener.
func (s *LDAPServer) startListeners() error {
	sysLogger := s.logger.WithSource("system")

	if address := s.config.Server.Address; address != "" {
		listener, err := net.Listen("tcp", address)
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.listener = listener
		s.mu.Unlock()
		sysLogger.Info("LDAP server listening", "address", address)
		s.wg.Go(func() { s.acceptConnections(listener, false) })
	}

	if address := s.config.Server.TLSAddress; address != "" && s.tlsConfig != nil {
		listener, err := tls.Listen("tcp", address, s.tlsConfig)
		if err != nil {
			return err
		}
		s.mu.Lock()
		s.tlsListener = listener
		s.mu.Unlock()
		sysLogger.Info("LDAPS server listening", "address", address)
		s.wg.Go(func() { s.acceptConnections(listener, true) })
	}
	return nil
}

// closeListeners closes the open LDAP listeners. A second call does nothing.
func (s *LDAPServer) closeListeners() error {
	s.mu.Lock()
	listeners := []net.Listener{s.listener, s.tlsListener}
	s.listener, s.tlsListener = nil, nil
	s.mu.Unlock()

	var errs []error
	for _, listener := range listeners {
		if listener != nil {
			errs = append(errs, listener.Close())
		}
	}
	return errors.Join(errs...)
}

// Stop gracefully stops the LDAP server. It closes the database also when ctx
// ends before all connections are closed, and returns every error on the way.
func (s *LDAPServer) Stop(ctx context.Context) error {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return ErrServerNotRunning
	}
	s.running = false
	s.mu.Unlock()

	// Cancel the server context
	s.cancel()

	// A watcher or a worker must not use the database after it is closed.
	if s.aclWatcher != nil {
		s.aclWatcher.Stop()
	}
	if s.configWatcher != nil {
		s.configWatcher.Stop()
	}
	s.workers.Wait()

	var errs []error
	if s.restServer != nil {
		errs = append(errs, s.restServer.Stop(ctx))
	}
	errs = append(errs, s.closeListeners(), s.waitForConnections(ctx), s.closeStores())

	err := errors.Join(errs...)
	if err != nil {
		s.logger.WithSource("system").Error("server stopped with errors", "error", err)
		return err
	}
	s.logger.WithSource("system").Info("server stopped gracefully")
	return nil
}

// waitForConnections waits until all connections are closed or ctx ends.
func (s *LDAPServer) waitForConnections(ctx context.Context) error {
	done := make(chan struct{})
	go func() {
		s.wg.Wait()
		close(done)
	}()

	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return fmt.Errorf("wait for open connections: %w", ctx.Err())
	}
}

// closeStores closes the backend, the replicated log, the log store and then the
// storage engine. Each one uses only what comes after it.
func (s *LDAPServer) closeStores() error {
	var errs []error
	if s.backend != nil {
		s.backend.Close()
	}
	if s.store != nil {
		if err := s.store.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close the replicated log: %w", err))
		}
	}
	if err := s.logger.CloseStore(); err != nil {
		errs = append(errs, fmt.Errorf("close log store: %w", err))
	}
	if s.engine != nil {
		if err := s.engine.Close(); err != nil {
			errs = append(errs, fmt.Errorf("close storage engine: %w", err))
		}
	}
	return errors.Join(errs...)
}

// discard releases a server that was never started.
func (s *LDAPServer) discard() error {
	s.cancel()
	var err error
	if s.restServer != nil {
		err = s.restServer.Stop(context.Background())
	}
	return errors.Join(err, s.closeStores())
}

// acceptConnections accepts incoming connections on the listener.
func (s *LDAPServer) acceptConnections(listener net.Listener, isTLS bool) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			if s.ctx.Err() != nil || isClosedError(err) {
				return
			}
			s.logger.Warn("accept error", "error", err.Error())
			continue
		}
		s.wg.Go(func() { s.handleConnection(conn, isTLS) })
	}
}

// handleConnection handles a single client connection.
func (s *LDAPServer) handleConnection(conn net.Conn, isTLS bool) {
	// Create server struct for connection
	srv := &server.Server{
		Handler: s.handler,
		Logger:  s.logger,
	}

	// Create and handle connection
	c := server.NewConnection(conn, srv)
	c.SetTLS(isTLS)
	c.SetPersistentSearchHandler(s.persistentSearchHandler)
	c.Handle()
}

// isClosedError checks if the error is due to a closed listener.
func isClosedError(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, net.ErrClosed) ||
		strings.Contains(err.Error(), "use of closed network connection")
}

// writePIDFile writes the process ID to the configured PID file.
func (s *LDAPServer) writePIDFile() error {
	pidFile := s.config.Server.PIDFile
	if pidFile == "" {
		return nil
	}

	pid := os.Getpid()
	if err := fsutil.WriteFile(pidFile, []byte(strconv.Itoa(pid))); err != nil {
		return fmt.Errorf("failed to write PID file: %w", err)
	}

	s.pidFile = pidFile
	s.logger.WithSource("system").Info("PID file written", "file", pidFile, "pid", pid)
	return nil
}

// removePIDFile removes the PID file. A file that is already gone is no error.
func (s *LDAPServer) removePIDFile() error {
	if s.pidFile == "" {
		return nil
	}
	// The path comes from the config file of the operator who runs the server.
	if err := os.Remove(s.pidFile); err != nil && !errors.Is(err, os.ErrNotExist) { // #nosec G703
		return fmt.Errorf("failed to remove PID file: %w", err)
	}
	s.logger.WithSource("system").Debug("PID file removed", "file", s.pidFile)
	return nil
}
