package schema

import (
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"reflect"
	"slices"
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
	modified, _ := splitModified(own)
	if len(definitions) == 0 && modified == "" {
		return Default(), nil
	}
	extended, err := Default().extend(definitions)
	if err != nil {
		return nil, err
	}
	extended.modified = modified // Also when the last definition was removed.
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
	definitions, err := readStored(stored)
	if err != nil {
		return nil, err
	}
	more, err := readDefinitions(added)
	if err != nil {
		return nil, err
	}
	definitions, changed, err := combine(definitions, more)
	if err != nil || !changed {
		return stored, err
	}
	return store(stored, definitions, now)
}

func readStored(stored []byte) ([]definition, error) {
	definitions, err := readDefinitions(stored)
	if err != nil {
		return nil, fmt.Errorf("the stored schema: %w", err)
	}
	return definitions, nil
}

// store checks the definitions and returns the value that takes the place of the
// stored one.
func store(stored []byte, definitions []definition, now time.Time) ([]byte, error) {
	if _, err := Default().extend(definitions); err != nil {
		return nil, err
	}
	modified, _ := splitModified(stored)
	value := []byte(modifiedLine + nextModified(modified, now) + "\n")
	for _, d := range definitions {
		value = append(value, d.line()...)
	}
	return value, nil
}

// combine returns the present definitions with the added ones and tells if they
// differ from the present ones.
func combine(present, added []definition) (all []definition, changed bool, err error) {
	all = slices.Clone(present)
	for _, d := range added {
		i := slices.IndexFunc(all, func(known definition) bool { return known.oid() == d.oid() })
		if i < 0 {
			all, changed = append(all, d), true
			continue
		}
		both, more, err := all[i].combined(d)
		if err != nil {
			return nil, false, err
		}
		all[i], changed = both, changed || more
	}
	return all, changed, nil
}

// combined returns the definition for one that comes again. Only a class can get
// something new, the attributes of its MAY, because this breaks no entry.
func (d definition) combined(again definition) (both definition, changed bool, err error) {
	if !reflect.DeepEqual(d.withoutMay(), again.withoutMay()) {
		return d, false, fmt.Errorf("%w: %s is already defined in another way", ErrDefinition, d.oid())
	}
	if d.class == nil {
		return d, false, nil
	}
	may := slices.Clone(d.class.May)
	for _, name := range again.class.May {
		if !containsName(may, name) {
			may = append(may, name)
		}
	}
	if len(may) == len(d.class.May) {
		return d, false, nil
	}
	both, err = d.withLists(d.class.Must, may)
	return both, true, err
}

// withoutMay returns what cannot change of a definition.
func (d definition) withoutMay() definition {
	if d.class == nil {
		return definition{at: d.at}
	}
	class := *d.class
	class.May = nil
	return definition{class: &class}
}

func containsName(names []string, name string) bool {
	return slices.ContainsFunc(names, func(known string) bool { return strings.EqualFold(known, name) })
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
	if err != nil && !errors.Is(err, ErrDefinition) {
		err = fmt.Errorf("%w: %w", ErrDefinition, err)
	}
	return d, err
}
