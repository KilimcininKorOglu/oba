package replica

import (
	"errors"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
	"github.com/KilimcininKorOglu/oba/internal/storage/stream"
)

// attrEntryDN is the attribute that repeats the DN of its entry.
const attrEntryDN = "entrydn"

// change is one command that is being applied. A Refusal or an engine error that
// refusalOf knows takes back all of it.
type change struct {
	db   *engine.ObaDB
	tx   any
	done Changes
}

// exists tells if an entry with a canonical DN exists.
func (c *change) exists(dn string) (bool, error) {
	_, err := c.db.Get(c.tx, dn)
	if errors.Is(err, engine.ErrEntryNotFound) {
		return false, nil
	}
	return err == nil, err
}

// require returns the refusal unless the entry exists.
func (c *change) require(dn string, refusal Refusal) error {
	exists, err := c.exists(dn)
	if err == nil && !exists {
		return refusal
	}
	return err
}

// requireFree returns Exists when the DN is taken.
func (c *change) requireFree(dn string) error {
	exists, err := c.exists(dn)
	if err == nil && exists {
		return Exists
	}
	return err
}

func (c *change) requireParent(dn string) error {
	parent := parentOf(dn)
	if parent == "" {
		return NoParent
	}
	return c.require(parent, NoParent)
}

func (c *change) put(event stream.ChangeEvent) error {
	event.DN = event.Entry.DN
	c.done.Entries = append(c.done.Entries, event)
	return c.db.Put(c.tx, event.Entry)
}

// setCanonicalDN gives the entry of a command its canonical DN.
func setCanonicalDN(entry *storage.Entry) error {
	dn, err := CanonicalDN(entry.DN)
	entry.DN = dn
	return err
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
	if err := setCanonicalDN(o.Entry); err != nil {
		return err
	}
	if err := c.requireFree(o.Entry.DN); err != nil {
		return err
	}
	if !o.Top {
		if err := c.requireParent(o.Entry.DN); err != nil {
			return err
		}
	}
	return c.put(stream.ChangeEvent{Operation: stream.OpInsert, Entry: o.Entry})
}

func (o Modify) apply(c *change) error {
	if err := setCanonicalDN(o.Entry); err != nil {
		return err
	}
	if err := c.require(o.Entry.DN, NotFound); err != nil {
		return err
	}
	return c.put(stream.ChangeEvent{Operation: stream.OpUpdate, Entry: o.Entry})
}

func (o Delete) apply(c *change) error {
	dn, err := CanonicalDN(o.DN)
	if err != nil {
		return err
	}
	if err := c.require(dn, NotFound); err != nil {
		return err
	}
	children, err := c.db.HasChildren(c.tx, dn)
	if err != nil {
		return err
	}
	if children {
		return HasChildren
	}
	c.done.Entries = append(c.done.Entries, stream.ChangeEvent{Operation: stream.OpDelete, DN: dn})
	return errors.Join(c.db.Delete(c.tx, dn), c.db.DeleteValue(c.tx, loginPrefix+dn))
}

func (o Move) apply(c *change) error {
	from, err := CanonicalDN(o.DN)
	if err != nil {
		return err
	}
	if err := setCanonicalDN(o.Entry); err != nil {
		return err
	}
	if err := c.require(from, NotFound); err != nil {
		return err
	}
	if from == o.Entry.DN {
		return c.put(stream.ChangeEvent{Operation: stream.OpModifyDN, Entry: o.Entry, OldDN: from})
	}
	if err := c.checkTarget(from, o.Entry.DN); err != nil {
		return err
	}
	moved, err := c.movedTree(from, o.Entry)
	if err != nil {
		return err
	}
	return c.move(moved)
}

func (c *change) checkTarget(from, to string) error {
	// A comma inside a value separates nothing, so the text alone does not tell.
	below, err := radix.IsDescendantOf(to, from)
	if err != nil {
		return InvalidDN
	}
	if below {
		return BelowItself
	}
	if err := c.requireFree(to); err != nil {
		return err
	}
	if parentOf(from) == parentOf(to) {
		return nil // The first entry of the directory has no parent.
	}
	return c.requireParent(to)
}

// movedTree returns the entries at and below from as they are after the move.
// The limit counts the data before the encryption, because each server can
// encrypt with its own key.
func (c *change) movedTree(from string, top *storage.Entry) ([]stream.ChangeEvent, error) {
	entries := c.db.SearchByDN(c.tx, from, storage.ScopeSubtree)
	defer entries.Close()
	var moved []stream.ChangeEvent
	total := 0
	for entries.Next() {
		entry := entries.Entry()
		event := stream.ChangeEvent{Operation: stream.OpModifyDN, Entry: top, OldDN: entry.DN}
		if entry.DN != from {
			entry.DN = strings.TrimSuffix(entry.DN, from) + top.DN
			if entry.HasAttribute(attrEntryDN) {
				entry.SetStringAttribute(attrEntryDN, entry.DN)
			}
			event.Entry = entry
		}
		size, err := engine.EntrySize(event.Entry)
		if err != nil {
			return nil, err
		}
		if total += size; total > engine.MaxEntrySize {
			return nil, TooLarge
		}
		moved = append(moved, event)
	}
	return moved, entries.Error()
}

// move deletes all entries before it stores the first one again, so that no uid
// is there twice.
func (c *change) move(moved []stream.ChangeEvent) error {
	for _, event := range moved {
		if err := c.db.Delete(c.tx, event.OldDN); err != nil {
			return err
		}
	}
	for _, event := range moved {
		if err := errors.Join(c.put(event), c.moveLogin(event.OldDN, event.Entry.DN)); err != nil {
			return err
		}
	}
	return nil
}

func (c *change) moveLogin(from, to string) error {
	state, exists, err := c.db.Value(c.tx, loginPrefix+from)
	if err != nil || !exists {
		return err
	}
	return errors.Join(c.db.DeleteValue(c.tx, loginPrefix+from), c.db.SetValue(c.tx, loginPrefix+to, state))
}

func (o Set) apply(c *change) error {
	c.done.Values = append(c.done.Values, o.Name)
	if o.Value == nil {
		return c.db.DeleteValue(c.tx, setPrefix+o.Name)
	}
	return c.db.SetValue(c.tx, setPrefix+o.Name, o.Value)
}

func (o SetLogin) apply(c *change) error {
	dn, err := CanonicalDN(o.DN)
	if err != nil {
		return err
	}
	if err := c.require(dn, NotFound); err != nil {
		return err
	}
	if len(o.State) == 0 {
		return c.db.DeleteValue(c.tx, loginPrefix+dn)
	}
	return c.db.SetValue(c.tx, loginPrefix+dn, o.State)
}
