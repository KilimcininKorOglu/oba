package logging

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// droppedAttribute of the parent entry holds the ID of the last dropped entry.
// A node of a cluster applies old commands again after a restart. The mark keeps
// it from storing, and archiving, a dropped entry a second time.
const droppedAttribute = "droppedupto"

// clearedAttribute of the parent entry holds the ID of the last entry that an
// administrator removed from all nodes. Unlike the limit, which each node applies
// for itself, this also counts for a node that learns of it from a snapshot.
const clearedAttribute = "clearedupto"

// dropBatch is the number of entries that one transaction deletes.
const dropBatch = 1000

// EntryDN returns the DN of the log entry with the ID.
func EntryDN(id uint64) string {
	return "id=" + strconv.FormatUint(id, 10) + "," + logsDN
}

// EntryID returns the ID of the log entry at dn, or 0 for any other DN.
func EntryID(dn string) uint64 {
	text, isEntry := strings.CutPrefix(dn, "id=")
	text, isLog := strings.CutSuffix(text, ","+logsDN)
	id, err := strconv.ParseUint(text, 10, 64)
	if !isEntry || !isLog || err != nil {
		return 0
	}
	return id
}

// find returns the entry at dn, or nil when there is none.
func find(db storage.StorageEngine, tx any, dn string) (*storage.Entry, error) {
	entry, err := db.Get(tx, dn)
	if errors.Is(err, engine.ErrEntryNotFound) {
		return nil, nil
	}
	return entry, err
}

// droppedMark returns the ID of the last dropped entry in the parent entry.
func droppedMark(parent *storage.Entry) (uint64, error) {
	return mark(parent, droppedAttribute)
}

// mark returns the ID in an attribute of the parent entry, or 0 without one.
func mark(parent *storage.Entry, attribute string) (uint64, error) {
	if parent == nil {
		return 0, nil
	}
	values := parent.GetAttribute(attribute)
	if len(values) == 0 {
		return 0, nil
	}
	return strconv.ParseUint(string(values[0]), 10, 64)
}

// ClearedIn returns the ID of the last cleared entry of the database that holds
// exactly these entries, or 0.
func ClearedIn(entries []*storage.Entry) (uint64, error) {
	for _, entry := range entries {
		if entry.DN == logsDN {
			return mark(entry, clearedAttribute)
		}
	}
	return 0, nil
}

// StoreReplicated stores an entry that comes from another node or from the Raft
// log. It returns false when the entry exists or was dropped, because an entry
// never changes.
func StoreReplicated(db storage.StorageEngine, tx any, entry *storage.Entry) (bool, error) {
	existing, err := find(db, tx, entry.DN)
	if err != nil || existing != nil {
		return false, err
	}
	if id := EntryID(entry.DN); id > 0 {
		parent, err := find(db, tx, logsDN)
		if err != nil {
			return false, err
		}
		dropped, err := droppedMark(parent)
		if err != nil || id <= dropped {
			return false, err
		}
	}
	if entry.DN == logsDN {
		// The marks tell what another node dropped, not what this node did.
		entry = entry.Clone()
		delete(entry.Attributes, droppedAttribute)
		delete(entry.Attributes, clearedAttribute)
	}
	return true, db.Put(tx, entry)
}

// Skip marks the entries up to the ID upTo as dropped, because the database does
// not hold any of them.
func Skip(db storage.StorageEngine, upTo uint64) error {
	return storage.Update(db, func(tx any) error {
		return setMark(db, tx, droppedAttribute, upTo)
	})
}

// Dropped returns the ID of the last entry that was dropped, or 0.
func Dropped(db storage.StorageEngine) (uint64, error) {
	var dropped uint64
	err := storage.View(db, func(tx any) error {
		parent, err := find(db, tx, logsDN)
		if err != nil {
			return err
		}
		dropped, err = droppedMark(parent)
		return err
	})
	return dropped, err
}

// Drop deletes the entries up to the ID upTo, because this node has too many.
func Drop(db storage.StorageEngine, upTo uint64) error {
	dropped, err := Dropped(db)
	if err != nil {
		return err
	}
	for dropped < upTo {
		first := dropped + 1
		dropped = min(dropped+dropBatch, upTo)
		if err := dropRange(db, first, dropped); err != nil {
			return err
		}
	}
	return nil
}

// Clear deletes the entries up to the ID upTo, because an administrator removed
// them from the cluster.
func Clear(db storage.StorageEngine, upTo uint64) error {
	if err := Drop(db, upTo); err != nil {
		return err
	}
	return storage.Update(db, func(tx any) error {
		return setMark(db, tx, clearedAttribute, upTo)
	})
}

// dropRange deletes the entries from the ID first to the ID last.
func dropRange(db storage.StorageEngine, first, last uint64) error {
	return storage.Update(db, func(tx any) error {
		for id := first; id <= last; id++ {
			if err := db.Delete(tx, EntryDN(id)); err != nil && !errors.Is(err, engine.ErrEntryNotFound) {
				return fmt.Errorf("delete log entry %d: %w", id, err)
			}
		}
		return setMark(db, tx, droppedAttribute, last)
	})
}

// setMark raises the ID in an attribute of the parent entry to upTo.
func setMark(db storage.StorageEngine, tx any, attribute string, upTo uint64) error {
	parent, err := find(db, tx, logsDN)
	if err != nil {
		return err
	}
	if parent == nil {
		parent = newLogsParent()
	}
	current, err := mark(parent, attribute)
	if err != nil || upTo <= current {
		return err
	}
	marked := parent.Clone()
	marked.SetStringAttribute(attribute, strconv.FormatUint(upTo, 10))
	return db.Put(tx, marked)
}
