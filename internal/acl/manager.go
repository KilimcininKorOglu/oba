package acl

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/raft"
)

// Manager manages ACL configuration with hot reload support.
type Manager struct {
	mu        sync.RWMutex
	config    *Config
	evaluator *Evaluator
	filePath  string
	logger    logging.Logger

	replicated    bool // the rules come from the Raft log, so the file has no effect
	singleChanges bool // the Raft log holds changes that apply on top of the file

	fileMu   sync.Mutex // guards the ACL file and fileText
	fileText []byte     // what the server loaded from the file or wrote to it

	// Metrics
	reloadCount   atomic.Uint64
	lastReload    time.Time
	lastError     error
	lastErrorTime time.Time

	// Version for Raft sync
	version atomic.Uint64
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

// NewManager creates a new ACL manager.
func NewManager(cfg *ManagerConfig) (*Manager, error) {
	if cfg == nil {
		cfg = &ManagerConfig{}
	}

	m := &Manager{
		logger:     cfg.Logger,
		lastReload: time.Now(),
	}

	if cfg.FilePath != "" {
		// Load from file
		m.filePath = cfg.FilePath
		config, text, err := loadFile(cfg.FilePath)
		if err != nil {
			return nil, fmt.Errorf("failed to load ACL file: %w", err)
		}
		m.config, m.fileText = config, text
		m.logInfo("ACL loaded from file",
			"file", cfg.FilePath,
			"rules", len(config.Rules),
			"defaultPolicy", config.DefaultPolicy,
		)
	} else if cfg.EmbeddedConfig != nil {
		// Use embedded config
		m.config = cfg.EmbeddedConfig
		m.logInfo("ACL loaded from embedded config",
			"rules", len(cfg.EmbeddedConfig.Rules),
			"defaultPolicy", cfg.EmbeddedConfig.DefaultPolicy,
		)
	} else {
		// Default config
		m.config = NewConfig()
		m.logInfo("ACL using default config", "defaultPolicy", m.config.DefaultPolicy)
	}

	m.evaluator = NewEvaluator(m.config)

	return m, nil
}

// ErrReplicatedRules reports a file that is not loaded, because the cluster has
// its own rules. Rules from the file would apply on this node only.
var ErrReplicatedRules = errors.New("the cluster manages the ACL rules, so the ACL file has no effect")

// Reload reloads ACL configuration from file.
// Returns error if reload fails; old config is preserved.
func (m *Manager) Reload() error {
	if m.filePath == "" {
		return fmt.Errorf("no ACL file configured; reload not supported")
	}

	m.logInfo("reloading ACL configuration", "file", m.filePath)

	m.fileMu.Lock()
	defer m.fileMu.Unlock()

	// Load new config
	newConfig, text, err := loadFile(m.filePath)
	if err != nil {
		m.mu.Lock()
		m.lastError = err
		m.lastErrorTime = time.Now()
		m.mu.Unlock()
		m.logError("ACL reload failed: load error", "error", err)
		return fmt.Errorf("failed to load ACL file: %w", err)
	}

	// Validate new config
	if errs := ValidateConfig(newConfig); len(errs) > 0 {
		m.mu.Lock()
		m.lastError = errs[0]
		m.lastErrorTime = time.Now()
		m.mu.Unlock()
		m.logError("ACL reload failed: validation error", "error", errs[0])
		return fmt.Errorf("ACL validation failed: %v", errs[0])
	}

	// Atomic swap
	m.mu.Lock()
	if m.replicated {
		m.mu.Unlock()
		return ErrReplicatedRules
	}
	oldRuleCount := len(m.config.Rules)
	m.config = newConfig
	m.evaluator = NewEvaluator(newConfig)
	m.lastReload = time.Now()
	m.lastError = nil
	m.mu.Unlock()
	m.fileText = text

	m.reloadCount.Add(1)

	m.logInfo("ACL configuration reloaded",
		"oldRules", oldRuleCount,
		"newRules", len(newConfig.Rules),
		"defaultPolicy", newConfig.DefaultPolicy,
	)

	return nil
}

// GetEvaluator returns the current ACL evaluator.
// Thread-safe for concurrent access.
func (m *Manager) GetEvaluator() *Evaluator {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator
}

// GetConfig returns the current ACL configuration.
// Thread-safe for concurrent access.
func (m *Manager) GetConfig() *Config {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.config
}

// AccessTo returns the access of the user to the target entry.
// Thread-safe wrapper around evaluator.
func (m *Manager) AccessTo(bindDN, targetDN string) Access {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator.AccessTo(bindDN, targetDN)
}

// CheckAccess checks if access is allowed.
// Thread-safe wrapper around evaluator.
func (m *Manager) CheckAccess(ctx *AccessContext) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator.CheckAccess(ctx)
}

