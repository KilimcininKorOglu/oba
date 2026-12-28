// Package mvcc provides Multi-Version Concurrency Control for ObaDB.
package mvcc

import (
	"encoding/binary"
	"maps"
	"slices"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/tx"
)

// VersionStore manages version chains for all entries.
// It provides methods to create, read, and delete versions with proper
// visibility rules based on transaction snapshots.
type VersionStore struct {
	// versions maps DN (Distinguished Name) to the latest version in the chain.
	versions map[string]*Version

	// pageManager handles page allocation and I/O.
	pageManager *storage.PageManager

	// cache provides LRU caching for frequently accessed entries.
	cache *EntryCache

	// mu protects concurrent access to the versions map.
	mu sync.RWMutex

	// activeWriters tracks which DNs have uncommitted writes.
	// This is used to detect write-write conflicts.
	activeWriters map[string]uint64

	// recent holds the last commits in their order, back to the oldest snapshot
	// of the last garbage collection.
	recent []commit

	// writerMu protects activeWriters and recent.
	writerMu sync.RWMutex
}

// commit is one commit and the DNs that it changed.
type commit struct {
	timestamp uint64
	dns       []string
}

// NewVersionStore creates a new VersionStore with the given PageManager.
func NewVersionStore(pm *storage.PageManager) *VersionStore {
	return NewVersionStoreWithCache(pm, DefaultCacheSize)
}

// NewVersionStoreWithCache creates a new VersionStore with a specified cache size.
func NewVersionStoreWithCache(pm *storage.PageManager, cacheSize int) *VersionStore {
	return &VersionStore{
		versions:      make(map[string]*Version),
		pageManager:   pm,
		cache:         NewEntryCache(cacheSize),
		activeWriters: make(map[string]uint64),
	}
}

// latest returns the newest version of dn, or nil. The caller holds vs.mu.
func (vs *VersionStore) latest(dn string) *Version {
	if version := vs.versions[dn]; version != nil {
		return version
	}
	if vs.cache != nil {
		if cached := vs.cache.Get(dn); cached != nil {
			return cached.Version
		}
	}
	return nil
}

func checkActive(txn *tx.Transaction) error {
	if txn == nil {
		return ErrNilTransaction
	}
	if !txn.IsActive() {
		return ErrTransactionAborted
	}
	return nil
}

// claimWriter makes the transaction the only writer of dn until it ends.
func (vs *VersionStore) claimWriter(dn string, txn *tx.Transaction) error {
	if err := checkActive(txn); err != nil {
		return err
	}
	vs.writerMu.Lock()
	defer vs.writerMu.Unlock()
	if writer, exists := vs.activeWriters[dn]; exists && writer != txn.ID {
		return ErrVersionConflict
	}
	vs.activeWriters[dn] = txn.ID
	return nil
}

// GetVisible returns the version of the entry visible to the given snapshot.
// It traverses the version chain to find the appropriate version.
//
// Visibility rules:
// 1. Start from the latest version
// 2. For each version in the chain:
//   - If uncommitted (CommitTS == 0): visible only to the creating transaction
//   - If committed (CommitTS > 0): visible if CommitTS <= snapshot
//
// 3. Return the first visible version found
// 4. If the visible version is deleted, return ErrVersionDeleted
// 5. If no visible version exists, return ErrNoVisibleVersion
func (vs *VersionStore) GetVisible(dn string, snapshot uint64) (*Version, error) {
	return vs.GetVisibleForTx(dn, snapshot, 0)
}

// GetVisibleForTx returns the version visible to a specific transaction.
// The activeTxID parameter allows uncommitted versions to be visible to their
// creating transaction.
func (vs *VersionStore) GetVisibleForTx(dn string, snapshot uint64, activeTxID uint64) (*Version, error) {
	vs.mu.RLock()
	version := vs.latest(dn)
	vs.mu.RUnlock()

	for ; version != nil; version = version.GetPrev() {
		if !version.IsVisibleTo(snapshot, activeTxID) {
			continue
		}
		if version.IsDeleted() {
			return nil, ErrVersionDeleted
		}
		return version.Clone(), nil
	}
	return nil, ErrVersionNotFound
}

