package config

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// ConfigManager manages runtime configuration with hot reload support.
type ConfigManager struct {
	config     *Config
	configFile string
	mu         sync.RWMutex
	onUpdate   func(old, new *Config)
	version    atomic.Uint64 // Config version for Raft sync
}

// NewConfigManager creates a new config manager.
func NewConfigManager(cfg *Config, configFile string) *ConfigManager {
	return &ConfigManager{
		config:     cfg,
		configFile: configFile,
	}
}

// SetOnUpdate sets the callback for config updates.
func (m *ConfigManager) SetOnUpdate(fn func(old, new *Config)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onUpdate = fn
}

// GetConfig returns the current config.
func (m *ConfigManager) GetConfig() *Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.config
}

// GetConfigFile returns the config file path.
func (m *ConfigManager) GetConfigFile() string {
	return m.configFile
}

// ConfigJSON represents config in JSON format with sensitive data masked.
type ConfigJSON struct {
	Server    ServerConfigJSON    `json:"server"`
	Directory DirectoryConfigJSON `json:"directory"`
	Logging   LogConfigJSON       `json:"logging"`
	Security  SecurityConfigJSON  `json:"security"`
	REST      RESTConfigJSON      `json:"rest"`
	Storage   StorageConfigJSON   `json:"storage"`
}

// DirectoryConfigJSON represents directory config in JSON.
type DirectoryConfigJSON struct {
	BaseDN string `json:"baseDN"`
	RootDN string `json:"rootDN"`
}

// ServerConfigJSON represents server config in JSON.
type ServerConfigJSON struct {
	Address        string `json:"address"`
	TLSAddress     string `json:"tlsAddress,omitempty"`
	MaxConnections int    `json:"maxConnections"`
	ReadTimeout    string `json:"readTimeout"`
	WriteTimeout   string `json:"writeTimeout"`
	TLSCert        string `json:"tlsCert,omitempty"`
	TLSKey         string `json:"tlsKey,omitempty"`
}

// LogConfigJSON represents logging config in JSON.
type LogConfigJSON struct {
	Level  string `json:"level"`
	Format string `json:"format"`
	Output string `json:"output"`
}

// SecurityConfigJSON represents security config in JSON.
type SecurityConfigJSON struct {
	RateLimit      RateLimitConfigJSON      `json:"rateLimit"`
	PasswordPolicy PasswordPolicyConfigJSON `json:"passwordPolicy"`
	Encryption     EncryptionConfigJSON     `json:"encryption"`
}

// RateLimitConfigJSON represents rate limit config in JSON.
type RateLimitConfigJSON struct {
	Enabled         bool   `json:"enabled"`
	MaxAttempts     int    `json:"maxAttempts"`
	LockoutDuration string `json:"lockoutDuration"`
}

// PasswordPolicyConfigJSON represents password policy config in JSON.
type PasswordPolicyConfigJSON struct {
	Enabled          bool   `json:"enabled"`
	MinLength        int    `json:"minLength"`
	RequireUppercase bool   `json:"requireUppercase"`
	RequireLowercase bool   `json:"requireLowercase"`
	RequireDigit     bool   `json:"requireDigit"`
	RequireSpecial   bool   `json:"requireSpecial"`
	MaxAge           string `json:"maxAge"`
	HistoryCount     int    `json:"historyCount"`
}

// EncryptionConfigJSON represents encryption config in JSON.
type EncryptionConfigJSON struct {
	Enabled bool   `json:"enabled"`
	KeyFile string `json:"keyFile,omitempty"`
}

// RESTConfigJSON represents REST config in JSON.
type RESTConfigJSON struct {
	Enabled        bool     `json:"enabled"`
	Address        string   `json:"address"`
	RateLimit      int      `json:"rateLimit"`
	TokenTTL       string   `json:"tokenTTL"`
	CORSOrigins    []string `json:"corsOrigins"`
	JWTSecret      string   `json:"jwtSecret"`
	InternalSecret string   `json:"internalSecret"`
}

