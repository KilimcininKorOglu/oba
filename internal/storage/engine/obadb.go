// Package engine provides the ObaDB storage engine implementation.
package engine

import (
	"encoding/binary"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/crypto"
	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/index"
	"github.com/KilimcininKorOglu/oba/internal/storage/mvcc"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
	"github.com/KilimcininKorOglu/oba/internal/storage/tx"
)

// File names for ObaDB storage.
const (
	DataFileName  = "data.oba"
	IndexFileName = "index.oba"
	WALFileName   = "wal.oba"

	// Cache files of old versions. Open reads them once and removes them.
	CacheDir           = "cache"
	RadixCacheFileName = "radix.cache"
	BTreeCacheFileName = "btree.cache"
	EntryCacheFileName = "entry.cache"
)

// ObaDB errors.
var (
	ErrDatabaseClosed    = errors.New("database is closed")
	ErrDatabaseReadOnly  = errors.New("database is read-only")
	ErrEntryNotFound     = errors.New("entry not found")
	ErrEntryExists       = errors.New("entry already exists")
	ErrInvalidDN         = errors.New("invalid distinguished name")
	ErrInvalidEntry      = errors.New("invalid entry")
	ErrTransactionClosed = errors.New("transaction is closed")
	ErrUIDNotUnique      = errors.New("uid attribute must be unique")
)

// ObaDB is the main storage engine implementation.
// It integrates all storage components into a cohesive API.
type ObaDB struct {
	// Core components
	pageManager     *storage.PageManager
	wal             *storage.WAL
	txManager       *tx.TxManager
	versionStore    *mvcc.VersionStore
	snapshotManager *mvcc.SnapshotManager
	radixTree       *radix.RadixTree
	indexManager    *index.IndexManager
	gc              *mvcc.GarbageCollector

	// Additional components
	bufferPool        *storage.BufferPool
	checkpointManager *storage.CheckpointManager

	// Encryption
	encryptionKey *crypto.EncryptionKey

	// Configuration
	options storage.EngineOptions
	path    string

	// State
	closed   bool
	readOnly bool
	mu       sync.RWMutex

	// opened is true when Open completed.
	opened bool

	// commitMu keeps the WAL, the version store and dirty consistent. A commit
	// and a checkpoint hold it.
	commitMu sync.Mutex

	// dirty is true when a transaction committed after the WAL image.
	dirty bool

	// hasImage is true when the WAL holds all entries.
	hasImage bool

	// indexesFit is true when index.oba matches the WAL at open.
	indexesFit bool

	// indexPages is the page file of the index manager.
	indexPages *storage.PageManager

	// Periodic checkpoints
	workers       sync.WaitGroup
	stop          chan struct{}
	stopOnce      sync.Once
	checkpointErr error // Read it only after workers.Wait
}

// Open opens or creates an ObaDB database at the given path.
func Open(path string, opts storage.EngineOptions) (*ObaDB, error) {
	// Validate and apply defaults
	if err := opts.Validate(); err != nil {
		return nil, err
	}

	// Create directory if needed
	if opts.CreateIfNotExists {
		if err := fsutil.MkdirAll(path); err != nil {
			return nil, err
		}
	}

	db := &ObaDB{
		options:  opts,
		path:     path,
		closed:   false,
		readOnly: opts.ReadOnly,
		stop:     make(chan struct{}),
	}

	// Initialize components
	if err := db.initComponents(); err != nil {
		return nil, errors.Join(err, db.Close())
	}

	return db, nil
}

// initComponents initializes all storage components.
func (db *ObaDB) initComponents() error {
	for _, step := range []func() error{
		db.initEncryption,
		db.openFiles,
		db.initRadixTree,
		db.loadEntries,
		db.openIndexes,
		db.startSession,
		db.startWorkers,
	} {
		if err := step(); err != nil {
			return err
		}
	}
	db.opened = true
	return nil
}

// pageOptions returns the options of the page files.
func (db *ObaDB) pageOptions() storage.Options {
	return storage.Options{
		PageSize:     db.options.PageSize,
		InitialPages: db.options.InitialPages,
		CreateIfNew:  db.options.CreateIfNotExists,
		ReadOnly:     db.options.ReadOnly,
		SyncOnWrite:  db.options.SyncOnWrite,
	}
}

