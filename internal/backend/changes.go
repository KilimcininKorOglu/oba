package backend

import (
	"context"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/replica"
)

// Delete removes an entry from the directory.
func (b *ObaBackend) Delete(dn string) error {
	return b.submit(context.Background(), request{Action: deleteAction, Own: true, DN: dn})
}

func (b *ObaBackend) delete(ctx context.Context, w replica.Writer, dn string) error {
	name, err := writtenDN(dn)
	if err != nil {
		return err
	}
	return write(ctx, w, name, func() (replica.Operation, error) { return replica.Delete{DN: name}, nil })
}

// Modify modifies an existing entry.
// This is a convenience method that calls ModifyWithBindDN with an empty bindDN.
func (b *ObaBackend) Modify(dn string, changes []Modification) error {
	return b.ModifyWithBindDN(dn, changes, "")
}

// ModifyWithBindDN modifies an existing entry with operational attributes.
// The bindDN is used to set modifiersName.
func (b *ObaBackend) ModifyWithBindDN(dn string, changes []Modification, bindDN string) error {
	return b.submit(context.Background(), request{Action: modifyAction, Own: true, DN: dn, Changes: changes, User: bindDN})
}

func (b *ObaBackend) modify(ctx context.Context, w replica.Writer, dn string, changes []Modification, bindDN string) error {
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
	return b.modifyEntry(ctx, w, name, func(entry *Entry) error { return b.change(entry, changes, bindDN) })
}

// change makes the changes of the user bindDN to an entry and checks the result.
func (b *ObaBackend) change(entry *Entry, changes []Modification, bindDN string) error {
	if err := b.applyChanges(entry, changes); err != nil {
		return err
	}
	SetOperationalAttrs(entry, OpModify, bindDN)
	return b.checkEntry(entry)
}

// modifyEntry stores what change makes of an entry. An error of change leaves
// the entry as it was.
func (b *ObaBackend) modifyEntry(ctx context.Context, w replica.Writer, name string, change func(entry *Entry) error) error {
	return write(ctx, w, name, func() (replica.Operation, error) {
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

// applyChanges applies the changes in their order. RFC 4511, 4.6: only the entry
// after all of them must keep its naming values.
func (b *ObaBackend) applyChanges(entry *Entry, changes []Modification) error {
	before := entry.Clone()
	for _, change := range changes {
		if err := b.applyModification(entry, change); err != nil {
			return err
		}
	}
	return b.checkNaming(before, entry)
}

// applyModification applies one modification to entry. A replace without values
// removes the attribute and, unlike a delete, allows that it is missing.
func (b *ObaBackend) applyModification(entry *Entry, mod Modification) error {
	switch mod.Type {
	case ModAdd:
		if entry.HasAttribute(mod.Attribute) {
			if err := b.checkComparable(mod.Attribute); err != nil {
				return err
			}
		}
		return b.addValues(entry, mod.Attribute, mod.Values)
	case ModDelete:
		return b.deleteValues(entry, mod.Attribute, mod.Values)
	case ModReplace:
		entry.DeleteAttribute(mod.Attribute)
		return b.addValues(entry, mod.Attribute, mod.Values)
	}
	return fmt.Errorf("unknown modification type %d", mod.Type)
}
