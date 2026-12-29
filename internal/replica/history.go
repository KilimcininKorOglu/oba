package replica

import (
	"cmp"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/wire"
)

// keptChanges is the number of changed entries in the history. All servers must use
// the same number, or their databases would differ.
const keptChanges = 10_000

// ChangeIndexAttribute is the stored name of the attribute with the index of the
// command that last changed the entry.
const ChangeIndexAttribute = "obachangeindex"

const uuidAttribute = "entryuuid"

// errDamagedHistory means that the stored history cannot be read.
var errDamagedHistory = errors.New("damaged history of changes")

// UUID is the binary form of an entryUUID.
type UUID [16]byte

// EntryUUID returns the entryUUID of an entry, or false when it has no valid one.
func EntryUUID(entry *storage.Entry) (id UUID, valid bool) {
	values := entry.Attributes[uuidAttribute]
	if len(values) != 1 {
		return id, false
	}
	n, err := hex.Decode(id[:], []byte(strings.ReplaceAll(string(values[0][:min(len(values[0]), 36)]), "-", "")))
	return id, err == nil && n == len(id)
}

// ChangeIndex returns the index of the command that last changed the entry, or 0
// when the entry is older than the history.
func ChangeIndex(entry *storage.Entry) (uint64, error) {
	values := entry.Attributes[ChangeIndexAttribute]
	if len(values) == 0 {
		return 0, nil
	}
	index, err := strconv.ParseUint(string(values[0]), 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%w: entry %s: %w", errDamagedHistory, entry.DN, err)
	}
	return index, nil
}

// ChangedEntry is one change of one entry.
type ChangedEntry struct {
	ID     UUID
	Before schema.Key // Empty for a new entry
	After  schema.Key // Empty for a deleted entry
}

type changedBy struct {
	index   uint64
	entries []ChangedEntry
}

// History is the list of the last changes, up to a position of the log. Its lists
// never change, so a copy stays valid.
type History struct {
	Origin   RequestID // Names the data to which the positions belong
	Position uint64    // The last applied entry of the log

	start    uint64 // The list has every change after this index.
	commands []changedBy
	entries  int // Of all commands
}

// Since returns the changes after an index in their order. It returns false when the
// history does not reach back so far.
func (h History) Since(index uint64) ([]ChangedEntry, bool) {
	if index < h.start {
		return nil, false
	}
	first, _ := slices.BinarySearchFunc(h.commands, index+1, func(c changedBy, index uint64) int { return cmp.Compare(c.index, index) })
	var changes []ChangedEntry
	for _, command := range h.commands[first:] {
		changes = append(changes, command.entries...)
	}
	return changes, true
}

// after returns the history after a command that changed entries, and the indexes of
// the commands that it lost.
func (h History) after(added changedBy, limit int) (next History, lost []uint64) {
	next = h
	next.entries += len(added.entries)
	for len(next.commands) > 0 && next.entries > limit {
		oldest := next.commands[0]
		next.commands, next.entries, next.start = next.commands[1:], next.entries-len(oldest.entries), oldest.index
		lost = append(lost, oldest.index)
	}
	if next.entries > limit {
		next.entries, next.start = 0, added.index
		return next, lost
	}
	next.commands = append(next.commands, added)
	return next, lost
}

// restarted returns an empty history of other data.
func (h History) restarted(origin RequestID, index uint64) (next History, lost []uint64) {
	for _, command := range h.commands {
		lost = append(lost, command.index)
	}
	return History{Origin: origin, start: index}, lost
}

func changeName(index uint64) string { return fmt.Sprintf("%s%016x", changePrefix, index) }

// storeHistory writes the history after a command in its transaction.
func storeHistory(db *engine.ObaDB, tx any, next History, lost []uint64, added changedBy) error {
	w := &wire.Writer{}
	w.Bytes(next.Origin[:])
	w.Uint(next.start)
	err := db.SetValue(tx, historyName, w.Data())
	for _, index := range lost {
		err = errors.Join(err, db.DeleteValue(tx, changeName(index)))
	}
	if n := len(next.commands); n == 0 || next.commands[n-1].index != added.index {
		return err
	}
	return errors.Join(err, db.SetValue(tx, changeName(added.index), encodeChanges(added.entries)))
}

func encodeChanges(entries []ChangedEntry) []byte {
	w := &wire.Writer{}
	w.Count(len(entries))
	for _, entry := range entries {
		w.Bytes(entry.ID[:])
		w.String(string(entry.Before))
		w.String(string(entry.After))
	}
	return w.Data()
}

func decodeChanges(data []byte) ([]ChangedEntry, error) {
	r := wire.NewReader(data)
	entries := make([]ChangedEntry, r.Count())
	for i := range entries {
		copy(entries[i].ID[:], r.Bytes())
		entries[i].Before, entries[i].After = schema.Key(r.String()), schema.Key(r.String())
	}
	return entries, r.Done()
}

// loadHistory reads the history from the database.
func loadHistory(db *engine.ObaDB) (History, error) {
	var h History
	position, _, err := readState(func(name string) ([]byte, bool, error) { return db.Value(nil, name) })
	if err != nil {
		return h, err
	}
	h.Position = position.Index
	data, exists, err := db.Value(nil, historyName)
	if err != nil || !exists {
		return h, err
	}
	r := wire.NewReader(data)
	copy(h.Origin[:], r.Bytes())
	h.start = r.Uint()
	if err := r.Done(); err != nil {
		return h, fmt.Errorf("%w: %w", errDamagedHistory, err)
	}
	stored, err := db.Values(changePrefix)
	if err != nil {
		return h, err
	}
	for _, name := range slices.Sorted(maps.Keys(stored)) {
		index, err := strconv.ParseUint(strings.TrimPrefix(name, changePrefix), 16, 64)
		entries, decodeErr := decodeChanges(stored[name])
		if err := errors.Join(err, decodeErr); err != nil {
			return h, fmt.Errorf("%w: %s: %w", errDamagedHistory, name, err)
		}
		h.commands = append(h.commands, changedBy{index: index, entries: entries})
		h.entries += len(entries)
	}
	return h, nil
}

// record notes the change of an entry for the history.
func (c *change) record(entry *storage.Entry, before, after schema.Key) {
	if id, valid := EntryUUID(entry); valid {
		c.changed = append(c.changed, ChangedEntry{ID: id, Before: before, After: after})
	}
}

// storeHistory adds what the command changed to the history.
func (m *Machine) storeHistory(c *change, id RequestID) (History, error) {
	if len(c.changed) == 0 {
		return m.history, nil
	}
	added := changedBy{index: c.index, entries: c.changed}
	var next History
	var lost []uint64
	if m.history.Origin == (RequestID{}) || c.restart {
		next, lost = m.history.restarted(id, c.index)
	} else {
		next, lost = m.history.after(added, m.keptChanges)
	}
	return next, storeHistory(m.db, c.tx, next, lost, added)
}

// ReadHistory runs fn in a read transaction with the history that belongs to its
// snapshot. Errors of fn are returned unchanged.
func (m *Machine) ReadHistory(fn func(tx any, history History) error) error {
	tx, history, err := m.beginRead()
	if err != nil {
		return err
	}
	return errors.Join(fn(tx, history), m.db.Rollback(tx))
}

func (m *Machine) beginRead() (any, History, error) {
	m.mu.Lock() // No command comes between the snapshot and its history.
	defer m.mu.Unlock()
	tx, err := m.db.Begin()
	return tx, m.history, err
}
