package engine

import (
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/tx"
)

// ErrContentReplaced means that Replace changed the content during a search, so
// the search cannot give a result that fits together. A new search works.
var ErrContentReplaced = errors.New("the database content was replaced during the search")

// readView is what one reader sees.
type readView struct {
	db         *ObaDB
	snapshot   uint64
	activeTxID uint64
	content    uint64 // the value of ObaDB.content at the start
}

// view returns the view of a transaction, or of the present moment without one.
func (db *ObaDB) view(txnIface any) readView {
	view := readView{db: db, content: db.content.Load()}
	if txn, ok := txnIface.(*tx.Transaction); ok && txn != nil {
		view.snapshot, view.activeTxID = txn.Snapshot, txn.ID
		return view
	}
	view.snapshot = db.snapshotManager.CurrentTimestamp()
	return view
}

// entry returns the entry with the key, or ErrEntryNotFound.
func (v readView) entry(key string) (*storage.Entry, error) {
	version, err := v.db.versionStore.GetVisibleForTx(key, v.snapshot, v.activeTxID)
	// Only a check after the read proves that the read saw the old content.
	if v.db.content.Load() != v.content {
		return nil, ErrContentReplaced
	}
	if err != nil {
		return nil, entryError(err)
	}
	data, err := v.db.decryptData(version.GetData())
	if err != nil {
		return nil, err
	}
	return deserializeEntry(key, data)
}

// entryIterator reads the entries of a list of DNs that the view shows.
type entryIterator struct {
	view    readView
	dns     []string // Keys
	current *storage.Entry
	err     error
}

func (it *entryIterator) Next() bool {
	for it.err == nil && len(it.dns) > 0 {
		dn := it.dns[0]
		it.dns = it.dns[1:]
		entry, err := it.view.entry(dn)
		if errors.Is(err, ErrEntryNotFound) {
			continue
		}
		it.current, it.err = entry, err
		return err == nil
	}
	return false
}

func (it *entryIterator) Entry() *storage.Entry { return it.current }
func (it *entryIterator) Error() error          { return it.err }
func (it *entryIterator) Close()                { it.dns = nil }

// errorIterator is an iterator that returns an error.
type errorIterator struct {
	err error
}

func (it *errorIterator) Next() bool            { return false }
func (it *errorIterator) Entry() *storage.Entry { return nil }
func (it *errorIterator) Error() error          { return it.err }
func (it *errorIterator) Close()                {}
