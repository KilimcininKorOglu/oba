package backend

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
)

// ErrNotAllowedOnRDN is returned when a change would remove a value that names
// the entry.
var ErrNotAllowedOnRDN = errors.New("backend: the value names the entry, only a rename can remove it")

// namingValues returns the attribute values that name the entry dn, with the
// stored names of the attributes. RFC 4514, 3: a name has no options.
func (b *ObaBackend) namingValues(dn string) ([]radix.AttributeValue, error) {
	rdn, err := radix.GetRDN(dn)
	if err != nil {
		return nil, ErrInvalidDN
	}
	values, err := radix.ParseRDN(rdn)
	if err != nil {
		return nil, ErrInvalidDN
	}
	for i, value := range values {
		if strings.Contains(value.Type, ";") {
			return nil, ErrInvalidDN
		}
		if values[i].Type, err = b.storedName(value.Type); err != nil {
			return nil, err
		}
	}
	return values, nil
}

// sameName tells if both values give the same name in the database.
func sameName(a, b string) bool {
	return nameKey(a) == nameKey(b)
}

// nameKey returns a naming value as the database keeps it in a DN: in lowercase,
// whatever the type of the attribute is.
func nameKey(value string) string {
	return strings.ToLower(strings.TrimSpace(value))
}

// holds tells if the entry has the value.
func holds(entry *Entry, value radix.AttributeValue) bool {
	return slices.ContainsFunc(entry.GetAttribute(value.Type), func(stored string) bool {
		return sameName(stored, value.Value)
	})
}

// addNaming adds the naming values that the entry does not have yet.
func addNaming(entry *Entry, values []radix.AttributeValue) error {
	for _, value := range values {
		if isPasswordAttribute(value.Type) {
			return fmt.Errorf("%w: everyone can read it in the name of the entry", ErrPasswordRefused)
		}
		if !holds(entry, value) {
			entry.AddAttributeValue(value.Type, value.Value)
		}
	}
	return nil
}

// completeEntry returns the entry with the attributes that its name gives.
// RFC 4511, 4.7: a client does not have to send them. A name that comes in two
// spellings is one attribute.
func (b *ObaBackend) completeEntry(entry *Entry) (*Entry, error) {
	complete := NewEntry(entry.DN)
	for _, name := range slices.Sorted(maps.Keys(entry.Attributes)) {
		if err := b.addValues(complete, name, entry.Attributes[name]); err != nil {
			return nil, err
		}
	}
	values, err := b.namingValues(entry.DN)
	if err != nil {
		return nil, err
	}
	return complete, addNaming(complete, values)
}

// rename gives the entry its new DN and the values that name it. RFC 4511, 4.9:
// deleteoldrdn removes the values of the old name, and those of the new name join
// the entry after it, so a value of both names stays.
func (b *ObaBackend) rename(entry *Entry, newDN string, req *ModifyDNRequest) error {
	// The database keeps names in lowercase. The value stays as the client wrote it.
	added, err := b.namingValues(req.NewRDN)
	if err != nil {
		return err
	}
	removed, err := b.namingValues(entry.DN)
	if err != nil {
		return err
	}
	if req.DeleteOldRDN {
		for _, old := range removed {
			removeNaming(entry, old)
		}
	}
	entry.DN = newDN
	return addNaming(entry, added)
}

func removeNaming(entry *Entry, old radix.AttributeValue) {
	for _, stored := range slices.Clone(entry.GetAttribute(old.Type)) {
		if sameName(stored, old.Value) {
			entry.DeleteAttributeValue(old.Type, stored)
		}
	}
}

// checkNaming reports a naming value that before has and after does not.
func (b *ObaBackend) checkNaming(before, after *Entry) error {
	values, err := b.namingValues(before.DN)
	if err != nil {
		return err
	}
	for _, value := range values {
		if holds(before, value) && !holds(after, value) {
			return fmt.Errorf("%w: %s", ErrNotAllowedOnRDN, value.Type)
		}
	}
	return nil
}