// CreateVersion creates a new version for the given DN.
// The new version is linked to the previous version (if any) and becomes
// the latest version in the chain.
//
// The version is initially uncommitted (CommitTS == 0) and will be committed
// when the transaction commits.
func (vs *VersionStore) CreateVersion(txn *tx.Transaction, dn string, data []byte) error {
	_, _, err := vs.CreateVersionWithLocation(txn, dn, data)
	return err
}

// CreateVersionWithLocation creates a new version and returns its storage location.
func (vs *VersionStore) CreateVersionWithLocation(txn *tx.Transaction, dn string, data []byte) (storage.PageID, uint16, error) {
	if err := vs.claimWriter(dn, txn); err != nil {
		return 0, 0, err
	}

	// Allocate a page for the new version data
	pageID, slotID, err := vs.allocateStorage(data)
	if err != nil {
		// The DN stays with the transaction, because it can hold an earlier
		// write to it. The rollback or the commit releases it.
		return 0, 0, err
	}

	// Create the new version
	newVersion := NewVersion(txn.ID, data, pageID, slotID)

	// Link to the previous version
	vs.mu.Lock()
	if prevVersion := vs.latest(dn); prevVersion != nil {
		newVersion.SetPrev(prevVersion)
	}
	vs.versions[dn] = newVersion
	vs.mu.Unlock()

	// Add the page to the transaction's write set
	txn.AddToWriteSet(pageID)

	// Write-through: update cache
	if vs.cache != nil {
		vs.cache.Put(dn, newVersion, pageID, slotID)
	}

	return pageID, slotID, nil
}

// DeleteVersion marks the entry as deleted by creating a delete version.
// The delete version is linked to the previous version chain.
func (vs *VersionStore) DeleteVersion(txn *tx.Transaction, dn string) error {
	if err := checkActive(txn); err != nil {
		return err
	}

	vs.mu.RLock()
	latestVersion := vs.latest(dn)
	vs.mu.RUnlock()
	if latestVersion == nil {
		return ErrVersionNotFound
	}

	if err := vs.claimWriter(dn, txn); err != nil {
		return err
	}

	// Get the storage location from the latest version
	pageID, slotID := latestVersion.GetLocation()

	// Create a delete version
	deleteVersion := NewDeletedVersion(txn.ID, pageID, slotID)

	// Link to the previous version
	vs.mu.Lock()
	deleteVersion.SetPrev(vs.versions[dn])
	vs.versions[dn] = deleteVersion
	vs.mu.Unlock()

	// Add the page to the transaction's write set
	txn.AddToWriteSet(pageID)

	// Write-through: remove from cache
	if vs.cache != nil {
		vs.cache.Delete(dn)
	}

	return nil
}

// CommitVersion commits all versions created by the given transaction.
// This sets the CommitTS on all uncommitted versions created by the transaction.
func (vs *VersionStore) CommitVersion(txn *tx.Transaction, commitTS uint64) {
	if txn == nil {
		return
	}

	vs.mu.RLock()
	defer vs.mu.RUnlock()

	dns := vs.writtenBy(txn.ID)
	if len(dns) == 0 {
		return
	}
	for _, dn := range dns {
		for current := vs.versions[dn]; current != nil; current = current.GetPrev() {
			if current.GetTxID() == txn.ID && !current.IsCommitted() {
				current.Commit(commitTS)
			}
		}
	}

	// One step, so that ChangedSince always finds the DNs in one of both.
	vs.writerMu.Lock()
	defer vs.writerMu.Unlock()
	for _, dn := range dns {
		delete(vs.activeWriters, dn)
	}
	vs.recent = append(vs.recent, commit{timestamp: commitTS, dns: dns})
}

// ChangedSince returns every DN whose newest version a reader with this snapshot
// may not see: those with uncommitted changes and those with later commits. A DN
// can come more than once.
func (vs *VersionStore) ChangedSince(snapshot uint64) []string {
	vs.writerMu.RLock()
	defer vs.writerMu.RUnlock()

	dns := slices.Collect(maps.Keys(vs.activeWriters))
	for _, commit := range slices.Backward(vs.recent) {
		if commit.timestamp <= snapshot {
			break
		}
		dns = append(dns, commit.dns...)
	}
	return dns
}

