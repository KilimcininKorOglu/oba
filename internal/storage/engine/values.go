package engine

import (
	"bytes"
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/storage/mvcc"
)

// namedValues holds small values next to the entries. No search returns them.
// They change in the same transaction as the entries, so a value that describes
// the entries, such as the position in a replicated log, always fits them.
type namedValues struct {
	mu        sync.RWMutex
	committed map[string][]byte

	// pending holds the changes of each open transaction. A nil value is a
	// delete.
	pending map[uint64]map[string][]byte
}

// set changes a value in the transaction. A nil value deletes it.
func (v *namedValues) set(txID uint64, name string, value []byte) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.pending == nil {
		v.pending = make(map[uint64]map[string][]byte)
	}
	if v.pending[txID] == nil {
		v.pending[txID] = make(map[string][]byte)
	}
	v.pending[txID][name] = value
}

// get returns the value as the transaction sees it.
func (v *namedValues) get(txID uint64, name string) ([]byte, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if value, changed := v.pending[txID][name]; changed {
		return bytes.Clone(value), value != nil
	}
	value, exists := v.committed[name]
	return bytes.Clone(value), exists
}

// changes returns the changes of a transaction, sorted by name.
func (v *namedValues) changes(txID uint64) []walChange {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return valueChanges(v.pending[txID])
}

// all returns the committed values as changes, sorted by name.
func (v *namedValues) all() []walChange {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return valueChanges(v.committed)
}

func valueChanges(values map[string][]byte) []walChange {
	changes := make([]walChange, 0, len(values))
	for _, name := range slices.Sorted(maps.Keys(values)) {
		op := changeSetValue
		if values[name] == nil {
			op = changeDeleteValue
		}
		changes = append(changes, walChange{op: op, state: mvcc.EntryState{DN: name, Data: values[name]}})
	}
	return changes
}

// commit makes the changes of the transaction visible.
func (v *namedValues) commit(txID uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for name, value := range v.pending[txID] {
		v.store(name, value)
	}
	delete(v.pending, txID)
}

// store changes a committed value. The caller holds the lock.
func (v *namedValues) store(name string, value []byte) {
	if value == nil {
		delete(v.committed, name)
		return
	}
	if v.committed == nil {
		v.committed = make(map[string][]byte)
	}
	v.committed[name] = value
}

// load changes a committed value from the WAL.
func (v *namedValues) load(change walChange) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if change.op == changeDeleteValue {
		v.store(change.state.DN, nil)
		return
	}
	// The copy also turns no data into an empty value, which is no delete.
	v.store(change.state.DN, append([]byte{}, change.state.Data...))
}

// drop forgets the changes of a transaction.
func (v *namedValues) drop(txID uint64) {
	v.mu.Lock()
	defer v.mu.Unlock()
	delete(v.pending, txID)
}

// clear removes the committed values.
func (v *namedValues) clear() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.committed = nil
}

// SetValue stores a named value in the transaction.
func (db *ObaDB) SetValue(txnIface any, name string, value []byte) error {
	return db.changeValue(txnIface, name, append([]byte{}, value...))
}

// DeleteValue removes a named value in the transaction. A missing value is no
// error.
func (db *ObaDB) DeleteValue(txnIface any, name string) error {
	return db.changeValue(txnIface, name, nil)
}

func (db *ObaDB) changeValue(txnIface any, name string, value []byte) error {
	db.mu.RLock()
	defer db.mu.RUnlock()

	txn, err := db.activeTxn(txnIface)
	if err != nil {
		return err
	}
	db.values.set(txn.ID, name, value)
	return nil
}

// Value returns a named value as the transaction sees it, and tells if it
// exists. Without a transaction it returns the committed value.
func (db *ObaDB) Value(txnIface any, name string) ([]byte, bool, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return nil, false, ErrDatabaseClosed
	}
	var txID uint64 // No transaction has the ID 0.
	if txnIface != nil {
		txn, err := db.activeTxn(txnIface)
		if err != nil {
			return nil, false, err
		}
		txID = txn.ID
	}
	value, exists := db.values.get(txID, name)
	return value, exists, nil
}

// Values returns the committed values whose names start with prefix.
func (db *ObaDB) Values(prefix string) (map[string][]byte, error) {
	db.mu.RLock()
	defer db.mu.RUnlock()

	if db.closed {
		return nil, ErrDatabaseClosed
	}
	found := make(map[string][]byte)
	for _, value := range db.values.all() {
		if strings.HasPrefix(value.state.DN, prefix) {
			found[value.state.DN] = bytes.Clone(value.state.Data)
		}
	}
	return found, nil
}
