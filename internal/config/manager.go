package config

import (
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/value"
)

var errNoFile = errors.New("no config file configured")

// ConfigManager owns the configuration of a running server. Each setting that
// can change at runtime comes from the config file until a change through the
// API stores it. All other settings always come from the file.
type ConfigManager struct {
	configFile string
	load       func() (*Config, error)
	store      value.Store
	submit     func(change []byte) error

	changeMu  sync.Mutex // guards the config file and the order of its use
	refreshMu sync.Mutex // guards the order in which settings become current

	mu         sync.RWMutex // guards the fields below
	config     *Config
	fileConfig *Config // the content of the file
	onUpdate   func(old, new *Config)
}

// NewConfigManager creates a config manager for cfg, which comes from configFile.
// Changes stay in the memory until Attach gives it a store.
func NewConfigManager(cfg *Config, configFile string) *ConfigManager {
	m := &ConfigManager{
		configFile: configFile,
		load:       func() (*Config, error) { return loadValidConfig(configFile) },
		config:     cfg,
		fileConfig: cfg,
	}
	m.use(&value.Memory{})
	return m
}

func (m *ConfigManager) use(store value.Store) {
	m.store = store
	m.submit = store.Handle(value.Handler{Apply: m.apply, Refresh: m.Refresh})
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
func (m *ConfigManager) SetLoader(load func() (*Config, error)) { m.load = load }

// Attach makes the manager use the settings of the store. Call it before any
// other method that reads or changes the configuration.
func (m *ConfigManager) Attach(store value.Store) error {
	m.use(store)
	return m.useFile(m.getFileConfig(), false)
}

// SetOnUpdate sets the callback for config updates. It must not call the manager.
func (m *ConfigManager) SetOnUpdate(fn func(old, new *Config)) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.onUpdate = fn
}

// GetConfig returns the current config. Nobody may change it.
func (m *ConfigManager) GetConfig() *Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.config
}

// GetConfigFile returns the config file path.
func (m *ConfigManager) GetConfigFile() string { return m.configFile }

func (m *ConfigManager) getFileConfig() *Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.fileConfig
}

// storedSettings is the value in the store, by setting name.
type storedSettings map[string]storedSetting

type storedSetting struct {
	Value string         `json:"value"`
	File  value.FileNote `json:"file"`
}

func decodeSettings(data []byte) (storedSettings, error) {
	stored := storedSettings{}
	if data == nil {
		return stored, nil
	}
	if err := json.Unmarshal(data, &stored); err != nil {
		return nil, fmt.Errorf("stored settings: %w", err)
	}
	return stored, nil
}

// appliedTo returns a copy of the config with the stored settings.
func (s storedSettings) appliedTo(config *Config) (*Config, error) {
	config = copyConfig(config)
	for name, stored := range s {
		// A setting that only a later version knows is none of this server.
		if setting, known := settingsByName[name]; known {
			if err := setting.set(config, stored.Value); err != nil {
				return nil, fmt.Errorf("stored setting %s: %w", name, err)
			}
		}
	}
	return config, nil
}

// noteOf notes the value of a setting in the file of the server.
func noteOf(server uint64, fileConfig *Config, name string) value.FileNote {
	setting, known := settingsByName[name]
	if server == 0 || !known {
		return value.FileNote{}
	}
	return value.FileNote{Server: server, Content: setting.get(fileConfig)}
}

// useFile takes over the content of the file. Its values replace stored ones only
// when they were edited, or always with force. The files of a cluster have no
// effect on stored settings.
func (m *ConfigManager) useFile(loaded *Config, force bool) error {
	if server := m.store.SoleServer(); server != 0 {
		err := m.store.Replace(func(data []byte) ([]byte, error) {
			stored, err := decodeSettings(data)
			if len(stored) == 0 || err != nil {
				return data, err
			}
			for name, setting := range stored {
				note := noteOf(server, loaded, name)
				if note.Server != 0 && (force || setting.File.Edited(note)) {
					setting.Value = note.Content
				}
				setting.File = note
				stored[name] = setting
			}
			return json.Marshal(stored)
		})
		if err != nil {
			return err
		}
	}
	m.mu.Lock()
	m.fileConfig = loaded
	m.mu.Unlock()
	return m.Refresh()
}

// Refresh makes the stored settings current. Call it after another server or
// another part of this one can have changed them.
func (m *ConfigManager) Refresh() error {
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()
	data, err := m.store.Value()
	if err != nil {
		return err
	}
	stored, err := decodeSettings(data)
	if err != nil {
		return err
	}
	config, err := stored.appliedTo(m.getFileConfig())
	if err != nil {
		return err
	}

	m.mu.Lock()
	old, onUpdate := m.config, m.onUpdate
	if reflect.DeepEqual(old, config) {
		m.mu.Unlock()
		return nil
	}
	m.config = config
	m.mu.Unlock()
	if onUpdate != nil {
		onUpdate(old, config)
	}
	return nil
}

