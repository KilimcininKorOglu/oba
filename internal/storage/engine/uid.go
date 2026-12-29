package engine

import (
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
// other user has one of its uids. The lock covers the check and the write, so two
// transactions cannot take one uid.
func (db *ObaDB) createVersion(txn *tx.Transaction, entry *storage.Entry, data []byte) (storage.PageID, error) {
	key := string(entry.Key)
	uids := userUIDs(key, entry.Attributes)
	if len(uids) > 0 {
		db.uids.mu.Lock()
		defer db.uids.mu.Unlock()
		if err := db.checkUIDsUnique(txn, key, uids); err != nil {
			return 0, err
		}
	}
	pageID, _, err := db.versionStore.CreateVersionWithLocation(txn, key, data)
	if err != nil {
		return 0, err
	}
	for _, uid := range uids {
		db.uids.add(uid, key)
	}
	return pageID, nil
}

// checkUIDsUnique returns ErrUIDNotUnique if a user other than dn has one of the
// uids. The caller holds the lock of db.uids.
func (db *ObaDB) checkUIDsUnique(txn *tx.Transaction, dn string, uids []string) error {
	if err := db.prepareUIDs(txn); err != nil {
		return err
	}
	for _, uid := range uids {
		if err := db.checkUIDUnique(txn, dn, uid); err != nil {
			return err
		}
	}
	return nil
}

func (db *ObaDB) checkUIDUnique(txn *tx.Transaction, dn, uid string) error {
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
		uids, err := db.stateUIDs(state)
		if err != nil {
			db.uids.dns = nil
			return err
		}
		for _, uid := range uids {
			db.uids.add(uid, state.DN)
		}
	}
	db.uids.added, db.uids.kept = 0, db.uids.added
	return nil
}

// hasUID tells if the user has the uid for txn. A change of txn itself counts
// at once. A change of another transaction can still go either way, so both the
// old and the new uids are taken. The name goes when no state has the uid.
func (db *ObaDB) hasUID(txn *tx.Transaction, dn, uid string) (bool, error) {
	states, own := db.versionStore.LiveStates(txn, dn)
	found, first := false, false
	for i, state := range states {
		uids, err := db.stateUIDs(state)
		if err != nil {
			return false, err
		}
		if slices.Contains(uids, uid) {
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

// stateUIDs returns the uids of a user, or none when the entry is deleted or no
// user.
func (db *ObaDB) stateUIDs(state mvcc.EntryState) ([]string, error) {
	if !isUsersSubtreeDN(state.DN) {
		return nil, nil
	}
	entry, err := db.indexEntry(state)
	if err != nil || entry == nil {
		return nil, err
	}
	return userUIDs(state.DN, entry.Attributes), nil
}

// userUIDs returns the uids that must be unique. Only entries under ou=users have
// some. An option does not change the attribute, so "uid;x-old" counts too. The
// result holds the comparison form of each value, so two spellings of one uid are
// the same user.
func userUIDs(dn string, attrs map[string][][]byte) []string {
	if !isUsersSubtreeDN(dn) {
		return nil
	}
	var uids []string
	for name, values := range attrs {
		if base, _, _ := strings.Cut(name, ";"); !strings.EqualFold(base, "uid") {
			continue
		}
		for _, raw := range values {
			if uid := canonicalUID(raw); strings.Trim(uid, " ") != "" {
				uids = append(uids, uid)
			}
		}
	}
	return uids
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
