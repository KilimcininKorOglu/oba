package backend

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// ErrUndefinedAttribute is returned when a request names an attribute that the
// schema does not know, or an option that the server does not know.
var ErrUndefinedAttribute = errors.New("backend: undefined attribute type")

// storedName returns the name under which the database keeps the attribute.
func (b *ObaBackend) storedName(name string) (string, error) {
	description, known := b.attributeTypes().Describe(name)
	if !known || description.IsRange() {
		return "", fmt.Errorf("%w: %s", ErrUndefinedAttribute, name)
	}
	return description.Key(), nil
}

// resolveNames replaces the attribute names of a request with the stored ones.
// The rights and all rules then see one name for each attribute.
func (b *ObaBackend) resolveNames(r *request) error {
	if r.Entry != nil {
		attributes := make(map[string][]string, len(r.Entry.Attributes))
		for _, name := range slices.Sorted(maps.Keys(r.Entry.Attributes)) {
			stored, err := b.storedName(name)
			if err != nil {
				return err
			}
			attributes[stored] = append(attributes[stored], r.Entry.Attributes[name]...)
		}
		r.Entry.Attributes = attributes
	}
	for i, change := range r.Changes {
		stored, err := b.storedName(change.Attribute)
		if err != nil {
			return err
		}
		r.Changes[i].Attribute = stored
	}
	return nil
}

// ruleNames returns the names by which an access rule can name the attribute.
func (b *ObaBackend) ruleNames(name string) []string {
	if description, known := b.attributeTypes().Describe(name); known {
		return description.Type.AllNames()
	}
	return []string{name}
}

// indexFilter returns the filter for the indexes. An index holds the values of
// one type with all its options, but not those of its subtypes. So an item gets
// the plain name of its type, or no name when no index can answer it.
func (b *ObaBackend) indexFilter(f *filter.Filter) *filter.Filter {
	if f == nil {
		return nil
	}
	indexed := *f
	indexed.Attribute = b.indexName(f.Attribute)
	if f.Substring != nil {
		substring := *f.Substring
		substring.Attribute = b.indexName(substring.Attribute)
		indexed.Substring = &substring
	}
	indexed.Child = b.indexFilter(f.Child)
	indexed.Children = make([]*filter.Filter, len(f.Children))
	for i, child := range f.Children {
		indexed.Children[i] = b.indexFilter(child)
	}
	return &indexed
}

func (b *ObaBackend) indexName(name string) string {
	description, known := b.attributeTypes().Describe(name)
	if !known || b.attributeTypes().HasSubtypes(description.Type) {
		return ""
	}
	key := schema.Description{Type: description.Type}.Key()
	if _, computed := computedAttributes("")[key]; computed {
		return "" // No entry stores it.
	}
	return key
}

// Attribute is an attribute of an entry as a client gets it.
type Attribute struct {
	Name   string // In the spelling of the schema, such as "givenName"
	Values []string
}

// Selection tells which attributes of an entry a client asked for (RFC 4511,
// 4.5.1.8).
type Selection struct {
	schema         *schema.Schema
	allUser        bool // "*" or no list at all
	allOperational bool // "+" (RFC 3673)
	wanted         []schema.Description
}

// Select returns the selection for the attribute list of a request. A name that
// the server does not know selects nothing. "1.1" is such a name, so a list with
// it alone selects no attribute.
func (b *ObaBackend) Select(requested ...string) *Selection {
	s := &Selection{schema: b.attributeTypes(), allUser: len(requested) == 0}
	for _, name := range requested {
		switch name {
		case "*":
			s.allUser = true
		case "+":
			s.allOperational = true
		default:
			s.add(name)
		}
	}
	return s
}

// add selects an attribute, or all attributes of the class after "@" (RFC 4529).
func (s *Selection) add(name string) {
	if class, isClass := strings.CutPrefix(name, "@"); isClass {
		for _, attributeType := range s.schema.ClassAttributes(class) {
			s.wanted = append(s.wanted, schema.Description{Type: attributeType})
		}
		return
	}
	if description, known := s.schema.Describe(name); known {
		s.wanted = append(s.wanted, description)
	}
}

// Matches tells if a filter matches an entry that is not in the directory, such as
// the root DSE. It checks no rights. A nil filter matches every entry.
func (b *ObaBackend) Matches(entry *Entry, f *filter.Filter) bool {
	if f == nil {
		return true
	}
	searchable := filter.NewEntry(entry.DN)
	for name, values := range entry.Attributes {
		searchable.SetStringAttribute(name, values...)
	}
	return filter.NewEvaluator(b.attributeTypes()).Evaluate(f, searchable)
}

// Of returns the selected attributes of an entry, ordered by name.
func (s *Selection) Of(entry *Entry) []Attribute {
	var selected []Attribute
	for _, name := range slices.Sorted(maps.Keys(entry.Attributes)) {
		description, known := s.schema.Describe(name)
		if !s.wants(description, known) {
			continue
		}
		attribute := Attribute{Name: name, Values: entry.Attributes[name]}
		if known {
			attribute.Name = description.String()
		}
		selected = append(selected, attribute)
	}
	return selected
}

// keep returns the entry with only the selected attributes.
func (s *Selection) keep(entry *Entry) *Entry {
	kept := NewEntry(entry.DN)
	for name, values := range entry.Attributes {
		if description, known := s.schema.Describe(name); s.wants(description, known) {
			kept.Attributes[name] = values
		}
	}
	return kept
}

// wants is selects for an attribute that the schema may not know.
func (s *Selection) wants(description schema.Description, known bool) bool {
	if !known {
		return s.allUser
	}
	return s.selects(description)
}

func (s *Selection) selects(description schema.Description) bool {
	if description.Type.IsOperational() && s.allOperational || !description.Type.IsOperational() && s.allUser {
		return true
	}
	return slices.ContainsFunc(s.wanted, func(wanted schema.Description) bool {
		return s.schema.Covers(wanted, description)
	})
}
