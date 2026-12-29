package acl

import (
	"sync/atomic"

	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// Evaluator finds the rules that apply to a user and an entry.
type Evaluator struct {
	config *Config
	logger logging.Logger // Can be nil
	read   atomic.Pointer[readRules]
}

// readRules are the rules with their names read with one schema.
type readRules struct {
	types    *schema.Schema
	matchers []matcher
}

// NewEvaluator creates an evaluator. Nobody may change the configuration after
// it.
func NewEvaluator(config *Config) *Evaluator { return newEvaluator(config, nil) }

func newEvaluator(config *Config, logger logging.Logger) *Evaluator {
	if config == nil {
		config = NewConfig()
	}
	return &Evaluator{config: config, logger: logger}
}

// matchers returns the rules as the schema reads them. Own definitions of an
// operator can give a name of a rule its meaning, so a new schema reads all again.
func (e *Evaluator) matchers(types *schema.Schema) []matcher {
	if read := e.read.Load(); read != nil && read.types == types {
		return read.matchers
	}
	read := &readRules{types: types}
	for i, rule := range e.config.Rules {
		m, err := newMatcher(types, rule)
		if err != nil {
			if e.logger != nil {
				e.logger.Warn("ACL rule has no effect", "rule", i, "error", err)
			}
			continue
		}
		read.matchers = append(read.matchers, m)
	}
	e.read.Store(read)
	return read.matchers
}

// Access holds the rules that apply to one user and one entry, so that the
// checks of its attributes do not compare the DNs again.
type Access struct {
	rules        []*ACL
	defaultAllow bool
}

// FullAccess returns the access of an account that no rule limits.
func FullAccess() Access {
	return Access{defaultAllow: true}
}

// AccessTo returns the access of the user to the target entry, with the names in
// the rules read by the schema. An empty user is an anonymous one.
func (e *Evaluator) AccessTo(types *schema.Schema, user, target schema.Key) Access {
	access := Access{defaultAllow: e.config.IsDefaultAllow()}
	for _, m := range e.matchers(types) {
		if m.target(target) && m.subject(user, target) {
			access.rules = append(access.rules, m.rule)
		}
	}
	return access
}

// Allows checks the operation on the entry. It is true when the operation is
// allowed for one attribute only, and a rule that denies single attributes does
// not deny the entry.
func (a Access) Allows(operation Right) bool {
	return a.decide(operation, func(rule *ACL) bool {
		return !rule.Deny || rule.coversAllAttributes()
	})
}

// AllowsProxy tells if a rule lets the user work in the name of the target. The
// default policy has no say, because it knows nothing of this right.
func (a Access) AllowsProxy() bool {
	return Access{rules: a.rules}.Allows(Proxy)
}

// AllowsAttribute checks the operation on one attribute of the entry. The names
// are all those of its type.
func (a Access) AllowsAttribute(operation Right, names ...string) bool {
	return a.decide(operation, func(rule *ACL) bool {
		return rule.AppliesToAttribute(names...) && (operation == Read || !rule.excludesAccountState(names))
	})
}

// decide returns the decision of the first rule that has the right and applies,
// or the default policy.
func (a Access) decide(operation Right, applies func(*ACL) bool) bool {
	for _, rule := range a.rules {
		if rule.Rights.Has(operation) && applies(rule) {
			return !rule.Deny
		}
	}
	return a.defaultAllow
}
