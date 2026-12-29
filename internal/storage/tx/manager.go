// Package tx provides transaction management for ObaDB.
package tx

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// Transaction manager errors.
var (
	ErrTxNotFound     = errors.New("transaction not found")
	ErrTxNotActive    = errors.New("transaction is not active")
	ErrTxAlreadyEnded = errors.New("transaction has already ended")
	ErrWALWriteFailed = errors.New("failed to write WAL record")
	ErrWriteConflict  = errors.New("write conflict detected")
	ErrNilWAL         = errors.New("WAL is nil")
	ErrNilTransaction = errors.New("transaction is nil")
)

// TxManager manages transaction lifecycle: begin, commit, and rollback.
// It assigns unique transaction IDs, tracks active transactions, and
// manages the commit protocol.
type TxManager struct {
	// nextTxID is the next transaction ID to assign (atomic).
	nextTxID uint64

	// activeTx maps transaction IDs to active transactions.
	activeTx map[uint64]*Transaction

	// wal is the Write-Ahead Log for durability.
	wal *storage.WAL

	// clock returns the timestamp of the last commit that readers see. Without a
	// clock the ID of a transaction is its snapshot.
	clock func() uint64

	// mu protects activeTx map.
	mu sync.RWMutex

	// commitMu serializes commits to prevent conflicts.
	commitMu sync.Mutex
}

// NewTxManager creates a new transaction manager with the given WAL.
func NewTxManager(wal *storage.WAL) *TxManager {
	return &TxManager{
		nextTxID: 1, // Start from 1, 0 is reserved
		activeTx: make(map[uint64]*Transaction),
		wal:      wal,
	}
}

// Begin starts a new transaction and returns it.
// The transaction is assigned a unique, monotonically increasing ID.
// The WAL holds only committed transactions, so Begin writes nothing to it.
func (tm *TxManager) Begin() (*Transaction, error) {
	if tm.wal == nil {
		return nil, ErrNilWAL
	}

	// Atomically get and increment the next transaction ID
	txID := atomic.AddUint64(&tm.nextTxID, 1) - 1

	// Get current WAL LSN for the transaction start
	startLSN := tm.wal.CurrentLSN()

	// Create the transaction
	tx := NewTransaction(txID, startLSN)

	// The snapshot is taken under the lock, so OldestSnapshot never misses a
	// transaction that has an older one.
	tm.mu.Lock()
	defer tm.mu.Unlock()
	if tm.clock != nil {
		tx.Snapshot = tm.clock()
	}
	tm.activeTx[txID] = tx
	return tx, nil
}

// SetClock sets the source of the snapshots. Call it before the first Begin.
func (tm *TxManager) SetClock(clock func() uint64) {
	tm.clock = clock
}

// OldestSnapshot returns the oldest snapshot of the active transactions, and
// false when no transaction is active. Without a clock the snapshots are no
// timestamps, so it finds none.
func (tm *TxManager) OldestSnapshot() (uint64, bool) {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	oldest, found := uint64(0), false
	if tm.clock == nil {
		return oldest, found
	}
	for _, tx := range tm.activeTx {
		if !found || tx.Snapshot < oldest {
			oldest, found = tx.Snapshot, true
		}
	}
	return oldest, found
}

// Commit commits a transaction without changes. See CommitData.
func (tm *TxManager) Commit(tx *Transaction) error {
	return tm.CommitData(tx, nil)
}

// CommitData commits the transaction and returns when it is durable. The
// commit protocol:
// 1. Validate write set (no conflicts)
// 2. Write the commit record with the changes to the WAL and sync it
// 3. Mark transaction as committed
// 4. Remove from active transactions
//
// The changes and the commit are one record, so a crash keeps all changes of a
// transaction or none. When CommitData returns an error, the transaction is
// still active and the WAL does not hold it.
func (tm *TxManager) CommitData(tx *Transaction, changes []byte) error {
	return tm.commit(tx, storage.WALCommit, changes, tm.wal.AppendSync)
}

