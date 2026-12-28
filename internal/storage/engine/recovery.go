package engine

import (
	"encoding/binary"
	"errors"
	"fmt"
	"iter"
	"os"
	"path/filepath"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/index"
	"github.com/KilimcininKorOglu/oba/internal/storage/mvcc"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
	"github.com/KilimcininKorOglu/oba/internal/storage/tx"
)

// The WAL is the source of truth for the entries. It starts with an image, which
// holds every live entry, and each commit record after it holds the changes of
// one transaction. Open rebuilds the entries and the DN tree from it. A
// checkpoint replaces the WAL with a new image, so it does not grow forever.
//
// The attribute indexes are too large to rebuild at each start. A session
// record marks whether index.oba fits the WAL: Open writes a begin record and
// Close writes the matching commit record as the last record of the WAL. When
// that record is missing, the process ended early and Open rebuilds the indexes.

// sessionTxID is the transaction ID of the records that belong to no
// transaction: the session records and the records of an image.
const sessionTxID = 0

// imageBatchSize is the size at which an image starts a new record.
const imageBatchSize = 1024 * 1024

// errInvalidChange reports a commit record that cannot be read.
var errInvalidChange = fmt.Errorf("%w: invalid entry change", storage.ErrWALCorrupted)

const (
	changePut    byte = 0
	changeDelete byte = 1
)

// appendChange adds the new state of an entry to the data of a commit record.
func appendChange(buf []byte, change mvcc.EntryState) []byte {
	op := changePut
	if change.Deleted {
		op = changeDelete
	}
	buf = append(buf, op)
	buf = binary.AppendUvarint(buf, uint64(change.PageID))
	buf = binary.AppendUvarint(buf, uint64(len(change.DN)))
	buf = append(buf, change.DN...)
	buf = binary.AppendUvarint(buf, uint64(len(change.Data)))
	return append(buf, change.Data...)
}

// readChange reads the first change in buf and returns the rest of buf.
func readChange(buf []byte) (mvcc.EntryState, []byte, error) {
	if len(buf) == 0 || buf[0] > changeDelete {
		return mvcc.EntryState{}, nil, errInvalidChange
	}
	change := mvcc.EntryState{Deleted: buf[0] == changeDelete}
	pageID, n := binary.Uvarint(buf[1:])
	if n <= 0 {
		return mvcc.EntryState{}, nil, errInvalidChange
	}
	change.PageID = storage.PageID(pageID)

	dn, rest, err := readBytes(buf[1+n:])
	if err != nil {
		return mvcc.EntryState{}, nil, err
	}
	change.DN = string(dn)
	change.Data, rest, err = readBytes(rest)
	return change, rest, err
}

// readBytes reads a length and that many bytes.
func readBytes(buf []byte) (data, rest []byte, err error) {
	length, n := binary.Uvarint(buf)
	if n <= 0 || length > uint64(len(buf)-n) { // #nosec G115 -- Uvarint reads at most len(buf) bytes
		return nil, nil, errInvalidChange
	}
	buf = buf[n:]
	return buf[:length], buf[length:], nil
}

// loadEntries fills the version store and the DN tree.
func (db *ObaDB) loadEntries() error {
	if err := db.replayWAL(); err != nil {
		return err
	}
	if !db.hasImage {
		if err := db.loadLegacyEntries(); err != nil {
			return err
		}
	}

	// Loaded entries carry this commit timestamp. A read without a transaction
	// sees them only from it on.
	db.snapshotManager.SetTimestamp(mvcc.LoadedTimestamp)

	entries := db.versionStore.CommittedEntries()
	return db.radixTree.Load(func(yield func(radix.Location) bool) {
		for _, entry := range entries {
			if !yield(radix.Location{DN: entry.DN, PageID: entry.PageID}) {
				return
			}
		}
	})
}

// replayWAL loads the entries from the WAL, if it holds an image.
func (db *ObaDB) replayWAL() (err error) {
	wal := db.wal
	if db.readOnly {
		wal, err = storage.OpenWALReadOnly(filepath.Join(db.path, WALFileName), db.encryptionKey)
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		defer fsutil.CloseInto(&err, wal)
	}

	records := wal.Iterator(0)
	for records.Next() {
		record, err := records.Record()
		if err != nil {
			return err
		}
		if err := db.replayRecord(record); err != nil {
			return fmt.Errorf("WAL record %d: %w", record.LSN, err)
		}
	}
	return records.Error()
}

func (db *ObaDB) replayRecord(record *storage.WALRecord) error {
	db.indexesFit = false
	switch record.Type {
	case storage.WALImage:
		db.versionStore.Clear()
		db.hasImage = true
		db.dirty = false
	case storage.WALCommit:
		if !db.hasImage {
			return nil // An old version wrote it, without the changes.
		}
		db.indexesFit = record.TxID == sessionTxID && len(record.NewData) == 0
		db.dirty = db.dirty || record.TxID != sessionTxID
		return db.replayChanges(record.NewData)
	}
	return nil
}