// openFiles opens the data file and the WAL and creates the components that
// need only them.
func (db *ObaDB) openFiles() error {
	var err error
	db.pageManager, err = storage.OpenPageManager(filepath.Join(db.path, DataFileName), db.pageOptions())
	if err != nil {
		return err
	}
	if !db.readOnly {
		db.wal, err = storage.OpenWALWithEncryption(filepath.Join(db.path, WALFileName), db.encryptionKey)
		if err != nil {
			return err
		}
	}

	db.bufferPool = storage.NewBufferPool(db.options.BufferPoolSize, db.options.PageSize)
	db.bufferPool.SetFlushCallback(func(pageID storage.PageID, data []byte) error {
		page := &storage.Page{
			Header: storage.PageHeader{PageID: pageID},
			Data:   data,
		}
		return db.pageManager.WritePage(page)
	})

	if db.wal != nil {
		db.txManager = tx.NewTxManager(db.wal)
		db.initCheckpoints()
	}
	db.versionStore = mvcc.NewVersionStore(db.pageManager)
	db.snapshotManager = mvcc.NewSnapshotManager(db.txManager)
	return nil
}

func (db *ObaDB) initCheckpoints() {
	db.checkpointManager = storage.NewCheckpointManager(db.wal, db.pageManager)
	db.checkpointManager.SetBufferPool(db.bufferPool)
	db.checkpointManager.SetCheckpointInterval(db.options.CheckpointInterval)
	db.checkpointManager.SetActiveTxCallback(func() []uint64 {
		activeTxs := db.txManager.GetActiveTransactions()
		ids := make([]uint64, len(activeTxs))
		for i, t := range activeTxs {
			ids[i] = t.ID
		}
		return ids
	})
}

// startWorkers starts the garbage collector and the periodic checkpoints.
func (db *ObaDB) startWorkers() error {
	if db.readOnly {
		return nil
	}
	db.workers.Go(db.runCheckpoints)
	if !db.options.GCEnabled {
		return nil
	}
	db.gc = mvcc.NewGarbageCollectorWithConfig(
		db.versionStore,
		db.snapshotManager,
		db.pageManager,
		mvcc.GCConfig{Interval: db.options.GCInterval},
	)
	return db.gc.Start()
}

// initRadixTree initializes or loads the radix tree.
func (db *ObaDB) initRadixTree() error {
	// Check if we have a stored root page ID in the header
	header := db.pageManager.Header()

	if header.RootPages.DNIndex != 0 {
		var err error
		db.radixTree, err = radix.NewRadixTreeWithRoot(db.pageManager, header.RootPages.DNIndex)
		return err
	}

	// Create new tree
	var err error
	db.radixTree, err = radix.NewRadixTree(db.pageManager)
	if err != nil {
		return err
	}

	// Save root page ID to header
	header.RootPages.DNIndex = db.radixTree.RootPageID()
	if err := db.pageManager.UpdateHeader(header); err != nil {
		return err
	}

	return nil
}

// Close closes the database and releases all resources.
func (db *ObaDB) Close() error {
	// A running checkpoint needs the lock, so it must end first.
	db.stopOnce.Do(func() { close(db.stop) })
	db.workers.Wait()

	db.mu.Lock()
	defer db.mu.Unlock()

	if db.closed {
		return nil
	}
	db.closed = true

	return errors.Join(db.checkpointErr, db.closeData(), db.closeFiles())
}

// closeData stops the garbage collector and writes the data that is only in
// memory. It ends the session only when all of that worked.
func (db *ObaDB) closeData() error {
	var errs []error
	if db.gc != nil {
		errs = append(errs, db.gc.Close())
	}
	if db.bufferPool != nil {
		errs = append(errs, db.bufferPool.FlushAll())
	}
	if db.radixTree != nil && !db.readOnly {
		errs = append(errs, db.radixTree.Persist())
	}
	errs = append(errs, db.closeIndexes())
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if db.opened && !db.readOnly {
		return db.endSession()
	}
	return nil
}

