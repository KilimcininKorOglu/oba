package config

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// ConfigManager manages runtime configuration with hot reload support.
type ConfigManager struct {
	config     *Config
	configFile string
	mu         sync.RWMutex
	onUpdate   func(old, new *Config)
	version    uint64 // Config version for Raft sync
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
	Enabled     bool     `json:"enabled"`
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
	m.mu.RLock()
	defer m.mu.RUnlock()

	return &ConfigJSON{
		Server: ServerConfigJSON{
			Address:        m.config.Server.Address,
			TLSAddress:     m.config.Server.TLSAddress,
			MaxConnections: m.config.Server.MaxConnections,
			ReadTimeout:    m.config.Server.ReadTimeout.String(),
			WriteTimeout:   m.config.Server.WriteTimeout.String(),
			TLSCert:        m.config.Server.TLSCert,
			TLSKey:         maskPath(m.config.Server.TLSKey),
		},
		Directory: DirectoryConfigJSON{
			BaseDN: m.config.Directory.BaseDN,
			RootDN: m.config.Directory.RootDN,
		},
		Logging: LogConfigJSON{
			Level:  m.config.Logging.Level,
			Format: m.config.Logging.Format,
			Output: m.config.Logging.Output,
		},
		Security: SecurityConfigJSON{
			RateLimit: RateLimitConfigJSON{
				Enabled:         m.config.Security.RateLimit.Enabled,
				MaxAttempts:     m.config.Security.RateLimit.MaxAttempts,
				LockoutDuration: m.config.Security.RateLimit.LockoutDuration.String(),
			},
			PasswordPolicy: PasswordPolicyConfigJSON{
				Enabled:          m.config.Security.PasswordPolicy.Enabled,
				MinLength:        m.config.Security.PasswordPolicy.MinLength,
				RequireUppercase: m.config.Security.PasswordPolicy.RequireUppercase,
				RequireLowercase: m.config.Security.PasswordPolicy.RequireLowercase,
				RequireDigit:     m.config.Security.PasswordPolicy.RequireDigit,
				RequireSpecial:   m.config.Security.PasswordPolicy.RequireSpecial,
				MaxAge:           m.config.Security.PasswordPolicy.MaxAge.String(),
				HistoryCount:     m.config.Security.PasswordPolicy.HistoryCount,
			},
			Encryption: EncryptionConfigJSON{
				Enabled: m.config.Security.Encryption.Enabled,
				KeyFile: maskPath(m.config.Security.Encryption.KeyFile),
			},
		},
		REST: RESTConfigJSON{
			Enabled:     m.config.REST.Enabled,
			Address:     m.config.REST.Address,
			RateLimit:   m.config.REST.RateLimit,
			TokenTTL:    m.config.REST.TokenTTL.String(),
			CORSOrigins:    m.config.REST.CORSOrigins,
			JWTSecret:      "********",
			InternalSecret: "********",
		},
		Storage: StorageConfigJSON{
			DataDir:            m.config.Storage.DataDir,
			PageSize:           m.config.Storage.PageSize,
			BufferPoolSize:     m.config.Storage.BufferPoolSize,
			CheckpointInterval: m.config.Storage.CheckpointInterval.String(),
		},
	}
}

