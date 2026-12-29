// Package engine provides the ObaDB storage engine implementation.
package engine

import (
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/KilimcininKorOglu/oba/internal/crypto"
	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/schema"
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
	uids            uidNames
	values          namedValues

	// schema is built from the value SchemaValue. The database is its only owner.
	schema atomic.Pointer[schema.Schema]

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

	// changeMu keeps the newest versions, the DN tree and the indexes
	// consistent: a write changes all of them under it. A search that holds it
	// finds in the indexes exactly the newest versions. Take it after commitMu.
	changeMu sync.RWMutex

	// dirty is true when a transaction committed after the WAL image.
	dirty bool

	// content counts how often Replace changed the whole content.
	content atomic.Uint64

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
		db.loadSchema, // The keys of the indexes depend on it.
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

// pageOptions returns the options of the page files. Their pages need no sync of
// their own, because each start reads the entries from the WAL.
func (db *ObaDB) pageOptions() storage.Options {
	return storage.Options{
		PageSize:     db.options.PageSize,
		InitialPages: db.options.InitialPages,
		CreateIfNew:  db.options.CreateIfNotExists,
		ReadOnly:     db.options.ReadOnly,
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
	if db.txManager != nil {
		db.txManager.SetClock(db.snapshotManager.CurrentTimestamp)
	}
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
	// The next start needs the header together with the page that it names.
	return db.pageManager.Sync()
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
func (db *ObaDB) Begin() (any, error) {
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
	return db.commit(txnIface, (*tx.TxManager).CommitData)
}

// CommitLazy commits the transaction without a sync. Others that read the files
// find it when it returns. A crash of the system can lose it, but only together
// with every lazy commit after it, so the database always holds the result of the
// first commits. Sync makes them durable.
func (db *ObaDB) CommitLazy(txnIface any) error {
	return db.commit(txnIface, (*tx.TxManager).CommitLazy)
}

// Sync makes all committed transactions durable.
func (db *ObaDB) Sync() error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return ErrDatabaseClosed
	}
	if db.readOnly {
		return ErrDatabaseReadOnly
	}
	return db.wal.SyncMarked()
}

func (db *ObaDB) commit(txnIface any, write func(*tx.TxManager, *tx.Transaction, []byte) error) error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	txn, err := db.activeTxn(txnIface)
	if err != nil {
		return err
	}

	db.commitMu.Lock()
	defer db.commitMu.Unlock()

	changes := db.versionStore.Changes(txn)
	var data []byte
	for _, change := range changes {
		data = appendChange(data, entryChange(change))
	}
	for _, change := range db.values.changes(txn.ID) {
		data = appendChange(data, change)
	}
	// Wrong definitions must fail before the WAL holds them.
	changed, err := db.changedSchema(txn.ID)
	if err == nil {
		err = write(db.txManager, txn, data)
	}
	if err != nil {
		if undoErr := db.undo(txn, changes); undoErr != nil {
			return errors.Join(err, undoErr)
		}
		return err
	}
	// The timestamp becomes the current one last, so a new transaction sees all
	// changes of this one or none.
	db.versionStore.CommitVersion(txn, db.snapshotManager.CurrentTimestamp()+1)
	db.values.commit(txn.ID)
	if changed != nil {
		db.schema.Store(changed)
	}
	db.snapshotManager.AdvanceTimestamp()
	db.dirty = db.dirty || len(data) > 0
	return nil
}

// activeTxn is writeTxn for a transaction that has not ended.
func (db *ObaDB) activeTxn(txnIface any) (*tx.Transaction, error) {
	txn, err := db.writeTxn(txnIface)
	if err != nil {
		return nil, err
	}
	if !txn.IsActive() {
		return nil, tx.ErrTxNotActive
	}
	return txn, nil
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
func (db *ObaDB) Get(txnIface any, dn string) (*storage.Entry, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return nil, ErrDatabaseClosed
	}
	name, err := db.entryName(dn)
	if err != nil {
		return nil, err
	}
	return db.view(txnIface).entry(string(name.Key()))
}

// GetKey retrieves an entry by its key.
func (db *ObaDB) GetKey(txnIface any, key schema.Key) (*storage.Entry, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return nil, ErrDatabaseClosed
	}
	return db.view(txnIface).entry(string(key))
}