func (db *ObaDB) closeFiles() error {
	var errs []error
	if db.wal != nil {
		errs = append(errs, db.wal.Close())
	}
	if db.pageManager != nil {
		errs = append(errs, db.pageManager.Close())
	}
	return errors.Join(errs...)
}

// Begin starts a new transaction.
func (db *ObaDB) Begin() (interface{}, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return nil, ErrDatabaseClosed
	}

	if db.txManager == nil {
		return nil, ErrDatabaseReadOnly
	}

	return db.txManager.Begin()
}

// Commit commits the transaction.
// The changes are durable when it returns. When it fails, the transaction is
// rolled back.
func (db *ObaDB) Commit(txnIface any) error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	txn, err := db.writeTxn(txnIface)
	if err != nil {
		return err
	}
	if !txn.IsActive() {
		return tx.ErrTxNotActive
	}

	db.commitMu.Lock()
	defer db.commitMu.Unlock()

	changes := db.versionStore.Changes(txn)
	var data []byte
	for _, change := range changes {
		data = appendChange(data, change)
	}
	if err := db.txManager.CommitData(txn, data); err != nil {
		if undoErr := db.undo(txn, changes); undoErr != nil {
			return errors.Join(err, undoErr)
		}
		return err
	}
	db.versionStore.CommitVersion(txn, db.snapshotManager.AdvanceTimestamp())
	db.dirty = db.dirty || len(changes) > 0
	return nil
}

// writeTxn checks that the database takes writes and returns the transaction.
func (db *ObaDB) writeTxn(txnIface any) (*tx.Transaction, error) {
	if db.closed {
		return nil, ErrDatabaseClosed
	}
	if db.readOnly {
		return nil, ErrDatabaseReadOnly
	}
	txn, ok := txnIface.(*tx.Transaction)
	if !ok || txn == nil {
		return nil, tx.ErrNilTransaction
	}
	return txn, nil
}

// Rollback aborts the transaction.
func (db *ObaDB) Rollback(txnIface any) error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	txn, err := db.writeTxn(txnIface)
	if err != nil {
		return err
	}
	return db.undo(txn, db.versionStore.Changes(txn))
}

// Get retrieves an entry by its DN.
func (db *ObaDB) Get(txnIface interface{}, dn string) (*storage.Entry, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return nil, ErrDatabaseClosed
	}

	if dn == "" {
		return nil, ErrInvalidDN
	}

	// Normalize DN
	dn = normalizeDN(dn)

	// Get snapshot timestamp
	var snapshot uint64
	var activeTxID uint64
	if txn, ok := txnIface.(*tx.Transaction); ok && txn != nil {
		snapshot = txn.Snapshot
		activeTxID = txn.ID
	} else {
		snapshot = db.snapshotManager.CurrentTimestamp()
	}

	// Get version from version store
	version, err := db.versionStore.GetVisibleForTx(dn, snapshot, activeTxID)
	if err != nil {
		if err == mvcc.ErrVersionNotFound || err == mvcc.ErrNoVisibleVersion {
			return nil, ErrEntryNotFound
		}
		if err == mvcc.ErrVersionDeleted {
			return nil, ErrEntryNotFound
		}
		return nil, err
	}

	// Deserialize entry from version data
	data := version.GetData()

	// Decrypt if encryption is enabled
	data, err = db.decryptData(data)
	if err != nil {
		return nil, err
	}

	entry, err := deserializeEntry(dn, data)
	if err != nil {
		return nil, err
	}

	return entry, nil
}

