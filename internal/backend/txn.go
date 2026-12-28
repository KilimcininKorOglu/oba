package backend

import (
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
)

// view runs fn in a read transaction. Errors of fn are returned unchanged.
func (b *ObaBackend) view(fn func(txn any) error) error {
	txn, err := b.engine.Begin()
	if err != nil {
		return wrapStorageError(err)
	}
	return storage.Abort(b.engine, txn, fn(txn))
}

// update runs fn in a write transaction and commits it when fn succeeds.
// Errors of fn are returned unchanged.
func (b *ObaBackend) update(fn func(txn any) error) error {
	txn, err := b.engine.Begin()
	if err != nil {
		return wrapStorageError(err)
	}
	if err := fn(txn); err != nil {
		return storage.Abort(b.engine, txn, err)
	}
	return wrapStorageError(b.engine.Commit(txn))
}

// put stores entry in its own transaction, through Raft in cluster mode.
func (b *ObaBackend) put(entry *storage.Entry) error {
	if b.clusterWriter != nil {
		return wrapStorageError(b.clusterWriter.Put(entry))
	}
	return b.update(func(txn any) error {
		return wrapStorageError(b.engine.Put(txn, entry))
	})
}

// checkAbsent returns ErrEntryExists when dn exists.
func (b *ObaBackend) checkAbsent(txn any, dn string) error {
	if _, err := b.engine.Get(txn, dn); err == nil {
		return ErrEntryExists
	}
	return nil
}

// checkParent returns ErrNoParent when dn is no root entry and its parent does
// not exist.
func (b *ObaBackend) checkParent(txn any, dn string) error {
	parentDN, err := radix.GetParentDN(dn)
	if err != nil {
		return ErrInvalidDN
	}
	if parentDN == "" {
		return nil
	}
	if _, err := b.engine.Get(txn, parentDN); err != nil {
		return ErrNoParent
	}
	return nil
}

// checkDeletable returns an error when dn does not exist or has children.
func (b *ObaBackend) checkDeletable(txn any, dn string) error {
	if _, err := b.engine.Get(txn, dn); err != nil {
		return ErrEntryNotFound
	}
	hasChildren, err := b.engine.HasChildren(txn, dn)
	if err != nil {
		return wrapStorageError(err)
	}
	if hasChildren {
		return ErrNotAllowedOnNonLeaf
	}
	return nil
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
		if len(mod.Values) == 0 {
			entry.DeleteAttribute(name)
		}
		for _, value := range mod.Values {
			if isPasswordAttribute(name) {
				deletePassword(entry, name, value)
			} else {
				entry.DeleteAttributeValue(name, value)
			}
		}
	case ModReplace:
		if len(mod.Values) == 0 {
			entry.DeleteAttribute(name)
			return
		}
		entry.SetAttribute(name, mod.Values...)
	}
}