// StorageConfigJSON represents storage config in JSON.
type StorageConfigJSON struct {
	DataDir            string `json:"dataDir"`
	PageSize           int    `json:"pageSize"`
	BufferPoolSize     string `json:"bufferPoolSize"`
	CheckpointInterval string `json:"checkpointInterval"`
}

// ToJSON returns config as JSON-serializable struct with sensitive data masked.
func (m *ConfigManager) ToJSON() *ConfigJSON {
	c := m.GetConfig()

	return &ConfigJSON{
		Server: serverJSON(&c.Server),
		Directory: DirectoryConfigJSON{
			BaseDN: c.Directory.BaseDN,
			RootDN: c.Directory.RootDN,
		},
		Logging:  loggingJSON(&c.Logging),
		Security: securityJSON(&c.Security),
		REST:     restJSON(&c.REST),
		Storage:  storageJSON(&c.Storage),
	}
}

// GetSection returns a specific config section.
func (m *ConfigManager) GetSection(section string) (any, error) {
	c := m.GetConfig()

	switch strings.ToLower(section) {
	case "server":
		return serverJSON(&c.Server), nil
	case "logging":
		return loggingJSON(&c.Logging), nil
	case "security":
		return securityJSON(&c.Security), nil
	case "rest":
		return restJSON(&c.REST), nil
	case "storage":
		return storageJSON(&c.Storage), nil
	default:
		return nil, fmt.Errorf("unknown section: %s", section)
	}
}

func serverJSON(c *ServerConfig) ServerConfigJSON {
	return ServerConfigJSON{
		Address:        c.Address,
		TLSAddress:     c.TLSAddress,
		MaxConnections: c.MaxConnections,
		ReadTimeout:    c.ReadTimeout.String(),
		WriteTimeout:   c.WriteTimeout.String(),
		TLSCert:        c.TLSCert,
		TLSKey:         c.TLSKey,
	}
}

func loggingJSON(c *LogConfig) LogConfigJSON {
	return LogConfigJSON{
		Level:  c.Level,
		Format: c.Format,
		Output: c.Output,
	}
}

func securityJSON(c *SecurityConfig) SecurityConfigJSON {
	return SecurityConfigJSON{
		RateLimit: RateLimitConfigJSON{
			Enabled:         c.RateLimit.Enabled,
			MaxAttempts:     c.RateLimit.MaxAttempts,
			LockoutDuration: c.RateLimit.LockoutDuration.String(),
		},
		PasswordPolicy: PasswordPolicyConfigJSON{
			Enabled:          c.PasswordPolicy.Enabled,
			MinLength:        c.PasswordPolicy.MinLength,
			RequireUppercase: c.PasswordPolicy.RequireUppercase,
			RequireLowercase: c.PasswordPolicy.RequireLowercase,
			RequireDigit:     c.PasswordPolicy.RequireDigit,
			RequireSpecial:   c.PasswordPolicy.RequireSpecial,
			MaxAge:           c.PasswordPolicy.MaxAge.String(),
			HistoryCount:     c.PasswordPolicy.HistoryCount,
		},
		Encryption: EncryptionConfigJSON{
			Enabled: c.Encryption.Enabled,
			KeyFile: c.Encryption.KeyFile,
		},
	}
}

func restJSON(c *RESTConfig) RESTConfigJSON {
	return RESTConfigJSON{
		Enabled:        c.Enabled,
		Address:        c.Address,
		RateLimit:      c.RateLimit,
		TokenTTL:       c.TokenTTL.String(),
		CORSOrigins:    c.CORSOrigins,
		JWTSecret:      "********",
		InternalSecret: "********",
	}
}

func storageJSON(c *StorageConfig) StorageConfigJSON {
	return StorageConfigJSON{
		DataDir:            c.DataDir,
		PageSize:           c.PageSize,
		BufferPoolSize:     c.BufferPoolSize,
		CheckpointInterval: c.CheckpointInterval.String(),
	}
}

// UpdateSection updates a config section with hot-reload support. It changes
// nothing when one of the values is invalid.
func (m *ConfigManager) UpdateSection(section string, data map[string]any) error {
	values, err := ToStringMap(data)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	newConfig, err := m.validUpdate(section, values)
	if err != nil {
		return err
	}
	m.replaceConfig(newConfig)
	return nil
}

