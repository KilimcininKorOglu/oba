package backend

import (
	"github.com/KilimcininKorOglu/oba/internal/server"
)

// ModifyEntry modifies an existing entry with proper validation.
// This method provides additional validation and error handling beyond the basic Modify method.
// Returns ErrEntryNotFound if the entry does not exist.
// Returns ErrInvalidEntry if the modifications would result in an invalid entry.
func (b *ObaBackend) ModifyEntry(dn string, changes []server.Modification) error {
	if dn == "" {
		return ErrInvalidDN
	}

	if len(changes) == 0 {
		return nil
	}

	normalizedDN := normalizeDN(dn)

	return b.update(func(txn any) error {
		storageEntry, err := b.engine.Get(txn, normalizedDN)
		if err != nil {
			return ErrEntryNotFound
		}

		entry := convertFromStorageEntry(storageEntry)
		for _, mod := range changes {
			// Both packages number the modification types as RFC 4511 does.
			applyModification(entry, Modification{
				Type:      ModificationType(mod.Type),
				Attribute: mod.Attribute,
				Values:    mod.Values,
			})
		}

		if err := b.checkEntry(entry); err != nil {
			return err
		}
		return wrapStorageError(b.engine.Put(txn, convertToStorageEntry(entry)))
	})
}