// Put stores an entry.
func (db *ObaDB) Put(txnIface any, entry *storage.Entry) error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	txn, err := db.writeTxn(txnIface)
	if err != nil {
		return err
	}

	if entry == nil || entry.DN == "" {
		return ErrInvalidEntry
	}

	// Normalize DN
	dn := normalizeDN(entry.DN)
	entry.DN = dn

	// Check uid uniqueness
	if err := db.checkUIDUnique(txn, dn, entry.Attributes); err != nil {
		return err
	}

	// Serialize entry
	data, err := serializeEntry(entry)
	if err != nil {
		return err
	}

	// Encrypt data if encryption is enabled
	data, err = db.encryptData(data)
	if err != nil {
		return err
	}

	// Check if entry exists (for index update)
	oldEntry, err := db.indexedEntry(txn, dn)
	if err != nil && !errors.Is(err, ErrEntryNotFound) {
		return err
	}

	// Create version in version store and get the storage location
	pageID, _, err := db.versionStore.CreateVersionWithLocation(txn, dn, data)
	if err != nil {
		return err
	}

	if err := db.setTreeEntry(dn, pageID, true); err != nil {
		return err
	}
	newEntry := &index.Entry{DN: dn, Attributes: entry.Attributes, PageID: pageID}
	return db.indexManager.UpdateIndexes(oldEntry, newEntry)
}

// indexedEntry returns the entry as the transaction sees it and as the indexes
// hold it, or ErrEntryNotFound.
func (db *ObaDB) indexedEntry(txn *tx.Transaction, dn string) (*index.Entry, error) {
	version, err := db.versionStore.GetVisibleForTx(dn, txn.Snapshot, txn.ID)
	if err != nil {
		return nil, entryError(err)
	}
	pageID, _ := version.GetLocation()
	return db.indexEntry(mvcc.EntryState{DN: dn, Data: version.GetData(), PageID: pageID})
}

// entryError turns the reasons why a version store has no entry into
// ErrEntryNotFound.
func entryError(err error) error {
	for _, missing := range []error{mvcc.ErrVersionNotFound, mvcc.ErrNoVisibleVersion, mvcc.ErrVersionDeleted} {
		if errors.Is(err, missing) {
			return ErrEntryNotFound
		}
	}
	return err
}

// Delete removes an entry.
func (db *ObaDB) Delete(txnIface any, dn string) error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	txn, err := db.writeTxn(txnIface)
	if err != nil {
		return err
	}

	if dn == "" {
		return ErrInvalidDN
	}

	// Normalize DN
	dn = normalizeDN(dn)

	oldEntry, err := db.indexedEntry(txn, dn)
	if err != nil {
		return err
	}

	// Delete version in version store
	if err := db.versionStore.DeleteVersion(txn, dn); err != nil {
		return err
	}
	if err := db.setTreeEntry(dn, 0, false); err != nil {
		return err
	}
	return db.indexManager.UpdateIndexes(oldEntry, nil)
}

// HasChildren returns true if the entry at the given DN has child entries.
func (db *ObaDB) HasChildren(txnIface interface{}, dn string) (bool, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return false, ErrDatabaseClosed
	}

	if dn == "" {
		return false, ErrInvalidDN
	}

	// Normalize DN
	dn = normalizeDN(dn)

	// Use the radix tree to check for children
	return db.radixTree.HasChildren(dn)
}

// SearchByDN searches for entries by DN with the given scope.
func (db *ObaDB) SearchByDN(txnIface interface{}, baseDN string, scope storage.Scope) storage.Iterator {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return &errorIterator{err: ErrDatabaseClosed}
	}

	// Normalize base DN
	baseDN = normalizeDN(baseDN)

	// Get snapshot info
	var snapshot uint64
	var activeTxID uint64
	if txn, ok := txnIface.(*tx.Transaction); ok && txn != nil {
		snapshot = txn.Snapshot
		activeTxID = txn.ID
	} else {
		snapshot = db.snapshotManager.CurrentTimestamp()
	}

	// Handle empty base DN (iterate all entries)
	if baseDN == "" && scope == storage.ScopeSubtree {
		return db.createAllEntriesIterator(snapshot, activeTxID)
	}

	// Convert storage.Scope to radix.Scope
	radixScope := radix.Scope(scope)

	// Create radix tree iterator
	radixIter, err := db.radixTree.Iterator(baseDN, radixScope)
	if err != nil {
		return &errorIterator{err: err}
	}

	return &dnIterator{
		db:         db,
		radixIter:  radixIter,
		snapshot:   snapshot,
		activeTxID: activeTxID,
	}
}

