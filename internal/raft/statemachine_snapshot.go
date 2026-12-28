package raft

import (
	"cmp"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/logging"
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

	// Decode everything first: a corrupt snapshot must not change a database.
	entries, err := decodeEntries(sections.main)
	if err != nil {
		return fmt.Errorf("read main database: %w", err)
	}
	logs, err := decodeEntries(sections.log)
	if err != nil {
		return fmt.Errorf("read log database: %w", err)
	}

	if err := replaceEntries(sm.mainEngine, entries); err != nil {
		return fmt.Errorf("restore main database: %w", err)
	}
	if err := mergeLogs(sm.logEngine, logs); err != nil {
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

// restoreBatch is the number of entries that a restore writes in one transaction.
const restoreBatch = 500

// replaceEntries makes entries the content of the database. It writes only what
// is different, because clients of a running node search at the same time.
func replaceEntries(db storage.StorageEngine, entries []*storage.Entry) error {
	changed := make(map[string]*storage.Entry, len(entries))
	for _, entry := range entries {
		changed[entry.DN] = entry
	}
	var removed []string
	var renamed []*storage.Entry
	err := forEachEntry(db, func(old *storage.Entry) {
		entry, exists := changed[old.DN]
		switch {
		case !exists:
			removed = append(removed, old.DN)
		case entriesEqual(old, entry):
			delete(changed, old.DN)
		case extractCanonicalUID(old.Attributes) != extractCanonicalUID(entry.Attributes):
			renamed = append(renamed, withoutUID(entry))
		}
	})
	if err != nil {
		return err
	}

	if err := deleteEntries(db, removed); err != nil {
		return err
	}
	// Two entries can have exchanged their uid, and the database refuses the same
	// uid twice. So each old uid goes before a new one comes.
	if err := putEntries(db, renamed); err != nil {
		return err
	}
	return putEntries(db, slices.DeleteFunc(entries, func(entry *storage.Entry) bool {
		return changed[entry.DN] == nil
	}))
}

// withoutUID returns a copy of the entry that has no uid.
func withoutUID(entry *storage.Entry) *storage.Entry {
	copied := entry.Clone()
	maps.DeleteFunc(copied.Attributes, func(name string, _ [][]byte) bool {
		return strings.EqualFold(name, "uid")
	})
	return copied
}

func putEntries(db storage.StorageEngine, entries []*storage.Entry) error {
	return inBatches(db, entries, func(tx any, entry *storage.Entry) error {
		return db.Put(tx, entry)
	})
}

// inBatches calls write for each entry, with one transaction for many entries.
func inBatches(db storage.StorageEngine, entries []*storage.Entry, write func(tx any, entry *storage.Entry) error) error {
	for batch := range slices.Chunk(entries, restoreBatch) {
		if err := storage.Update(db, func(tx any) error {
			for _, entry := range batch {
				if err := write(tx, entry); err != nil {
					return fmt.Errorf("put entry %q: %w", entry.DN, err)
				}
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
}

// mergeLogs adds the log entries of a snapshot and drops those that an
// administrator removed. The node keeps newer entries, which it can have already,
// because the log database stays as it is at a start. It also keeps older ones
// than the sender has, until it moves them to its own archive.
func mergeLogs(db storage.StorageEngine, entries []*storage.Entry) error {
	if db == nil || len(entries) == 0 {
		return nil
	}
	if err := inBatches(db, entries, func(tx any, entry *storage.Entry) error {
		_, err := logging.StoreReplicated(db, tx, entry)
		return err
	}); err != nil {
		return err
	}
	cleared, err := logging.ClearedIn(entries)
	if err != nil {
		return err
	}
	if cleared > 0 {
		if err := logging.Clear(db, cleared); err != nil {
			return err
		}
	}
	return skipMissingLogs(db)
}

// skipMissingLogs marks the IDs before the oldest log entry as dropped, so that a
// new node does not look for millions of entries that it never had.
func skipMissingLogs(db storage.StorageEngine) error {
	var oldest uint64
	if err := forEachEntry(db, func(entry *storage.Entry) {
		if id := logging.EntryID(entry.DN); id > 0 && (oldest == 0 || id < oldest) {
			oldest = id
		}
	}); err != nil || oldest == 0 {
		return err
	}
	return logging.Skip(db, oldest-1)
}

// decodeEntries decodes the output of snapshotEngine. No data means no entries.
func decodeEntries(data []byte) ([]*storage.Entry, error) {
	if len(data) == 0 {
		return nil, nil
	}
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

// deleteAllEntries deletes every entry of db.
func deleteAllEntries(db storage.StorageEngine) error {
	var dns []string
	if err := forEachEntry(db, func(entry *storage.Entry) {
		if entry.DN != "" {
			dns = append(dns, entry.DN)
		}
	}); err != nil {
		return err
	}
	return deleteEntries(db, dns)
}

// deleteEntries deletes the entries in one transaction.
func deleteEntries(db storage.StorageEngine, dns []string) error {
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
