// Package config provides configuration parsing and management for the Oba LDAP server.
package config

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// ValidationError represents a configuration validation error.
type ValidationError struct {
	Field   string
	Message string
}

// Error implements the error interface.
func (e ValidationError) Error() string {
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

// ValidateConfig validates the configuration and returns a list of validation errors.
// An empty slice indicates the configuration is valid.
func ValidateConfig(config *Config) []error {
	var errs []error

	// Validate server configuration
	errs = append(errs, validateServerConfig(&config.Server)...)

	// Validate directory configuration
	errs = append(errs, validateDirectoryConfig(&config.Directory)...)

	// Validate storage configuration
	errs = append(errs, validateStorageConfig(&config.Storage)...)

	// Validate logging configuration
	errs = append(errs, validateLogConfig(&config.Logging)...)

	// Validate security configuration
	errs = append(errs, validateSecurityConfig(&config.Security)...)

	// Validate ACL configuration
	errs = append(errs, validateACLConfig(&config.ACL)...)

	// Validate REST configuration
	errs = append(errs, validateRESTConfig(&config.REST)...)

	return append(errs, validateClusterConfig(&config.Cluster)...)
}

// validateClusterConfig checks a server that can have other members. Without a
// certificate it could not prove who it is, so it does not start.
func validateClusterConfig(config *ClusterConfig) []error {
	if !config.Enabled {
		return nil
	}
	var errs []error
	fail := func(field, message string) {
		errs = append(errs, ValidationError{Field: "cluster." + field, Message: message})
	}
	for field, value := range map[string]string{"caCert": config.CACert, "cert": config.Cert, "key": config.Key} {
		if value == "" {
			fail(field, "is required, see 'oba cluster issue-cert -h'")
		}
	}
	if err := validateAddress(config.Listen); err != nil {
		fail("listen", err.Error())
	}
	if config.Address != "" || len(config.Peers) == 0 {
		if err := ValidateMemberAddress(config.Address); err != nil {
			fail("address", err.Error())
		}
	}
	if config.Join && len(config.Peers) > 0 {
		fail("join", "a server that joins a cluster has no peers setting")
	}
	return append(errs, validatePeers(config.Peers)...)
}

func validatePeers(peers []PeerConfig) []error {
	var errs []error
	ids, addrs := map[uint64]bool{}, map[string]bool{}
	for i, peer := range peers {
		field := fmt.Sprintf("cluster.peers[%d]", i)
		if peer.ID == 0 || ids[peer.ID] {
			errs = append(errs, ValidationError{Field: field + ".id", Message: "must be positive and different for each server"})
		}
		if err := ValidateMemberAddress(peer.Addr); err != nil {
			errs = append(errs, ValidationError{Field: field + ".addr", Message: err.Error()})
		} else if addrs[peer.Addr] {
			errs = append(errs, ValidationError{Field: field + ".addr", Message: "is the address of another server"})
		}
		ids[peer.ID], addrs[peer.Addr] = true, true
	}
	return errs
}

// ValidateMemberAddress checks the address under which other servers reach a
// member. Unlike an address to listen on it needs a host.
func ValidateMemberAddress(addr string) error {
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid address: %w", err)
	}
	if number, err := strconv.ParseUint(port, 10, 16); err != nil || number == 0 {
		return fmt.Errorf("invalid address %q: the port must be a number from 1 to 65535", addr)
	}
	if ip := net.ParseIP(host); host == "" || ip != nil && ip.IsUnspecified() {
		return fmt.Errorf("invalid address %q: other servers need the host name or IP address of this server", addr)
	}
	return nil
}

// minTokenKeySize is the size of a SHA-256 value. A shorter key is not allowed
// for HS256 (RFC 7518, 3.2), because it can be guessed from a token.
const minTokenKeySize = 32

