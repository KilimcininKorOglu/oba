package backend

import (
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/replica"
)

// Delete removes an entry from the directory.
func (b *ObaBackend) Delete(dn string) error {
	name, err := writtenDN(dn)
	if err != nil {
		return err
	}
	return b.write(name, func() (replica.Operation, error) { return replica.Delete{DN: name}, nil })
}

// Modify modifies an existing entry.
// This is a convenience method that calls ModifyWithBindDN with an empty bindDN.
func (b *ObaBackend) Modify(dn string, changes []Modification) error {
	return b.ModifyWithBindDN(dn, changes, "")
}

// ModifyWithBindDN modifies an existing entry with operational attributes.
// The bindDN is used to set modifiersName.
func (b *ObaBackend) ModifyWithBindDN(dn string, changes []Modification, bindDN string) error {
	name, err := writtenDN(dn)
	if err != nil {
		return err
	}
	if len(changes) == 0 {
		return nil
	}
	changes, err = b.protectChanges(changes, bindDN)
	if err != nil {
		return err
	}
	return b.modifyEntry(name, func(entry *Entry) error {
		for _, mod := range changes {
			applyModification(entry, mod)
		}
		SetOperationalAttrs(entry, OpModify, bindDN)
		return b.checkEntry(entry)
	})
}

// modifyEntry stores what change makes of an entry. An error of change leaves
// the entry as it was.
func (b *ObaBackend) modifyEntry(name string, change func(entry *Entry) error) error {
	return b.write(name, func() (replica.Operation, error) {
		entry, err := b.getEntry(name)
		if err != nil {
			return nil, err
		}
		if err := change(entry); err != nil {
			return nil, err
		}
		return replica.Modify{Entry: convertToStorageEntry(entry)}, nil
	})
}

// checkEntry enforces the OU placement rules and, when a schema is set, the
// schema.
func (b *ObaBackend) checkEntry(entry *Entry) error {
	if err := validateEntryPlacement(entry); err != nil {
		return err
	}
	return b.validateEntry(entry)
}

// applyModification applies one modification to entry. A delete or replace
// without values removes the whole attribute.
func applyModification(entry *Entry, mod Modification) {
	name := strings.ToLower(mod.Attribute)

	switch mod.Type {
	case ModAdd:
		for _, value := range mod.Values {
			entry.AddAttributeValue(name, value)
		}
	case ModDelete:
		deleteValues(entry, name, mod.Values)
	case ModReplace:
		if len(mod.Values) == 0 {
			entry.DeleteAttribute(name)
			return
		}
		entry.SetAttribute(name, mod.Values...)
	}
}

func deleteValues(entry *Entry, name string, values []string) {
	if len(values) == 0 {
		entry.DeleteAttribute(name)
	}
	for _, value := range values {
		if isPasswordAttribute(name) {
			deletePassword(entry, name, value)
		} else {
			entry.DeleteAttributeValue(name, value)
		}
	}
}