// CommitLazy is CommitData without the sync. The transaction is in the file, so a
// backup of the running server has it. A crash of the system can lose it, but only
// together with every lazy one after it. WAL.Sync makes it durable.
func (tm *TxManager) CommitLazy(tx *Transaction, changes []byte) error {
	return tm.commit(tx, storage.WALCommitLazy, changes, tm.wal.AppendWritten)
}

func (tm *TxManager) commit(tx *Transaction, recordType storage.WALType, changes []byte, write func(*storage.WALRecord) (uint64, error)) error {
	if err := tm.checkActive(tx); err != nil {
		return err
	}

	// Serialize commits to prevent conflicts
	tm.commitMu.Lock()
	defer tm.commitMu.Unlock()

	// Validate write set (check for conflicts with other committed transactions)
	if err := tm.validateWriteSet(tx); err != nil {
		return err
	}

	record := storage.NewWALRecord(0, tx.ID, recordType)
	record.NewData = changes
	if _, err := write(record); err != nil {
		return fmt.Errorf("%w: %w", ErrWALWriteFailed, err)
	}

	tm.end(tx, TxCommitted)
	return nil
}

// checkActive returns an error when tx is not an active transaction of tm.
func (tm *TxManager) checkActive(tx *Transaction) error {
	if tx == nil {
		return ErrNilTransaction
	}
	if tm.wal == nil {
		return ErrNilWAL
	}
	if !tx.IsActive() {
		return ErrTxNotActive
	}
	if tm.GetTransaction(tx.ID) == nil {
		return ErrTxNotFound
	}
	return nil
}

// end sets the final state of the transaction and forgets it.
func (tm *TxManager) end(tx *Transaction, state TxState) {
	tx.SetState(state)

	tm.mu.Lock()
	delete(tm.activeTx, tx.ID)
	tm.mu.Unlock()
}

// Rollback aborts the transaction. The WAL never got its changes, so Rollback
// writes nothing to it.
func (tm *TxManager) Rollback(tx *Transaction) error {
	if err := tm.checkActive(tx); err != nil {
		return err
	}

	// Clear the write set (cleanup)
	tx.ClearWriteSet()

	tm.end(tx, TxAborted)
	return nil
}

// GetActiveTransactions returns a list of all active transactions.
// The returned transactions are clones to prevent external modification.
func (tm *TxManager) GetActiveTransactions() []*Transaction {
	tm.mu.RLock()
	defer tm.mu.RUnlock()

	result := make([]*Transaction, 0, len(tm.activeTx))
	for _, tx := range tm.activeTx {
		result = append(result, tx.Clone())
	}
	return result
}

// GetTransaction returns the transaction with the given ID if it's active.
// Returns nil if the transaction is not found or not active.
func (tm *TxManager) GetTransaction(txID uint64) *Transaction {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	return tm.activeTx[txID]
}

// ActiveCount returns the number of active transactions.
func (tm *TxManager) ActiveCount() int {
	tm.mu.RLock()
	defer tm.mu.RUnlock()
	return len(tm.activeTx)
}

// validateWriteSet checks for write conflicts with other transactions.
// In a simple implementation, we check if any page in the write set
// is also in another active transaction's write set.
func (tm *TxManager) validateWriteSet(tx *Transaction) error {
	writeSet := tx.GetWriteSet()
	if len(writeSet) == 0 {
		return nil
	}

	tm.mu.RLock()
	defer tm.mu.RUnlock()

	for _, otherTx := range tm.activeTx {
		if otherTx.ID == tx.ID {
			continue
		}

		otherWriteSet := otherTx.GetWriteSet()
		for _, pageID := range writeSet {
			if slices.Contains(otherWriteSet, pageID) {
				return ErrWriteConflict
			}
		}
	}

	return nil
}

// NextTxID returns the next transaction ID that will be assigned.
// This is useful for testing and debugging.
func (tm *TxManager) NextTxID() uint64 {
	return atomic.LoadUint64(&tm.nextTxID)
}
