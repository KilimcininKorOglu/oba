package engine

import (
	"errors"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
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

// entry returns an entry with a normalized DN, or ErrEntryNotFound.
func (v readView) entry(dn string) (*storage.Entry, error) {
	version, err := v.db.versionStore.GetVisibleForTx(dn, v.snapshot, v.activeTxID)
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
	return deserializeEntry(dn, data)
}

// entryIterator reads the entries of a list of DNs that the view shows and the
// filter takes. A nil filter takes all.
type entryIterator struct {
	view    readView
	filter  storage.FilterMatcher
	nextDN  func() (string, bool)
	stop    func()
	current *storage.Entry
	err     error
}

func (it *entryIterator) Next() bool {
	for it.err == nil {
		dn, ok := it.nextDN()
		if !ok {
			return false
		}
		entry, err := it.view.entry(dn)
		if errors.Is(err, ErrEntryNotFound) {
			continue
		}
		if err != nil {
			it.err = err
			return false
		}
		if it.filter == nil || it.filter.Match(entry) {
			it.current = entry
			return true
		}
	}
	return false
}

func (it *entryIterator) Entry() *storage.Entry { return it.current }
func (it *entryIterator) Error() error          { return it.err }
func (it *entryIterator) Close()                { it.stop() }

// iterate returns the entries of the scope that the filter takes.
func (db *ObaDB) iterate(txnIface any, baseDN string, scope radix.Scope, filter storage.FilterMatcher) storage.Iterator {
	entries, err := db.radixTree.Iterator(baseDN, scope)
	if err != nil {
		return &errorIterator{err: err}
	}
	return &entryIterator{
		view:   db.view(txnIface),
		filter: filter,
		nextDN: func() (string, bool) {
			dn, _, _, ok := entries.Next()
			return dn, ok
		},
		stop: entries.Close,
	}
}

// iterateAll returns all entries of the database.
func (db *ObaDB) iterateAll(txnIface any) storage.Iterator {
	var dns []string
	err := db.radixTree.IterateSubtree("", func(dn string, _ storage.PageID, _ uint16) bool {
		dns = append(dns, dn)
		return true
	})
	if err != nil {
		return &errorIterator{err: err}
	}
	return &entryIterator{
		view: db.view(txnIface),
		nextDN: func() (string, bool) {
			if len(dns) == 0 {
				return "", false
			}
			dn := dns[0]
			dns = dns[1:]
			return dn, true
		},
		stop: func() {},
	}
}

// errorIterator is an iterator that returns an error.
type errorIterator struct {
	err error
}

func (it *errorIterator) Next() bool            { return false }
func (it *errorIterator) Entry() *storage.Entry { return nil }
func (it *errorIterator) Error() error          { return it.err }
func (it *errorIterator) Close()                {}
