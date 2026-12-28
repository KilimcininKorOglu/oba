package main

import (
	"crypto/tls"
	"fmt"
	"slices"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/password"
)

// handleSIGHUP handles the SIGHUP signal for ACL reload.
func (s *LDAPServer) handleSIGHUP() {
	sysLogger := s.logger.WithSource("system")
	sysLogger.Info("received SIGHUP, reloading ACL configuration")

	if s.aclManager == nil {
		sysLogger.Warn("ACL manager not configured, nothing to reload")
		return
	}

	if !s.aclManager.IsFileMode() {
		sysLogger.Warn("ACL loaded from embedded config, hot reload not supported")
		return
	}

	if err := s.aclManager.Reload(); err != nil {
		sysLogger.Error("ACL reload failed", "error", err)
		return
	}

	stats := s.aclManager.Stats()
	sysLogger.Info("ACL configuration reloaded successfully",
		"rules", stats.RuleCount,
		"defaultPolicy", stats.DefaultPolicy,
		"reloadCount", stats.ReloadCount,
	)
}

// SetMaxConnections updates the maximum connections limit at runtime.
func (s *LDAPServer) SetMaxConnections(limit int) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.maxConnections = limit
}

// GetMaxConnections returns the current maximum connections limit.
func (s *LDAPServer) GetMaxConnections() int {
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	return s.maxConnections
}

// SetReadTimeout updates the read timeout for new connections.
func (s *LDAPServer) SetReadTimeout(timeout time.Duration) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.readTimeout = timeout
}

// GetReadTimeout returns the current read timeout.
func (s *LDAPServer) GetReadTimeout() time.Duration {
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	return s.readTimeout
}

// SetWriteTimeout updates the write timeout for new connections.
func (s *LDAPServer) SetWriteTimeout(timeout time.Duration) {
	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()
	s.writeTimeout = timeout
}

// GetWriteTimeout returns the current write timeout.
func (s *LDAPServer) GetWriteTimeout() time.Duration {
	s.settingsMu.RLock()
	defer s.settingsMu.RUnlock()
	return s.writeTimeout
}

// ReloadTLSCert reloads TLS certificate and key from files.
func (s *LDAPServer) ReloadTLSCert(certFile, keyFile string) error {
	cert, err := tls.LoadX509KeyPair(certFile, keyFile)
	if err != nil {
		return fmt.Errorf("failed to load TLS certificate: %w", err)
	}

	s.settingsMu.Lock()
	defer s.settingsMu.Unlock()

	// Update TLS config with new certificate
	if s.tlsConfig != nil {
		s.tlsConfig.Certificates = []tls.Certificate{cert}
	}
	s.tlsCertFile = certFile
	s.tlsKeyFile = keyFile

	return nil
}

// handleConfigReload handles config file changes and applies hot-reloadable settings.
func (s *LDAPServer) handleConfigReload(oldCfg, newCfg *config.Config) {
	s.logger.Info("config file changed, applying hot-reloadable settings")

	s.reloadLogging(oldCfg, newCfg)
	s.reloadServerSettings(oldCfg, newCfg)
	s.reloadTLS(oldCfg, newCfg)
	s.reloadSecurity(oldCfg, newCfg)
	s.reloadREST(oldCfg, newCfg)

	// Update stored config
	s.config = newCfg
	s.logger.Info("config reload completed")
}

// applyChange calls apply with the new value of a setting and logs the change.
// It does nothing when the value is the same.
func applyChange[T comparable](s *LDAPServer, name string, oldValue, newValue T, apply func(T)) {
	if oldValue == newValue {
		return
	}
	apply(newValue)
	s.logger.Info(name+" changed", "old", oldValue, "new", newValue)
}

func (s *LDAPServer) reloadLogging(oldCfg, newCfg *config.Config) {
	applyChange(s, "log level", oldCfg.Logging.Level, newCfg.Logging.Level, func(level string) {
		s.logger.SetLevel(logging.ParseLevel(level))
	})
	applyChange(s, "log format", oldCfg.Logging.Format, newCfg.Logging.Format, func(format string) {
		s.logger.SetFormat(logging.ParseFormat(format))
	})
}

func (s *LDAPServer) reloadServerSettings(oldCfg, newCfg *config.Config) {
	applyChange(s, "max connections", oldCfg.Server.MaxConnections, newCfg.Server.MaxConnections, s.SetMaxConnections)
	applyChange(s, "read timeout", oldCfg.Server.ReadTimeout, newCfg.Server.ReadTimeout, s.SetReadTimeout)
	applyChange(s, "write timeout", oldCfg.Server.WriteTimeout, newCfg.Server.WriteTimeout, s.SetWriteTimeout)
}

func (s *LDAPServer) reloadTLS(oldCfg, newCfg *config.Config) {
	certFile, keyFile := newCfg.Server.TLSCert, newCfg.Server.TLSKey
	if oldCfg.Server.TLSCert == certFile && oldCfg.Server.TLSKey == keyFile {
		return
	}
	if certFile == "" || keyFile == "" {
		return
	}
	if err := s.ReloadTLSCert(certFile, keyFile); err != nil {
		s.logger.Error("failed to reload TLS certificate", "error", err)
		return
	}
	s.logger.Info("TLS certificate reloaded")
}

func (s *LDAPServer) reloadSecurity(oldCfg, newCfg *config.Config) {
	if limit := newCfg.Security.RateLimit; oldCfg.Security.RateLimit != limit {
		s.backend.SetRateLimitConfig(limit.Enabled, limit.MaxAttempts, limit.LockoutDuration)
		s.logger.Info("rate limit config changed",
			"enabled", limit.Enabled,
			"maxAttempts", limit.MaxAttempts,
			"lockoutDuration", limit.LockoutDuration,
		)
	}

	if policy := newCfg.Security.PasswordPolicy; oldCfg.Security.PasswordPolicy != policy {
		s.backend.SetPasswordPolicy(convertPasswordPolicy(&policy))
		s.logger.Info("password policy changed", "enabled", policy.Enabled)
	}
}

func (s *LDAPServer) reloadREST(oldCfg, newCfg *config.Config) {
	if s.restServer == nil {
		return
	}
	applyChange(s, "REST rate limit", oldCfg.REST.RateLimit, newCfg.REST.RateLimit, s.restServer.SetRateLimit)
	applyChange(s, "REST token TTL", oldCfg.REST.TokenTTL, newCfg.REST.TokenTTL, s.restServer.SetTokenTTL)
	if !slices.Equal(oldCfg.REST.CORSOrigins, newCfg.REST.CORSOrigins) {
		s.restServer.SetCORSOrigins(newCfg.REST.CORSOrigins)
		s.logger.Info("REST CORS origins changed")
	}
}

// convertPasswordPolicy converts config password policy to password.Policy.
func convertPasswordPolicy(cfg *config.PasswordPolicyConfig) *password.Policy {
	return &password.Policy{
		Enabled:          cfg.Enabled,
		MinLength:        cfg.MinLength,
		RequireUppercase: cfg.RequireUppercase,
		RequireLowercase: cfg.RequireLowercase,
		RequireDigit:     cfg.RequireDigit,
		RequireSpecial:   cfg.RequireSpecial,
		MaxAge:           cfg.MaxAge,
		HistoryCount:     cfg.HistoryCount,
	}
}
