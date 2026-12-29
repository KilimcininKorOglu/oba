package replica

import (
	"errors"
	"strconv"

	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/storage/stream"
)

// change is one command that is being applied. A Refusal or an engine error that
// refusalOf knows takes back all of it.
type change struct {
	db    *engine.ObaDB
	tx    any
	done  Changes
	size  int    // Of all entries that it stored
	reply []byte // See Answered.

	index   uint64         // The place of the command in the log
	changed []ChangedEntry // For the history
	restart bool           // The history before the command is of no use any more.
}

// name reads the DN of an entry in a command.
func (c *change) name(dn string) (schema.DN, error) {
	name, err := c.db.Schema().ParseDN(dn)
	if err != nil || name.Depth() == 0 {
		return schema.DN{}, InvalidDN
	}
	return name, nil
}

// find returns the entry with the key, or nil when there is none.
func (c *change) find(key schema.Key) (*storage.Entry, error) {
	entry, err := c.db.GetKey(c.tx, key)
	if errors.Is(err, engine.ErrEntryNotFound) {
		return nil, nil
	}
	return entry, err
}

// require returns the entry dn, or NotFound.
func (c *change) require(dn string) (*storage.Entry, error) {
	name, err := c.name(dn)
	if err != nil {
		return nil, err
	}
	entry, err := c.find(name.Key())
	if err == nil && entry == nil {
		return nil, NotFound
	}
	return entry, err
}

// requireFree returns Exists when an entry has the name.
func (c *change) requireFree(name schema.DN) error {
	entry, err := c.find(name.Key())
	if err == nil && entry != nil {
		return Exists
	}
	return err
}

// below returns the name with the spelling of its parent in the database. An
// entry thus always shows the written names of the entries above it. Only a top
// entry can be without a parent.
func (c *change) below(name schema.DN, top bool) (schema.DN, error) {
	parent, err := c.find(name.Above(1).Key())
	if err != nil {
		return schema.DN{}, err
	}
	if parent == nil {
		if top {
			return name, nil
		}
		return schema.DN{}, NoParent
	}
	if c.db.Schema().IsAlias(parent.Attributes) {
		return schema.DN{}, BelowAlias
	}
	above, err := c.name(parent.DN)
	return name.Lowest(1).Below(above), err
}

// put stores an entry that had the key before. The limit counts the data before the
// encryption, because each server can encrypt with its own key.
func (c *change) put(event stream.ChangeEvent, before schema.Key) error {
	event.Entry.Attributes[ChangeIndexAttribute] = [][]byte{strconv.AppendUint(nil, c.index, 10)}
	size, err := engine.EntrySize(event.Entry)
	if err != nil {
		return err
	}
	if c.size += size; c.size > engine.MaxEntrySize {
		return TooLarge
	}
	if err := c.db.Put(c.tx, event.Entry); err != nil {
		return err
	}
	event.DN, event.Key = event.Entry.DN, event.Entry.Key
	c.done.Entries = append(c.done.Entries, event)
	c.record(event.Entry, before, event.Key)
	return nil
}

func (o Answered) apply(c *change) error {
	c.reply = o.Reply
	return o.Operation.apply(c)
}

func (o Batch) apply(c *change) error {
	for _, operation := range o {
		if err := operation.apply(c); err != nil {
			return err
		}
	}
	return nil
}

func (o Add) apply(c *change) error {
	name, err := c.name(o.Entry.DN)
	if err != nil {
		return err
	}
	if err := c.requireFree(name); err != nil {
		return err
	}
	if name, err = c.below(name, o.Top); err != nil {
		return err
	}
	o.Entry.DN = name.String()
	return c.put(stream.ChangeEvent{Operation: stream.OpInsert, Entry: o.Entry}, "")
}

func (o Modify) apply(c *change) error {
	stored, err := c.require(o.Entry.DN)
	if err != nil {
		return err
	}
	o.Entry.DN = stored.DN // Only a Move changes the spelling.
	if types := c.db.Schema(); types.IsReferral(stored.Attributes) != types.IsReferral(o.Entry.Attributes) {
		// This hides or shows the entries below, which do not change themselves.
		children, err := c.db.HasChildren(c.tx, stored.DN)
		if err != nil {
			return err
		}
		c.restart = c.restart || children
	}
	return c.put(stream.ChangeEvent{Operation: stream.OpUpdate, Entry: o.Entry}, stored.Key)
}

