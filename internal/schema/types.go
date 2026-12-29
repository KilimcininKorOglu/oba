// Package schema provides LDAP schema data structures including object classes,
// attribute types, syntaxes, and matching rules.
package schema

import "strings"

// Schema represents the complete LDAP schema containing all definitions
// for object classes, attribute types, syntaxes, and matching rules.
type Schema struct {
	ObjectClasses  map[string]*ObjectClass
	AttributeTypes map[string]*AttributeType
	Syntaxes       map[string]*Syntax
	MatchingRules  map[string]*MatchingRule

	own      []definition // The definitions of the operator
	modified string       // The time of their last change
}

// NewSchema creates a new empty Schema with initialized maps.
func NewSchema() *Schema {
	return &Schema{
		ObjectClasses:  make(map[string]*ObjectClass),
		AttributeTypes: make(map[string]*AttributeType),
		Syntaxes:       make(map[string]*Syntax),
		MatchingRules:  make(map[string]*MatchingRule),
	}
}

// MatchingRule defines how attribute values are compared for equality,
// ordering, and substring matching operations.
type MatchingRule struct {
	OID         string
	Name        string
	Names       []string // Aliases
	Description string
	Syntax      string // Syntax OID this rule applies to
	Obsolete    bool
}

// NewMatchingRule creates a new MatchingRule with the given OID and name.
func NewMatchingRule(oid, name string) *MatchingRule {
	return &MatchingRule{
		OID:   oid,
		Name:  name,
		Names: []string{name},
	}
}

// GetObjectClass retrieves an object class by OID or by one of its names, in any
// case. Returns nil if not found.
func (s *Schema) GetObjectClass(nameOrOID string) *ObjectClass {
	return s.ObjectClasses[strings.ToLower(nameOrOID)]
}

// GetAttributeType retrieves an attribute type by OID or by one of its names, in
// any case. Returns nil if not found.
func (s *Schema) GetAttributeType(nameOrOID string) *AttributeType {
	return s.AttributeTypes[strings.ToLower(nameOrOID)]
}

// register stores a definition under its OID and its names. RFC 4512, 1.4: the
// case of a name does not count.
func register[T any](definitions map[string]T, definition T, oid, name string, aliases []string) {
	for _, key := range append([]string{oid, name}, aliases...) {
		if key != "" {
			definitions[strings.ToLower(key)] = definition
		}
	}
}

// GetSyntax retrieves a syntax by OID.
// Returns nil if not found.
func (s *Schema) GetSyntax(oid string) *Syntax {
	return s.Syntaxes[oid]
}

// GetMatchingRule retrieves a matching rule by OID or by one of its names, in any
// case. Returns nil if not found.
func (s *Schema) GetMatchingRule(nameOrOID string) *MatchingRule {
	return s.MatchingRules[strings.ToLower(nameOrOID)]
}

// AddObjectClass adds an object class to the schema.
func (s *Schema) AddObjectClass(oc *ObjectClass) {
	register(s.ObjectClasses, oc, oc.OID, oc.Name, oc.Names)
}

// AddAttributeType adds an attribute type to the schema.
func (s *Schema) AddAttributeType(at *AttributeType) {
	register(s.AttributeTypes, at, at.OID, at.Name, at.Names)
}

// AddSyntax adds a syntax to the schema by its OID.
func (s *Schema) AddSyntax(syn *Syntax) {
	if syn.OID != "" {
		s.Syntaxes[syn.OID] = syn
	}
}

// AddMatchingRule adds a matching rule to the schema.
func (s *Schema) AddMatchingRule(mr *MatchingRule) {
	register(s.MatchingRules, mr, mr.OID, mr.Name, mr.Names)
}