// NewestEntry returns the newest state of an entry, also an uncommitted one. An
// entry that does not exist is a deleted one.
func (vs *VersionStore) NewestEntry(dn string) EntryState {
	vs.mu.RLock()
	defer vs.mu.RUnlock()
	if version := vs.versions[dn]; version != nil {
		return newEntryState(dn, version)
	}
	return EntryState{DN: dn, Deleted: true}
}

// NewestEntries returns NewestEntry of all entries, the deleted ones included.
func (vs *VersionStore) NewestEntries() []EntryState {
	vs.mu.RLock()
	defer vs.mu.RUnlock()

	entries := make([]EntryState, 0, len(vs.versions))
	for dn, version := range vs.versions {
		entries = append(entries, newEntryState(dn, version))
	}
	return entries
}

// writtenBy returns the DNs with uncommitted changes of the transaction.
func (vs *VersionStore) writtenBy(txID uint64) []string {
	vs.writerMu.RLock()
	defer vs.writerMu.RUnlock()

	var dns []string
	for dn, writer := range vs.activeWriters {
		if writer == txID {
			dns = append(dns, dn)
		}
	}
	return dns
}

// EntryState is the content of an entry at one point in time.
type EntryState struct {
	DN      string
	Data    []byte
	PageID  storage.PageID
	Deleted bool
}

func newEntryState(dn string, version *Version) EntryState {
	pageID, _ := version.GetLocation()
	return EntryState{
		DN:      dn,
		Data:    version.GetData(),
		PageID:  pageID,
		Deleted: version.IsDeleted(),
	}
}

// Changes returns the state of every entry that the uncommitted transaction
// wrote.
func (vs *VersionStore) Changes(txn *tx.Transaction) []EntryState {
	vs.mu.RLock()
	defer vs.mu.RUnlock()

	var changes []EntryState
	for _, dn := range vs.writtenBy(txn.ID) {
		// A failed write leaves the DN with the transaction but adds no version.
		version := vs.versions[dn]
		if version != nil && version.GetTxID() == txn.ID && !version.IsCommitted() {
			changes = append(changes, newEntryState(dn, version))
		}
	}
	return changes
}

// CommittedEntry returns the last committed state of an entry. It returns false
// when no such entry exists.
func (vs *VersionStore) CommittedEntry(dn string) (EntryState, bool) {
	vs.mu.RLock()
	defer vs.mu.RUnlock()
	return vs.committedEntry(dn)
}

func (vs *VersionStore) committedEntry(dn string) (EntryState, bool) {
	for current := vs.versions[dn]; current != nil; current = current.GetPrev() {
		if current.IsCommitted() {
			return newEntryState(dn, current), !current.IsDeleted()
		}
	}
	return EntryState{}, false
}

// LiveStates returns the states that an entry has or can still get when the open
// transactions end: the last committed one and the newest uncommitted one. own
// is true when that uncommitted state, always the first one, is from txn.
func (vs *VersionStore) LiveStates(txn *tx.Transaction, dn string) (states []EntryState, own bool) {
	vs.mu.RLock()
	defer vs.mu.RUnlock()

	if newest := vs.versions[dn]; newest != nil && !newest.IsCommitted() {
		states = append(states, newEntryState(dn, newest))
		own = newest.GetTxID() == txn.ID
	}
	if committed, exists := vs.committedEntry(dn); exists {
		states = append(states, committed)
	}
	return states, own
}

// CommittedEntries returns the last committed state of all entries.
func (vs *VersionStore) CommittedEntries() []EntryState {
	vs.mu.RLock()
	defer vs.mu.RUnlock()

	entries := make([]EntryState, 0, len(vs.versions))
	for dn := range vs.versions {
		if entry, ok := vs.committedEntry(dn); ok {
			entries = append(entries, entry)
		}
	}
	return entries
}

