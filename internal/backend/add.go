package backend

import (
	"errors"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// ErrNoParent is returned when the parent entry does not exist. It counts as
// ErrEntryNotFound, because RFC 4511 (4.7) gives both the same result.
var ErrNoParent = fmt.Errorf("%w: the parent entry does not exist", ErrEntryNotFound)

// baseEntriesName is the value that tells that the base entries were created. An
// administrator can delete them later, so a start must not create them again.
const baseEntriesName = "base-entries"

// CreateBaseEntries creates the entry baseDN with ou=users and ou=groups below
// it in a new database. An interrupted run is finished by the next one.
func (b *ObaBackend) CreateBaseEntries(baseDN string) error {
	if baseDN == "" {
		return nil
	}
	if _, created, err := b.store.Value(baseEntriesName); err != nil || created {
		return err
	}
	base, err := writtenDN(baseDN)
	if err != nil {
		return fmt.Errorf("base DN %q: %w", baseDN, err)
	}
	for _, entry := range []*Entry{baseEntry(base), organizationalUnit("users", base), organizationalUnit("groups", base)} {
		if err := b.add(entry, "", entry.DN == base); err != nil && !errors.Is(err, ErrEntryExists) {
			return fmt.Errorf("create base entry %s: %w", entry.DN, err)
		}
	}
	return b.write(baseEntriesName, func() (replica.Operation, error) {
		return replica.Set{Name: baseEntriesName, Value: []byte(base)}, nil
	})
}

// Add adds a new entry to the directory.
// This is a convenience method that calls AddWithBindDN with an empty bindDN.
func (b *ObaBackend) Add(entry *Entry) error {
	return b.AddWithBindDN(entry, "")
}

// AddWithBindDN adds a new entry to the directory with operational attributes.
// The bindDN is used to set creatorsName and modifiersName.
func (b *ObaBackend) AddWithBindDN(entry *Entry, bindDN string) error {
	return b.add(entry, bindDN, false)
}

// add stores a new entry. Only the top entry of the directory needs no parent.
func (b *ObaBackend) add(entry *Entry, bindDN string, top bool) error {
	if entry == nil || entry.DN == "" {
		return ErrInvalidEntry
	}
	dn, err := writtenDN(entry.DN)
	if err != nil {
		return err
	}
	if entry, err = b.completeEntry(entry); err != nil {
		return err
	}
	entry.DN = dn
	SetOperationalAttrs(entry, OpAdd, bindDN)

	if err := b.protectEntry(entry, bindDN); err != nil {
		return err
	}
	if err := b.checkEntry(entry); err != nil {
		return err
	}
	return b.write(dn, func() (replica.Operation, error) {
		return replica.Add{Entry: convertToStorageEntry(entry), Top: top}, nil
	})
}

// GetEntry retrieves an entry by its DN.
// Returns nil if the entry does not exist.
func (b *ObaBackend) GetEntry(dn string) (*storage.Entry, error) {
	if dn == "" {
		return nil, ErrInvalidDN
	}
	entry, err := b.getStored(normalizeDN(dn))
	if errors.Is(err, ErrEntryNotFound) {
		return nil, nil
	}
	return entry, err
}
