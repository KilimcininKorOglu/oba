package schema

import (
	"cmp"
	"crypto/rand"
	"fmt"
	"math/big"
	"slices"
	"strings"
)

// Field is an attribute that an administrator adds without writing a definition. See
// "Fields" in docs/ldap-design.md.
type Field struct {
	Name        string
	Type        string // text, number, date or boolean
	SingleValue bool
	Class       string // The own object class that allows the field, a new one or a present one
}

// fieldType is a type of field with its syntax and its matching rules.
type fieldType struct{ name, syntax, rules string }

var fieldTypes = []fieldType{
	{"text", SyntaxDirectoryString, "EQUALITY caseIgnoreMatch ORDERING caseIgnoreOrderingMatch SUBSTR caseIgnoreSubstringsMatch"},
	{"number", SyntaxInteger, "EQUALITY integerMatch ORDERING integerOrderingMatch"},
	{"date", SyntaxGeneralizedTime, "EQUALITY generalizedTimeMatch ORDERING generalizedTimeOrderingMatch"},
	{"boolean", SyntaxBoolean, "EQUALITY booleanMatch"},
}

// FieldType returns the type of a field with the syntax, or the syntax itself when no
// type has it.
func FieldType(syntax string) string {
	for _, t := range fieldTypes {
		if t.syntax == syntax {
			return t.name
		}
	}
	return syntax
}

// FieldDefinitions returns the definitions of a new field in the form for Merge. It
// checks what goes into the text, and Merge checks the rest.
func (s *Schema) FieldDefinitions(f Field) ([]byte, error) {
	i := slices.IndexFunc(fieldTypes, func(t fieldType) bool { return t.name == f.Type })
	if i < 0 {
		return nil, fmt.Errorf("%w: a field cannot have the type %q", ErrDefinition, f.Type)
	}
	for _, name := range []string{f.Name, f.Class} {
		if !isDescriptor(name) {
			return nil, fmt.Errorf("%w: the name %q must start with a letter and have only letters, digits and hyphens, all in ASCII", ErrDefinition, name)
		}
	}
	single := ""
	if f.SingleValue {
		single = " SINGLE-VALUE"
	}
	class, err := s.classWith(f.Class, f.Name)
	if err != nil {
		return nil, err
	}
	oid, err := newOID()
	if err != nil {
		return nil, err
	}
	at := fmt.Sprintf("%s: ( %s NAME '%s' %s SYNTAX %s%s )\n", typesAttribute, oid, f.Name, fieldTypes[i].rules, fieldTypes[i].syntax, single)
	return []byte(at + class.line()), nil
}

// classWith returns the own class with one more attribute, or a new class.
func (s *Schema) classWith(name, attribute string) (definition, error) {
	for _, d := range s.own {
		if d.class != nil && (containsName(d.names(), name) || d.oid() == name) {
			return d.withLists(d.class.Must, append(slices.Clone(d.class.May), attribute))
		}
	}
	oid, err := newOID()
	if err != nil {
		return definition{}, err
	}
	return readLine(fmt.Sprintf("%s: ( %s NAME '%s' SUP top AUXILIARY MAY %s )", classesAttribute, oid, name, attribute))
}

// newOID returns an OID that needs no registration: the arc 2.25 with a random UUID
// (RFC 9562, version 4) as one number (ITU-T X.667, clause 7).
func newOID() (string, error) {
	var uuid [16]byte
	if _, err := rand.Read(uuid[:]); err != nil {
		return "", fmt.Errorf("make an OID: %w", err)
	}
	uuid[6] = uuid[6]&0x0f | 0x40
	uuid[8] = uuid[8]&0x3f | 0x80
	return "2.25." + new(big.Int).SetBytes(uuid[:]).String(), nil
}

// OwnTypes returns the own attribute types by their names.
func (s *Schema) OwnTypes() []*AttributeType {
	var types []*AttributeType
	for _, d := range s.own {
		if d.at != nil {
			types = append(types, d.at)
		}
	}
	slices.SortFunc(types, func(a, b *AttributeType) int { return compareNames(a.CanonicalName(), b.CanonicalName()) })
	return types
}

// OwnClasses returns the own object classes by their names.
func (s *Schema) OwnClasses() []*ObjectClass {
	var classes []*ObjectClass
	for _, d := range s.own {
		if d.class != nil {
			classes = append(classes, d.class)
		}
	}
	slices.SortFunc(classes, func(a, b *ObjectClass) int { return compareNames(a.CanonicalName(), b.CanonicalName()) })
	return classes
}

func compareNames(a, b string) int { return cmp.Compare(strings.ToLower(a), strings.ToLower(b)) }

// Allowed returns the names of the attributes that the class itself lists, with the
// spelling of their definitions.
func (s *Schema) Allowed(class *ObjectClass) []string {
	names := []string{}
	for _, name := range slices.Concat(class.Must, class.May) {
		names = append(names, s.GetAttributeType(name).CanonicalName())
	}
	return names
}