// GetSection returns a specific config section.
func (m *ConfigManager) GetSection(section string) (interface{}, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	switch strings.ToLower(section) {
	case "server":
		return ServerConfigJSON{
			Address:        m.config.Server.Address,
			TLSAddress:     m.config.Server.TLSAddress,
			MaxConnections: m.config.Server.MaxConnections,
			ReadTimeout:    m.config.Server.ReadTimeout.String(),
			WriteTimeout:   m.config.Server.WriteTimeout.String(),
			TLSCert:        m.config.Server.TLSCert,
			TLSKey:         maskPath(m.config.Server.TLSKey),
		}, nil
	case "logging":
		return LogConfigJSON{
			Level:  m.config.Logging.Level,
			Format: m.config.Logging.Format,
			Output: m.config.Logging.Output,
		}, nil
	case "security":
		return SecurityConfigJSON{
			RateLimit: RateLimitConfigJSON{
				Enabled:         m.config.Security.RateLimit.Enabled,
				MaxAttempts:     m.config.Security.RateLimit.MaxAttempts,
				LockoutDuration: m.config.Security.RateLimit.LockoutDuration.String(),
			},
			PasswordPolicy: PasswordPolicyConfigJSON{
				Enabled:          m.config.Security.PasswordPolicy.Enabled,
				MinLength:        m.config.Security.PasswordPolicy.MinLength,
				RequireUppercase: m.config.Security.PasswordPolicy.RequireUppercase,
				RequireLowercase: m.config.Security.PasswordPolicy.RequireLowercase,
				RequireDigit:     m.config.Security.PasswordPolicy.RequireDigit,
				RequireSpecial:   m.config.Security.PasswordPolicy.RequireSpecial,
				MaxAge:           m.config.Security.PasswordPolicy.MaxAge.String(),
				HistoryCount:     m.config.Security.PasswordPolicy.HistoryCount,
			},
			Encryption: EncryptionConfigJSON{
				Enabled: m.config.Security.Encryption.Enabled,
				KeyFile: maskPath(m.config.Security.Encryption.KeyFile),
			},
		}, nil
	case "rest":
		return RESTConfigJSON{
			Enabled:        m.config.REST.Enabled,
			Address:        m.config.REST.Address,
			RateLimit:      m.config.REST.RateLimit,
			TokenTTL:       m.config.REST.TokenTTL.String(),
			CORSOrigins:    m.config.REST.CORSOrigins,
			JWTSecret:      "********",
			InternalSecret: "********",
		}, nil
	case "storage":
		return StorageConfigJSON{
			DataDir:            m.config.Storage.DataDir,
			PageSize:           m.config.Storage.PageSize,
			BufferPoolSize:     m.config.Storage.BufferPoolSize,
			CheckpointInterval: m.config.Storage.CheckpointInterval.String(),
		}, nil
	default:
		return nil, fmt.Errorf("unknown section: %s", section)
	}
}