// SearchByFilter searches for entries matching the given filter.
func (db *ObaDB) SearchByFilter(txnIface interface{}, baseDN string, f interface{}) storage.Iterator {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return &errorIterator{err: ErrDatabaseClosed}
	}

	// Normalize base DN
	baseDN = normalizeDN(baseDN)

	// Get snapshot info
	var snapshot uint64
	var activeTxID uint64
	if txn, ok := txnIface.(*tx.Transaction); ok && txn != nil {
		snapshot = txn.Snapshot
		activeTxID = txn.ID
	} else {
		snapshot = db.snapshotManager.CurrentTimestamp()
	}

	// Create radix tree iterator for subtree scope
	radixIter, err := db.radixTree.Iterator(baseDN, radix.ScopeSubtree)
	if err != nil {
		return &errorIterator{err: err}
	}

	// Create filter matcher function
	var filterMatcher storage.FilterMatcher
	if f != nil {
		if matcher, ok := f.(storage.FilterMatcher); ok {
			filterMatcher = matcher
		}
	}

	return &filterIterator{
		db:            db,
		radixIter:     radixIter,
		filterMatcher: filterMatcher,
		snapshot:      snapshot,
		activeTxID:    activeTxID,
	}
}

// CreateIndex creates a new index for the given attribute.
func (db *ObaDB) CreateIndex(attribute string, indexType storage.IndexType) error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return ErrDatabaseClosed
	}

	if db.readOnly {
		return ErrDatabaseReadOnly
	}

	return db.indexManager.CreateIndex(attribute, index.IndexType(indexType))
}

// DropIndex removes an index for the given attribute.
func (db *ObaDB) DropIndex(attribute string) error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return ErrDatabaseClosed
	}

	if db.readOnly {
		return ErrDatabaseReadOnly
	}

	return db.indexManager.DropIndex(attribute)
}

// ClearAll removes all entries from memory, the WAL and the indexes.
// This is used by cluster replay startup to rebuild deterministic state from Raft log.
func (db *ObaDB) ClearAll() error {
	db.mu.Lock()
	defer db.mu.Unlock()

	if db.closed {
		return ErrDatabaseClosed
	}
	if db.readOnly {
		return ErrDatabaseReadOnly
	}

	db.commitMu.Lock()
	defer db.commitMu.Unlock()

	// Without this, a restart would bring the entries back from the WAL.
	if err := db.wal.Rewrite(imageRecords(nil)); err != nil {
		return fmt.Errorf("write WAL image: %w", err)
	}
	db.dirty = false

	db.versionStore.Clear()
	return errors.Join(db.radixTree.Clear(), db.indexManager.ClearAll())
}

// ClearIndexes clears all index data.
// This is called when the main engine is cleared to ensure index consistency.
func (db *ObaDB) ClearIndexes() error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return ErrDatabaseClosed
	}

	if db.readOnly {
		return ErrDatabaseReadOnly
	}

	if db.indexManager == nil {
		return nil
	}

	return db.indexManager.ClearAll()
}

// Checkpoint replaces the WAL with an image of the live entries when a
// transaction committed since the last image.
func (db *ObaDB) Checkpoint() error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return ErrDatabaseClosed
	}

	if db.readOnly {
		return ErrDatabaseReadOnly
	}

	db.commitMu.Lock()
	defer db.commitMu.Unlock()

	// Persist radix tree first
	if err := db.radixTree.Persist(); err != nil {
		return err
	}

	// Sync index manager
	if err := db.indexManager.Sync(); err != nil {
		return err
	}

	if db.dirty {
		if err := db.writeImage(); err != nil {
			return err
		}
	}
	return db.checkpointManager.Checkpoint()
}

// Compact compacts the database to reclaim space. The checkpoint replaces the
// WAL with an image of the live entries.
func (db *ObaDB) Compact() error {
	if db.gc != nil {
		if _, err := db.gc.TriggerCollect(); err != nil && !errors.Is(err, mvcc.ErrGCClosed) {
			return err
		}
	}
	return db.Checkpoint()
}