// CheckAttributeAccess checks if access to a specific attribute is allowed.
func (m *Manager) CheckAttributeAccess(ctx *AccessContext, attr string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator.CheckAttributeAccess(ctx, attr)
}

// CanRead checks if the user can read the target entry.
func (m *Manager) CanRead(bindDN, targetDN string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator.CanRead(bindDN, targetDN)
}

// CanWrite checks if the user can write to the target entry.
func (m *Manager) CanWrite(bindDN, targetDN string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator.CanWrite(bindDN, targetDN)
}

// CanAdd checks if the user can add entries under the target DN.
func (m *Manager) CanAdd(bindDN, targetDN string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator.CanAdd(bindDN, targetDN)
}

// CanDelete checks if the user can delete the target entry.
func (m *Manager) CanDelete(bindDN, targetDN string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator.CanDelete(bindDN, targetDN)
}

// CanSearch checks if the user can search the target entry.
func (m *Manager) CanSearch(bindDN, targetDN string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator.CanSearch(bindDN, targetDN)
}

// CanCompare checks if the user can compare attributes on the target entry.
func (m *Manager) CanCompare(bindDN, targetDN string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator.CanCompare(bindDN, targetDN)
}

// FilterAttributes filters entry attributes based on ACL.
func (m *Manager) FilterAttributes(ctx *AccessContext, entry *Entry) *Entry {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator.FilterAttributes(ctx, entry)
}

// FilterAttributeList returns a list of attributes the user can access.
func (m *Manager) FilterAttributeList(ctx *AccessContext, attrs []string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.evaluator.FilterAttributeList(ctx, attrs)
}

// Stats returns reload statistics.
func (m *Manager) Stats() ManagerStats {
	m.mu.RLock()
	defer m.mu.RUnlock()

	return ManagerStats{
		FilePath:      m.filePath,
		RuleCount:     len(m.config.Rules),
		DefaultPolicy: m.config.DefaultPolicy,
		ReloadCount:   m.reloadCount.Load(),
		LastReload:    m.lastReload,
		LastError:     m.lastError,
		LastErrorTime: m.lastErrorTime,
	}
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

// IsFileMode returns true if manager is using file-based config.
func (m *Manager) IsFileMode() bool {
	return m.filePath != ""
}

// FilePath returns the ACL file path (empty if using embedded config).
func (m *Manager) FilePath() string {
	return m.filePath
}

// logInfo logs an info message if logger is available.
func (m *Manager) logInfo(msg string, keysAndValues ...any) {
	if m.logger != nil {
		m.logger.Info(msg, keysAndValues...)
	}
}

// logInfoFromRaft logs Raft-applied events without feeding them back into log replication.
func (m *Manager) logInfoFromRaft(msg string, keysAndValues ...any) {
	if m.logger != nil {
		m.logger.WithSource("raft").Info(msg, keysAndValues...)
	}
}

// logError logs an error message if logger is available.
func (m *Manager) logError(msg string, keysAndValues ...any) {
	if m.logger != nil {
		m.logger.Error(msg, keysAndValues...)
	}
}

// GetRule returns a rule at the specified index.
func (m *Manager) GetRule(index int) (*ACL, error) {
	config := m.GetConfig()
	if err := config.checkIndex(index); err != nil {
		return nil, err
	}
	return config.Rules[index], nil
}

// GetRules returns all rules.
func (m *Manager) GetRules() []*ACL {
	m.mu.RLock()
	defer m.mu.RUnlock()

	rules := make([]*ACL, len(m.config.Rules))
	copy(rules, m.config.Rules)
	return rules
}

// ErrFileEdited reports rules that are not saved, because the file holds an edit
// that the server does not use.
var ErrFileEdited = errors.New("the ACL file has an edit that is not active")

// SaveChange saves the rules after a change. It does not replace an edit of the
// file that the server has not loaded, such as one with an error.
func (m *Manager) SaveChange() error {
	return m.save(func(text []byte) error {
		if !bytes.Equal(text, m.fileText) {
			return ErrFileEdited
		}
		return nil
	})
}

// SaveToFile saves current ACL config to file.
func (m *Manager) SaveToFile() error {
	return m.save(func([]byte) error { return nil })
}

// save writes the rules to the ACL file when check accepts its present content.
// The comments before the first setting stay.
func (m *Manager) save(check func(text []byte) error) error {
	if m.filePath == "" {
		return fmt.Errorf("no ACL file configured")
	}

	m.fileMu.Lock()
	defer m.fileMu.Unlock()
	text, err := os.ReadFile(m.filePath) // #nosec G304 -- path is the aclFile setting
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("failed to read ACL file: %w", err)
	}
	if err := check(text); err != nil {
		return err
	}
	data := []byte(headComment(string(text)) + configToYAML(m.GetConfig()))
	if err := fsutil.WriteFile(m.filePath, data); err != nil {
		return fmt.Errorf("failed to write ACL file: %w", err)
	}
	m.fileText = data

	m.logInfo("ACL saved to file", "file", m.filePath)
	return nil
}

