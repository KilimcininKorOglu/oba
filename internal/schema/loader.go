package schema

import (
	"bufio"
	"bytes"
	"cmp"
	"errors"
	"io"
	"os"
	"strings"
)

// Loader errors
var (
	ErrSchemaFileNotFound = errors.New("schema file not found")
	ErrInvalidLDIF        = errors.New("invalid LDIF format")
	ErrInheritanceCycle   = errors.New("inheritance cycle detected")
)

// LoadSchema loads a schema from an LDIF file at the given path.
func LoadSchema(path string) (*Schema, error) {
	data, err := os.ReadFile(path) // #nosec G304 -- path is a schema file the operator names
	if err != nil {
		if os.IsNotExist(err) {
			return nil, ErrSchemaFileNotFound
		}
		return nil, err
	}

	return LoadSchemaFromLDIF(bytes.NewReader(data))
}

// LoadSchemaFromLDIF loads a schema from an LDIF-formatted reader.
// The LDIF format for schema entries follows RFC 4512.
//
// Example LDIF schema entry:
//
//	dn: cn=schema
//	objectClass: top
//	objectClass: ldapSubentry
//	objectClass: subschema
//	objectClasses: ( 2.5.6.0 NAME 'top' ABSTRACT MUST objectClass )
//	attributeTypes: ( 2.5.4.0 NAME 'objectClass' EQUALITY objectIdentifierMatch ... )
func LoadSchemaFromLDIF(r io.Reader) (*Schema, error) {
	l := ldifLoader{schema: NewSchema()}

	scanner := bufio.NewScanner(r)
	for scanner.Scan() {
		if err := l.readLine(scanner.Text()); err != nil {
			return nil, err
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if err := l.endAttribute(); err != nil {
		return nil, err
	}

	if err := resolveObjectClassInheritance(l.schema); err != nil {
		return nil, err
	}
	if err := resolveAttributeTypeInheritance(l.schema); err != nil {
		return nil, err
	}
	return l.schema, nil
}

// ldifLoader adds the definitions of an LDIF file to a schema.
type ldifLoader struct {
	schema *Schema
	attr   string // attribute that is open, or ""
	value  strings.Builder
}

func (l *ldifLoader) readLine(line string) error {
	// A line that starts with a space continues the line before it. The added
	// space keeps the tokens apart.
	if strings.HasPrefix(line, " ") || strings.HasPrefix(line, "\t") {
		l.value.WriteString(" " + strings.TrimLeft(line, " \t"))
		return nil
	}

	if err := l.endAttribute(); err != nil {
		return err
	}
	if strings.HasPrefix(line, "#") {
		return nil
	}
	if attr, value, found := strings.Cut(line, ":"); found {
		l.attr = strings.TrimSpace(attr)
		l.value.WriteString(strings.TrimSpace(value))
	}
	return nil
}

// endAttribute adds the definition of the open attribute to the schema.
func (l *ldifLoader) endAttribute() error {
	attr, value := l.attr, strings.TrimSpace(l.value.String())
	l.attr = ""
	l.value.Reset()
	if value == "" {
		return nil
	}

	switch strings.ToLower(attr) {
	case "attributetypes":
		return addDefinition(value, parseAttributeType, l.schema.AddAttributeType)
	case "objectclasses":
		return addDefinition(value, parseObjectClass, l.schema.AddObjectClass)
	case "matchingrules":
		return addDefinition(value, parseMatchingRule, l.schema.AddMatchingRule)
	case "ldapsyntaxes":
		return addDefinition(value, parseSyntaxDef, l.schema.AddSyntax)
	}
	return nil
}

func addDefinition[T any](value string, parse func(string) (T, error), add func(T)) error {
	definition, err := parse(value)
	if err != nil {
		return err
	}
	add(definition)
	return nil
}

// LoadDefaultSchema loads the built-in default schema with standard
// LDAP object classes and attribute types.
func LoadDefaultSchema() *Schema {
	s := NewSchema()

	// The order makes the dependencies available when they are needed.
	for _, load := range []func(*Schema) error{
		loadDefaultSyntaxes,
		loadDefaultMatchingRules,
		loadDefaultAttributeTypes,
		loadDefaultObjectClasses,
		resolveObjectClassInheritance,
		resolveAttributeTypeInheritance,
	} {
		if err := load(s); err != nil {
			// The definitions are constants, so only a programming error fails.
			panic("schema: invalid built-in definition: " + err.Error())
		}
	}

	return s
}

// resolveObjectClassInheritance resolves the inheritance chain for all object classes.
// It collects MUST and MAY attributes from all superiors.
func resolveObjectClassInheritance(s *Schema) error {
	resolved := make(map[string]bool)

	var resolve func(oc *ObjectClass, visited map[string]bool) error
	resolve = func(oc *ObjectClass, visited map[string]bool) error {
		if oc == nil {
			return nil
		}

		key := oc.OID
		if key == "" {
			key = oc.Name
		}

		if resolved[key] {
			return nil
		}

		if visited[key] {
			return ErrInheritanceCycle
		}
		visited[key] = true

		if oc.Superior != "" {
			sup := s.GetObjectClass(oc.Superior)
			if sup != nil {
				if err := resolve(sup, visited); err != nil {
					return err
				}
			}
		}

		resolved[key] = true
		return nil
	}

	for _, oc := range s.ObjectClasses {
		visited := make(map[string]bool)
		if err := resolve(oc, visited); err != nil {
			return err
		}
	}

	return nil
}

// resolveAttributeTypeInheritance resolves the inheritance chain for all attribute types.
// It inherits syntax and matching rules from superiors.
func resolveAttributeTypeInheritance(s *Schema) error {
	resolved := make(map[string]bool)

	var resolve func(at *AttributeType, visited map[string]bool) error
	resolve = func(at *AttributeType, visited map[string]bool) error {
		if at == nil {
			return nil
		}

		key := at.OID
		if key == "" {
			key = at.Name
		}

		if resolved[key] {
			return nil
		}

		if visited[key] {
			return ErrInheritanceCycle
		}
		visited[key] = true

		if at.Superior != "" {
			sup := s.GetAttributeType(at.Superior)
			if sup != nil {
				if err := resolve(sup, visited); err != nil {
					return err
				}

				// Inherit properties from superior if not set
				at.Syntax = cmp.Or(at.Syntax, sup.Syntax)
				at.Equality = cmp.Or(at.Equality, sup.Equality)
				at.Ordering = cmp.Or(at.Ordering, sup.Ordering)
				at.Substring = cmp.Or(at.Substring, sup.Substring)
			}
		}

		resolved[key] = true
		return nil
	}

	for _, at := range s.AttributeTypes {
		visited := make(map[string]bool)
		if err := resolve(at, visited); err != nil {
			return err
		}
	}

	return nil
}

// GetAllMustAttributes returns all required attributes for an object class,
// including those inherited from superiors.
func (s *Schema) GetAllMustAttributes(ocName string) []string {
	oc := s.GetObjectClass(ocName)
	if oc == nil {
		return nil
	}

	seen := make(map[string]bool)
	var result []string

	var collect func(oc *ObjectClass)
	collect = func(oc *ObjectClass) {
		if oc == nil {
			return
		}

		// Collect from superior first
		if oc.Superior != "" {
			sup := s.GetObjectClass(oc.Superior)
			collect(sup)
		}

		// Add this class's MUST attributes
		for _, attr := range oc.Must {
			if !seen[attr] {
				seen[attr] = true
				result = append(result, attr)
			}
		}
	}

	collect(oc)
	return result
}

// GetAllMayAttributes returns all optional attributes for an object class,
// including those inherited from superiors.
func (s *Schema) GetAllMayAttributes(ocName string) []string {
	oc := s.GetObjectClass(ocName)
	if oc == nil {
		return nil
	}

	seen := make(map[string]bool)
	var result []string

	var collect func(oc *ObjectClass)
	collect = func(oc *ObjectClass) {
		if oc == nil {
			return
		}

		// Collect from superior first
		if oc.Superior != "" {
			sup := s.GetObjectClass(oc.Superior)
			collect(sup)
		}

		// Add this class's MAY attributes
		for _, attr := range oc.May {
			if !seen[attr] {
				seen[attr] = true
				result = append(result, attr)
			}
		}
	}

	collect(oc)
	return result
}

// GetEffectiveSyntax returns the effective syntax OID for an attribute type,
// resolving inheritance if necessary.
func (s *Schema) GetEffectiveSyntax(atName string) string {
	at := s.GetAttributeType(atName)
	if at == nil {
		return ""
	}

	// Walk up the inheritance chain
	for at != nil {
		if at.Syntax != "" {
			return at.Syntax
		}
		if at.Superior == "" {
			break
		}
		at = s.GetAttributeType(at.Superior)
	}

	return ""
}

// GetEffectiveEqualityMatch returns the effective equality matching rule
// for an attribute type, resolving inheritance if necessary.
func (s *Schema) GetEffectiveEqualityMatch(atName string) string {
	at := s.GetAttributeType(atName)
	if at == nil {
		return ""
	}

	// Walk up the inheritance chain
	for at != nil {
		if at.Equality != "" {
			return at.Equality
		}
		if at.Superior == "" {
			break
		}
		at = s.GetAttributeType(at.Superior)
	}

	return ""
}
