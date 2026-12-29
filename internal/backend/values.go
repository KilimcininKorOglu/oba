package backend

import (
	"errors"
	"fmt"
	"maps"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

var (
	// ErrNoSuchAttribute is returned when the entry does not have the attribute
	// or the value that a request names.
	ErrNoSuchAttribute = errors.New("backend: no such attribute or value")
	// ErrValueExists is returned when an attribute would hold a value twice.
	ErrValueExists = errors.New("backend: the value already exists")
	// ErrReadOnlyAttribute is returned when a client gives an attribute that only
	// the server sets.
	ErrReadOnlyAttribute = errors.New("backend: only the server sets the attribute")
	// ErrNoEqualityRule is returned when a request compares the values of an
	// attribute that has no equality rule, or one that the server does not have.
	ErrNoEqualityRule = errors.New("backend: the values of the attribute cannot be compared")
	// ErrInvalidValue is returned when a value does not have the syntax of its
	// attribute.
	ErrInvalidValue = errors.New("backend: the value has a wrong syntax")
)

// checkWritable refuses the attributes that the schema marks with
// NO-USER-MODIFICATION (RFC 4512, 4.1.2).
func (b *ObaBackend) checkWritable(names ...string) error {
	for _, name := range names {
		base, _, _ := strings.Cut(name, ";")
		if at := b.attributeTypes().GetAttributeType(base); at != nil && at.IsReadOnly() {
			return fmt.Errorf("%w: %s", ErrReadOnlyAttribute, name)
		}
	}
	return nil
}

func (b *ObaBackend) attributeTypes() *schema.Schema {
	if b.schema != nil {
		return b.schema
	}
	return schema.Default()
}

// typeOf returns the type of a stored attribute, or nil when the schema does not
// know it.
func (b *ObaBackend) typeOf(attribute string) *schema.AttributeType {
	base, _, _ := strings.Cut(attribute, ";")
	return b.attributeTypes().GetAttributeType(base)
}

// valueKeys returns the function that gives equal values of the attribute the
// same key, by the equality rule of its type. Values that the rule cannot compare
// are equal only when all bytes are, so that no change touches another value.
func (b *ObaBackend) valueKeys(attribute string) func(value string) string {
	comparison, found := b.attributeTypes().Equality(b.typeOf(attribute))
	return func(value string) string {
		if found {
			if prepared, valid := comparison.Value([]byte(value)); valid {
				return "form " + prepared
			}
		}
		return "bytes " + value
	}
}

// checkComparable refuses a change of single values when the attribute has no
// equality rule (RFC 4512, 2.5.1).
func (b *ObaBackend) checkComparable(name string) error {
	if b.attributeTypes().HasEquality(b.typeOf(name)) {
		return nil
	}
	return fmt.Errorf("%w: %s", ErrNoEqualityRule, name)
}

// addValues adds the values to the attribute. RFC 4512, 2.2: no two values of an
// attribute are equal.
func (b *ObaBackend) addValues(entry *Entry, name string, values []string) error {
	key := b.valueKeys(name)
	known := make(map[string]bool)
	for _, value := range entry.GetAttribute(name) {
		known[key(value)] = true
	}
	for _, value := range values {
		if known[key(value)] {
			return fmt.Errorf("%w: %s", ErrValueExists, name)
		}
		known[key(value)] = true
		entry.AddAttributeValue(name, value)
	}
	return nil
}

// deleteValues removes the values, or the whole attribute when there are none.
func (b *ObaBackend) deleteValues(entry *Entry, name string, values []string) error {
	missing := fmt.Errorf("%w: %s", ErrNoSuchAttribute, name)
	if !entry.HasAttribute(name) {
		return missing
	}
	if len(values) == 0 {
		entry.DeleteAttribute(name)
		return nil
	}
	if err := b.checkComparable(name); err != nil {
		return err
	}
	if !isPasswordAttribute(name) {
		if !b.removeValues(entry, name, values) {
			return missing
		}
		return nil
	}
	for _, value := range values {
		if !deletePassword(entry, name, value) {
			return missing
		}
	}
	return nil
}

// removeValues removes the values and tells if the entry had all of them.
func (b *ObaBackend) removeValues(entry *Entry, name string, values []string) bool {
	key := b.valueKeys(name)
	missing := make(map[string]bool)
	for _, value := range values {
		missing[key(value)] = true
	}
	named := maps.Clone(missing)

	var kept []string
	for _, value := range entry.GetAttribute(name) {
		if delete(missing, key(value)); !named[key(value)] {
			kept = append(kept, value)
		}
	}
	if entry.SetAttribute(name, kept...); len(kept) == 0 {
		entry.DeleteAttribute(name)
	}
	return len(missing) == 0
}
