package acl

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
)

// ErrInvalidChange reports a change that the rules do not allow.
var ErrInvalidChange = errors.New("invalid ACL change")

// Action is the kind of a Change.
type Action string

// The actions.
const (
	Insert    Action = "insert"
	Replace   Action = "replace"
	Remove    Action = "remove"
	SetPolicy Action = "setPolicy"
)

// Change is one change of the rules. It is plain data, so a server can send it
// to another one.
type Change struct {
	Action Action `json:"action"`
	Index  int    `json:"index"`
	Rule   *ACL   `json:"rule,omitempty"`
	Policy string `json:"policy,omitempty"`
}

// InsertRule inserts the rule before index, or at the end for an index that no
// rule has, such as -1.
func InsertRule(rule *ACL, index int) Change {
	return Change{Action: Insert, Rule: rule, Index: index}
}

// ReplaceRule replaces the rule at index.
func ReplaceRule(index int, rule *ACL) Change {
	return Change{Action: Replace, Rule: rule, Index: index}
}

// RemoveRule removes the rule at index.
func RemoveRule(index int) Change { return Change{Action: Remove, Index: index} }

// ReplacePolicy sets the policy for a request that no rule matches.
func ReplacePolicy(policy string) Change { return Change{Action: SetPolicy, Policy: policy} }

// apply changes config, which must be a copy.
func (c Change) apply(config *Config) error {
	switch c.Action {
	case Insert:
		return config.insert(c.Index, c.Rule)
	case Replace:
		return config.replace(c.Index, c.Rule)
	case Remove:
		if err := config.checkIndex(c.Index); err != nil {
			return err
		}
		config.Rules = slices.Delete(config.Rules, c.Index, c.Index+1)
		return nil
	case SetPolicy:
		if err := ValidatePolicy(c.Policy); err != nil {
			return err
		}
		config.DefaultPolicy = strings.ToLower(c.Policy)
		return nil
	}
	return fmt.Errorf("unknown action %q", c.Action)
}

func (c *Config) insert(index int, rule *ACL) error {
	if err := ValidateRule(rule); err != nil {
		return err
	}
	if index < 0 || index > len(c.Rules) {
		index = len(c.Rules)
	}
	c.Rules = slices.Insert(c.Rules, index, rule)
	return nil
}

func (c *Config) replace(index int, rule *ACL) error {
	if err := ValidateRule(rule); err != nil {
		return err
	}
	if err := c.checkIndex(index); err != nil {
		return err
	}
	c.Rules[index] = rule
	return nil
}

func (c *Config) checkIndex(index int) error {
	if index < 0 || index >= len(c.Rules) {
		return fmt.Errorf("rule index %d out of range (%d rules)", index, len(c.Rules))
	}
	return nil
}

// with returns a changed copy of the configuration.
func (c *Config) with(change Change) (*Config, error) {
	changed := &Config{DefaultPolicy: c.DefaultPolicy, Rules: slices.Clone(c.Rules)}
	if err := change.apply(changed); err != nil {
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

// ValidateRule validates a single ACL rule.
func ValidateRule(rule *ACL) error {
	switch {
	case rule == nil:
		return errors.New("rule cannot be nil")
	case rule.Target == "":
		return ErrMissingTarget
	case rule.Subject == "":
		return ErrMissingSubject
	case rule.Rights == 0:
		return ErrMissingRights
	}
	return rule.checkNames()
}

// ruleJSON is the stored form of a rule. The names of the rights and the scope
// stay readable when a later version numbers them in another way.
type ruleJSON struct {
	Target     string   `json:"target"`
	Subject    string   `json:"subject"`
	Scope      string   `json:"scope"`
	Rights     []string `json:"rights"`
	Attributes []string `json:"attributes,omitempty"`
	Deny       bool     `json:"deny,omitempty"`
}

// MarshalJSON implements json.Marshaler.
func (a *ACL) MarshalJSON() ([]byte, error) {
	return json.Marshal(ruleJSON{
		Target:     a.Target,
		Subject:    a.Subject,
		Scope:      a.Scope.String(),
		Rights:     rightsToStrings(a.Rights),
		Attributes: a.Attributes,
		Deny:       a.Deny,
	})
}

// UnmarshalJSON implements json.Unmarshaler. It refuses an incomplete rule.
func (a *ACL) UnmarshalJSON(data []byte) error {
	var stored ruleJSON
	if err := json.Unmarshal(data, &stored); err != nil {
		return err
	}
	rights, err := ParseRights(stored.Rights)
	if err != nil {
		return err
	}
	scope, err := ParseScope(stored.Scope)
	if err != nil {
		return err
	}
	*a = ACL{
		Target:     stored.Target,
		Subject:    stored.Subject,
		Scope:      scope,
		Rights:     rights,
		Attributes: stored.Attributes,
		Deny:       stored.Deny,
	}
	return ValidateRule(a)
}

// rightsToStrings returns the names of the rights.
func rightsToStrings(r Right) []string {
	if r == All {
		return []string{"all"}
	}
	var names []string
	for _, right := range []Right{Read, Write, Add, Delete, Search, Compare} {
		if r.Has(right) {
			names = append(names, right.String())
		}
	}
	return names
}
