// Package acl provides Access Control List (ACL) data structures and evaluation
// for the Oba LDAP server.
package acl

import (
	"slices"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
)

// Matcher provides DN and subject matching functionality for ACL evaluation.
type Matcher struct{}

// NewMatcher creates a new Matcher instance.
func NewMatcher() *Matcher {
	return &Matcher{}
}

// MatchesTarget checks if the target DN matches the ACL rule's target pattern.
func (m *Matcher) MatchesTarget(rule *ACL, targetDN string) bool {
	if rule.Target == "*" {
		return true
	}

	switch rule.Scope {
	case ScopeBase:
		return m.MatchesPattern(rule.Target, targetDN)
	case ScopeOne:
		return m.isImmediateChild(rule.Target, targetDN)
	case ScopeSubtree:
		return m.isSubtreeMatch(rule.Target, targetDN)
	default:
		return false
	}
}

// MatchesSubject checks if the bind DN matches the ACL rule's subject.
func (m *Matcher) MatchesSubject(rule *ACL, bindDN, targetDN string) bool {
	switch strings.ToLower(rule.Subject) {
	case "anonymous":
		// Matches only unauthenticated users
		return bindDN == ""

	case "authenticated":
		// Matches any authenticated user
		return bindDN != ""

	case "self":
		// Matches when the bind DN equals the target DN
		return bindDN != "" && m.NormalizeDN(bindDN) == m.NormalizeDN(targetDN)

	case "*":
		// Matches everyone (anonymous and authenticated)
		return true

	default:
		return bindDN != "" && m.MatchesPattern(rule.Subject, bindDN)
	}
}

// isImmediateChild checks if target is an immediate child of parent.
// For example: "uid=alice,ou=users,dc=example,dc=com" is an immediate child of "ou=users,dc=example,dc=com"
func (m *Matcher) isImmediateChild(parent, target string) bool {
	depth, below := m.depthBelow(parent, target)
	return parent != "" && below && depth == 1
}

// isSubtreeMatch checks if target is equal to or a descendant of base. An empty
// base holds every entry.
func (m *Matcher) isSubtreeMatch(base, target string) bool {
	_, below := m.depthBelow(base, target)
	return below
}

// depthBelow returns how many levels dn is below the entry that pattern names.
// It returns false when dn is not that entry or below it.
func (m *Matcher) depthBelow(pattern, dn string) (int, bool) {
	patternParts := m.ParseDN(strings.ToLower(pattern))
	dnParts := m.ParseDN(strings.ToLower(dn))

	depth := len(dnParts) - len(patternParts)
	if len(dnParts) == 0 || depth < 0 {
		return 0, false
	}
	return depth, slices.EqualFunc(patternParts, dnParts[depth:], matchesRDN)
}

// matchesRDN checks one RDN of a DN. The pattern "*" matches any RDN and
// "uid=*" any value of uid.
func matchesRDN(pattern, rdn string) bool {
	if pattern == "*" || pattern == rdn {
		return true
	}
	prefix, wildcard := strings.CutSuffix(pattern, "=*")
	return wildcard && strings.HasPrefix(rdn, prefix+"=")
}

// ParseDN splits a DN into its RDN components and removes the spaces around
// attribute types and values. An escaped comma belongs to its value.
// For example: "uid=alice, ou=users,dc=example,dc=com" returns
// ["uid=alice", "ou=users", "dc=example", "dc=com"]
func (m *Matcher) ParseDN(dn string) []string {
	parts := radix.SplitDN(dn)
	for i, part := range parts {
		if attribute, value, found := strings.Cut(part, "="); found {
			parts[i] = strings.TrimSpace(attribute) + "=" + strings.TrimSpace(value)
		}
	}
	return parts
}

// GetParentDN returns the parent DN of the given DN.
// For example: "uid=alice,ou=users,dc=example,dc=com" returns "ou=users,dc=example,dc=com"
func (m *Matcher) GetParentDN(dn string) string {
	parts := m.ParseDN(dn)
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts[1:], ",")
}

// NormalizeDN normalizes a DN for comparison by converting to lowercase
// and trimming whitespace around components.
func (m *Matcher) NormalizeDN(dn string) string {
	return strings.Join(m.ParseDN(strings.ToLower(dn)), ",")
}

// MatchesPattern checks if a DN matches a pattern with wildcards.
// Supports "*" as a wildcard for any single RDN component.
// For example: "uid=*,ou=users,dc=example,dc=com" matches "uid=alice,ou=users,dc=example,dc=com"
func (m *Matcher) MatchesPattern(pattern, dn string) bool {
	if pattern == "*" {
		return true
	}
	depth, below := m.depthBelow(pattern, dn)
	return below && depth == 0
}
