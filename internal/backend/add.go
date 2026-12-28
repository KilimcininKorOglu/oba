package backend

import (
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// ErrNoParent is returned when the parent entry does not exist.
var ErrNoParent = ErrEntryNotFound

// ErrObjectClassRequired is returned when an entry is missing the objectClass attribute.
var ErrObjectClassRequired = ErrInvalidEntry

// AddEntry adds a new entry to the directory with full validation.
// This method accepts a storage.Entry and performs the following checks:
// 1. Validates the DN is not empty
// 2. Checks if the entry already exists (returns ErrEntryExists)
// 3. Checks if the parent entry exists (returns ErrNoParent)
// 4. Validates that objectClass attribute is present
// 5. Validates entry against schema if available
// 6. Inserts the entry into storage within a transaction
func (b *ObaBackend) AddEntry(entry *storage.Entry) error {
	if entry == nil || entry.DN == "" {
		return ErrInvalidEntry
	}

	normalizedDN := normalizeDN(entry.DN)

	if !hasStorageObjectClass(entry) {
		return ErrObjectClassRequired
	}

	// Convert to backend entry for validation
	backendEntry := convertFromStorageEntry(entry)
	backendEntry.DN = normalizedDN
	if err := b.protectEntry(backendEntry, ""); err != nil {
		return err
	}
	if err := b.checkEntry(backendEntry); err != nil {
		return err
	}
	storageEntry := convertToStorageEntry(backendEntry)

	return b.update(func(txn any) error {
		if err := b.checkAbsent(txn, normalizedDN); err != nil {
			return err
		}
		if err := b.checkParent(txn, normalizedDN); err != nil {
			return err
		}
		return wrapStorageError(b.engine.Put(txn, storageEntry))
	})
}

// GetEntry retrieves an entry by its DN.
// Returns nil if the entry does not exist.
func (b *ObaBackend) GetEntry(dn string) (*storage.Entry, error) {
	if dn == "" {
		return nil, ErrInvalidDN
	}

	normalizedDN := normalizeDN(dn)

	var entry *storage.Entry
	err := b.view(func(txn any) error {
		found, err := b.engine.Get(txn, normalizedDN)
		if err == nil {
			entry = found
		}
		return nil // A missing entry is no error here.
	})
	if err != nil {
		return nil, err
	}
	return entry, nil
}

// hasStorageObjectClass checks if the storage entry has an objectClass attribute with at least one value.
func hasStorageObjectClass(entry *storage.Entry) bool {
	if entry == nil || entry.Attributes == nil {
		return false
	}

	// Check for objectClass attribute (case-insensitive)
	for name, values := range entry.Attributes {
		if strings.EqualFold(name, "objectclass") {
			return len(values) > 0
		}
	}

	return false
}
