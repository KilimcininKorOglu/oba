package acl

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/raft"
)

// ruleEdit changes a copy of the configuration.
type ruleEdit func(config *Config) error

// change makes an edited copy of the configuration current. A reader that holds
// the configuration from before keeps it unchanged. After an error nothing is
// different.
func (m *Manager) change(edit ruleEdit) error {
	m.mu.Lock()
	defer m.mu.Unlock()

	changed := &Config{DefaultPolicy: m.config.DefaultPolicy, Rules: slices.Clone(m.config.Rules)}
	if err := edit(changed); err != nil {
		return err
	}
	m.config = changed
	m.evaluator = NewEvaluator(changed)
	return nil
}

// addRule inserts the rule before index, or at the end for an index that no
// rule has.
func addRule(rule *ACL, index int) ruleEdit {
	return func(config *Config) error {
		if err := ValidateRule(rule); err != nil {
			return err
		}
		if index < 0 || index > len(config.Rules) {
			index = len(config.Rules)
		}
		config.Rules = slices.Insert(config.Rules, index, rule)
		return nil
	}
}

func updateRule(index int, rule *ACL) ruleEdit {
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

func deleteRule(index int) ruleEdit {
	return func(config *Config) error {
		if err := config.checkIndex(index); err != nil {
			return err
		}
		config.Rules = slices.Delete(config.Rules, index, index+1)
		return nil
	}
}

func setPolicy(policy string) ruleEdit {
	return func(config *Config) error {
		if err := ValidatePolicy(policy); err != nil {
			return err
		}
		config.DefaultPolicy = strings.ToLower(policy)
		return nil
	}
}

func replaceRules(data []raft.ACLRuleData, policy string) ruleEdit {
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

// ValidatePolicy reports why policy is no default policy.
func ValidatePolicy(policy string) error {
	if policy = strings.ToLower(policy); policy != "allow" && policy != "deny" {
		return fmt.Errorf("invalid policy: %s (must be allow or deny)", policy)
	}
	return nil
}

// AddRule adds a rule before the rule at index. With -1 it is the last rule.
func (m *Manager) AddRule(rule *ACL, index int) error {
	if err := m.change(addRule(rule, index)); err != nil {
		return err
	}
	m.logInfo("ACL rule added", "index", index, "target", rule.Target, "subject", rule.Subject)
	return nil
}

// UpdateRule replaces the rule at index.
func (m *Manager) UpdateRule(index int, rule *ACL) error {
	if err := m.change(updateRule(index, rule)); err != nil {
		return err
	}
	m.logInfo("ACL rule updated", "index", index, "target", rule.Target, "subject", rule.Subject)
	return nil
}

// DeleteRule removes the rule at index.
func (m *Manager) DeleteRule(index int) error {
	if err := m.change(deleteRule(index)); err != nil {
		return err
	}
	m.logInfo("ACL rule deleted", "index", index)
	return nil
}

// SetDefaultPolicy sets the policy for a request that no rule matches.
func (m *Manager) SetDefaultPolicy(policy string) error {
	if err := m.change(setPolicy(policy)); err != nil {
		return err
	}
	m.logInfo("ACL default policy changed", "policy", policy)
	return nil
}

// applyFromRaft makes a replicated change current.
func (m *Manager) applyFromRaft(edit ruleEdit) error {
	if err := m.change(edit); err != nil {
		return err
	}
	m.version.Add(1)
	return nil
}

// ApplyFullConfigFromRaft applies a full ACL config from Raft replication.
func (m *Manager) ApplyFullConfigFromRaft(rules []raft.ACLRuleData, defaultPolicy string) error {
	if err := m.applyFromRaft(replaceRules(rules, defaultPolicy)); err != nil {
		return err
	}
	m.mu.Lock()
	m.lastReload = time.Now()
	m.mu.Unlock()
	m.reloadCount.Add(1)
	m.logInfoFromRaft("ACL config applied from Raft", "rules", len(rules), "defaultPolicy", defaultPolicy)
	return nil
}

// AddRuleFromRaft adds a rule from Raft replication.
func (m *Manager) AddRuleFromRaft(ruleData *raft.ACLRuleData, index int) error {
	rule, err := newRuleFromRaft(ruleData)
	if err != nil {
		return err
	}
	if err := m.applyFromRaft(addRule(rule, index)); err != nil {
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
	if err := m.applyFromRaft(updateRule(index, rule)); err != nil {
		return err
	}
	m.logInfoFromRaft("ACL rule updated from Raft", "index", index, "target", rule.Target)
	return nil
}

// DeleteRuleFromRaft deletes a rule from Raft replication.
func (m *Manager) DeleteRuleFromRaft(index int) error {
	if err := m.applyFromRaft(deleteRule(index)); err != nil {
		return err
	}
	m.logInfoFromRaft("ACL rule deleted from Raft", "index", index)
	return nil
}

// SetDefaultPolicyFromRaft sets default policy from Raft replication.
func (m *Manager) SetDefaultPolicyFromRaft(policy string) error {
	if err := m.applyFromRaft(setPolicy(policy)); err != nil {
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
}

// GetACLSnapshot returns the current ACL config as a snapshot for Raft.
func (m *Manager) GetACLSnapshot() ([]byte, error) {
	config := m.GetConfig()
	return json.Marshal(&ACLSnapshot{
		Version:       m.version.Load(),
		DefaultPolicy: config.DefaultPolicy,
		Rules:         rulesToData(config.Rules),
	})
}

// RestoreACLSnapshot restores ACL from a Raft snapshot.
func (m *Manager) RestoreACLSnapshot(data []byte) error {
	var snapshot ACLSnapshot
	if err := json.Unmarshal(data, &snapshot); err != nil {
		return fmt.Errorf("failed to unmarshal ACL snapshot: %w", err)
	}
	if err := m.change(replaceRules(snapshot.Rules, snapshot.DefaultPolicy)); err != nil {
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
