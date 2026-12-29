package backend

import (
	"errors"
	"fmt"
	"maps"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/schema"
)

// ErrNotAllowedOnRDN is returned when a change would remove a value that names
// the entry.
var ErrNotAllowedOnRDN = errors.New("backend: the value names the entry, only a rename can remove it")

// holds tells if the entry has the value that names it.
func (b *ObaBackend) holds(entry *Entry, value schema.NameValue) bool {
	return b.hasValue(entry, value.Type, value.Value)
}

// addNaming adds the values that name the entry and that it does not have yet.
func (b *ObaBackend) addNaming(entry *Entry, name schema.DN) error {
	for _, value := range name.Name().Values {
		if isPasswordAttribute(value.Type) {
			return fmt.Errorf("%w: everyone can read it in the name of the entry", ErrPasswordRefused)
		}
		if !b.holds(entry, value) {
			entry.AddAttributeValue(value.Type, value.Value)
		}
	}
	return nil
}

// completeEntry returns the entry with the attributes that its name gives.
// RFC 4511, 4.7: a client does not have to send them. An attribute that comes in
// two spellings is one attribute.
func (b *ObaBackend) completeEntry(entry *Entry, name schema.DN) (*Entry, error) {
	complete := NewEntry(name.String())
	for _, attribute := range slices.Sorted(maps.Keys(entry.Attributes)) {
		if err := b.addValues(complete, attribute, entry.Attributes[attribute]); err != nil {
			return nil, err
		}
	}
	return complete, b.addNaming(complete, name)
}

// rename gives the entry its new DN and the values that name it. RFC 4511, 4.9:
// deleteoldrdn removes the values of the old name, and those of the new name join
// the entry after it, so a value of both names stays.
func (b *ObaBackend) rename(entry *Entry, to schema.DN, deleteOld bool) error {
	from, err := b.entryName(entry.DN)
	if err != nil {
		return err
	}
	if deleteOld {
		for _, old := range from.Name().Values {
			b.removeNaming(entry, old)
		}
	}
	entry.DN = to.String()
	return b.addNaming(entry, to)
}

func (b *ObaBackend) removeNaming(entry *Entry, old schema.NameValue) {
	equal := b.equalTo(old.Type, old.Value)
	for _, stored := range slices.Clone(entry.GetAttribute(old.Type)) {
		if equal(stored) {
			entry.DeleteAttributeValue(old.Type, stored)
		}
	}
}

// checkNaming reports a naming value that before has and after does not.
func (b *ObaBackend) checkNaming(before, after *Entry) error {
	name, err := b.entryName(before.DN)
	if err != nil {
		return err
	}
	for _, value := range name.Name().Values {
		if b.holds(before, value) && !b.holds(after, value) {
			return fmt.Errorf("%w: %s", ErrNotAllowedOnRDN, value.Type)
		}
	}
	return nil
}
