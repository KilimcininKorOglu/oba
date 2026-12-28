package acl

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/value"
)

var (
	// ErrReplicatedRules reports a file that has no effect, because the cluster
	// has its own rules. Rules from the file would apply on this server only.
	ErrReplicatedRules = errors.New("the cluster manages the ACL rules, so the ACL file has no effect")

	// ErrNotSaved reports a change that is active and stored, but not in the ACL
	// file.
	ErrNotSaved = errors.New("the change is active, but the ACL file does not show it")

	errNoFile = errors.New("no ACL file configured")
)

// Manager holds the ACL rules of a running server. The rules come from a file of
// the operator until a change through the API stores them.
type Manager struct {
	filePath string // Empty when the rules are in the main config file
	logger   logging.Logger
	store    value.Store
	submit   func(change []byte) error

	changeMu  sync.Mutex // guards the ACL file and the order of its use
	refreshMu sync.Mutex // guards the order in which stored rules become current

	mu        sync.RWMutex // guards the fields below
	config    *Config
	evaluator *Evaluator
	fileRules *Config // The rules of the file
	stats     ManagerStats
}

// ManagerConfig holds configuration for ACLManager.
type ManagerConfig struct {
	// FilePath is the path to the ACL YAML file.
	// If empty, uses embedded config.
	FilePath string

	// EmbeddedConfig is the ACL config from main config.yaml.
	// Used when FilePath is empty.
	EmbeddedConfig *Config

	// Logger for logging reload events.
	Logger logging.Logger
}

// ManagerStats holds ACL manager statistics.
type ManagerStats struct {
	FilePath      string
	RuleCount     int
	DefaultPolicy string
	ReloadCount   uint64
	LastReload    time.Time
	LastError     error
	LastErrorTime time.Time
}

// NewManager creates a manager with the rules of the file. Changes stay in the
// memory until Attach gives it a store.
func NewManager(cfg *ManagerConfig) (*Manager, error) {
	if cfg == nil {
		cfg = &ManagerConfig{}
	}

	rules := cfg.EmbeddedConfig
	switch {
	case cfg.FilePath != "":
		var err error
		if rules, err = LoadFromFile(cfg.FilePath); err != nil {
			return nil, fmt.Errorf("failed to load ACL file: %w", err)
		}
	case rules == nil:
		rules = NewConfig()
	}

	m := &Manager{
		filePath:  cfg.FilePath,
		logger:    cfg.Logger,
		config:    rules,
		evaluator: NewEvaluator(rules),
		fileRules: rules,
		stats:     ManagerStats{FilePath: cfg.FilePath, LastReload: time.Now()},
	}
	m.use(&value.Memory{})
	m.logInfo("ACL loaded", "file", cfg.FilePath, "rules", len(rules.Rules), "defaultPolicy", rules.DefaultPolicy)
	return m, nil
}

// Attach makes the manager use the rules of the store. Call it before any other
// method.
func (m *Manager) Attach(store value.Store) error {
	m.use(store)
	if err := m.useFile(m.fileRules, false); err != nil && !errors.Is(err, ErrReplicatedRules) {
		return err
	}
	return nil
}

func (m *Manager) use(store value.Store) {
	m.store = store
	m.submit = store.Handle(value.Handler{Apply: m.apply, Refresh: m.Refresh, Errors: []error{ErrInvalidChange}})
}

// storedRules is the value in the store.
type storedRules struct {
	Rules *Config        `json:"rules"`
	File  value.FileNote `json:"file"`
}

// decodeRules returns nil when nothing is stored.
func decodeRules(data []byte) (*storedRules, error) {
	if data == nil {
		return nil, nil
	}
	stored := &storedRules{}
	if err := json.Unmarshal(data, stored); err != nil {
		return nil, fmt.Errorf("stored ACL rules: %w", err)
	}
	if errs := ValidateConfig(stored.Rules); len(errs) > 0 {
		return nil, fmt.Errorf("stored ACL rules: %w", errors.Join(errs...))
	}
	return stored, nil
}

// noteOf notes which rules the file of the server holds.
func noteOf(server uint64, rules *Config) value.FileNote {
	if server == 0 {
		return value.FileNote{}
	}
	return value.FileNote{Server: server, Content: configToYAML(rules)}
}

// useFile takes over the rules of the file. They replace stored rules only when
// the file was edited, or always with force.
func (m *Manager) useFile(rules *Config, force bool) error {
	server := m.store.SoleServer()
	if server == 0 {
		return m.useFileInCluster(rules)
	}
	err := m.store.Replace(func(data []byte) ([]byte, error) {
		stored, err := decodeRules(data)
		if stored == nil || err != nil {
			return nil, err
		}
		note := noteOf(server, rules)
		if force || stored.File.Edited(note) {
			stored.Rules = rules
		}
		stored.File = note
		return json.Marshal(stored)
	})
	if err != nil {
		return err
	}
	m.setFileRules(rules)
	return m.Refresh()
}

// useFileInCluster takes over the rules of the file while nothing is stored.
func (m *Manager) useFileInCluster(rules *Config) error {
	m.setFileRules(rules)
	if err := m.Refresh(); err != nil {
		return err
	}
	data, err := m.store.Value()
	if err == nil && data != nil {
		return ErrReplicatedRules
	}
	return err
}

func (m *Manager) setFileRules(rules *Config) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.fileRules = rules
}

func (m *Manager) getFileRules() *Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.fileRules
}