// validateRESTConfig validates the token key and the limits of the REST API.
func validateRESTConfig(config *RESTConfig) []error {
	var errs []error
	if size := len(config.JWTSecret); size > 0 && size < minTokenKeySize {
		errs = append(errs, ValidationError{Field: "rest.jwtSecret", Message: fmt.Sprintf(
			"has %d bytes and needs at least %d: create one with 'openssl rand -hex 32', or leave it empty for a random key", size, minTokenKeySize)})
	}
	if config.RateLimit < 0 {
		errs = append(errs, ValidationError{Field: "rest.rateLimit", Message: "must be non-negative"})
	}
	if config.TokenTTL < time.Second { // A token counts whole seconds.
		errs = append(errs, ValidationError{Field: "rest.tokenTTL", Message: "must be at least 1s"})
	}
	return errs
}

// validateServerConfig validates server configuration.
func validateServerConfig(config *ServerConfig) []error {
	var errs []error

	// Validate address format
	if config.Address != "" {
		if err := validateAddress(config.Address); err != nil {
			errs = append(errs, ValidationError{
				Field:   "server.address",
				Message: err.Error(),
			})
		}
	}

	// Validate TLS address format
	if config.TLSAddress != "" {
		if err := validateAddress(config.TLSAddress); err != nil {
			errs = append(errs, ValidationError{
				Field:   "server.tlsAddress",
				Message: err.Error(),
			})
		}
	}

	errs = append(errs, validateTLSPair(config)...)
	return append(errs, validateServerLimits(config)...)
}

// validateTLSPair checks that a certificate and its key come together.
func validateTLSPair(config *ServerConfig) []error {
	switch {
	case config.TLSCert == "" && config.TLSKey != "":
		return []error{ValidationError{
			Field:   "server.tlsCert",
			Message: "TLS certificate is required when TLS key is specified",
		}}
	case config.TLSCert != "" && config.TLSKey == "":
		return []error{ValidationError{
			Field:   "server.tlsKey",
			Message: "TLS key is required when TLS certificate is specified",
		}}
	case config.TLSClientCA != "" && config.TLSCert == "":
		return []error{ValidationError{
			Field:   "server.tlsClientCA",
			Message: "a client CA needs a TLS certificate and a key of the server",
		}}
	default:
		return nil
	}
}

func validateServerLimits(config *ServerConfig) []error {
	var errs []error

	// Validate max connections
	if config.MaxConnections < 0 {
		errs = append(errs, ValidationError{
			Field:   "server.maxConnections",
			Message: "must be non-negative",
		})
	}

	// Validate timeouts
	if config.ReadTimeout < 0 {
		errs = append(errs, ValidationError{
			Field:   "server.readTimeout",
			Message: "must be non-negative",
		})
	}

	if config.WriteTimeout < 0 {
		errs = append(errs, ValidationError{
			Field:   "server.writeTimeout",
			Message: "must be non-negative",
		})
	}

	return errs
}

// validateDirectoryConfig validates directory configuration.
func validateDirectoryConfig(config *DirectoryConfig) []error {
	var errs []error

	// Validate baseDN format if provided
	if config.BaseDN != "" {
		if err := schema.CheckDN(config.BaseDN); err != nil {
			errs = append(errs, ValidationError{
				Field:   "directory.baseDN",
				Message: err.Error(),
			})
		}
	}

	// Validate rootDN format if provided
	if config.RootDN != "" {
		if err := schema.CheckDN(config.RootDN); err != nil {
			errs = append(errs, ValidationError{
				Field:   "directory.rootDN",
				Message: err.Error(),
			})
		}
	}

	return errs
}