// RollbackVersion removes all uncommitted versions created by the given transaction.
// This restores the version chain to its state before the transaction started.
func (vs *VersionStore) RollbackVersion(txn *tx.Transaction) {
	if txn == nil {
		return
	}

	vs.mu.Lock()
	defer vs.mu.Unlock()

	for _, dn := range vs.writtenBy(txn.ID) {
		// Find the first version not created by this transaction
		current := vs.versions[dn]
		for current != nil && current.GetTxID() == txn.ID && !current.IsCommitted() {
			current = current.GetPrev()
		}

		if current == nil {
			// All versions were from this transaction, remove the entry
			delete(vs.versions, dn)
		} else {
			vs.versions[dn] = current
		}

		// The cache can hold an uncommitted version
		if vs.cache != nil {
			vs.cache.Delete(dn)
		}

		// Clear the active writer for this DN
		vs.clearActiveWriter(dn, txn.ID)
	}
}

// allocateStorage allocates storage for version data.
// Returns the PageID and SlotID where the data is stored.
func (vs *VersionStore) allocateStorage(data []byte) (storage.PageID, uint16, error) {
	if vs.pageManager == nil {
		// If no page manager, use dummy values (for testing without persistence)
		return 0, 0, nil
	}

	// Allocate a data page for the version
	pageID, err := vs.pageManager.AllocatePage(storage.PageTypeData)
	if err != nil {
		return 0, 0, err
	}

	// For simplicity, we use slot 0 for each version
	// In a real implementation, we would use a slotted page format
	slotID := uint16(0)

	// Write the data to the page
	page, err := vs.pageManager.ReadPage(pageID)
	if err != nil {
		return 0, 0, err
	}

	// Store the data length and data in the page
	if len(data)+4 <= len(page.Data) {
		// Write data length (4 bytes) + data
		binary.LittleEndian.PutUint32(page.Data, uint32(len(data))) // #nosec G115 -- the data fits one page
		copy(page.Data[4:], data)
		page.Header.ItemCount = 1

		if err := vs.pageManager.WritePage(page); err != nil {
			return 0, 0, err
		}
	}

	return pageID, slotID, nil
}

// clearActiveWriter removes the active writer for a DN if it matches the given txID.
func (vs *VersionStore) clearActiveWriter(dn string, txID uint64) {
	vs.writerMu.Lock()
	defer vs.writerMu.Unlock()

	if existingTxID, exists := vs.activeWriters[dn]; exists && existingTxID == txID {
		delete(vs.activeWriters, dn)
	}
}

// GetLatestVersion returns the latest version for a DN (regardless of visibility).
// This is useful for debugging and testing.
func (vs *VersionStore) GetLatestVersion(dn string) *Version {
	vs.mu.RLock()
	defer vs.mu.RUnlock()
	return vs.versions[dn]
}

// LoadedTimestamp is the commit timestamp of the entries that a database holds
// when it opens.
const LoadedTimestamp = 1

// LoadCommittedVersion loads a committed version from disk into the version store.
// This is used during database initialization to restore persisted data.
func (vs *VersionStore) LoadCommittedVersion(dn string, data []byte, pageID storage.PageID, slotID uint16) {
	version := NewVersion(0, data, pageID, slotID)
	version.CommitTS = LoadedTimestamp

	vs.mu.Lock()
	vs.versions[dn] = version
	vs.mu.Unlock()
}

// Forget removes an entry that a replayed transaction deleted.
func (vs *VersionStore) Forget(dn string) {
	vs.mu.Lock()
	delete(vs.versions, dn)
	vs.mu.Unlock()
}

// GetVersionChain returns all versions in the chain for a DN.
// This is useful for debugging and testing.
func (vs *VersionStore) GetVersionChain(dn string) []*Version {
	vs.mu.RLock()
	latestVersion := vs.versions[dn]
	vs.mu.RUnlock()

	if latestVersion == nil {
		return nil
	}

	var chain []*Version
	current := latestVersion
	for current != nil {
		chain = append(chain, current.Clone())
		current = current.GetPrev()
	}

	return chain
}