// Stats returns statistics about the storage engine.
func (db *ObaDB) Stats() *storage.EngineStats {
	db.mu.RLock()
	defer db.mu.RUnlock()

	stats := &storage.EngineStats{}

	if db.closed {
		return stats
	}

	// Page manager stats
	if db.pageManager != nil {
		pmStats := db.pageManager.Stats()
		stats.TotalPages = pmStats.TotalPages
		stats.FreePages = pmStats.FreePages
		stats.UsedPages = pmStats.UsedPages
	}

	// Entry count from radix tree
	if db.radixTree != nil {
		stats.EntryCount = uint64(db.radixTree.EntryCount())
	}

	// Index count
	if db.indexManager != nil {
		stats.IndexCount = db.indexManager.IndexCount()
	}

	// Active transactions
	if db.txManager != nil {
		stats.ActiveTransactions = db.txManager.ActiveCount()
	}

	// Buffer pool stats
	if db.bufferPool != nil {
		bpStats := db.bufferPool.Stats()
		stats.BufferPoolSize = bpStats.Size
		stats.DirtyPages = bpStats.DirtyPages
	}

	// Checkpoint LSN
	if db.checkpointManager != nil {
		stats.LastCheckpointLSN = db.checkpointManager.LastCheckpointLSN()
	}

	return stats
}

// indexEntry returns a stored state as the indexes hold it, or nil when the
// entry is deleted. The indexes find an old reference only with its page.
func (db *ObaDB) indexEntry(state mvcc.EntryState) (*index.Entry, error) {
	if state.Deleted {
		return nil, nil
	}
	data, err := db.decryptData(state.Data)
	if err != nil {
		return nil, err
	}
	entry, err := deserializeEntry(state.DN, data)
	if err != nil {
		return nil, err
	}
	return &index.Entry{DN: state.DN, Attributes: entry.Attributes, PageID: state.PageID}, nil
}

// checkUIDUnique checks if the uid attribute value is unique across all entries.
// Returns ErrUIDNotUnique if another entry with the same uid exists.
func (db *ObaDB) checkUIDUnique(txn *tx.Transaction, dn string, attrs map[string][][]byte) error {
	uidValue := extractCanonicalUID(attrs)
	if uidValue == "" {
		return nil // No uid attribute, nothing to check
	}
	if !isUsersSubtreeDN(dn) {
		return nil // UID uniqueness is enforced for user entries under ou=users
	}

	// Full scan over subtree to include all users.
	iter := db.SearchByDN(txn, "", storage.ScopeSubtree)
	defer iter.Close()

	for iter.Next() {
		existing := iter.Entry()
		if existing == nil || existing.DN == "" || existing.DN == dn {
			continue
		}
		if !isUsersSubtreeDN(existing.DN) {
			continue
		}
		if extractCanonicalUID(existing.Attributes) == uidValue {
			return ErrUIDNotUnique
		}
	}

	if err := iter.Error(); err != nil {
		return err
	}

	return nil
}

func extractCanonicalUID(attrs map[string][][]byte) string {
	for name, values := range attrs {
		if strings.ToLower(name) != "uid" {
			continue
		}
		for _, raw := range values {
			if len(raw) == 0 {
				continue
			}
			uid := strings.ToLower(strings.TrimSpace(string(raw)))
			if uid != "" {
				return uid
			}
		}
	}
	return ""
}

func isUsersSubtreeDN(dn string) bool {
	normalized := normalizeDN(dn)
	if normalized == "" {
		return false
	}
	// Prefix with comma so both "uid=x,ou=users,..." and "ou=users,..." match.
	return strings.Contains(","+normalized, ",ou=users,")
}

// normalizeDN normalizes a DN for consistent storage and lookup.
func normalizeDN(dn string) string {
	return strings.TrimSpace(strings.ToLower(dn))
}