// validateStorageConfig validates storage configuration.
func validateStorageConfig(config *StorageConfig) []error {
	var errs []error

	// Validate data directory
	if config.DataDir == "" {
		errs = append(errs, ValidationError{
			Field:   "storage.dataDir",
			Message: "data directory is required",
		})
	}

	// Validate page size
	validPageSizes := map[int]bool{4096: true, 8192: true, 16384: true, 32768: true}
	if config.PageSize != 0 && !validPageSizes[config.PageSize] {
		errs = append(errs, ValidationError{
			Field:   "storage.pageSize",
			Message: "must be 4096, 8192, 16384, or 32768",
		})
	}

	// Validate buffer pool size format
	if config.BufferPoolSize != "" {
		if _, err := parseSize(config.BufferPoolSize); err != nil {
			errs = append(errs, ValidationError{
				Field:   "storage.bufferPoolSize",
				Message: err.Error(),
			})
		}
	}

	// Validate checkpoint interval
	if config.CheckpointInterval < 0 {
		errs = append(errs, ValidationError{
			Field:   "storage.checkpointInterval",
			Message: "must be non-negative",
		})
	}

	return errs
}

// validateLogConfig validates logging configuration.
func validateLogConfig(config *LogConfig) []error {
	var errs []error

	// Validate log level
	validLevels := map[string]bool{"debug": true, "info": true, "warn": true, "error": true}
	if config.Level != "" && !validLevels[strings.ToLower(config.Level)] {
		errs = append(errs, ValidationError{
			Field:   "logging.level",
			Message: "must be debug, info, warn, or error",
		})
	}

	// Validate log format
	validFormats := map[string]bool{"text": true, "json": true}
	if config.Format != "" && !validFormats[strings.ToLower(config.Format)] {
		errs = append(errs, ValidationError{
			Field:   "logging.format",
			Message: "must be text or json",
		})
	}

	// Validate output
	if config.Output != "" && config.Output != "stdout" && config.Output != "stderr" {
		// Check if it's a valid file path
		dir := filepath.Dir(config.Output)
		if !filepath.IsAbs(config.Output) {
			errs = append(errs, ValidationError{
				Field:   "logging.output",
				Message: "must be stdout, stderr, or an absolute file path",
			})
		} else if _, err := os.Stat(dir); os.IsNotExist(err) {
			errs = append(errs, ValidationError{
				Field:   "logging.output",
				Message: fmt.Sprintf("directory %s does not exist", dir),
			})
		}
	}

	return append(errs, validateLogStoreConfig(&config.Store)...)
}

func validateLogStoreConfig(config *LogStoreConfig) []error {
	var errs []error
	if config.MaxAge < 0 {
		errs = append(errs, ValidationError{Field: "logging.store.maxAge", Message: "must not be negative"})
	}
	if config.RetainDays < 0 {
		errs = append(errs, ValidationError{Field: "logging.store.retainDays", Message: "must not be negative"})
	}
	return errs
}

// validateSecurityConfig validates security configuration.
func validateSecurityConfig(config *SecurityConfig) []error {
	var errs []error

	// Validate password policy
	errs = append(errs, validatePasswordPolicyConfig(&config.PasswordPolicy)...)

	// Validate rate limit
	errs = append(errs, validateRateLimitConfig(&config.RateLimit)...)

	return errs
}

// validatePasswordPolicyConfig validates password policy configuration.
func validatePasswordPolicyConfig(config *PasswordPolicyConfig) []error {
	var errs []error

	if config.Enabled {
		if config.MinLength < 1 {
			errs = append(errs, ValidationError{
				Field:   "security.passwordPolicy.minLength",
				Message: "must be at least 1 when password policy is enabled",
			})
		}

		if config.HistoryCount < 0 {
			errs = append(errs, ValidationError{
				Field:   "security.passwordPolicy.historyCount",
				Message: "must be non-negative",
			})
		}

		if config.MaxAge < 0 {
			errs = append(errs, ValidationError{
				Field:   "security.passwordPolicy.maxAge",
				Message: "must be non-negative",
			})
		}
	}

	return errs
}

