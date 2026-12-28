package backend

import (
	"errors"
	"fmt"
	"maps"
	"strings"
	"sync"
	"unicode/utf8"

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

// standardTypes describes the attributes of the standards.
var standardTypes = sync.OnceValue(schema.LoadDefaultSchema)

func (b *ObaBackend) attributeTypes() *schema.Schema {
	if b.schema != nil {
		return b.schema
	}
	return standardTypes()
}

// valueKeys returns the function that gives equal values of the attribute the
// same key, by the equality rule of its type. The values of an unknown attribute
// are equal only when all bytes are, so that no change touches another value.
func (b *ObaBackend) valueKeys(attribute string) func(value string) string {
	base, _, _ := strings.Cut(attribute, ";")
	switch b.attributeTypes().GetEffectiveEqualityMatch(base) {
	case "caseIgnoreMatch", "caseIgnoreIA5Match", "caseIgnoreListMatch", "objectIdentifierMatch", "booleanMatch", "UUIDMatch":
		return foldText
	case "telephoneNumberMatch", "numericStringMatch":
		return func(value string) string {
			return foldText(strings.NewReplacer(" ", "", "-", "").Replace(value))
		}
	case "distinguishedNameMatch", "uniqueMemberMatch":
		return normalizeDN
	}
	return func(value string) string { return value }
}

// foldText returns the text without the differences in case and in spaces that
// RFC 4518 calls insignificant. Data that is no text stays as it is.
func foldText(value string) string {
	if !utf8.ValidString(value) {
		return value
	}
	// RFC 3454, B.2 keeps the dot of this letter. ToLower drops it, and two
	// different Turkish words would be equal.
	value = strings.ReplaceAll(value, "\u0130", "i\u0307")
	return strings.ToLower(strings.Join(strings.Fields(value), " "))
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