// UpdateSection changes settings of a section, stores them and makes them
// current. A server without other members also writes them to its config file.
// With ErrNotSaved only the file is behind. After any other error nothing is
// different.
func (m *ConfigManager) UpdateSection(section string, data map[string]any) error {
	values, err := ToStringMap(data)
	if err != nil {
		return err
	}
	m.changeMu.Lock()
	defer m.changeMu.Unlock()

	var fileErr error
	ownFile := m.configFile != "" && m.store.SoleServer() != 0
	if ownFile {
		fileErr = m.reload(false) // The change must not hide an edit that is not loaded yet.
	}
	change, err := json.Marshal(settingsChange{Section: section, Values: values})
	if err != nil {
		return err
	}
	if err := m.submit(change); err != nil {
		return err
	}
	if err := m.Refresh(); err != nil {
		return err
	}
	if ownFile && fileErr == nil {
		fileErr = m.save(func(c *Config) (*Config, error) { return c.withSettings(section, values) })
	}
	if fileErr != nil {
		return fmt.Errorf("%w: %w", ErrNotSaved, fileErr)
	}
	return nil
}

// settingsChange is a change of a section on its way to the leader.
type settingsChange struct {
	Section string            `json:"section"`
	Values  map[string]string `json:"values"`
}

// apply returns the stored settings after a change, when the config stays valid
// with them.
func (m *ConfigManager) apply(data, changeData []byte) ([]byte, error) {
	var change settingsChange
	if err := json.Unmarshal(changeData, &change); err != nil {
		return nil, fmt.Errorf("invalid change of the settings: %w", err)
	}
	stored, err := decodeSettings(data)
	if err != nil {
		return nil, err
	}
	fileConfig := m.getFileConfig()
	config, err := stored.appliedTo(fileConfig)
	if err != nil {
		return nil, err
	}
	if config, err = config.withSettings(change.Section, change.Values); err != nil {
		return nil, err
	}
	if errs := ValidateConfig(config); len(errs) > 0 {
		return nil, fmt.Errorf("validation failed: %w", errs[0])
	}
	server := m.store.SoleServer()
	for _, name := range settingNames(change.Section, change.Values) {
		stored[name] = storedSetting{
			Value: settingsByName[name].get(config),
			File:  noteOf(server, fileConfig, name),
		}
	}
	if len(stored) == 0 {
		return data, nil
	}
	return json.Marshal(stored)
}

// Reload sets every setting that can change at runtime to its value in the
// config file. In a cluster it leaves out the stored settings.
func (m *ConfigManager) Reload() error { return m.reloadFile(true) }

// ReloadEdits applies what changed in the config file since the server read or
// wrote it last.
func (m *ConfigManager) ReloadEdits() error { return m.reloadFile(false) }

func (m *ConfigManager) reloadFile(force bool) error {
	if m.configFile == "" {
		return errNoFile
	}
	m.changeMu.Lock()
	defer m.changeMu.Unlock()
	return m.reload(force)
}

// reload loads the config file. The caller holds changeMu.
func (m *ConfigManager) reload(force bool) error {
	loaded, err := m.load()
	if err != nil {
		return err
	}
	return m.useFile(loaded, force)
}

// SaveToFile saves the settings that can change at runtime to the config file.
// Only a file that does not exist gets the whole config.
func (m *ConfigManager) SaveToFile() error {
	if m.configFile == "" {
		return errNoFile
	}
	m.changeMu.Lock()
	defer m.changeMu.Unlock()

	err := m.reload(false)
	config := m.GetConfig()
	if errors.Is(err, ErrFileNotFound) {
		if err := fsutil.WriteFile(m.configFile, []byte(config.YAML())); err != nil {
			return err
		}
		return m.useFile(config, false)
	}
	if err != nil {
		return err
	}
	return m.save(func(c *Config) (*Config, error) { return c.withChanges(c, config) })
}

// save changes the config file and takes over its new content. The caller holds
// changeMu.
func (m *ConfigManager) save(change func(*Config) (*Config, error)) error {
	if err := saveSettings(m.configFile, change); err != nil {
		return fmt.Errorf("failed to write config file: %w", err)
	}
	return m.reload(false)
}

// copyConfig creates a deep copy of config.
func copyConfig(c *Config) *Config {
	newConfig := *c
	newConfig.REST.CORSOrigins = slices.Clone(c.REST.CORSOrigins)
	return &newConfig
}
