package backend

import (
	"context"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// Delete removes an entry from the directory.
func (b *ObaBackend) Delete(dn string) error {
	return b.submit(context.Background(), request{Action: deleteAction, Own: true, DN: dn})
}

// delete removes an entry and the links to it for the user bindDN.
func (s *Session) delete(ctx context.Context, w replica.Writer, dn, bindDN string) error {
	name, err := s.backend.entryName(dn)
	if err != nil {
		return err
	}
	return backendError(w.WriteTree(ctx, func() (replica.Operation, error) {
		stored, err := s.backend.getStored(name.Key())
		if err != nil {
			return nil, err
		}
		if err := s.begin(stored); err != nil {
			return nil, err
		}
		linked, err := s.backend.linksTo([]schema.DN{name}, func(link schema.DN) (string, bool) {
			return "", link.Key() == name.Key()
		})
		if err != nil {
			return nil, err
		}
		delete(linked, name.Key()) // It goes with its own links.
		operation, err := s.withLinks(replica.Delete{DN: dn}, linked, bindDN)
		if err != nil {
			return nil, err
		}
		return s.finish(operation, nil)
	}))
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

func (s *Session) modify(ctx context.Context, w replica.Writer, dn string, changes []Modification, bindDN string) error {
	name, err := s.backend.entryName(dn)
	if err != nil {
		return err
	}
	passwords := s.backend.policedPasswords(changes, bindDN)
	if changes, err = s.backend.protectChanges(changes, bindDN); err != nil {
		return err
	}
	if err := passwords.prepare(s.backend, name.Key()); err != nil {
		return err
	}
	return write(ctx, w, name.Key(), func() (replica.Operation, error) {
		stored, err := s.backend.getStored(name.Key())
		if err != nil {
			return nil, err
		}
		return s.modified(stored, changes, passwords, bindDN)
	})
}

// modified returns the operation that makes the changes to the stored entry.
func (s *Session) modified(stored *storage.Entry, changes []Modification, passwords newPasswords, bindDN string) (replica.Operation, error) {
	if err := s.begin(stored); err != nil {
		return nil, err
	}
	if len(changes) == 0 {
		return s.finishUnchanged(stored)
	}
	entry := convertFromStorageEntry(stored)
	used := s.backend.usedPasswords(entry)
	if err := s.backend.change(entry, changes, bindDN); err != nil {
		return nil, err
	}
	if err := passwords.checkReuse(used); err != nil {
		return nil, err
	}
	after := convertToStorageEntry(entry)
	return s.finish(replica.Modify{Entry: after}, after)
}

// finishUnchanged ends a modify without changes. Only the copies need a place in
// the log.
func (s *Session) finishUnchanged(stored *storage.Entry) (replica.Operation, error) {
	if !s.extras.Before.Wanted && !s.extras.After.Wanted {
		return nil, errUnchanged
	}
	return s.finish(replica.Batch{}, stored)
}

// change makes the changes of the user bindDN to an entry and checks the result.
func (b *ObaBackend) change(entry *Entry, changes []Modification, bindDN string) error {
	before := passwordsOf(entry)
	if err := b.applyChanges(entry, changes); err != nil {
		return err
	}
	b.notePasswordChange(before, entry)
	SetOperationalAttrs(entry, OpModify, bindDN)
	return b.checkEntry(entry)
}

// modifyEntry stores what change makes of an entry. An error of change leaves
// the entry as it was.
func (b *ObaBackend) modifyEntry(ctx context.Context, w replica.Writer, key schema.Key, change func(entry *Entry) error) error {
	return write(ctx, w, key, func() (replica.Operation, error) {
		stored, err := b.getStored(key)
		if err != nil {
			return nil, err
		}
		entry := convertFromStorageEntry(stored)
		if err := change(entry); err != nil {
			return nil, err
		}
		return replica.Modify{Entry: convertToStorageEntry(entry)}, nil
	})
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
	case ModIncrement:
		return b.incrementValues(entry, mod.Attribute, mod.Values)
	}
	return fmt.Errorf("unknown modification type %d", mod.Type)
}