// serializeEntry serializes an entry to bytes.
func serializeEntry(entry *storage.Entry) ([]byte, error) {
	if entry == nil {
		return nil, ErrInvalidEntry
	}

	size := 4 + len(entry.DN) + 4
	for name, values := range entry.Attributes {
		size += 2 + len(name) + 4
		for _, v := range values {
			size += 4 + len(v)
		}
	}

	buf := make([]byte, size)
	offset := 0

	binary.LittleEndian.PutUint32(buf[offset:], uint32(len(entry.DN)))
	offset += 4
	copy(buf[offset:], entry.DN)
	offset += len(entry.DN)

	binary.LittleEndian.PutUint32(buf[offset:], uint32(len(entry.Attributes)))
	offset += 4

	for name, values := range entry.Attributes {
		binary.LittleEndian.PutUint16(buf[offset:], uint16(len(name)))
		offset += 2
		copy(buf[offset:], name)
		offset += len(name)

		binary.LittleEndian.PutUint32(buf[offset:], uint32(len(values)))
		offset += 4

		for _, v := range values {
			binary.LittleEndian.PutUint32(buf[offset:], uint32(len(v)))
			offset += 4
			copy(buf[offset:], v)
			offset += len(v)
		}
	}

	return buf, nil
}

// deserializeEntry deserializes an entry from bytes.
func deserializeEntry(dn string, data []byte) (*storage.Entry, error) {
	if len(data) < 8 {
		return nil, ErrInvalidEntry
	}

	entry := &storage.Entry{
		DN:         dn,
		Attributes: make(map[string][][]byte),
	}

	offset := 0
	dnLen := binary.LittleEndian.Uint32(data[offset:])
	offset += 4 + int(dnLen)

	if offset+4 > len(data) {
		return entry, nil
	}

	attrCount := binary.LittleEndian.Uint32(data[offset:])
	offset += 4

	for i := uint32(0); i < attrCount && offset < len(data); i++ {
		if offset+2 > len(data) {
			break
		}

		nameLen := binary.LittleEndian.Uint16(data[offset:])
		offset += 2

		if offset+int(nameLen) > len(data) {
			break
		}

		name := string(data[offset : offset+int(nameLen)])
		offset += int(nameLen)

		if offset+4 > len(data) {
			break
		}

		valueCount := binary.LittleEndian.Uint32(data[offset:])
		offset += 4

		values := make([][]byte, 0, valueCount)

		for j := uint32(0); j < valueCount && offset < len(data); j++ {
			if offset+4 > len(data) {
				break
			}

			valueLen := binary.LittleEndian.Uint32(data[offset:])
			offset += 4

			if offset+int(valueLen) > len(data) {
				break
			}

			value := make([]byte, valueLen)
			copy(value, data[offset:offset+int(valueLen)])
			offset += int(valueLen)

			values = append(values, value)
		}

		entry.Attributes[name] = values
	}

	return entry, nil
}

// errorIterator is an iterator that returns an error.
type errorIterator struct {
	err error
}

func (it *errorIterator) Next() bool            { return false }
func (it *errorIterator) Entry() *storage.Entry { return nil }
func (it *errorIterator) Error() error          { return it.err }
func (it *errorIterator) Close()                {}

// dnIterator iterates over entries by DN.
type dnIterator struct {
	db         *ObaDB
	radixIter  *radix.RadixIterator
	snapshot   uint64
	activeTxID uint64
	current    *storage.Entry
	err        error
}

func (it *dnIterator) Next() bool {
	for {
		dn, _, _, ok := it.radixIter.Next()
		if !ok {
			return false
		}

		version, err := it.db.versionStore.GetVisibleForTx(dn, it.snapshot, it.activeTxID)
		if err != nil {
			continue
		}

		data := version.GetData()
		// Decrypt if needed
		data, err = it.db.decryptData(data)
		if err != nil {
			it.err = err
			return false
		}

		entry, err := deserializeEntry(dn, data)
		if err != nil {
			it.err = err
			return false
		}

		it.current = entry
		return true
	}
}

func (it *dnIterator) Entry() *storage.Entry { return it.current }
func (it *dnIterator) Error() error          { return it.err }
func (it *dnIterator) Close()                { it.radixIter.Close() }

// filterIterator iterates over entries matching a filter.
type filterIterator struct {
	db            *ObaDB
	radixIter     *radix.RadixIterator
	filterMatcher storage.FilterMatcher
	snapshot      uint64
	activeTxID    uint64
	current       *storage.Entry
	err           error
}

