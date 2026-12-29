package schema

import (
	"encoding/base64"
	"fmt"
	"maps"
	"reflect"
	"strings"
	"time"
	"unicode/utf8"
)

// The attributes that hold the definitions of an operator (RFC 4512, 4.2).
const (
	typesAttribute   = "attributeTypes"
	classesAttribute = "objectClasses"
)

// definition is an attribute type or an object class of an operator.
type definition struct {
	text  string
	at    *AttributeType
	class *ObjectClass
}

func (d definition) oid() string {
	if d.at != nil {
		return d.at.OID
	}
	return d.class.OID
}

func (d definition) names() []string {
	if d.at != nil {
		return d.at.Names
	}
	return d.class.Names
}

func (d definition) attribute() string {
	if d.at != nil {
		return typesAttribute
	}
	return classesAttribute
}

// line returns the definition as a line of LDIF.
func (d definition) line() string { return d.attribute() + ": " + d.text + "\n" }

// WithDefinitions returns the built-in schema with the definitions of an
// operator, which Merge has checked. Without definitions it is Default.
func WithDefinitions(own []byte) (*Schema, error) {
	definitions, err := readDefinitions(own)
	if err != nil {
		return nil, err
	}
	if len(definitions) == 0 {
		return Default(), nil
	}
	extended, err := Default().extend(definitions)
	if err != nil {
		return nil, err
	}
	extended.modified, _ = splitModified(own)
	return extended, nil
}

// CheckForm checks that the text is a schema file. Merge checks the rest, because
// a definition can name a stored one.
func CheckForm(text []byte) error {
	_, err := readDefinitions(text)
	return err
}

// Merge adds definitions to the stored ones and returns both with the time of the
// change. A definition that is already stored changes nothing. On an error
// nothing is added.
func Merge(stored, added []byte, now time.Time) ([]byte, error) {
	definitions, err := readDefinitions(stored)
	if err != nil {
		return nil, fmt.Errorf("the stored schema: %w", err)
	}
	more, err := readDefinitions(added)
	if err != nil {
		return nil, err
	}
	if more, err = notDefined(definitions, more); err != nil || len(more) == 0 {
		return stored, err
	}
	if _, err := Default().extend(append(definitions, more...)); err != nil {
		return nil, err
	}
	modified, text := splitModified(stored)
	merged := []byte(modifiedLine + nextModified(modified, now) + "\n" + text)
	for _, d := range more {
		merged = append(merged, d.line()...)
	}
	return merged, nil
}

// notDefined returns the added definitions that are not among the present ones.
// It refuses one that differs from a present one with the same OID.
func notDefined(present, added []definition) ([]definition, error) {
	known := make(map[string]definition)
	for _, d := range present {
		known[d.oid()] = d
	}
	var missing []definition
	for _, d := range added {
		same, exists := known[d.oid()]
		if !exists {
			known[d.oid()] = d
			missing = append(missing, d)
		} else if !reflect.DeepEqual(same.at, d.at) || !reflect.DeepEqual(same.class, d.class) {
			return nil, fmt.Errorf("%w: %s is already defined in another way", ErrDefinition, d.oid())
		}
	}
	return missing, nil
}

// extend returns a schema with the definitions of an operator. The receiver stays
// as it is.
func (s *Schema) extend(definitions []definition) (*Schema, error) {
	extended := &Schema{
		ObjectClasses:  maps.Clone(s.ObjectClasses),
		AttributeTypes: maps.Clone(s.AttributeTypes),
		Syntaxes:       s.Syntaxes,
		MatchingRules:  s.MatchingRules,
		own:            definitions,
	}
	taken := make(map[string]bool)
	var types []*AttributeType
	var classes []*ObjectClass
	for _, d := range definitions {
		if err := s.checkNames(d, taken); err != nil {
			return nil, err
		}
		if d.at != nil {
			types = append(types, d.at)
		} else {
			classes = append(classes, d.class)
		}
	}
	if err := extended.add(types, classes); err != nil {
		return nil, err
	}
	for _, at := range types {
		if err := extended.checkOwnType(at); err != nil {
			return nil, err
		}
	}
	return extended, nil
}

