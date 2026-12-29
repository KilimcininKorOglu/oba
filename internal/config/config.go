// Package config provides configuration parsing and management for the Oba LDAP server.
package config

import (
	"path/filepath"
	"time"
)

// Config holds the complete server configuration.
type Config struct {
	Server    ServerConfig    `yaml:"server"`
	Directory DirectoryConfig `yaml:"directory"`
	Storage   StorageConfig   `yaml:"storage"`
	Logging   LogConfig       `yaml:"logging"`
	Security  SecurityConfig  `yaml:"security"`
	ACL       ACLConfig       `yaml:"acl"`
	ACLFile   string          `yaml:"aclFile"`
	REST      RESTConfig      `yaml:"rest"`
	Cluster   ClusterConfig   `yaml:"cluster"`
}

// ResolvePaths resolves relative paths in the configuration to absolute paths.
// This should be called after loading the configuration and before using it.
func (c *Config) ResolvePaths() error {
	paths := []*string{
		&c.Storage.DataDir,
		&c.Storage.WALDir,
		&c.Server.TLSCert,
		&c.Server.TLSKey,
		&c.Server.TLSClientCA,
		&c.Security.Encryption.KeyFile,
		&c.ACLFile,
		&c.Server.PIDFile,
		&c.Cluster.CACert,
		&c.Cluster.Cert,
		&c.Cluster.Key,
	}
	for _, path := range paths {
		if *path == "" {
			continue
		}
		absolute, err := filepath.Abs(*path)
		if err != nil {
			return err
		}
		*path = absolute
	}
	return nil
}

// ServerConfig holds server-related configuration.
type ServerConfig struct {
	Address        string        `yaml:"address"`
	TLSAddress     string        `yaml:"tlsAddress"`
	TLSCert        string        `yaml:"tlsCert"`
	TLSKey         string        `yaml:"tlsKey"`
	TLSClientCA    string        `yaml:"tlsClientCA"` // Signs the certificates of LDAP clients
	MaxConnections int           `yaml:"maxConnections"`
	ReadTimeout    time.Duration `yaml:"readTimeout"`
	WriteTimeout   time.Duration `yaml:"writeTimeout"`
	PIDFile        string        `yaml:"pidFile"`
}

// DirectoryConfig holds directory-related configuration.
type DirectoryConfig struct {
	BaseDN       string `yaml:"baseDN"`
	RootDN       string `yaml:"rootDN"`
	RootPassword string `yaml:"rootPassword"`

	// SchemaFile holds the own attribute types and object classes.
	SchemaFile string `yaml:"schemaFile"`
}

// StorageConfig holds storage engine configuration.
type StorageConfig struct {
	DataDir            string        `yaml:"dataDir"`
	WALDir             string        `yaml:"walDir"`
	PageSize           int           `yaml:"pageSize"`
	BufferPoolSize     string        `yaml:"bufferPoolSize"`
	CheckpointInterval time.Duration `yaml:"checkpointInterval"`
	CacheSize          int           `yaml:"cacheSize"`
}

// LogConfig holds logging configuration.
type LogConfig struct {
	Level  string         `yaml:"level"`
	Format string         `yaml:"format"`
	Output string         `yaml:"output"`
	Store  LogStoreConfig `yaml:"store"`
}

// LogStoreConfig holds log storage configuration.
type LogStoreConfig struct {
	Enabled    bool          `yaml:"enabled"`
	DBPath     string        `yaml:"dbPath"`
	MaxEntries int           `yaml:"maxEntries"`
	MaxAge     time.Duration `yaml:"maxAge"`     // Max age before archiving
	ArchiveDir string        `yaml:"archiveDir"` // Directory for archives
	Compress   bool          `yaml:"compress"`   // Compress archives
	RetainDays int           `yaml:"retainDays"` // Days to retain archives (0 = forever)
}

// SecurityConfig holds security-related configuration.
type SecurityConfig struct {
	// AllowPlaintextBind accepts passwords on LDAP connections without TLS.
	AllowPlaintextBind bool                 `yaml:"allowPlaintextBind"`
	PasswordPolicy     PasswordPolicyConfig `yaml:"passwordPolicy"`
	RateLimit          RateLimitConfig      `yaml:"rateLimit"`
	Encryption         EncryptionConfig     `yaml:"encryption"`
}

// EncryptionConfig holds encryption at rest configuration.
type EncryptionConfig struct {
	Enabled bool   `yaml:"enabled"`
	KeyFile string `yaml:"keyFile"`
}

// PasswordPolicyConfig holds password policy configuration.
type PasswordPolicyConfig struct {
	Enabled          bool          `yaml:"enabled"`
	MinLength        int           `yaml:"minLength"`
	RequireUppercase bool          `yaml:"requireUppercase"`
	RequireLowercase bool          `yaml:"requireLowercase"`
	RequireDigit     bool          `yaml:"requireDigit"`
	RequireSpecial   bool          `yaml:"requireSpecial"`
	MaxAge           time.Duration `yaml:"maxAge"`
	HistoryCount     int           `yaml:"historyCount"`
}

// RateLimitConfig holds rate limiting configuration.
type RateLimitConfig struct {
	Enabled         bool          `yaml:"enabled"`
	MaxAttempts     int           `yaml:"maxAttempts"`
	LockoutDuration time.Duration `yaml:"lockoutDuration"`
}

// ACLConfig holds access control list configuration.
type ACLConfig struct {
	DefaultPolicy string          `yaml:"defaultPolicy"`
	Rules         []ACLRuleConfig `yaml:"rules"`
}

// ACLRuleConfig holds a single ACL rule configuration.
type ACLRuleConfig struct {
	Target     string   `yaml:"target"`
	Subject    string   `yaml:"subject"`
	Scope      string   `yaml:"scope"` // base, onelevel or subtree (default)
	Rights     []string `yaml:"rights"`
	Attributes []string `yaml:"attributes"`
	Deny       bool     `yaml:"deny"`
}

// RESTConfig holds REST API configuration.
type RESTConfig struct {
	Enabled     bool          `yaml:"enabled"`
	Address     string        `yaml:"address"`
	TLSAddress  string        `yaml:"tlsAddress"`
	JWTSecret   string        `yaml:"jwtSecret"`
	TokenTTL    time.Duration `yaml:"tokenTTL"`
	RateLimit   int           `yaml:"rateLimit"`
	CORSOrigins []string      `yaml:"corsOrigins"`
}

// ClusterConfig describes a server that can have other members. The certificate
// names the server, so no setting repeats its ID.
type ClusterConfig struct {
	Enabled          bool         `yaml:"enabled"`
	Listen           string       `yaml:"listen"`  // The address of the cluster port
	Address          string       `yaml:"address"` // Where the other servers reach it
	CACert           string       `yaml:"caCert"`
	Cert             string       `yaml:"cert"`
	Key              string       `yaml:"key"`
	Join             bool         `yaml:"join"`  // A new server waits until a cluster adds it.
	Peers            []PeerConfig `yaml:"peers"` // The first members of a new cluster
	SnapshotInterval uint64       `yaml:"snapshotInterval"`
}

// PeerConfig is one of the first members of a cluster.
type PeerConfig struct {
	ID   uint64 `yaml:"id"`
	Addr string `yaml:"addr"`
}