// validateRateLimitConfig validates rate limit configuration.
func validateRateLimitConfig(config *RateLimitConfig) []error {
	var errs []error

	if config.Enabled {
		if config.MaxAttempts < 1 {
			errs = append(errs, ValidationError{
				Field:   "security.rateLimit.maxAttempts",
				Message: "must be at least 1 when rate limiting is enabled",
			})
		}

		if config.LockoutDuration <= 0 {
			errs = append(errs, ValidationError{
				Field:   "security.rateLimit.lockoutDuration",
				Message: "must be positive when rate limiting is enabled",
			})
		}
	}

	return errs
}

// validateACLConfig validates ACL configuration.
func validateACLConfig(config *ACLConfig) []error {
	var errs []error

	// Validate default policy
	validPolicies := map[string]bool{"allow": true, "deny": true}
	if config.DefaultPolicy != "" && !validPolicies[strings.ToLower(config.DefaultPolicy)] {
		errs = append(errs, ValidationError{
			Field:   "acl.defaultPolicy",
			Message: "must be allow or deny",
		})
	}

	for i, rule := range config.Rules {
		errs = append(errs, validateACLRule(i, rule)...)
	}
	return errs
}

// The names that the acl package accepts.
var (
	aclScopes = []string{"", "base", "one", "onelevel", "sub", "subtree"}
	aclRights = []string{"read", "write", "add", "delete", "search", "compare", "all", "proxy"}

	aclSubjects = []string{"anonymous", "authenticated", "self"} // A subject can also be a DN.
)

// checkACLName checks the DN of a target or a subject.
func checkACLName(name string) string {
	if name == "" {
		return "a value is required"
	}
	if err := schema.CheckPattern(name); err != nil {
		return err.Error()
	}
	return ""
}

// validateACLRule validates the rule at index i.
func validateACLRule(i int, rule ACLRuleConfig) []error {
	var errs []error
	fail := func(field, message string) {
		errs = append(errs, ValidationError{Field: fmt.Sprintf("acl.rules[%d].%s", i, field), Message: message})
	}
	if problem := checkACLName(rule.Target); problem != "" {
		fail("target", problem)
	}
	if problem := checkACLName(rule.Subject); problem != "" && !slices.Contains(aclSubjects, strings.ToLower(rule.Subject)) {
		fail("subject", problem)
	}
	if !slices.Contains(aclScopes, strings.ToLower(rule.Scope)) {
		fail("scope", "invalid scope: "+rule.Scope)
	}
	if len(rule.Rights) == 0 {
		fail("rights", "at least one right is required")
	}
	for _, right := range rule.Rights {
		if !slices.Contains(aclRights, strings.ToLower(right)) {
			fail("rights", "invalid right: "+right)
		}
	}
	return errs
}

// validateAddress validates a network address in host:port format.
func validateAddress(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("invalid address format: %v", err)
	}

	// Validate port
	if port == "" {
		return fmt.Errorf("port is required")
	}

	return nil
}

// parseSize parses a size string like "256MB" or "1GB".
func parseSize(s string) (int64, error) {
	s = strings.TrimSpace(strings.ToUpper(s))
	if s == "" {
		return 0, nil
	}

	multipliers := map[string]int64{
		"B":  1,
		"KB": 1024,
		"MB": 1024 * 1024,
		"GB": 1024 * 1024 * 1024,
		"TB": 1024 * 1024 * 1024 * 1024,
	}

	for suffix, mult := range multipliers {
		if before, ok := strings.CutSuffix(s, suffix); ok {
			numStr := before
			var num int64
			if _, err := fmt.Sscanf(numStr, "%d", &num); err != nil {
				return 0, fmt.Errorf("invalid size format: %s", s)
			}
			return num * mult, nil
		}
	}

	// Try parsing as plain number
	var num int64
	if _, err := fmt.Sscanf(s, "%d", &num); err != nil {
		return 0, fmt.Errorf("invalid size format: %s", s)
	}
	return num, nil
}
