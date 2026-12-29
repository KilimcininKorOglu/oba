package acl

import (
	"fmt"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// The subjects that are no DN. Their case does not matter.
const (
	subjectAnonymous     = "anonymous"
	subjectAuthenticated = "authenticated"
	subjectSelf          = "self"

	anyName = "*" // Every entry as a target, everyone as a subject
)

// checkNames checks the form of the target and the subject. A type that no
// schema has yet is right, because the operator can add it later.
func (a *ACL) checkNames() error {
	if err := schema.CheckPattern(a.Target); err != nil {
		return fmt.Errorf("%w: target %q", ErrInvalidName, a.Target)
	}
	switch strings.ToLower(a.Subject) {
	case subjectAnonymous, subjectAuthenticated, subjectSelf:
		return nil
	}
	if err := schema.CheckPattern(a.Subject); err != nil {
		return fmt.Errorf("%w: subject %q", ErrInvalidName, a.Subject)
	}
	return nil
}

// matcher is a rule whose names were read with one schema.
type matcher struct {
	rule    *ACL
	target  func(target schema.Key) bool
	subject func(user, target schema.Key) bool
}

// newMatcher reads the names of a rule. With an error no entry has such a name,
// so the rule holds for nothing.
func newMatcher(types *schema.Schema, rule *ACL) (matcher, error) {
	target, err := matchTarget(types, rule)
	if err != nil {
		return matcher{}, fmt.Errorf("target %q: %w", rule.Target, err)
	}
	subject, err := matchSubject(types, rule.Subject)
	if err != nil {
		return matcher{}, fmt.Errorf("subject %q: %w", rule.Subject, err)
	}
	return matcher{rule: rule, target: target, subject: subject}, nil
}

func matchTarget(types *schema.Schema, rule *ACL) (func(schema.Key) bool, error) {
	if rule.Target == anyName {
		return func(schema.Key) bool { return true }, nil
	}
	pattern, err := types.ParsePattern(rule.Target)
	if err != nil {
		return nil, err
	}
	return func(target schema.Key) bool {
		levels, within := pattern.Levels(target)
		return within && rule.Scope.holds(levels)
	}, nil
}

// holds tells if the scope of a target holds for an entry so many levels below
// it.
func (s Scope) holds(levels int) bool {
	switch s {
	case ScopeBase:
		return levels == 0
	case ScopeOne:
		return levels == 1
	case ScopeSubtree:
		return true
	}
	return false
}

func matchSubject(types *schema.Schema, subject string) (func(user, target schema.Key) bool, error) {
	switch strings.ToLower(subject) {
	case anyName:
		return func(_, _ schema.Key) bool { return true }, nil
	case subjectAnonymous:
		return func(user, _ schema.Key) bool { return user == "" }, nil
	case subjectAuthenticated:
		return func(user, _ schema.Key) bool { return user != "" }, nil
	case subjectSelf:
		return func(user, target schema.Key) bool { return user != "" && user == target }, nil
	}
	pattern, err := types.ParsePattern(subject)
	if err != nil {
		return nil, err
	}
	return func(user, _ schema.Key) bool {
		levels, within := pattern.Levels(user)
		return user != "" && within && levels == 0
	}, nil
}