// CheckUpdate reports why a change of a section is invalid. The Raft leader calls
// it before it writes the change to the log.
func (m *ConfigManager) CheckUpdate(section string, data map[string]string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, err := m.validUpdate(section, data)
	return err
}

// validUpdate returns the config after a change. The caller holds mu.
func (m *ConfigManager) validUpdate(section string, data map[string]string) (*Config, error) {
	newConfig, err := m.config.withSettings(section, data)
	if err != nil {
		return nil, err
	}
	if errs := ValidateConfig(newConfig); len(errs) > 0 {
		return nil, fmt.Errorf("validation failed: %w", errs[0])
	}
	return newConfig, nil
}

// replaceConfig makes newConfig current and starts the update callback. The
// caller holds mu.
func (m *ConfigManager) replaceConfig(newConfig *Config) {
	oldConfig := m.config
	m.config = newConfig
	if m.onUpdate != nil {
		go m.onUpdate(oldConfig, newConfig)
	}
}

// Reload reloads config from file.
func (m *ConfigManager) Reload() error {
	if m.configFile == "" {
		return fmt.Errorf("no config file configured")
	}

	newConfig, err := LoadConfig(m.configFile)
	if err != nil {
		return fmt.Errorf("failed to load config: %w", err)
	}

	if errs := ValidateConfig(newConfig); len(errs) > 0 {
		return fmt.Errorf("validation failed: %w", errs[0])
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.replaceConfig(newConfig)
	return nil
}

// SaveToFile saves current config to file.
func (m *ConfigManager) SaveToFile() error {
	if m.configFile == "" {
		return fmt.Errorf("no config file configured")
	}

	m.mu.RLock()
	data := m.configToYAML()
	m.mu.RUnlock()

	if err := fsutil.WriteFile(m.configFile, []byte(data)); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}

	return nil
}