// checkNames checks that the OID and the names are new. Names of classes, types
// and matching rules are different, because an OID value can be any of them.
func (s *Schema) checkNames(d definition, taken map[string]bool) error {
	if len(d.names()) == 0 {
		return fmt.Errorf("%w: %s has no name", ErrDefinition, d.oid())
	}
	for i, name := range append([]string{d.oid()}, d.names()...) {
		if i > 0 && !isDescriptor(name) {
			return fmt.Errorf("%w: %s has the invalid name %q", ErrDefinition, d.oid(), name)
		}
		key := strings.ToLower(name)
		if taken[key] || s.GetAttributeType(key) != nil || s.GetObjectClass(key) != nil || s.GetMatchingRule(key) != nil || s.GetSyntax(key) != nil {
			return fmt.Errorf("%w: %s is already defined", ErrDefinition, name)
		}
		taken[key] = true
	}
	return nil
}

// checkOwnType refuses a type that the server would have to maintain or protect.
func (s *Schema) checkOwnType(at *AttributeType) error {
	if at.IsOperational() || at.NoUserMod || at.Collective {
		return fmt.Errorf("%w: %s must be a user attribute", ErrDefinition, at.CanonicalName())
	}
	for superior := s.GetAttributeType(at.Superior); superior != nil; superior = s.GetAttributeType(superior.Superior) {
		// Passwords have one attribute, which the server hashes and hides.
		if superior.IsOperational() || superior == s.GetAttributeType("userPassword") {
			return fmt.Errorf("%w: %s cannot inherit from %s", ErrDefinition, at.CanonicalName(), superior.CanonicalName())
		}
	}
	return nil
}

// readDefinitions reads a schema file in the form of LDIF (RFC 2849).
func readDefinitions(data []byte) ([]definition, error) {
	if !utf8.Valid(data) {
		return nil, fmt.Errorf("%w: the text is not UTF-8", ErrDefinition)
	}
	var definitions []definition
	for number, line := range unfold(string(data)) {
		if line == "" || line[0] == '#' {
			continue
		}
		d, err := readLine(line)
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", number, err)
		}
		if d != (definition{}) {
			definitions = append(definitions, d)
		}
	}
	return definitions, nil
}

// unfold gives each line with its number. A line that starts with a space
// continues the line before it.
func unfold(text string) func(yield func(int, string) bool) {
	return func(yield func(int, string) bool) {
		start, open := 0, ""
		number := 0
		for line := range strings.Lines(text) {
			number++
			line = strings.TrimRight(line, "\r\n")
			if more, folded := strings.CutPrefix(line, " "); folded && start > 0 {
				open += more
				continue
			}
			if start > 0 && !yield(start, open) {
				return
			}
			start, open = number, line
		}
		if start > 0 {
			yield(start, open)
		}
	}
}

// readLine reads one attribute. It returns no definition for the lines that only
// describe the entry around the definitions.
func readLine(line string) (definition, error) {
	name, value, found := strings.Cut(line, ":")
	if !found {
		return definition{}, fmt.Errorf("%w: %q is no attribute", ErrDefinition, line)
	}
	if encoded, isBase64 := strings.CutPrefix(value, ":"); isBase64 {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(encoded))
		if err != nil || !utf8.Valid(decoded) {
			return definition{}, fmt.Errorf("%w: %s has a wrong base64 value", ErrDefinition, name)
		}
		value = string(decoded)
	}
	d := definition{text: strings.Join(strings.Fields(value), " ")}
	var err error
	switch strings.ToLower(name) {
	case strings.ToLower(typesAttribute):
		d.at, err = parseAttributeType(d.text)
	case strings.ToLower(classesAttribute):
		d.class, err = parseObjectClass(d.text)
	case "version", "dn", "cn", "objectclass", "modifytimestamp":
		return definition{}, nil
	default:
		err = fmt.Errorf("%w: a schema file has no attribute %s", ErrDefinition, name)
	}
	return d, err
}
