package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// ConfigManager owns the configuration of a running server. The config file, the
// REST API and Raft change it only through this type.
type ConfigManager struct {
	configFile string
	load       func() (*Config, error)
	version    atomic.Uint64 // Config version for Raft sync

	mu         sync.RWMutex // guards config, replicated and onUpdate
	config     *Config
	replicated map[string]string // the settings that came from Raft
	onUpdate   func(old, new *Config)

	fileMu     sync.Mutex // guards the config file and fileConfig
	fileConfig *Config    // the last content of the file, to find an edit

	applyMu sync.Mutex // guards applied and the order of the callbacks
	applied *Config    // the config that the callback got last
}

// NewConfigManager creates a config manager for cfg, which comes from configFile.
func NewConfigManager(cfg *Config, configFile string) *ConfigManager {
	return &ConfigManager{
		configFile: configFile,
		config:     cfg,
		replicated: make(map[string]string),
		fileConfig: cfg,
		applied:    cfg,
		load:       func() (*Config, error) { return loadValidConfig(configFile) },
	}
}

func loadValidConfig(path string) (*Config, error) {
	cfg, err := LoadConfig(path)
	if err != nil {
		return nil, fmt.Errorf("failed to load config: %w", err)
	}
	if errs := ValidateConfig(cfg); len(errs) > 0 {
		return nil, fmt.Errorf("validation failed: %w", errors.Join(errs...))
	}
	return cfg, nil
}

// SetLoader sets the function that loads the config file. A server whose flags
// and environment variables override the file needs its own one. Call it before
// the first reload.
func (m *ConfigManager) SetLoader(load func() (*Config, error)) {
	m.load = load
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

// UpdateSection changes a config section of the running server and saves the
// change to the config file. It changes nothing when one of the values is
// invalid. With ErrNotSaved the change is active but not in the file.
func (m *ConfigManager) UpdateSection(section string, data map[string]any) error {
	values, err := ToStringMap(data)
	if err != nil {
		return err
	}

	m.fileMu.Lock()
	defer m.fileMu.Unlock()

	fileErr := m.takeEdits() // The save must not hide an edit from the watcher.
	if err := m.activate(section, values); err != nil {
		return err
	}
	m.applyUpdates()
	if fileErr == nil && m.configFile != "" {
		fileErr = m.saveSection(section, values)
	}
	return notSaved(fileErr)
}

// takeEdits makes the edits of the config file current that the watcher has not
// seen yet. The caller holds fileMu.
func (m *ConfigManager) takeEdits() error {
	if m.configFile == "" {
		return nil
	}
	loaded, err := m.load()
	if err != nil {
		return err
	}
	if err := m.activateFile(loaded, lastFile); err != nil {
		return err
	}
	m.fileConfig = loaded
	return nil
}

// lastFile and current select the config that a loaded file is compared with.
func lastFile(fileConfig, _ *Config) *Config { return fileConfig }
func current(_, config *Config) *Config      { return config }

// activate makes a valid change of a section current.
func (m *ConfigManager) activate(section string, values map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	newConfig, err := m.validUpdate(section, values)
	if err != nil {
		return err
	}
	m.config = newConfig
	return nil
}

// saveSection saves the values to the config file. The caller holds fileMu.
func (m *ConfigManager) saveSection(section string, values map[string]string) error {
	err := saveSettings(m.configFile, func(c *Config) (*Config, error) { return c.withSettings(section, values) })
	if err != nil {
		return err
	}
	return m.noteSaved()
}

// noteSaved takes over what this manager wrote, so it does not look like an edit
// of the file. The caller holds fileMu.
func (m *ConfigManager) noteSaved() error {
	loaded, err := m.load()
	if err != nil {
		return err
	}
	m.fileConfig = loaded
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

// applyUpdates tells the callback about the current config. Each call reads the
// config again under applyMu, so the last change is always the last one applied.
func (m *ConfigManager) applyUpdates() {
	m.applyMu.Lock()
	defer m.applyMu.Unlock()

	m.mu.RLock()
	current, onUpdate := m.config, m.onUpdate
	m.mu.RUnlock()

	if current == m.applied {
		return
	}
	if onUpdate != nil {
		onUpdate(m.applied, current)
	}
	m.applied = current
}

// Reload sets every setting that can change at runtime to its value in the
// config file.
func (m *ConfigManager) Reload() error {
	return m.reload(current)
}

// ReloadEdits applies what changed in the config file since the server read or
// wrote it last. Other settings keep the values that the cluster gave them.
func (m *ConfigManager) ReloadEdits() error {
	return m.reload(lastFile)
}

// reload applies the settings of the config file that differ from the config that
// base selects.
func (m *ConfigManager) reload(base func(fileConfig, config *Config) *Config) error {
	if m.configFile == "" {
		return fmt.Errorf("no config file configured")
	}

	m.fileMu.Lock()
	defer m.fileMu.Unlock()
	loaded, err := m.load()
	if err != nil {
		return err
	}
	if err := m.activateFile(loaded, base); err != nil {
		return err
	}
	m.fileConfig = loaded
	m.applyUpdates()
	return nil
}

// activateFile makes the settings of the loaded file current.
func (m *ConfigManager) activateFile(loaded *Config, base func(fileConfig, config *Config) *Config) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	newConfig, err := m.config.withChanges(base(m.fileConfig, m.config), loaded)
	if err != nil {
		return err
	}
	if errs := ValidateConfig(newConfig); len(errs) > 0 {
		return fmt.Errorf("validation failed: %w", errors.Join(errs...))
	}
	if !reflect.DeepEqual(newConfig, m.config) {
		m.config = newConfig
	}
	return nil
}

// SaveToFile saves the settings that can change at runtime to the config file.
// Only a file that does not exist gets the whole config.
func (m *ConfigManager) SaveToFile() error {
	if m.configFile == "" {
		return fmt.Errorf("no config file configured")
	}

	m.fileMu.Lock()
	defer m.fileMu.Unlock()
	err := m.takeEdits()
	config := m.GetConfig()
	if errors.Is(err, ErrFileNotFound) {
		m.fileConfig = config
		return fsutil.WriteFile(m.configFile, []byte(config.YAML()))
	}
	if err != nil {
		return err
	}
	m.applyUpdates()
	err = saveSettings(m.configFile, func(c *Config) (*Config, error) { return c.withChanges(c, config) })
	if err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}
	return m.noteSaved()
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
	m.config = newConfig
	maps.Copy(m.replicated, settingNames(section, data))
	m.version.Add(1)
	go m.applyUpdates() // It logs, and in a cluster a log line waits for this Raft command.
	return nil
}

// ConfigSnapshot represents config data for Raft snapshot.
type ConfigSnapshot struct {
	Version uint64            `json:"version"`
	Data    map[string]string `json:"data"`
}

// GetConfigSnapshot returns the settings that the cluster changed. It stands for
// the changes in the Raft log, so a setting that comes only from the config file
// of this node is not in it.
func (m *ConfigManager) GetConfigSnapshot() ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return json.Marshal(&ConfigSnapshot{
		Version: m.version.Load(),
		Data:    m.replicated,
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
	m.config = newConfig
	maps.Copy(m.replicated, snapshot.Data)
	m.version.Store(snapshot.Version)
	go m.applyUpdates() // As in ApplyFromRaft.
	return nil
}
