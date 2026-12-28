package backend

// DeleteEntry removes an entry from the directory with proper validation.
// This method checks for children before deletion and returns appropriate errors.
// Returns ErrEntryNotFound if the entry does not exist.
// Returns ErrNotAllowedOnNonLeaf if the entry has children.
func (b *ObaBackend) DeleteEntry(dn string) error {
	if dn == "" {
		return ErrInvalidDN
	}
	return b.deleteLocal(normalizeDN(dn))
}

// deleteLocal checks and deletes dn in one local transaction.
func (b *ObaBackend) deleteLocal(dn string) error {
	return b.update(func(txn any) error {
		if err := b.checkDeletable(txn, dn); err != nil {
			return err
		}
		return wrapStorageError(b.engine.Delete(txn, dn))
	})
}
