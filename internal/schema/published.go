package schema

import (
	"cmp"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"
)

const (
	// standardCreated is the time of the first version of the built-in
	// definitions.
	standardCreated = "20261229000000Z"

	// standardModified is the time of the present version. Clients keep the
	// schema until this time changes, so set it with each change of a built-in
	// definition. A test compares it with the definitions.
	standardModified = "20261229150700Z"

	timeLayout = "20060102150405Z"

	// modifiedLine starts the stored own definitions with the time of their last
	// change.
	modifiedLine = "modifyTimestamp: "
)

// Definitions returns the text of every definition by the attribute of the
// subschema subentry that holds it (RFC 4512, 4.2).
func (s *Schema) Definitions() map[string][]string {
	published := map[string][]string{
		"ldapSyntaxes":   slices.Clone(standardSyntaxes),
		"matchingRules":  slices.Clone(standardMatchingRules),
		typesAttribute:   slices.Concat(standardAttributeTypes...),
		classesAttribute: slices.Concat(standardObjectClasses...),
	}
	for _, d := range s.own {
		published[d.attribute()] = append(published[d.attribute()], d.text)
	}
	published["matchingRuleUse"] = s.ruleUses()
	return published
}

// ruleUses returns for each rule that the server has the types that a client can
// use it with in an extensible filter (RFC 4512, 4.1.4).
func (s *Schema) ruleUses() []string {
	types := slices.SortedFunc(maps.Values(s.AttributeTypes), func(a, b *AttributeType) int {
		return cmp.Compare(a.CanonicalName(), b.CanonicalName())
	})
	types = slices.Compact(types) // A type stands under each of its names.
	rules := slices.SortedFunc(maps.Values(s.MatchingRules), func(a, b *MatchingRule) int { return cmp.Compare(a.OID, b.OID) })
	var uses []string
	for _, definition := range slices.Compact(rules) {
		rule, known := s.Rule(definition.OID)
		var names []string
		for _, at := range types {
			if known && rule.Suits(at) {
				names = append(names, at.CanonicalName())
			}
		}
		if len(names) > 0 {
			uses = append(uses, fmt.Sprintf("( %s NAME '%s' APPLIES ( %s ) )", definition.OID, definition.Name, strings.Join(names, " $ ")))
		}
	}
	return uses
}

// Created returns the time of the first version of the schema.
func (s *Schema) Created() string { return standardCreated }

// Modified returns the time of the last change. It comes from the definitions, so
// all servers with the same definitions return the same time.
func (s *Schema) Modified() string { return max(standardModified, s.modified) }

// splitModified separates the time of the last change from the stored own
// definitions.
func splitModified(stored []byte) (modified, definitions string) {
	text, found := strings.CutPrefix(string(stored), modifiedLine)
	if !found {
		return "", text
	}
	modified, definitions, _ = strings.Cut(text, "\n")
	return modified, definitions
}

// nextModified returns the time of a change that happens now. It is always later
// than the time before, because a client compares only the times.
func nextModified(before string, now time.Time) string {
	next := now.UTC().Format(timeLayout)
	before = max(before, standardModified)
	if next > before {
		return next
	}
	last, err := time.Parse(timeLayout, before)
	if err != nil {
		return next
	}
	return last.Add(time.Second).Format(timeLayout)
}