func (db *ObaDB) replayChanges(data []byte) error {
	for len(data) > 0 {
		change, rest, err := readChange(data)
		if err != nil {
			return err
		}
		if change.Deleted {
			db.versionStore.Forget(change.DN)
		} else {
			db.versionStore.LoadCommittedVersion(change.DN, change.Data, change.PageID, 0)
		}
		data = rest
	}
	return nil
}

// loadLegacyEntries loads the entries of a database from a version without
// images: from the cache files when they fit the WAL, else from the pages.
func (db *ObaDB) loadLegacyEntries() error {
	cacheDir := filepath.Join(db.path, CacheDir)
	var lsn uint64
	if db.wal != nil {
		lsn = db.wal.CurrentLSN()
	}
	// Both files are optional. Without a usable one, the tree from the root page
	// stays in place and the entries come from the pages.
	if err := db.radixTree.LoadCache(filepath.Join(cacheDir, RadixCacheFileName), lsn); err != nil && db.radixTree.Root() == nil {
		return err
	}
	if err := db.versionStore.LoadCache(filepath.Join(cacheDir, EntryCacheFileName), lsn); err != nil {
		db.versionStore.Clear()
	}

	var loadErr error
	err := db.radixTree.IterateSubtree("", func(dn string, pageID storage.PageID, slotID uint16) bool {
		if pageID == 0 || db.versionStore.HasEntry(dn) {
			return true
		}
		data, err := db.readLegacyEntry(pageID)
		if errors.Is(err, ErrInvalidEntry) {
			return true // The old version kept entries over one page only in the cache.
		}
		if err != nil {
			loadErr = fmt.Errorf("load entry %s: %w", dn, err)
			return false
		}
		db.versionStore.LoadCommittedVersion(dn, data, pageID, slotID)
		return true
	})
	return errors.Join(err, loadErr)
}

// readLegacyEntry reads the entry data from a page.
func (db *ObaDB) readLegacyEntry(pageID storage.PageID) ([]byte, error) {
	page, err := db.pageManager.ReadPage(pageID)
	if err != nil {
		return nil, err
	}
	if len(page.Data) < 4 {
		return nil, ErrInvalidEntry
	}
	length := uint64(binary.LittleEndian.Uint32(page.Data))
	data := page.Data[4:]
	if length == 0 || length > uint64(len(data)) {
		return nil, ErrInvalidEntry
	}
	return data[:length], nil
}

// startSession makes the WAL complete and marks that index.oba can change from
// now on without a matching WAL record.
func (db *ObaDB) startSession() error {
	if db.readOnly {
		return nil
	}
	if !db.hasImage {
		if err := db.writeImage(); err != nil {
			return err
		}
		if err := db.removeLegacyCaches(); err != nil {
			return err
		}
	}
	_, err := db.wal.AppendSync(storage.NewWALRecord(0, sessionTxID, storage.WALBegin))
	return err
}

// endSession marks that index.oba fits the WAL.
func (db *ObaDB) endSession() error {
	_, err := db.wal.AppendSync(storage.NewWALRecord(0, sessionTxID, storage.WALCommit))
	return err
}

