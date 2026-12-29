package engine

import (
	"maps"
	"slices"
	"strings"
	"sync"

	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/mvcc"
	"github.com/KilimcininKorOglu/oba/internal/storage/tx"
)

// minUIDSweep is the least number of new names between two sweeps.
const minUIDSweep = 1000

// uidNames finds the users that can have a uid without a search over all
// entries. It holds the key of every DN that has the uid, and also DNs that had it before,
// so the version store always decides. The names come from the entries at the
// first write of a user.
type uidNames struct {
	mu    sync.Mutex
	dns   map[string]map[string]struct{} // uid to DNs, nil before the first use
	added int                            // DNs added since the last sweep
	kept  int                            // DNs that the last sweep left
}

func (n *uidNames) add(uid, dn string) {
	if n.dns[uid] == nil {
		n.dns[uid] = make(map[string]struct{})
	}
	if _, known := n.dns[uid][dn]; !known {
		n.dns[uid][dn] = struct{}{}
		n.added++
	}
}

func (n *uidNames) remove(uid, dn string) {
	delete(n.dns[uid], dn)
	if len(n.dns[uid]) == 0 {
		delete(n.dns, uid)
	}
}

// createVersion stores the new data of an entry. A user gets it only when no
// other user has the same uid. The lock covers the check and the write, so two
// transactions cannot take one uid.
func (db *ObaDB) createVersion(txn *tx.Transaction, entry *storage.Entry, data []byte) (storage.PageID, error) {
	key := string(entry.Key)
	uid := userUID(key, entry.Attributes)
	if uid != "" {
		db.uids.mu.Lock()
		defer db.uids.mu.Unlock()
		if err := db.checkUIDUnique(txn, key, uid); err != nil {
			return 0, err
		}
	}
	pageID, _, err := db.versionStore.CreateVersionWithLocation(txn, key, data)
	if err == nil && uid != "" {
		db.uids.add(uid, key)
	}
	return pageID, err
}

// checkUIDUnique returns ErrUIDNotUnique if a user other than dn has the uid.
// The caller holds the lock of db.uids.
func (db *ObaDB) checkUIDUnique(txn *tx.Transaction, dn, uid string) error {
	if err := db.prepareUIDs(txn); err != nil {
		return err
	}
	for other := range db.uids.dns[uid] {
		if other == dn {
			continue
		}
		taken, err := db.hasUID(txn, other, uid)
		if err != nil {
			return err
		}
		if taken {
			return ErrUIDNotUnique
		}
	}
	return nil
}

// prepareUIDs reads the names at the first use. Later it removes the names that
// nobody has any more, once they can be half of all.
func (db *ObaDB) prepareUIDs(txn *tx.Transaction) error {
	if db.uids.dns == nil {
		return db.loadUIDs()
	}
	if db.uids.added < max(minUIDSweep, db.uids.kept) {
		return nil
	}
	kept := 0
	for uid, dns := range db.uids.dns {
		for dn := range dns {
			if _, err := db.hasUID(txn, dn, uid); err != nil {
				return err
			}
		}
		kept += len(dns)
	}
	db.uids.added, db.uids.kept = 0, kept
	return nil
}

func (db *ObaDB) loadUIDs() error {
	names := make(map[string]map[string]struct{})
	db.uids.dns = names
	for _, state := range db.versionStore.CommittedEntries() {
		uid, err := db.stateUID(state)
		if err != nil {
			db.uids.dns = nil
			return err
		}
		if uid != "" {
			db.uids.add(uid, state.DN)
		}
	}
	db.uids.added, db.uids.kept = 0, db.uids.added
	return nil
}

// hasUID tells if the user has the uid for txn. A change of txn itself counts
// at once. A change of another transaction can still go either way, so both the
// old and the new uid are taken. The name goes when no state has the uid.
func (db *ObaDB) hasUID(txn *tx.Transaction, dn, uid string) (bool, error) {
	states, own := db.versionStore.LiveStates(txn, dn)
	found, first := false, false
	for i, state := range states {
		stateUID, err := db.stateUID(state)
		if err != nil {
			return false, err
		}
		if stateUID == uid {
			found = true
			first = first || i == 0
		}
	}
	if !found {
		db.uids.remove(uid, dn)
	}
	if own {
		return first, nil
	}
	return found, nil
}

// stateUID returns the uid of a user, or "" when the entry is deleted or no user.
func (db *ObaDB) stateUID(state mvcc.EntryState) (string, error) {
	if !isUsersSubtreeDN(state.DN) {
		return "", nil
	}
	entry, err := db.indexEntry(state)
	if err != nil || entry == nil {
		return "", err
	}
	return extractCanonicalUID(entry.Attributes), nil
}

// userUID returns the uid that must be unique, or "" when there is none. Only
// entries under ou=users have one.
func userUID(dn string, attrs map[string][][]byte) string {
	if !isUsersSubtreeDN(dn) {
		return ""
	}
	return extractCanonicalUID(attrs)
}

// extractCanonicalUID returns the first uid. An option does not change the
// attribute, so "uid;x-old" counts too, after the plain name. The result is the
// comparison form of the value, so two spellings of one uid are the same user.
func extractCanonicalUID(attrs map[string][][]byte) string {
	for _, name := range slices.Sorted(maps.Keys(attrs)) {
		if base, _, _ := strings.Cut(name, ";"); !strings.EqualFold(base, "uid") {
			continue
		}
		for _, raw := range attrs[name] {
			if uid := canonicalUID(raw); strings.Trim(uid, " ") != "" {
				return uid
			}
		}
	}
	return ""
}

// canonicalUID returns the comparison form of a uid. One that the rule cannot
// compare is equal only to the same bytes.
func canonicalUID(raw []byte) string {
	s := schema.Default()
	if comparison, found := s.Equality(s.GetAttributeType("uid")); found {
		if uid, valid := comparison.Value(raw); valid {
			return uid
		}
	}
	return string(raw)
}

// isUsersSubtreeDN tells if the key names ou=users or an entry below it.
func isUsersSubtreeDN(key string) bool {
	return strings.Contains(","+key, ",ou=users,")
}