// entryName reads the DN of an entry. The root of the tree is no entry.
func (db *ObaDB) entryName(dn string) (schema.DN, error) {
	name, err := db.Schema().ParseDN(dn)
	if err != nil {
		return name, fmt.Errorf("%w: %w", ErrInvalidDN, err)
	}
	if name.Depth() == 0 {
		return name, ErrInvalidDN
	}
	return name, nil
}

// Put stores an entry and sets its key.
func (db *ObaDB) Put(txnIface any, entry *storage.Entry) error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	txn, err := db.writeTxn(txnIface)
	if err != nil {
		return err
	}

	if entry == nil {
		return ErrInvalidEntry
	}
	name, err := db.entryName(entry.DN)
	if err != nil {
		return err
	}
	entry.DN, entry.Key = name.String(), name.Key()
	key := string(entry.Key)
	if len(key) > MaxDNSize {
		return fmt.Errorf("%w: a key of %d bytes, limit %d", ErrEntryTooLarge, len(key), MaxDNSize)
	}

	data, err := db.encodeEntry(entry)
	if err != nil {
		return err
	}

	db.changeMu.Lock()
	defer db.changeMu.Unlock()
	oldEntry, err := db.indexEntry(db.versionStore.NewestEntry(key))
	if err != nil {
		return err
	}

	pageID, err := db.createVersion(txn, entry, data)
	if err != nil {
		return err
	}

	if err := db.setTreeEntry(key, pageID, true); err != nil {
		return err
	}
	newEntry := &index.Entry{DN: key, Attributes: entry.Attributes, PageID: pageID}
	return db.indexManager.UpdateIndexes(oldEntry, newEntry)
}

// encodeEntry returns the stored form of an entry, encrypted if the database is.
func (db *ObaDB) encodeEntry(entry *storage.Entry) ([]byte, error) {
	data, err := serializeEntry(entry)
	if err != nil {
		return nil, err
	}
	return db.encryptData(data)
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

	name, err := db.entryName(dn)
	if err != nil {
		return err
	}
	key := string(name.Key())

	if _, err := db.versionStore.GetVisibleForTx(key, txn.Snapshot, txn.ID); err != nil {
		return entryError(err)
	}

	db.changeMu.Lock()
	defer db.changeMu.Unlock()
	oldEntry, err := db.indexEntry(db.versionStore.NewestEntry(key))
	if err != nil {
		return err
	}

	// Delete version in version store
	if err := db.versionStore.DeleteVersion(txn, key); err != nil {
		return err
	}
	if err := db.setTreeEntry(key, 0, false); err != nil {
		return err
	}
	return db.indexManager.UpdateIndexes(oldEntry, nil)
}

// HasChildren returns true if the entry at the given DN has child entries.
func (db *ObaDB) HasChildren(txnIface any, dn string) (bool, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return false, ErrDatabaseClosed
	}

	name, err := db.entryName(dn)
	if err != nil {
		return false, err
	}
	return db.radixTree.HasChildren(string(name.Key()))
}

// CreateIndex creates a new index for the given attribute and fills it with the
// entries that exist.
func (db *ObaDB) CreateIndex(attribute string, indexType storage.IndexType) error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return ErrDatabaseClosed
	}

	if db.readOnly {
		return ErrDatabaseReadOnly
	}

	db.changeMu.Lock()
	defer db.changeMu.Unlock()
	if err := db.indexManager.CreateIndex(attribute, index.IndexType(indexType)); err != nil {
		return err
	}
	if err := db.fillIndex(attribute); err != nil {
		return errors.Join(err, db.indexManager.DropIndex(attribute))
	}
	return nil
}

// fillIndex adds the newest state of every entry to a new index.
func (db *ObaDB) fillIndex(attribute string) error {
	for _, state := range db.versionStore.NewestEntries() {
		entry, err := db.indexEntry(state)
		if err != nil {
			return err
		}
		if entry == nil {
			continue
		}
		if err := db.indexManager.Fill(attribute, entry); err != nil {
			return err
		}
	}
	return nil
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
