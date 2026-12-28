package raft

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// currentSnapshotVersion is the latest snapshot format version. A snapshot
// holds the version and then four sections with a 32-bit length each: main
// database, log database, config and ACL. Version 1 has no version byte and
// ends before the config section.
const currentSnapshotVersion uint8 = 2

// Snapshot creates a snapshot of the current state.
// This serializes all entries from both databases, plus config and ACL.
func (sm *ObaDBStateMachine) Snapshot() ([]byte, error) {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if sm.mainEngine == nil {
		return nil, errors.New("main engine is nil")
	}

	var e encoder
	e.byte(currentSnapshotVersion)
	for _, section := range []func() ([]byte, error){
		func() ([]byte, error) { return snapshotEngine(sm.mainEngine) },
		sm.snapshotLog,
		sm.snapshotConfig,
		sm.snapshotACL,
	} {
		data, err := section()
		if err != nil {
			return nil, err
		}
		e.bytes32(data)
	}
	return e.result()
}

func (sm *ObaDBStateMachine) snapshotLog() ([]byte, error) {
	if sm.logEngine == nil {
		return nil, nil
	}
	return snapshotEngine(sm.logEngine)
}

func (sm *ObaDBStateMachine) snapshotConfig() ([]byte, error) {
	if sm.configApplier == nil {
		return nil, nil
	}
	return sm.configApplier.GetConfigSnapshot()
}

func (sm *ObaDBStateMachine) snapshotACL() ([]byte, error) {
	if sm.aclApplier == nil {
		return nil, nil
	}
	return sm.aclApplier.GetACLSnapshot()
}

// forEachEntry calls fn for every entry of db. The entry is valid only during
// the call.
func forEachEntry(db storage.StorageEngine, fn func(entry *storage.Entry)) error {
	return storage.View(db, func(tx any) error {
		iter := db.SearchByDN(tx, "", storage.ScopeSubtree)
		defer iter.Close()
		for iter.Next() {
			if entry := iter.Entry(); entry != nil {
				fn(entry)
			}
		}
		return iter.Error()
	})
}

// snapshotEngine encodes all entries of one database.
func snapshotEngine(db storage.StorageEngine) ([]byte, error) {
	var entries []*storage.Entry
	if err := forEachEntry(db, func(entry *storage.Entry) {
		entries = append(entries, entry.Clone())
	}); err != nil {
		return nil, err
	}

	var e encoder
	e.count32(len(entries))
	for _, entry := range entries {
		data, err := serializeEntry(entry)
		if err != nil {
			return nil, err
		}
		e.bytes32(data)
	}
	return e.result()
}

// Restore restores state from a snapshot.
func (sm *ObaDBStateMachine) Restore(data []byte) error {
	sm.mu.Lock()
	defer sm.mu.Unlock()

	if len(data) == 0 {
		return nil
	}
	sections, err := readSnapshot(data)
	if err != nil {
		return err
	}

	if err := restoreEngine(sm.mainEngine, sections.main); err != nil {
		return fmt.Errorf("restore main database: %w", err)
	}
	if err := restoreEngine(sm.logEngine, sections.log); err != nil {
		return fmt.Errorf("restore log database: %w", err)
	}
	if err := sm.restoreConfig(sections.config); err != nil {
		return fmt.Errorf("restore config: %w", err)
	}
	if err := sm.restoreACL(sections.acl); err != nil {
		return fmt.Errorf("restore ACL: %w", err)
	}
	return nil
}

func (sm *ObaDBStateMachine) restoreConfig(data []byte) error {
	if len(data) == 0 || sm.configApplier == nil {
		return nil
	}
	return sm.configApplier.RestoreConfigSnapshot(data)
}

func (sm *ObaDBStateMachine) restoreACL(data []byte) error {
	if len(data) == 0 || sm.aclApplier == nil {
		return nil
	}
	return sm.aclApplier.RestoreACLSnapshot(data)
}

// snapshotSections holds the raw sections of a snapshot. A section the
// snapshot does not have is empty.
type snapshotSections struct {
	main, log, config, acl []byte
}

// readSnapshot splits a snapshot. It reads all sections before anything is
// restored, so a truncated snapshot changes nothing.
func readSnapshot(data []byte) (*snapshotSections, error) {
	d := decoder{data: data}
	hasConfig := data[0] > 0 && data[0] <= currentSnapshotVersion
	if hasConfig {
		hasConfig = d.byte() >= 2
	}

	sections := &snapshotSections{main: d.bytes32()}
	if d.more() {
		sections.log = d.bytes32()
	}
	if hasConfig && d.more() {
		sections.config = d.bytes32()
	}
	if hasConfig && d.more() {
		sections.acl = d.bytes32()
	}
	if err := d.err(); err != nil {
		return nil, err
	}
	return sections, nil
}

// restoreEngine replaces all entries of one database with the snapshot data. It
// does nothing when the snapshot or the node does not have the database.
func restoreEngine(db storage.StorageEngine, data []byte) error {
	if len(data) == 0 || db == nil {
		return nil
	}

	// Decode everything first: a corrupt snapshot must not empty the database.
	entries, err := decodeEntries(data)
	if err != nil {
		return err
	}
	if err := deleteAllEntries(db); err != nil {
		return err
	}
	for _, entry := range entries {
		if err := storage.Update(db, func(tx any) error {
			return db.Put(tx, entry)
		}); err != nil {
			return fmt.Errorf("put entry %q: %w", entry.DN, err)
		}
	}
	return nil
}

// decodeEntries decodes the output of snapshotEngine.
func decodeEntries(data []byte) ([]*storage.Entry, error) {
	d := decoder{data: data}
	var entries []*storage.Entry
	for range d.uint32() {
		record := d.bytes32()
		if err := d.err(); err != nil {
			return nil, err
		}
		entry, err := deserializeEntry(record)
		if err != nil {
			return nil, err
		}
		entries = append(entries, entry)
	}
	return entries, d.err()
}

// deleteAllEntries deletes every entry of db in one transaction.
func deleteAllEntries(db storage.StorageEngine) error {
	var dns []string
	if err := forEachEntry(db, func(entry *storage.Entry) {
		if entry.DN != "" {
			dns = append(dns, entry.DN)
		}
	}); err != nil {
		return err
	}
	if len(dns) == 0 {
		return nil
	}

	// A child has a longer DN than its parent, so children go first.
	slices.SortFunc(dns, func(a, b string) int {
		return cmp.Or(cmp.Compare(len(b), len(a)), cmp.Compare(b, a))
	})
	return storage.Update(db, func(tx any) error {
		for _, dn := range dns {
			if err := db.Delete(tx, dn); err != nil {
				return fmt.Errorf("delete entry %q: %w", dn, err)
			}
		}
		return nil
	})
}