// headComment returns the comments and empty lines at the start of a file.
func headComment(text string) string {
	length := 0
	for line := range strings.Lines(text) {
		if trimmed := strings.TrimSpace(line); trimmed != "" && !strings.HasPrefix(trimmed, "#") {
			break
		}
		length += len(line)
	}
	return text[:length]
}

// configToYAML converts a config to a YAML string.
func configToYAML(config *Config) string {
	var sb strings.Builder

	sb.WriteString("version: 1\n")
	fmt.Fprintf(&sb, "defaultPolicy: %s\n", config.DefaultPolicy)
	sb.WriteString("rules:\n")

	for _, rule := range config.Rules {
		fmt.Fprintf(&sb, "  - target: %q\n", rule.Target)
		fmt.Fprintf(&sb, "    subject: %q\n", rule.Subject)
		fmt.Fprintf(&sb, "    scope: %s\n", rule.Scope.String())
		sb.WriteString("    rights:\n")
		for _, r := range rightsToStrings(rule.Rights) {
			fmt.Fprintf(&sb, "      - %s\n", r)
		}
		if len(rule.Attributes) > 0 {
			sb.WriteString("    attributes:\n")
			for _, a := range rule.Attributes {
				fmt.Fprintf(&sb, "      - %q\n", a)
			}
		}
		if rule.Deny {
			sb.WriteString("    deny: true\n")
		}
	}

	return sb.String()
}

// rightsToStrings converts Right flags to string slice.
func rightsToStrings(r Right) []string {
	if r == All {
		return []string{"all"}
	}

	var rights []string
	if r.Has(Read) {
		rights = append(rights, "read")
	}
	if r.Has(Write) {
		rights = append(rights, "write")
	}
	if r.Has(Add) {
		rights = append(rights, "add")
	}
	if r.Has(Delete) {
		rights = append(rights, "delete")
	}
	if r.Has(Search) {
		rights = append(rights, "search")
	}
	if r.Has(Compare) {
		rights = append(rights, "compare")
	}
	return rights
}

// SetFilePath sets the ACL file path.
func (m *Manager) SetFilePath(path string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.filePath = path
}

// ValidateRule validates a single ACL rule.
func ValidateRule(rule *ACL) error {
	if rule == nil {
		return fmt.Errorf("rule cannot be nil")
	}
	if rule.Target == "" {
		return ErrMissingTarget
	}
	if rule.Subject == "" {
		return ErrMissingSubject
	}
	if rule.Rights == 0 {
		return ErrMissingRights
	}
	return nil
}

// GetVersion returns the current ACL version for Raft sync.
func (m *Manager) GetVersion() uint64 {
	return m.version.Load()
}

// IncrementVersion increments and returns the new ACL version.
func (m *Manager) IncrementVersion() uint64 {
	return m.version.Add(1)
}

// ruleDataToACL converts raft.ACLRuleData to ACL.
func ruleDataToACL(data *raft.ACLRuleData) (*ACL, error) {
	rights, err := ParseRights(data.Rights)
	if err != nil {
		return nil, err
	}
	scope, err := ParseScope(data.Scope)
	if err != nil {
		return nil, err
	}
	return &ACL{
		Target:     data.Target,
		Subject:    data.Subject,
		Scope:      scope,
		Rights:     rights,
		Attributes: data.Attributes,
		Deny:       data.Deny,
	}, nil
}

// newRuleFromRaft converts the rule of an add or update command. It refuses the
// rules that AddRule refuses.
func newRuleFromRaft(data *raft.ACLRuleData) (*ACL, error) {
	if data == nil {
		return nil, fmt.Errorf("rule data cannot be nil")
	}
	rule, err := ruleDataToACL(data)
	if err != nil {
		return nil, err
	}
	return rule, ValidateRule(rule)
}

// aclToRuleData converts ACL to raft.ACLRuleData.
func aclToRuleData(rule *ACL) raft.ACLRuleData {
	return raft.ACLRuleData{
		Target:     rule.Target,
		Subject:    rule.Subject,
		Scope:      rule.Scope.String(),
		Rights:     rightsToStrings(rule.Rights),
		Attributes: rule.Attributes,
		Deny:       rule.Deny,
	}
}

// ToRuleDataSlice converts ACL rules to raft.ACLRuleData slice for Raft commands.
func (m *Manager) ToRuleDataSlice() []raft.ACLRuleData {
	return rulesToData(m.GetConfig().Rules)
}

// GetDefaultPolicy returns the current default policy.
func (m *Manager) GetDefaultPolicy() string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.config.DefaultPolicy
}