func (o Delete) apply(c *change) error {
	entry, err := c.require(o.DN)
	if err != nil {
		return err
	}
	children, err := c.db.HasChildren(c.tx, entry.DN)
	if err != nil {
		return err
	}
	if children {
		return HasChildren
	}
	c.done.Entries = append(c.done.Entries, stream.ChangeEvent{Operation: stream.OpDelete, DN: entry.DN, Key: entry.Key})
	c.record(entry, entry.Key, "")
	return errors.Join(c.db.Delete(c.tx, entry.DN), c.db.DeleteValue(c.tx, loginName(entry.Key)))
}

func (o Move) apply(c *change) error {
	from, err := c.require(o.DN)
	if err != nil {
		return err
	}
	to, err := c.name(o.Entry.DN)
	if err != nil {
		return err
	}
	if to, err = c.target(from.Key, to); err != nil {
		return err
	}
	o.Entry.DN = to.String()
	if from.DN == o.Entry.DN {
		return c.put(stream.ChangeEvent{Operation: stream.OpModifyDN, Entry: o.Entry, OldDN: from.DN}, from.Key)
	}
	moved, err := c.movedTree(from, o.Entry, to)
	if err != nil {
		return err
	}
	return c.move(moved)
}

// target checks the new name of an entry and returns it with the spelling of its
// parent.
func (c *change) target(from schema.Key, name schema.DN) (schema.DN, error) {
	to := name.Key()
	if to != from {
		if to.IsWithin(from) {
			return schema.DN{}, BelowItself
		}
		if err := c.requireFree(name); err != nil {
			return schema.DN{}, err
		}
	}
	// The first entry of the directory has no parent and keeps its place.
	return c.below(name, from.Parent() == to.Parent())
}

// movedEntry is an entry of a moved tree in its new place.
type movedEntry struct {
	event stream.ChangeEvent
	from  schema.Key
}

// movedTree returns the entries at and below from as they are after the move of
// from to the name of top. It stops at the limit of put, before the tree fills the
// memory.
func (c *change) movedTree(from, top *storage.Entry, to schema.DN) ([]movedEntry, error) {
	entries := c.db.SearchByDN(c.tx, from.DN, storage.ScopeSubtree)
	defer entries.Close()
	depth := len(from.Key.Names())
	var moved []movedEntry
	total := c.size
	for entries.Next() {
		entry := entries.Entry()
		event := stream.ChangeEvent{Operation: stream.OpModifyDN, Entry: top, OldDN: entry.DN}
		if entry.Key != from.Key {
			name, err := c.name(entry.DN)
			if err != nil {
				return nil, err
			}
			entry.DN = name.Lowest(name.Depth() - depth).Below(to).String()
			event.Entry = entry
		}
		size, err := engine.EntrySize(event.Entry)
		if err != nil {
			return nil, err
		}
		if total += size; total > engine.MaxEntrySize {
			return nil, TooLarge
		}
		moved = append(moved, movedEntry{event: event, from: entry.Key})
	}
	return moved, entries.Error()
}

// move deletes all entries before it stores the first one again, so that no uid
// is there twice.
func (c *change) move(moved []movedEntry) error {
	for _, entry := range moved {
		if err := c.db.Delete(c.tx, entry.event.OldDN); err != nil {
			return err
		}
	}
	for _, entry := range moved {
		if err := c.put(entry.event, entry.from); err != nil {
			return err
		}
		if err := c.moveLogin(entry.from, entry.event.Entry.Key); err != nil {
			return err
		}
	}
	return nil
}

func (c *change) moveLogin(from, to schema.Key) error {
	state, exists, err := c.db.Value(c.tx, loginName(from))
	if err != nil || !exists || from == to {
		return err
	}
	return errors.Join(c.db.DeleteValue(c.tx, loginName(from)), c.db.SetValue(c.tx, loginName(to), state))
}

func (o Set) apply(c *change) error {
	c.done.Values = append(c.done.Values, o.Name)
	if o.Value == nil {
		return c.db.DeleteValue(c.tx, setPrefix+o.Name)
	}
	return c.db.SetValue(c.tx, setPrefix+o.Name, o.Value)
}

func (o SetLogin) apply(c *change) error {
	entry, err := c.find(o.Key)
	if err != nil {
		return err
	}
	if entry == nil {
		return NotFound
	}
	if len(o.State) == 0 {
		return c.db.DeleteValue(c.tx, loginName(o.Key))
	}
	return c.db.SetValue(c.tx, loginName(o.Key), o.State)
}
