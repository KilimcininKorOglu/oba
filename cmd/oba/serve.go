// Package main provides the serve command for the oba LDAP server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
)

// shutdownTimeout is how long the server waits for open connections.
const shutdownTimeout = 30 * time.Second

// errStoreStopped ends a server that can no longer keep its data. It must not
// stay in service with old answers.
var errStoreStopped = errors.New("the replicated log stopped")

// serveOptions holds the command-line flags of the serve command. An empty
// value keeps the value of the config file.
type serveOptions struct {
	configFile string
	address    string
	tlsAddress string
	dataDir    string
	logLevel   string
	help       bool
}

// parseServeFlags parses the command-line flags of the serve command.
func parseServeFlags(args []string) (*serveOptions, error) {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)

	opts := &serveOptions{}
	fs.StringVar(&opts.configFile, "config", "", "Path to configuration file")
	fs.StringVar(&opts.address, "address", "", "Listen address (overrides config)")
	fs.StringVar(&opts.tlsAddress, "tls-address", "", "TLS listen address (overrides config)")
	fs.StringVar(&opts.dataDir, "data-dir", "", "Data directory path (overrides config)")
	fs.StringVar(&opts.logLevel, "log-level", "", "Log level: debug, info, warn, error (overrides config)")
	fs.BoolVar(&opts.help, "h", false, "Show help message")
	fs.BoolVar(&opts.help, "help", false, "Show help message")
	return opts, fs.Parse(args)
}

// loadConfig returns the validated configuration. A flag overrides the config
// file, and an environment variable overrides both.
func (o *serveOptions) loadConfig() (*config.Config, error) {
	cfg := config.DefaultConfig()
	if o.configFile != "" {
		var err error
		cfg, err = config.LoadConfig(o.configFile)
		if err != nil {
			return nil, fmt.Errorf("failed to load config: %w", err)
		}
	}

	for _, override := range []struct {
		target *string
		value  string
	}{
		{&cfg.Server.Address, o.address},
		{&cfg.Server.TLSAddress, o.tlsAddress},
		{&cfg.Storage.DataDir, o.dataDir},
		{&cfg.Logging.Level, o.logLevel},
	} {
		if override.value != "" {
			*override.target = override.value
		}
	}
	if err := applyEnvOverrides(cfg); err != nil {
		return nil, err
	}

	// Resolve relative paths to absolute paths
	if err := cfg.ResolvePaths(); err != nil {
		return nil, fmt.Errorf("failed to resolve paths: %w", err)
	}
	if errs := config.ValidateConfig(cfg); len(errs) > 0 {
		return nil, fmt.Errorf("configuration errors:\n%w", errors.Join(errs...))
	}
	return cfg, nil
}

// serveCmd handles the serve command.
func serveCmd(args []string) int {
	opts, err := parseServeFlags(args)
	if err != nil {
		return 1 // The flag package has printed the error
	}
	if opts.help {
		return showHelp(printServeUsage)
	}
	if err := serve(opts); err != nil {
		fmt.Fprintf(os.Stderr, "Error: %v\n", err)
		return 1
	}
	return 0
}

// serve runs the server until a signal or an error stops it.
func serve(opts *serveOptions) (err error) {
	cfg, err := opts.loadConfig()
	if err != nil {
		return err
	}
	srv, err := newServer(cfg, opts.configFile, opts.loadConfig)
	if err != nil {
		return fmt.Errorf("failed to create server: %w", err)
	}

	if err := srv.writePIDFile(); err != nil {
		return errors.Join(err, srv.discard())
	}
	defer func() { err = errors.Join(err, srv.removePIDFile()) }()

	return srv.run()
}

// run starts the server and handles signals until the server stops.
func (s *LDAPServer) run() error {
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	defer signal.Stop(sigCh)

	errCh := make(chan error, 1)
	go func() {
		errCh <- s.Start()
	}()

	for {
		select {
		case sig := <-sigCh:
			if sig == syscall.SIGHUP {
				s.handleSIGHUP()
				continue
			}
			s.logger.Info("received signal, shutting down", "signal", sig.String())
			return s.shutdown()
		case err := <-errCh:
			return errors.Join(err, s.shutdown()) // The database must close cleanly.
		case <-s.store.Done():
			return errors.Join(errStoreStopped, s.shutdown())
		}
	}
}

// shutdown stops the server and waits at most shutdownTimeout for open
// connections.
func (s *LDAPServer) shutdown() error {
	ctx, cancel := context.WithTimeout(context.Background(), shutdownTimeout)
	defer cancel()
	if err := s.Stop(ctx); err != nil {
		return fmt.Errorf("shutdown: %w", err)
	}
	return nil
}
