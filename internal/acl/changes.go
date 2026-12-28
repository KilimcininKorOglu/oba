package acl

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/raft"
)

// ErrInvalidChange reports a change that the rules do not allow.
var ErrInvalidChange = errors.New("invalid ACL change")

// Edit changes a copy of the configuration.
type Edit func(config *Config) error

// InsertRule inserts the rule before index, or at the end for an index that no
// rule has, such as -1.
func InsertRule(rule *ACL, index int) Edit {
	return func(config *Config) error {
		if err := ValidateRule(rule); err != nil {
			return err
		}
		at := index
		if at < 0 || at > len(config.Rules) {
			at = len(config.Rules)
		}
		config.Rules = slices.Insert(config.Rules, at, rule)
		return nil
	}
}

// ReplaceRule replaces the rule at index.
func ReplaceRule(index int, rule *ACL) Edit {
	return func(config *Config) error {
		if err := ValidateRule(rule); err != nil {
			return err
		}
		if err := config.checkIndex(index); err != nil {
			return err
		}
		config.Rules[index] = rule
		return nil
	}
}

// RemoveRule removes the rule at index.
func RemoveRule(index int) Edit {
	return func(config *Config) error {
		if err := config.checkIndex(index); err != nil {
			return err
		}
		config.Rules = slices.Delete(config.Rules, index, index+1)
		return nil
	}
}

// ReplacePolicy sets the policy for a request that no rule matches.
func ReplacePolicy(policy string) Edit {
	return func(config *Config) error {
		if err := ValidatePolicy(policy); err != nil {
			return err
		}
		config.DefaultPolicy = strings.ToLower(policy)
		return nil
	}
}

func replaceAll(data []raft.ACLRuleData, policy string) Edit {
	return func(config *Config) error {
		config.DefaultPolicy = policy
		config.Rules = make([]*ACL, len(data))
		for i := range data {
			rule, err := ruleDataToACL(&data[i])
			if err != nil {
				return fmt.Errorf("failed to convert rule %d: %w", i, err)
			}
			config.Rules[i] = rule
		}
		return nil
	}
}

func (c *Config) checkIndex(index int) error {
	if index < 0 || index >= len(c.Rules) {
		return fmt.Errorf("rule index %d out of range (%d rules)", index, len(c.Rules))
	}
	return nil
}

// with returns an edited copy of the configuration.
func (c *Config) with(edit Edit) (*Config, error) {
	changed := &Config{DefaultPolicy: c.DefaultPolicy, Rules: slices.Clone(c.Rules)}
	if err := edit(changed); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidChange, err)
	}
	return changed, nil
}

// ValidatePolicy reports why policy is no default policy.
func ValidatePolicy(policy string) error {
	if policy = strings.ToLower(policy); policy != "allow" && policy != "deny" {
		return fmt.Errorf("invalid policy: %s (must be allow or deny)", policy)
	}
	return nil
}

// Change makes an edited copy of the configuration current. A reader that holds
// the configuration from before keeps it unchanged. After an error nothing is
// different.
func (m *Manager) Change(edit Edit) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.edit(edit)
}

// edit does the work of Change. The caller holds the lock.
func (m *Manager) edit(edit Edit) error {
	changed, err := m.config.with(edit)
	if err != nil {
		return err
	}
	m.config = changed
	m.evaluator = NewEvaluator(changed)
	return nil
}

// Proposal returns the complete rules after an edit, for the Raft log. It does
// not change the current rules.
func (m *Manager) Proposal(edit Edit) (*raft.ACLCommand, error) {
	changed, err := m.GetConfig().with(edit)
	if err != nil {
		return nil, err
	}
	return &raft.ACLCommand{
		DefaultPolicy: changed.DefaultPolicy,
		Rules:         rulesToData(changed.Rules),
		Version:       m.GetVersion() + 1,
	}, nil
}

// HasSingleChanges tells if the Raft log holds changes of an older version and
// no complete rules after them. Such changes apply on top of the ACL file at
// each start, so an edit of the file can move them to another rule.
func (m *Manager) HasSingleChanges() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.singleChanges
}

// applyFromRaft makes a replicated change current. A complete change replaces
// all rules. From the first change on the ACL file has no effect.
func (m *Manager) applyFromRaft(edit Edit, complete bool) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.edit(edit); err != nil {
		return err
	}
	m.replicated, m.singleChanges = true, !complete
	m.version.Add(1)
	return nil
}

