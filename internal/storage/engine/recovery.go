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
	changePut         byte = 0
	changeDelete      byte = 1
	changeSetValue    byte = 2
	changeDeleteValue byte = 3
)

// walChange is one change in a commit record. For a named value the DN of the
// state is the name of the value.
type walChange struct {
	op    byte
	state mvcc.EntryState
}

func entryChange(state mvcc.EntryState) walChange {
	if state.Deleted {
		return walChange{op: changeDelete, state: state}
	}
	return walChange{op: changePut, state: state}
}

// appendChange adds a change to the data of a commit record.
func appendChange(buf []byte, change walChange) []byte {
	buf = append(buf, change.op)
	buf = binary.AppendUvarint(buf, uint64(change.state.PageID))
	buf = binary.AppendUvarint(buf, uint64(len(change.state.DN)))
	buf = append(buf, change.state.DN...)
	buf = binary.AppendUvarint(buf, uint64(len(change.state.Data)))
	return append(buf, change.state.Data...)
}

// readChange reads the first change in buf and returns the rest of buf.
func readChange(buf []byte) (walChange, []byte, error) {
	if len(buf) == 0 || buf[0] > changeDeleteValue {
		return walChange{}, nil, errInvalidChange
	}
	pageID, n := binary.Uvarint(buf[1:])
	if n <= 0 {
		return walChange{}, nil, errInvalidChange
	}
	name, rest, err := readBytes(buf[1+n:])
	if err != nil {
		return walChange{}, nil, err
	}
	data, rest, err := readBytes(rest)
	return walChange{
		op: buf[0],
		state: mvcc.EntryState{
			DN:      string(name),
			Data:    data,
			PageID:  storage.PageID(pageID),
			Deleted: buf[0] == changeDelete,
		},
	}, rest, err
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

	// Loaded entries carry this commit timestamp. A read without a transaction
	// sees them only from it on.
	db.snapshotManager.SetTimestamp(mvcc.LoadedTimestamp)
	return db.loadTree()
}

// replayWAL loads the entries and the named values from the WAL. Only the WAL of
// a new database is empty.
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
	if !db.hasImage && record.Type != storage.WALImage {
		return fmt.Errorf("%w: it starts without an image", storage.ErrWALCorrupted)
	}
	db.indexesFit = false
	switch record.Type {
	case storage.WALImage:
		db.versionStore.Clear()
		db.values.clear()
		db.hasImage = true
		db.dirty = false
	case storage.WALCommit, storage.WALCommitLazy:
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
		state := change.state
		switch change.op {
		case changePut:
			db.versionStore.LoadCommittedVersion(state.DN, state.Data, state.PageID, 0)
		case changeDelete:
			db.versionStore.Forget(state.DN)
		default:
			db.values.load(change)
		}
		data = rest
	}
	return nil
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
	}
	_, err := db.wal.AppendSync(storage.NewWALRecord(0, sessionTxID, storage.WALBegin))
	return err
}

// endSession marks that index.oba fits the WAL.
func (db *ObaDB) endSession() error {
	_, err := db.wal.AppendSync(storage.NewWALRecord(0, sessionTxID, storage.WALCommit))
	return err
}

// writeImage replaces the WAL with an image of the committed entries and named
// values. The caller makes sure that no transaction commits meanwhile.
func (db *ObaDB) writeImage() error {
	if err := db.wal.Rewrite(imageRecords(db.committedState())); err != nil {
		return fmt.Errorf("write WAL image: %w", err)
	}
	db.hasImage = true
	db.dirty = false
	return nil
}

// committedState returns the changes that lead from an empty database to the
// committed content.
func (db *ObaDB) committedState() []walChange {
	var state []walChange
	for _, entry := range db.versionStore.CommittedEntries() {
		state = append(state, entryChange(entry))
	}
	return append(state, db.values.all()...)
}

func imageRecords(changes []walChange) iter.Seq[*storage.WALRecord] {
	return func(yield func(*storage.WALRecord) bool) {
		if !yield(storage.NewWALRecord(0, sessionTxID, storage.WALImage)) {
			return
		}
		var batch []byte
		for i, change := range changes {
			batch = appendChange(batch, change)
			last := i == len(changes)-1
			if !last && len(batch)+len(changes[i+1].state.Data) < imageBatchSize {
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

// openIndexes opens index.oba and rebuilds it when it does not fit the WAL or
// has another format. A read-only database cannot rebuild it and then works
// without indexes, because an index that does not fit hides entries.
func (db *ObaDB) openIndexes() error {
	if _, err := os.Stat(filepath.Join(db.path, IndexFileName)); err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		db.indexesFit = false
	}
	if db.readOnly && !db.indexesFit {
		return nil
	}
	err := db.openIndexFile()
	if err == nil && db.indexesFit {
		return nil
	}
	if db.readOnly {
		if errors.Is(err, index.ErrMetadataNotFound) {
			return nil
		}
		return err
	}
	return db.rebuildIndexes(err)
}

// rebuildIndexes replaces index.oba. openErr tells why the present file is not
// open, nil when it is.
func (db *ObaDB) rebuildIndexes(openErr error) error {
	// Without a readable file only the default indexes are known.
	definitions := map[string]index.IndexType{}
	if openErr == nil {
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
	im, err := index.OpenIndexManager(pm)
	if err != nil {
		return errors.Join(err, pm.Close())
	}
	im.UseSchema(db.Schema)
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
	im.UseSchema(db.Schema)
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
	if len(changes) > 0 {
		db.changeMu.Lock()
		defer db.changeMu.Unlock()
	}
	var errs []error
	for _, change := range changes {
		if err := db.undoChange(change); err != nil {
			errs = append(errs, fmt.Errorf("undo change of %s: %w", change.DN, err))
		}
	}
	db.values.drop(txn.ID)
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