// EntryCount returns the number of entries in the version store.
func (vs *VersionStore) EntryCount() int {
	vs.mu.RLock()
	defer vs.mu.RUnlock()
	return len(vs.versions)
}

// HasEntry returns true if an entry exists for the given DN.
func (vs *VersionStore) HasEntry(dn string) bool {
	vs.mu.RLock()
	defer vs.mu.RUnlock()
	_, exists := vs.versions[dn]
	return exists
}

// Clear removes all versions from the store.
// This is useful for testing.
func (vs *VersionStore) Clear() {
	vs.mu.Lock()
	defer vs.mu.Unlock()

	vs.writerMu.Lock()
	defer vs.writerMu.Unlock()

	vs.versions = make(map[string]*Version)
	vs.activeWriters = make(map[string]uint64)
	vs.recent = nil
	if vs.cache != nil {
		vs.cache.Clear()
	}
}

// GarbageCollect removes old versions that are no longer visible to any active snapshot.
// The oldestActiveSnapshot parameter is the oldest snapshot timestamp that is still active.
// Versions with CommitTS < oldestActiveSnapshot and that have newer committed versions
// can be safely removed.
func (vs *VersionStore) GarbageCollect(oldestActiveSnapshot uint64) int {
	vs.mu.Lock()
	defer vs.mu.Unlock()

	removedCount := 0
	vs.forgetCommits(oldestActiveSnapshot)

	for dn, latestVersion := range vs.versions {
		removedCount += dropOldVersions(latestVersion, oldestActiveSnapshot)

		// If the latest version is deleted and committed, and there are no
		// active snapshots that could see the non-deleted version, remove the entry
		if latestVersion.IsDeleted() && latestVersion.IsCommitted() {
			if latestVersion.GetCommitTS() < oldestActiveSnapshot {
				delete(vs.versions, dn)
				removedCount++
			}
		}
	}

	return removedCount
}

// forgetCommits removes the commits that every reader sees.
func (vs *VersionStore) forgetCommits(oldestSnapshot uint64) {
	vs.writerMu.Lock()
	defer vs.writerMu.Unlock()
	vs.recent = slices.DeleteFunc(vs.recent, func(c commit) bool { return c.timestamp <= oldestSnapshot })
}

// dropOldVersions removes every version before the newest one that the snapshot
// sees, and returns how many it removed.
func dropOldVersions(latest *Version, snapshot uint64) int {
	for v := latest; v != nil; v = v.GetPrev() {
		if !v.IsCommitted() || v.GetCommitTS() > snapshot {
			continue
		}
		removed := 0
		for old := v.GetPrev(); old != nil; old = old.GetPrev() {
			removed++
		}
		v.SetPrev(nil)
		return removed
	}
	return 0
}

// Stats returns statistics about the version store.
type VersionStoreStats struct {
	EntryCount       int
	TotalVersions    int
	ActiveWriters    int
	AverageChainLen  float64
	MaxChainLen      int
	DeletedEntries   int
	UncommittedCount int
}

// Stats returns current statistics about the version store.
func (vs *VersionStore) Stats() VersionStoreStats {
	vs.mu.RLock()
	defer vs.mu.RUnlock()

	vs.writerMu.RLock()
	defer vs.writerMu.RUnlock()

	stats := VersionStoreStats{
		EntryCount:    len(vs.versions),
		ActiveWriters: len(vs.activeWriters),
	}

	totalChainLen := 0
	for _, version := range vs.versions {
		chainLen := version.ChainLength()
		totalChainLen += chainLen
		stats.TotalVersions += chainLen

		if chainLen > stats.MaxChainLen {
			stats.MaxChainLen = chainLen
		}

		if version.IsDeleted() {
			stats.DeletedEntries++
		}

		// Count uncommitted versions
		current := version
		for current != nil {
			if !current.IsCommitted() {
				stats.UncommittedCount++
			}
			current = current.GetPrev()
		}
	}

	if stats.EntryCount > 0 {
		stats.AverageChainLen = float64(totalChainLen) / float64(stats.EntryCount)
	}

	return stats
}