// ApplyFullConfigFromRaft applies a full ACL config from Raft replication.
func (m *Manager) ApplyFullConfigFromRaft(rules []raft.ACLRuleData, defaultPolicy string) error {
	if err := m.applyFromRaft(replaceAll(rules, defaultPolicy), true); err != nil {
		return err
	}
	m.mu.Lock()
	m.lastReload = time.Now()
	m.mu.Unlock()
	m.reloadCount.Add(1)
	m.logInfoFromRaft("ACL config applied from Raft", "rules", len(rules), "defaultPolicy", defaultPolicy)
	return nil
}

// AddRuleFromRaft adds a rule from the log of an older version, which stored
// single changes. So do UpdateRuleFromRaft, DeleteRuleFromRaft and
// SetDefaultPolicyFromRaft.
func (m *Manager) AddRuleFromRaft(ruleData *raft.ACLRuleData, index int) error {
	rule, err := newRuleFromRaft(ruleData)
	if err != nil {
		return err
	}
	if err := m.applyFromRaft(InsertRule(rule, index), false); err != nil {
		return err
	}
	m.logInfoFromRaft("ACL rule added from Raft", "index", index, "target", rule.Target)
	return nil
}

// UpdateRuleFromRaft updates a rule from Raft replication.
func (m *Manager) UpdateRuleFromRaft(ruleData *raft.ACLRuleData, index int) error {
	rule, err := newRuleFromRaft(ruleData)
	if err != nil {
		return err
	}
	if err := m.applyFromRaft(ReplaceRule(index, rule), false); err != nil {
		return err
	}
	m.logInfoFromRaft("ACL rule updated from Raft", "index", index, "target", rule.Target)
	return nil
}

// DeleteRuleFromRaft deletes a rule from Raft replication.
func (m *Manager) DeleteRuleFromRaft(index int) error {
	if err := m.applyFromRaft(RemoveRule(index), false); err != nil {
		return err
	}
	m.logInfoFromRaft("ACL rule deleted from Raft", "index", index)
	return nil
}

// SetDefaultPolicyFromRaft sets default policy from Raft replication.
func (m *Manager) SetDefaultPolicyFromRaft(policy string) error {
	if err := m.applyFromRaft(ReplacePolicy(policy), false); err != nil {
		return err
	}
	m.logInfoFromRaft("ACL default policy set from Raft", "policy", policy)
	return nil
}

// ACLSnapshot represents ACL data for Raft snapshot.
type ACLSnapshot struct {
	Version       uint64             `json:"version"`
	DefaultPolicy string             `json:"defaultPolicy"`
	Rules         []raft.ACLRuleData `json:"rules"`

	// SingleChanges is the value of HasSingleChanges.
	SingleChanges bool `json:"singleChanges,omitempty"`
}

// GetACLSnapshot returns the rules that the cluster stored, as a snapshot for
// Raft. It returns nil when the rules come only from the ACL file of this node.
func (m *Manager) GetACLSnapshot() ([]byte, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if !m.replicated {
		return nil, nil
	}
	return json.Marshal(&ACLSnapshot{
		Version:       m.version.Load(),
		DefaultPolicy: m.config.DefaultPolicy,
		Rules:         rulesToData(m.config.Rules),
		SingleChanges: m.singleChanges,
	})
}

// RestoreACLSnapshot restores ACL from a Raft snapshot.
func (m *Manager) RestoreACLSnapshot(data []byte) error {
	var snapshot ACLSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("failed to unmarshal ACL snapshot: %w", err)
	}
	if err := m.applyFromRaft(replaceAll(snapshot.Rules, snapshot.DefaultPolicy), !snapshot.SingleChanges); err != nil {
		return err
	}
	m.version.Store(snapshot.Version)
	m.logInfoFromRaft("ACL restored from Raft snapshot",
		"rules", len(snapshot.Rules),
		"defaultPolicy", snapshot.DefaultPolicy,
	)
	return nil
}

func rulesToData(rules []*ACL) []raft.ACLRuleData {
	result := make([]raft.ACLRuleData, len(rules))
	for i, rule := range rules {
		result[i] = aclToRuleData(rule)
	}
	return result
}