// removeLegacyCaches removes the cache files of an old version. The WAL now
// holds their content, and they would only take space.
func (db *ObaDB) removeLegacyCaches() error {
	for _, name := range []string{RadixCacheFileName, BTreeCacheFileName, EntryCacheFileName} {
		err := os.Remove(filepath.Join(db.path, CacheDir, name))
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

// writeImage replaces the WAL with an image of the committed entries. The
// caller makes sure that no transaction commits meanwhile.
func (db *ObaDB) writeImage() error {
	if err := db.wal.Rewrite(imageRecords(db.versionStore.CommittedEntries())); err != nil {
		return fmt.Errorf("write WAL image: %w", err)
	}
	db.hasImage = true
	db.dirty = false
	return nil
}

func imageRecords(entries []mvcc.EntryState) iter.Seq[*storage.WALRecord] {
	return func(yield func(*storage.WALRecord) bool) {
		if !yield(storage.NewWALRecord(0, sessionTxID, storage.WALImage)) {
			return
		}
		var batch []byte
		for i, entry := range entries {
			batch = appendChange(batch, entry)
			last := i == len(entries)-1
			if !last && len(batch)+len(entries[i+1].Data) < imageBatchSize {
				continue
			}
			record := storage.NewWALRecord(0, sessionTxID, storage.WALCommit)
			record.NewData = batch
			if !yield(record) {
				return
			}
			batch = nil
		}
	}
}

// openIndexes opens index.oba and rebuilds it when it does not fit the WAL.
func (db *ObaDB) openIndexes() error {
	if _, err := os.Stat(filepath.Join(db.path, IndexFileName)); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		db.indexesFit = false
	}
	err := db.openIndexFile()
	if db.readOnly || db.indexesFit {
		return err
	}

	// A crash can leave a damaged file. Then only the default indexes are known.
	definitions := map[string]index.IndexType{}
	if err == nil {
		definitions = db.indexManager.Definitions()
		if err := db.closeIndexes(); err != nil {
			return err
		}
	}
	if err := db.rebuildIndexFile(definitions); err != nil {
		return fmt.Errorf("rebuild indexes: %w", err)
	}
	return db.openIndexFile()
}

func (db *ObaDB) openIndexFile() error {
	pm, err := storage.OpenPageManager(filepath.Join(db.path, IndexFileName), db.pageOptions())
	if err != nil {
		return err
	}
	im, err := index.NewIndexManager(pm)
	if err != nil {
		return errors.Join(err, pm.Close())
	}
	db.indexPages, db.indexManager = pm, im
	return nil
}

// closeIndexes writes index.oba to disk and closes it.
func (db *ObaDB) closeIndexes() error {
	if db.indexManager == nil {
		return nil
	}
	var err error
	if !db.readOnly {
		err = errors.Join(db.indexManager.Close(), db.indexPages.Sync())
	}
	err = errors.Join(err, db.indexPages.Close())
	db.indexManager, db.indexPages = nil, nil
	return err
}

// rebuildIndexFile writes a new index.oba from the entries and puts it in place
// of the old one.
func (db *ObaDB) rebuildIndexFile(definitions map[string]index.IndexType) error {
	target := filepath.Join(db.path, IndexFileName)
	path := target + ".rebuild"
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := db.writeIndexFile(path, definitions); err != nil {
		if removeErr := os.Remove(path); !errors.Is(removeErr, os.ErrNotExist) {
			err = errors.Join(err, removeErr)
		}
		return err
	}
	return fsutil.Rename(path, target)
}

func (db *ObaDB) writeIndexFile(path string, definitions map[string]index.IndexType) (err error) {
	opts := db.pageOptions()
	opts.CreateIfNew = true
	opts.SyncOnWrite = false // One sync at the end is enough for a new file.
	pm, err := storage.OpenPageManager(path, opts)
	if err != nil {
		return err
	}
	defer fsutil.CloseInto(&err, pm)

	im, err := index.NewIndexManager(pm)
	if err != nil {
		return err
	}
	for attr, indexType := range definitions {
		if _, exists := im.GetIndex(attr); exists {
			continue
		}
		if err := im.CreateIndex(attr, indexType); err != nil {
			return err
		}
	}
	for _, state := range db.versionStore.CommittedEntries() {
		entry, err := db.indexEntry(state)
		if err != nil {
			return err
		}
		if err := im.UpdateIndexes(nil, entry); err != nil {
			return err
		}
	}
	return errors.Join(im.Close(), pm.Sync())
}

// undo takes back the changes of an active transaction in the DN tree, the
// indexes and the version store, and ends the transaction.
func (db *ObaDB) undo(txn *tx.Transaction, changes []mvcc.EntryState) error {
	var errs []error
	for _, change := range changes {
		if err := db.undoChange(change); err != nil {
			errs = append(errs, fmt.Errorf("undo change of %s: %w", change.DN, err))
		}
	}
	// The transaction keeps its DNs until the tree and the indexes are back.
	db.versionStore.RollbackVersion(txn)
	err := db.txManager.Rollback(txn)
	if len(errs) == 0 {
		return err
	}
	return errors.Join(append(errs, err)...)
}

func (db *ObaDB) undoChange(change mvcc.EntryState) error {
	committed, exists := db.versionStore.CommittedEntry(change.DN)
	if err := db.setTreeEntry(change.DN, committed.PageID, exists); err != nil {
		return err
	}
	committed.Deleted = !exists
	before, err := db.indexEntry(committed)
	if err != nil {
		return err
	}
	after, err := db.indexEntry(change)
	if err != nil {
		return err
	}
	return db.indexManager.UpdateIndexes(after, before)
}

// setTreeEntry makes the DN tree hold the entry or not. An entry that is in the
// tree keeps its page, because reads take the page from the version store.
func (db *ObaDB) setTreeEntry(dn string, pageID storage.PageID, exists bool) error {
	if exists {
		if err := db.radixTree.Insert(dn, pageID, 0); !errors.Is(err, radix.ErrEntryExists) {
			return err
		}
		return nil
	}
	if err := db.radixTree.Delete(dn); !errors.Is(err, radix.ErrEntryNotFound) {
		return err
	}
	return nil
}

// runCheckpoints takes a checkpoint at each interval until Close.
func (db *ObaDB) runCheckpoints() {
	ticker := time.NewTicker(db.options.CheckpointInterval)
	defer ticker.Stop()
	for {
		select {
		case <-db.stop:
			return
		case <-ticker.C:
			// Without a checkpoint the WAL is longer but still complete. Close
			// reports the last failure.
			db.checkpointErr = db.checkpointIfChanged()
		}
	}
}

func (db *ObaDB) checkpointIfChanged() error {
	db.commitMu.Lock()
	dirty := db.dirty
	db.commitMu.Unlock()
	if !dirty {
		return nil
	}
	if err := db.Checkpoint(); err != nil {
		return fmt.Errorf("periodic checkpoint: %w", err)
	}
	return nil
}
