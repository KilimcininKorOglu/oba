package schema

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// Errors of a removal.
var (
	ErrNoOwnDefinition = errors.New("schema: there is no own definition with the OID")
	ErrInUse           = errors.New("schema: the definition is in use")
)

// Remove returns the stored definitions without the one with the OID. An attribute
// type also leaves the lists of the own classes. The caller checks that no entry
// needs the definition.
func Remove(stored []byte, oid string, now time.Time) ([]byte, error) {
	definitions, err := readStored(stored)
	if err != nil {
		return nil, err
	}
	i := slices.IndexFunc(definitions, func(d definition) bool { return d.oid() == oid })
	if i < 0 {
		return nil, fmt.Errorf("%w %q", ErrNoOwnDefinition, oid)
	}
	removed := definitions[i]
	definitions = slices.Delete(definitions, i, i+1)
	if removed.at != nil {
		if err := leaveClasses(definitions, append(removed.names(), oid)); err != nil {
			return nil, err
		}
	}
	value, err := store(stored, definitions, now)
	if err != nil { // The others were right with it, so one of them needs it.
		return nil, fmt.Errorf("%w: %w", ErrInUse, err)
	}
	return value, nil
}

// leaveClasses removes the names of an attribute type from the classes.
func leaveClasses(definitions []definition, names []string) error {
	isRemoved := func(name string) bool { return containsName(names, name) }
	for i, d := range definitions {
		if d.class == nil || !slices.ContainsFunc(slices.Concat(d.class.Must, d.class.May), isRemoved) {
			continue
		}
		must := slices.DeleteFunc(slices.Clone(d.class.Must), isRemoved)
		may := slices.DeleteFunc(slices.Clone(d.class.May), isRemoved)
		var err error
		if definitions[i], err = d.withLists(must, may); err != nil {
			return err
		}
	}
	return nil
}

// withLists returns the class with other attributes. All other words of its text stay,
// also the extensions, which the server does not read.
func (d definition) withLists(must, may []string) (definition, error) {
	tokens, err := tokenize(strings.TrimSpace(d.text[1 : len(d.text)-1]))
	if err != nil {
		return definition{}, err
	}
	words := []string{"(", tokens[0]}
	var extensions []string
	for i := 1; i < len(tokens); i++ {
		word := strings.ToUpper(tokens[i])
		switch {
		case word == "MUST" || word == "MAY":
			i++
		case strings.HasPrefix(word, "X-"):
			extensions = append(extensions, word, group(tokens[i+1]))
			i++
		case word == "NAME" || word == "DESC" || word == "SUP":
			words = append(words, word, group(tokens[i+1]))
			i++
		default:
			words = append(words, word)
		}
	}
	words = append(words, attributeList("MUST", must)...)
	words = append(words, attributeList("MAY", may)...)
	words = append(append(words, extensions...), ")")
	return readLine(classesAttribute + ": " + strings.Join(words, " "))
}

// group returns the value of a word, in parentheses when it is a list.
func group(value string) string {
	value = strings.TrimSpace(value)
	if strings.HasPrefix(value, "'") && strings.Count(value, "'") == 2 || !strings.ContainsAny(value, " $") {
		return value
	}
	return "( " + value + " )"
}

func attributeList(word string, names []string) []string {
	if len(names) == 0 {
		return nil
	}
	return []string{word, "(", strings.Join(names, " $ "), ")"}
}

// Needs tells if an entry with the attributes is valid in this schema, but not
// without the definitions that the other schema lacks.
func (s *Schema) Needs(without *Schema, attributes map[string][][]byte) bool {
	for name, values := range attributes {
		present, known := s.Describe(name)
		if !known {
			continue
		}
		if _, stays := without.Describe(name); !stays {
			return true
		}
		if slices.ContainsFunc(values, func(value []byte) bool {
			return !without.HasSyntax(present.Type, value) && s.HasSyntax(present.Type, value)
		}) {
			return true
		}
	}
	return false
}

// OwnDefinitions returns the texts of the own definitions by their attribute, such as
// attributeTypes.
func (s *Schema) OwnDefinitions() map[string][]string {
	texts := make(map[string][]string)
	for _, d := range s.own {
		texts[d.attribute()] = append(texts[d.attribute()], d.text)
	}
	return texts
}
