package backend

import (
	"context"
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
// it in a new database, all of them or none. It waits until this server leads.
func (b *ObaBackend) CreateBaseEntries(ctx context.Context, baseDN string) error {
	if baseDN == "" {
		return nil
	}
	if _, created, err := b.store.Value(baseEntriesName); err != nil || created {
		return err
	}
	base, err := b.entryName(baseDN)
	if err != nil {
		return fmt.Errorf("base DN %q: %w", baseDN, err)
	}
	err = b.store.WriteTree(ctx, func() (replica.Operation, error) { return b.baseEntries(base.String()) })
	if err := backendError(err); err != nil {
		return fmt.Errorf("create the base entries: %w", err)
	}
	return nil
}

func (b *ObaBackend) baseEntries(base string) (replica.Operation, error) {
	if _, created, err := b.store.Value(baseEntriesName); err != nil || created {
		return nil, errors.Join(err, errUnchanged)
	}
	top, err := b.baseEntry(base)
	if err != nil {
		return nil, err
	}
	batch := replica.Batch{replica.Set{Name: baseEntriesName, Value: []byte(base)}}
	for _, entry := range []*Entry{top, organizationalUnit("users", base), organizationalUnit("groups", base)} {
		_, err := b.getEntry(entry.DN)
		if err == nil {
			continue
		}
		if !errors.Is(err, ErrEntryNotFound) {
			return nil, err
		}
		stored, err := b.newEntry(entry, "")
		if err != nil {
			return nil, err
		}
		batch = append(batch, replica.Add{Entry: stored, Top: entry == top})
	}
	return batch, nil
}

// Add adds a new entry to the directory.
// This is a convenience method that calls AddWithBindDN with an empty bindDN.
func (b *ObaBackend) Add(entry *Entry) error {
	return b.AddWithBindDN(entry, "")
}

// AddWithBindDN adds a new entry to the directory with operational attributes.
// The bindDN is used to set creatorsName and modifiersName.
func (b *ObaBackend) AddWithBindDN(entry *Entry, bindDN string) error {
	return b.submit(context.Background(), request{Action: addAction, Own: true, Entry: entry, User: bindDN})
}

func (s *Session) add(ctx context.Context, w replica.Writer, entry *Entry, bindDN string) error {
	stored, err := s.backend.newEntry(entry, bindDN)
	if err != nil {
		return err
	}
	return write(ctx, w, stored.Key, func() (replica.Operation, error) {
		if err := s.assert(stored); err != nil {
			return nil, err
		}
		return s.finish(replica.Add{Entry: stored}, stored)
	})
}

// newEntry returns the form in which a new entry is stored.
func (b *ObaBackend) newEntry(entry *Entry, bindDN string) (*storage.Entry, error) {
	if entry == nil || entry.DN == "" {
		return nil, ErrInvalidEntry
	}
	name, err := b.entryName(entry.DN)
	if err != nil {
		return nil, err
	}
	if entry, err = b.completeEntry(entry, name); err != nil {
		return nil, err
	}
	SetOperationalAttrs(entry, OpAdd, bindDN)

	if err := b.protectEntry(entry, bindDN); err != nil {
		return nil, err
	}
	b.notePasswordChange(nil, entry)
	if err := b.checkEntry(entry); err != nil {
		return nil, err
	}
	stored := convertToStorageEntry(entry)
	stored.Key = name.Key()
	return stored, nil
}

// GetEntry retrieves an entry by its DN.
// Returns nil if the entry does not exist.
func (b *ObaBackend) GetEntry(dn string) (*storage.Entry, error) {
	name, err := b.entryName(dn)
	if err != nil {
		return nil, err
	}
	entry, err := b.getStored(name.Key())
	if errors.Is(err, ErrEntryNotFound) {
		return nil, nil
	}
	return entry, err
}