// Refresh makes the stored rules current. Call it after another server or
// another part of this one can have changed them.
func (m *Manager) Refresh() error {
	m.refreshMu.Lock()
	defer m.refreshMu.Unlock()
	data, err := m.store.Value()
	if err != nil {
		return err
	}
	stored, err := decodeRules(data)
	if err != nil {
		return err
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	rules := m.fileRules
	if stored != nil {
		rules = stored.Rules
	}
	// A reader that holds the configuration from before keeps it unchanged.
	m.config, m.evaluator = rules, NewEvaluator(rules)
	return nil
}

// Change changes the rules, stores them and makes them current. A server without
// other members also writes them to its ACL file. With ErrNotSaved only the file
// is behind. After any other error nothing is different.
func (m *Manager) Change(change Change) error {
	m.changeMu.Lock()
	defer m.changeMu.Unlock()

	var fileErr error
	ownFile := m.IsFileMode() && m.store.SoleServer() != 0
	if ownFile {
		fileErr = m.reload(false) // The save must not remove an edit that is not loaded yet.
	}
	if err := m.storeChange(change); err != nil {
		return err
	}
	if ownFile && fileErr == nil {
		fileErr = m.save()
	}
	if fileErr != nil {
		return fmt.Errorf("%w: %w", ErrNotSaved, fileErr)
	}
	return nil
}

// storeChange has the changed rules stored and makes them current.
func (m *Manager) storeChange(change Change) error {
	data, err := json.Marshal(change)
	if err != nil {
		return err
	}
	if err := m.submit(data); err != nil {
		return err
	}
	return m.Refresh()
}

// apply returns the stored rules after a change.
func (m *Manager) apply(data, changeData []byte) ([]byte, error) {
	var change Change
	if err := json.Unmarshal(changeData, &change); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidChange, err)
	}
	stored, err := decodeRules(data)
	if err != nil {
		return nil, err
	}
	fileRules := m.getFileRules()
	if stored == nil {
		stored = &storedRules{Rules: fileRules}
	}
	if stored.Rules, err = stored.Rules.with(change); err != nil {
		return nil, err
	}
	stored.File = noteOf(m.store.SoleServer(), fileRules)
	return json.Marshal(stored)
}

// Reload makes the rules of the ACL file current, also instead of rules that a
// change through the API stored. After an error the old rules stay.
func (m *Manager) Reload() error { return m.reloadFile(true) }

// ReloadEdits is a Reload that does nothing when the file has no edit.
func (m *Manager) ReloadEdits() error { return m.reloadFile(false) }

func (m *Manager) reloadFile(force bool) error {
	if !m.IsFileMode() {
		return errNoFile
	}
	m.changeMu.Lock()
	defer m.changeMu.Unlock()
	err := m.reload(force)

	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.stats.LastError, m.stats.LastErrorTime = err, time.Now()
		return err
	}
	m.stats.LastError, m.stats.LastReload = nil, time.Now()
	m.stats.ReloadCount++
	return nil
}

// reload loads the ACL file. The caller holds changeMu.
func (m *Manager) reload(force bool) error {
	rules, err := LoadFromFile(m.filePath)
	if err != nil {
		return fmt.Errorf("failed to load ACL file: %w", err)
	}
	if errs := ValidateConfig(rules); len(errs) > 0 {
		return fmt.Errorf("ACL validation failed: %w", errors.Join(errs...))
	}
	return m.useFile(rules, force)
}

// GetEvaluator returns the current ACL evaluator.
func (m *Manager) GetEvaluator() *Evaluator {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator
}

// GetConfig returns the current ACL configuration. Nobody may change it.
func (m *Manager) GetConfig() *Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.config
}

// AccessTo returns the access of the user to the target entry.
func (m *Manager) AccessTo(bindDN, targetDN string) Access {
	return m.GetEvaluator().AccessTo(bindDN, targetDN)
}

// CheckAccess checks if access is allowed.
func (m *Manager) CheckAccess(ctx *AccessContext) bool {
	return m.GetEvaluator().CheckAccess(ctx)
}

// CanRead checks if the user can read the target entry.
func (m *Manager) CanRead(bindDN, targetDN string) bool {
	return m.GetEvaluator().CanRead(bindDN, targetDN)
}

// CanWrite checks if the user can write to the target entry.
func (m *Manager) CanWrite(bindDN, targetDN string) bool {
	return m.GetEvaluator().CanWrite(bindDN, targetDN)
}

// CanDelete checks if the user can delete the target entry.
func (m *Manager) CanDelete(bindDN, targetDN string) bool {
	return m.GetEvaluator().CanDelete(bindDN, targetDN)
}

// CanSearch checks if the user can search the target entry.
func (m *Manager) CanSearch(bindDN, targetDN string) bool {
	return m.GetEvaluator().CanSearch(bindDN, targetDN)
}

// Stats returns reload statistics.
func (m *Manager) Stats() ManagerStats {
	m.mu.RLock()
	defer m.mu.RUnlock()
	stats := m.stats
	stats.RuleCount, stats.DefaultPolicy = len(m.config.Rules), m.config.DefaultPolicy
	return stats
}

// IsFileMode returns true if manager is using file-based config.
func (m *Manager) IsFileMode() bool { return m.filePath != "" }

// FilePath returns the ACL file path (empty if using embedded config).
func (m *Manager) FilePath() string { return m.filePath }

// GetRule returns a rule at the specified index.
func (m *Manager) GetRule(index int) (*ACL, error) {
	config := m.GetConfig()
	if err := config.checkIndex(index); err != nil {
		return nil, err
	}
	return config.Rules[index], nil
}

// GetRules returns all rules.
func (m *Manager) GetRules() []*ACL { return slices.Clone(m.GetConfig().Rules) }

func (m *Manager) logInfo(msg string, keysAndValues ...any) {
	if m.logger != nil {
		m.logger.Info(msg, keysAndValues...)
	}
}