func (it *filterIterator) Next() bool {
	for {
		dn, _, _, ok := it.radixIter.Next()
		if !ok {
			return false
		}

		version, err := it.db.versionStore.GetVisibleForTx(dn, it.snapshot, it.activeTxID)
		if err != nil {
			continue
		}

		data := version.GetData()
		// Decrypt if needed
		data, err = it.db.decryptData(data)
		if err != nil {
			it.err = err
			return false
		}

		entry, err := deserializeEntry(dn, data)
		if err != nil {
			it.err = err
			return false
		}

		if it.filterMatcher != nil {
			if !it.filterMatcher.Match(entry) {
				continue
			}
		}

		it.current = entry
		return true
	}
}

func (it *filterIterator) Entry() *storage.Entry { return it.current }
func (it *filterIterator) Error() error          { return it.err }
func (it *filterIterator) Close()                { it.radixIter.Close() }

// Ensure ObaDB implements StorageEngine interface.
var _ storage.StorageEngine = (*ObaDB)(nil)

// initEncryption initializes encryption if configured.
func (db *ObaDB) initEncryption() error {
	// Check for raw key first
	if len(db.options.EncryptionKey) > 0 {
		key, err := crypto.NewEncryptionKey(db.options.EncryptionKey)
		if err != nil {
			return err
		}
		db.encryptionKey = key
		return nil
	}

	// Check for key file
	if db.options.EncryptionKeyFile != "" {
		key, err := crypto.LoadKeyFromFile(db.options.EncryptionKeyFile)
		if err != nil {
			return err
		}
		db.encryptionKey = key
		return nil
	}

	// No encryption configured
	return nil
}

// IsEncrypted returns true if the database is using encryption.
func (db *ObaDB) IsEncrypted() bool {
	return db.encryptionKey != nil
}

// encryptData encrypts data if encryption is enabled.
func (db *ObaDB) encryptData(data []byte) ([]byte, error) {
	if db.encryptionKey == nil {
		return data, nil
	}
	return db.encryptionKey.Encrypt(data)
}

// decryptData decrypts data if encryption is enabled.
func (db *ObaDB) decryptData(data []byte) ([]byte, error) {
	if db.encryptionKey == nil {
		return data, nil
	}
	return db.encryptionKey.Decrypt(data)
}

// createAllEntriesIterator creates an iterator that iterates over all entries in the database.
func (db *ObaDB) createAllEntriesIterator(snapshot uint64, activeTxID uint64) storage.Iterator {
	// Collect all entries using IterateSubtree
	var entries []iteratorEntry
	err := db.radixTree.IterateSubtree("", func(dn string, pageID storage.PageID, slotID uint16) bool {
		entries = append(entries, iteratorEntry{dn: dn, pageID: pageID, slotID: slotID})
		return true
	})

	return &allEntriesIterator{
		err:        err,
		db:         db,
		entries:    entries,
		index:      0,
		snapshot:   snapshot,
		activeTxID: activeTxID,
	}
}

type iteratorEntry struct {
	dn     string
	pageID storage.PageID
	slotID uint16
}

// allEntriesIterator iterates over all entries in the database.
type allEntriesIterator struct {
	db         *ObaDB
	entries    []iteratorEntry
	index      int
	snapshot   uint64
	activeTxID uint64
	current    *storage.Entry
	err        error
}

func (it *allEntriesIterator) Next() bool {
	for it.err == nil && it.index < len(it.entries) {
		entry := it.entries[it.index]
		it.index++

		version, err := it.db.versionStore.GetVisibleForTx(entry.dn, it.snapshot, it.activeTxID)
		if err != nil {
			continue
		}

		data := version.GetData()
		data, err = it.db.decryptData(data)
		if err != nil {
			it.err = err
			return false
		}

		storageEntry, err := deserializeEntry(entry.dn, data)
		if err != nil {
			it.err = err
			return false
		}

		it.current = storageEntry
		return true
	}
	return false
}

func (it *allEntriesIterator) Entry() *storage.Entry { return it.current }
func (it *allEntriesIterator) Error() error          { return it.err }
func (it *allEntriesIterator) Close()                {}