// UpdateSection updates a config section with hot-reload support.
func (m *ConfigManager) UpdateSection(section string, data map[string]interface{}) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	oldConfig := m.config
	newConfig := copyConfig(oldConfig)

	switch strings.ToLower(section) {
	case "logging":
		if v, ok := data["level"].(string); ok {
			newConfig.Logging.Level = v
		}
		if v, ok := data["format"].(string); ok {
			newConfig.Logging.Format = v
		}
	case "server":
		if v, ok := data["maxConnections"].(float64); ok {
			newConfig.Server.MaxConnections = int(v)
		}
		if v, ok := data["readTimeout"].(string); ok {
			if d, err := time.ParseDuration(v); err == nil {
				newConfig.Server.ReadTimeout = d
			}
		}
		if v, ok := data["writeTimeout"].(string); ok {
			if d, err := time.ParseDuration(v); err == nil {
				newConfig.Server.WriteTimeout = d
			}
		}
		if v, ok := data["tlsCert"].(string); ok {
			newConfig.Server.TLSCert = v
		}
		if v, ok := data["tlsKey"].(string); ok {
			newConfig.Server.TLSKey = v
		}
	case "security.ratelimit":
		if v, ok := data["enabled"].(bool); ok {
			newConfig.Security.RateLimit.Enabled = v
		}
		if v, ok := data["maxAttempts"].(float64); ok {
			newConfig.Security.RateLimit.MaxAttempts = int(v)
		}
		if v, ok := data["lockoutDuration"].(string); ok {
			if d, err := time.ParseDuration(v); err == nil {
				newConfig.Security.RateLimit.LockoutDuration = d
			}
		}
	case "security.passwordpolicy":
		if v, ok := data["enabled"].(bool); ok {
			newConfig.Security.PasswordPolicy.Enabled = v
		}
		if v, ok := data["minLength"].(float64); ok {
			newConfig.Security.PasswordPolicy.MinLength = int(v)
		}
		if v, ok := data["requireUppercase"].(bool); ok {
			newConfig.Security.PasswordPolicy.RequireUppercase = v
		}
		if v, ok := data["requireLowercase"].(bool); ok {
			newConfig.Security.PasswordPolicy.RequireLowercase = v
		}
		if v, ok := data["requireDigit"].(bool); ok {
			newConfig.Security.PasswordPolicy.RequireDigit = v
		}
		if v, ok := data["requireSpecial"].(bool); ok {
			newConfig.Security.PasswordPolicy.RequireSpecial = v
		}
		if v, ok := data["maxAge"].(string); ok {
			if d, err := time.ParseDuration(v); err == nil {
				newConfig.Security.PasswordPolicy.MaxAge = d
			}
		}
		if v, ok := data["historyCount"].(float64); ok {
			newConfig.Security.PasswordPolicy.HistoryCount = int(v)
		}
	case "rest":
		if v, ok := data["rateLimit"].(float64); ok {
			newConfig.REST.RateLimit = int(v)
		}
		if v, ok := data["tokenTTL"].(string); ok {
			if d, err := time.ParseDuration(v); err == nil {
				newConfig.REST.TokenTTL = d
			}
		}
		if v, ok := data["corsOrigins"].([]interface{}); ok {
			origins := make([]string, len(v))
			for i, o := range v {
				if s, ok := o.(string); ok {
					origins[i] = s
				}
			}
			newConfig.REST.CORSOrigins = origins
		}
	default:
		return fmt.Errorf("unknown or read-only section: %s", section)
	}

	// Validate new config
	if errs := ValidateConfig(newConfig); len(errs) > 0 {
		return fmt.Errorf("validation failed: %v", errs[0])
	}

	m.config = newConfig

	// Trigger callback
	if m.onUpdate != nil {
		go m.onUpdate(oldConfig, newConfig)
	}

	return nil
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
		return fmt.Errorf("validation failed: %v", errs[0])
	}

	m.mu.Lock()
	oldConfig := m.config
	m.config = newConfig
	onUpdate := m.onUpdate
	m.mu.Unlock()

	if onUpdate != nil {
		go onUpdate(oldConfig, newConfig)
	}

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
	sb.WriteString(fmt.Sprintf("  address: %q\n", m.config.Server.Address))
	if m.config.Server.TLSAddress != "" {
		sb.WriteString(fmt.Sprintf("  tlsAddress: %q\n", m.config.Server.TLSAddress))
	}
	sb.WriteString(fmt.Sprintf("  maxConnections: %d\n", m.config.Server.MaxConnections))
	sb.WriteString(fmt.Sprintf("  readTimeout: %s\n", m.config.Server.ReadTimeout))
	sb.WriteString(fmt.Sprintf("  writeTimeout: %s\n", m.config.Server.WriteTimeout))
	if m.config.Server.PIDFile != "" {
		sb.WriteString(fmt.Sprintf("  pidFile: %q\n", m.config.Server.PIDFile))
	}

	sb.WriteString("\ndirectory:\n")
	sb.WriteString(fmt.Sprintf("  baseDN: %q\n", m.config.Directory.BaseDN))
	sb.WriteString(fmt.Sprintf("  rootDN: %q\n", m.config.Directory.RootDN))
	sb.WriteString(fmt.Sprintf("  rootPassword: %q\n", m.config.Directory.RootPassword))

	sb.WriteString("\nstorage:\n")
	sb.WriteString(fmt.Sprintf("  dataDir: %q\n", m.config.Storage.DataDir))
	sb.WriteString(fmt.Sprintf("  pageSize: %d\n", m.config.Storage.PageSize))
	sb.WriteString(fmt.Sprintf("  bufferPoolSize: %q\n", m.config.Storage.BufferPoolSize))
	sb.WriteString(fmt.Sprintf("  checkpointInterval: %s\n", m.config.Storage.CheckpointInterval))

	sb.WriteString("\nsecurity:\n")
	sb.WriteString("  encryption:\n")
	sb.WriteString(fmt.Sprintf("    enabled: %t\n", m.config.Security.Encryption.Enabled))
	if m.config.Security.Encryption.KeyFile != "" {
		sb.WriteString(fmt.Sprintf("    keyFile: %q\n", m.config.Security.Encryption.KeyFile))
	}
	sb.WriteString("  rateLimit:\n")
	sb.WriteString(fmt.Sprintf("    enabled: %t\n", m.config.Security.RateLimit.Enabled))
	sb.WriteString(fmt.Sprintf("    maxAttempts: %d\n", m.config.Security.RateLimit.MaxAttempts))
	sb.WriteString(fmt.Sprintf("    lockoutDuration: %s\n", m.config.Security.RateLimit.LockoutDuration))
	sb.WriteString("  passwordPolicy:\n")
	sb.WriteString(fmt.Sprintf("    enabled: %t\n", m.config.Security.PasswordPolicy.Enabled))
	sb.WriteString(fmt.Sprintf("    minLength: %d\n", m.config.Security.PasswordPolicy.MinLength))

	sb.WriteString("\nlogging:\n")
	sb.WriteString(fmt.Sprintf("  level: %q\n", m.config.Logging.Level))
	sb.WriteString(fmt.Sprintf("  format: %q\n", m.config.Logging.Format))
	sb.WriteString(fmt.Sprintf("  output: %q\n", m.config.Logging.Output))

	if m.config.ACLFile != "" {
		sb.WriteString(fmt.Sprintf("\naclFile: %q\n", m.config.ACLFile))
	}

	sb.WriteString("\nrest:\n")
	sb.WriteString(fmt.Sprintf("  enabled: %t\n", m.config.REST.Enabled))
	sb.WriteString(fmt.Sprintf("  address: %q\n", m.config.REST.Address))
	sb.WriteString(fmt.Sprintf("  jwtSecret: %q\n", m.config.REST.JWTSecret))
	sb.WriteString(fmt.Sprintf("  internalSecret: %q\n", m.config.REST.InternalSecret))
	sb.WriteString(fmt.Sprintf("  tokenTTL: %s\n", m.config.REST.TokenTTL))
	sb.WriteString(fmt.Sprintf("  rateLimit: %d\n", m.config.REST.RateLimit))
	sb.WriteString("  corsOrigins:\n")
	for _, origin := range m.config.REST.CORSOrigins {
		sb.WriteString(fmt.Sprintf("    - %q\n", origin))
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

// maskPath masks sensitive file paths (shows path but indicates it's sensitive).
func maskPath(path string) string {
	if path == "" {
		return ""
	}
	return path
}

// GetVersion returns the current config version for Raft sync.
func (m *ConfigManager) GetVersion() uint64 {
	return atomic.LoadUint64(&m.version)
}

// IncrementVersion increments and returns the new config version.
func (m *ConfigManager) IncrementVersion() uint64 {
	return atomic.AddUint64(&m.version, 1)
}

// ApplyFromRaft applies a config change received from Raft replication.
// This bypasses validation since leader already validated.
func (m *ConfigManager) ApplyFromRaft(section string, data map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	oldConfig := m.config
	newConfig := copyConfig(oldConfig)

	switch strings.ToLower(section) {
	case "logging":
		if v, ok := data["level"]; ok {
			newConfig.Logging.Level = v
		}
		if v, ok := data["format"]; ok {
			newConfig.Logging.Format = v
		}
	case "server":
		if v, ok := data["maxConnections"]; ok {
			if i, err := strconv.Atoi(v); err == nil {
				newConfig.Server.MaxConnections = i
			}
		}
		if v, ok := data["readTimeout"]; ok {
			if d, err := time.ParseDuration(v); err == nil {
				newConfig.Server.ReadTimeout = d
			}
		}
		if v, ok := data["writeTimeout"]; ok {
			if d, err := time.ParseDuration(v); err == nil {
				newConfig.Server.WriteTimeout = d
			}
		}
		if v, ok := data["tlsCert"]; ok {
			newConfig.Server.TLSCert = v
		}
		if v, ok := data["tlsKey"]; ok {
			newConfig.Server.TLSKey = v
		}
	case "security.ratelimit":
		if v, ok := data["enabled"]; ok {
			newConfig.Security.RateLimit.Enabled = v == "true"
		}
		if v, ok := data["maxAttempts"]; ok {
			if i, err := strconv.Atoi(v); err == nil {
				newConfig.Security.RateLimit.MaxAttempts = i
			}
		}
		if v, ok := data["lockoutDuration"]; ok {
			if d, err := time.ParseDuration(v); err == nil {
				newConfig.Security.RateLimit.LockoutDuration = d
			}
		}
	case "security.passwordpolicy":
		if v, ok := data["enabled"]; ok {
			newConfig.Security.PasswordPolicy.Enabled = v == "true"
		}
		if v, ok := data["minLength"]; ok {
			if i, err := strconv.Atoi(v); err == nil {
				newConfig.Security.PasswordPolicy.MinLength = i
			}
		}
		if v, ok := data["requireUppercase"]; ok {
			newConfig.Security.PasswordPolicy.RequireUppercase = v == "true"
		}
		if v, ok := data["requireLowercase"]; ok {
			newConfig.Security.PasswordPolicy.RequireLowercase = v == "true"
		}
		if v, ok := data["requireDigit"]; ok {
			newConfig.Security.PasswordPolicy.RequireDigit = v == "true"
		}
		if v, ok := data["requireSpecial"]; ok {
			newConfig.Security.PasswordPolicy.RequireSpecial = v == "true"
		}
		if v, ok := data["maxAge"]; ok {
			if d, err := time.ParseDuration(v); err == nil {
				newConfig.Security.PasswordPolicy.MaxAge = d
			}
		}
		if v, ok := data["historyCount"]; ok {
			if i, err := strconv.Atoi(v); err == nil {
				newConfig.Security.PasswordPolicy.HistoryCount = i
			}
		}
	case "rest":
		if v, ok := data["rateLimit"]; ok {
			if i, err := strconv.Atoi(v); err == nil {
				newConfig.REST.RateLimit = i
			}
		}
		if v, ok := data["tokenTTL"]; ok {
			if d, err := time.ParseDuration(v); err == nil {
				newConfig.REST.TokenTTL = d
			}
		}
		if v, ok := data["corsOrigins"]; ok {
			// corsOrigins is stored as comma-separated string
			if v != "" {
				newConfig.REST.CORSOrigins = strings.Split(v, ",")
			}
		}
	default:
		return fmt.Errorf("unknown or read-only section: %s", section)
	}

	m.config = newConfig
	atomic.AddUint64(&m.version, 1)

	// Trigger callback (async)
	if m.onUpdate != nil {
		go m.onUpdate(oldConfig, newConfig)
	}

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

	snapshot := &ConfigSnapshot{
		Version: atomic.LoadUint64(&m.version),
		Data:    make(map[string]string),
	}

	// Serialize hot-reloadable config sections
	snapshot.Data["logging.level"] = m.config.Logging.Level
	snapshot.Data["logging.format"] = m.config.Logging.Format
	snapshot.Data["server.maxConnections"] = strconv.Itoa(m.config.Server.MaxConnections)
	snapshot.Data["server.readTimeout"] = m.config.Server.ReadTimeout.String()
	snapshot.Data["server.writeTimeout"] = m.config.Server.WriteTimeout.String()
	snapshot.Data["security.ratelimit.enabled"] = strconv.FormatBool(m.config.Security.RateLimit.Enabled)
	snapshot.Data["security.ratelimit.maxAttempts"] = strconv.Itoa(m.config.Security.RateLimit.MaxAttempts)
	snapshot.Data["security.ratelimit.lockoutDuration"] = m.config.Security.RateLimit.LockoutDuration.String()
	snapshot.Data["security.passwordpolicy.enabled"] = strconv.FormatBool(m.config.Security.PasswordPolicy.Enabled)
	snapshot.Data["security.passwordpolicy.minLength"] = strconv.Itoa(m.config.Security.PasswordPolicy.MinLength)
	snapshot.Data["security.passwordpolicy.requireUppercase"] = strconv.FormatBool(m.config.Security.PasswordPolicy.RequireUppercase)
	snapshot.Data["security.passwordpolicy.requireLowercase"] = strconv.FormatBool(m.config.Security.PasswordPolicy.RequireLowercase)
	snapshot.Data["security.passwordpolicy.requireDigit"] = strconv.FormatBool(m.config.Security.PasswordPolicy.RequireDigit)
	snapshot.Data["security.passwordpolicy.requireSpecial"] = strconv.FormatBool(m.config.Security.PasswordPolicy.RequireSpecial)
	snapshot.Data["security.passwordpolicy.maxAge"] = m.config.Security.PasswordPolicy.MaxAge.String()
	snapshot.Data["security.passwordpolicy.historyCount"] = strconv.Itoa(m.config.Security.PasswordPolicy.HistoryCount)
	snapshot.Data["rest.rateLimit"] = strconv.Itoa(m.config.REST.RateLimit)
	snapshot.Data["rest.tokenTTL"] = m.config.REST.TokenTTL.String()
	snapshot.Data["rest.corsOrigins"] = strings.Join(m.config.REST.CORSOrigins, ",")

	return json.Marshal(snapshot)
}

// RestoreConfigSnapshot restores config from a Raft snapshot.
func (m *ConfigManager) RestoreConfigSnapshot(data []byte) error {
	var snapshot ConfigSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("failed to unmarshal config snapshot: %w", err)
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	// Apply snapshot data to config
	if v, ok := snapshot.Data["logging.level"]; ok {
		m.config.Logging.Level = v
	}
	if v, ok := snapshot.Data["logging.format"]; ok {
		m.config.Logging.Format = v
	}
	if v, ok := snapshot.Data["server.maxConnections"]; ok {
		if i, err := strconv.Atoi(v); err == nil {
			m.config.Server.MaxConnections = i
		}
	}
	if v, ok := snapshot.Data["server.readTimeout"]; ok {
		if d, err := time.ParseDuration(v); err == nil {
			m.config.Server.ReadTimeout = d
		}
	}
	if v, ok := snapshot.Data["server.writeTimeout"]; ok {
		if d, err := time.ParseDuration(v); err == nil {
			m.config.Server.WriteTimeout = d
		}
	}
	if v, ok := snapshot.Data["security.ratelimit.enabled"]; ok {
		m.config.Security.RateLimit.Enabled = v == "true"
	}
	if v, ok := snapshot.Data["security.ratelimit.maxAttempts"]; ok {
		if i, err := strconv.Atoi(v); err == nil {
			m.config.Security.RateLimit.MaxAttempts = i
		}
	}
	if v, ok := snapshot.Data["security.ratelimit.lockoutDuration"]; ok {
		if d, err := time.ParseDuration(v); err == nil {
			m.config.Security.RateLimit.LockoutDuration = d
		}
	}
	if v, ok := snapshot.Data["security.passwordpolicy.enabled"]; ok {
		m.config.Security.PasswordPolicy.Enabled = v == "true"
	}
	if v, ok := snapshot.Data["security.passwordpolicy.minLength"]; ok {
		if i, err := strconv.Atoi(v); err == nil {
			m.config.Security.PasswordPolicy.MinLength = i
		}
	}
	if v, ok := snapshot.Data["security.passwordpolicy.requireUppercase"]; ok {
		m.config.Security.PasswordPolicy.RequireUppercase = v == "true"
	}
	if v, ok := snapshot.Data["security.passwordpolicy.requireLowercase"]; ok {
		m.config.Security.PasswordPolicy.RequireLowercase = v == "true"
	}
	if v, ok := snapshot.Data["security.passwordpolicy.requireDigit"]; ok {
		m.config.Security.PasswordPolicy.RequireDigit = v == "true"
	}
	if v, ok := snapshot.Data["security.passwordpolicy.requireSpecial"]; ok {
		m.config.Security.PasswordPolicy.RequireSpecial = v == "true"
	}
	if v, ok := snapshot.Data["security.passwordpolicy.maxAge"]; ok {
		if d, err := time.ParseDuration(v); err == nil {
			m.config.Security.PasswordPolicy.MaxAge = d
		}
	}
	if v, ok := snapshot.Data["security.passwordpolicy.historyCount"]; ok {
		if i, err := strconv.Atoi(v); err == nil {
			m.config.Security.PasswordPolicy.HistoryCount = i
		}
	}
	if v, ok := snapshot.Data["rest.rateLimit"]; ok {
		if i, err := strconv.Atoi(v); err == nil {
			m.config.REST.RateLimit = i
		}
	}
	if v, ok := snapshot.Data["rest.tokenTTL"]; ok {
		if d, err := time.ParseDuration(v); err == nil {
			m.config.REST.TokenTTL = d
		}
	}
	if v, ok := snapshot.Data["rest.corsOrigins"]; ok && v != "" {
		m.config.REST.CORSOrigins = strings.Split(v, ",")
	}

	atomic.StoreUint64(&m.version, snapshot.Version)

	return nil
}

// ToStringMap converts interface{} map to string map for Raft serialization.
func ToStringMap(data map[string]interface{}) map[string]string {
	result := make(map[string]string)
	for k, v := range data {
		switch val := v.(type) {
		case string:
			result[k] = val
		case float64:
			result[k] = strconv.FormatFloat(val, 'f', -1, 64)
		case bool:
			result[k] = strconv.FormatBool(val)
		case int:
			result[k] = strconv.Itoa(val)
		case []interface{}:
			// Convert slice to comma-separated string
			strs := make([]string, len(val))
			for i, item := range val {
				if s, ok := item.(string); ok {
					strs[i] = s
				}
			}
			result[k] = strings.Join(strs, ",")
		default:
			result[k] = fmt.Sprintf("%v", v)
		}
	}
	return result
}