// configToYAML converts config to YAML string.
func (m *ConfigManager) configToYAML() string {
	var sb strings.Builder

	sb.WriteString("server:\n")
	fmt.Fprintf(&sb, "  address: %q\n", m.config.Server.Address)
	if m.config.Server.TLSAddress != "" {
		fmt.Fprintf(&sb, "  tlsAddress: %q\n", m.config.Server.TLSAddress)
	}
	fmt.Fprintf(&sb, "  maxConnections: %d\n", m.config.Server.MaxConnections)
	fmt.Fprintf(&sb, "  readTimeout: %s\n", m.config.Server.ReadTimeout)
	fmt.Fprintf(&sb, "  writeTimeout: %s\n", m.config.Server.WriteTimeout)
	if m.config.Server.PIDFile != "" {
		fmt.Fprintf(&sb, "  pidFile: %q\n", m.config.Server.PIDFile)
	}

	sb.WriteString("\ndirectory:\n")
	fmt.Fprintf(&sb, "  baseDN: %q\n", m.config.Directory.BaseDN)
	fmt.Fprintf(&sb, "  rootDN: %q\n", m.config.Directory.RootDN)
	fmt.Fprintf(&sb, "  rootPassword: %q\n", m.config.Directory.RootPassword)

	sb.WriteString("\nstorage:\n")
	fmt.Fprintf(&sb, "  dataDir: %q\n", m.config.Storage.DataDir)
	fmt.Fprintf(&sb, "  pageSize: %d\n", m.config.Storage.PageSize)
	fmt.Fprintf(&sb, "  bufferPoolSize: %q\n", m.config.Storage.BufferPoolSize)
	fmt.Fprintf(&sb, "  checkpointInterval: %s\n", m.config.Storage.CheckpointInterval)

	sb.WriteString("\nsecurity:\n")
	sb.WriteString("  encryption:\n")
	fmt.Fprintf(&sb, "    enabled: %t\n", m.config.Security.Encryption.Enabled)
	if m.config.Security.Encryption.KeyFile != "" {
		fmt.Fprintf(&sb, "    keyFile: %q\n", m.config.Security.Encryption.KeyFile)
	}
	sb.WriteString("  rateLimit:\n")
	fmt.Fprintf(&sb, "    enabled: %t\n", m.config.Security.RateLimit.Enabled)
	fmt.Fprintf(&sb, "    maxAttempts: %d\n", m.config.Security.RateLimit.MaxAttempts)
	fmt.Fprintf(&sb, "    lockoutDuration: %s\n", m.config.Security.RateLimit.LockoutDuration)
	sb.WriteString("  passwordPolicy:\n")
	fmt.Fprintf(&sb, "    enabled: %t\n", m.config.Security.PasswordPolicy.Enabled)
	fmt.Fprintf(&sb, "    minLength: %d\n", m.config.Security.PasswordPolicy.MinLength)

	sb.WriteString("\nlogging:\n")
	fmt.Fprintf(&sb, "  level: %q\n", m.config.Logging.Level)
	fmt.Fprintf(&sb, "  format: %q\n", m.config.Logging.Format)
	fmt.Fprintf(&sb, "  output: %q\n", m.config.Logging.Output)

	if m.config.ACLFile != "" {
		fmt.Fprintf(&sb, "\naclFile: %q\n", m.config.ACLFile)
	}

	sb.WriteString("\nrest:\n")
	fmt.Fprintf(&sb, "  enabled: %t\n", m.config.REST.Enabled)
	fmt.Fprintf(&sb, "  address: %q\n", m.config.REST.Address)
	fmt.Fprintf(&sb, "  jwtSecret: %q\n", m.config.REST.JWTSecret)
	fmt.Fprintf(&sb, "  internalSecret: %q\n", m.config.REST.InternalSecret)
	fmt.Fprintf(&sb, "  tokenTTL: %s\n", m.config.REST.TokenTTL)
	fmt.Fprintf(&sb, "  rateLimit: %d\n", m.config.REST.RateLimit)
	sb.WriteString("  corsOrigins:\n")
	for _, origin := range m.config.REST.CORSOrigins {
		fmt.Fprintf(&sb, "    - %q\n", origin)
	}

	return sb.String()
}

// copyConfig creates a deep copy of config.
func copyConfig(c *Config) *Config {
	newConfig := *c
	newConfig.REST.CORSOrigins = make([]string, len(c.REST.CORSOrigins))
	copy(newConfig.REST.CORSOrigins, c.REST.CORSOrigins)
	return &newConfig
}

// GetVersion returns the current config version for Raft sync.
func (m *ConfigManager) GetVersion() uint64 {
	return m.version.Load()
}

// IncrementVersion increments and returns the new config version.
func (m *ConfigManager) IncrementVersion() uint64 {
	return m.version.Add(1)
}

// ApplyFromRaft applies a config change received from Raft replication. It
// depends only on the change and not on the other settings of this node, so every
// node accepts or refuses the same change. The leader does the full validation.
func (m *ConfigManager) ApplyFromRaft(section string, data map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	newConfig, err := m.config.withSettings(section, data)
	if err != nil {
		return err
	}
	m.replaceConfig(newConfig)
	m.version.Add(1)
	return nil
}

// ConfigSnapshot represents config data for Raft snapshot.
type ConfigSnapshot struct {
	Version uint64            `json:"version"`
	Data    map[string]string `json:"data"`
}

// GetConfigSnapshot returns the current config as a snapshot for Raft.
func (m *ConfigManager) GetConfigSnapshot() ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return json.Marshal(&ConfigSnapshot{
		Version: m.version.Load(),
		Data:    m.config.snapshotSettings(),
	})
}

// RestoreConfigSnapshot restores config from a Raft snapshot.
func (m *ConfigManager) RestoreConfigSnapshot(data []byte) error {
	var snapshot ConfigSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("failed to unmarshal config snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	newConfig, err := m.config.withSnapshot(snapshot.Data)
	if err != nil {
		return fmt.Errorf("failed to restore config snapshot: %w", err)
	}
	m.replaceConfig(newConfig)
	m.version.Store(snapshot.Version)
	return nil
}
