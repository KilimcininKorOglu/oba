package backend

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// The size of one command of a Restore.
const (
	restoreEntries = 1000
	restoreBytes   = 8 << 20
)

var (
	// ErrNothingToRestore is returned for a restore without entries.
	ErrNothingToRestore = errors.New("backend: there are no entries to restore")
	// ErrSameUUID is returned when two entries have one entryUUID.
	ErrSameUUID = errors.New("backend: another entry has the same entryUUID")
)

// restoredAttributes are the attributes that the server sets on a new entry and that a
// Restore takes from the backup.
var restoredAttributes = []string{
	strings.ToLower(AttrEntryUUID),
	strings.ToLower(AttrCreateTimestamp), strings.ToLower(AttrCreatorsName),
	strings.ToLower(AttrModifyTimestamp), strings.ToLower(AttrModifiersName),
	attrPasswordChanged, attrPasswordHistory,
}

// derivedAttributes are the attributes that the server finds itself. What a backup says
// about them has no effect.
var derivedAttributes = []string{
	attrStructuralClass, attrEntryDN, attrSubschemaSubentry, replica.ChangeIndexAttribute,
	strings.ToLower(AttrHasSubordinates), strings.ToLower(AttrNumSubordinates),
}

// Restore fills the empty database of a single server with the entries of a backup. The
// entries keep their identity and their history, but the schema and the rules hold for
// them as for new ones. A failed restore leaves a part of the entries, so its database
// is of no use.
type Restore struct {
	backend *ObaBackend
	base    schema.Key // The base DN of the server
	top     schema.Key // The first entry
	seen    map[replica.UUID]bool

	batch   replica.Batch
	size    int
	entries int
}

// NewRestore returns a restore for a server with the base DN.
func (b *ObaBackend) NewRestore(baseDN string) (*Restore, error) {
	base, err := b.ParseDN(baseDN)
	if err != nil {
		return nil, fmt.Errorf("base DN %q: %w", baseDN, err)
	}
	return &Restore{backend: b, base: base.Key(), seen: make(map[replica.UUID]bool)}, nil
}

// Add restores an entry. Its parent must come before it. Only the first entry needs none.
func (r *Restore) Add(ctx context.Context, entry *Entry) error {
	add, err := r.prepare(entry)
	if err != nil {
		return fmt.Errorf("entry %q: %w", entry.DN, err)
	}
	size, err := engine.EntrySize(add.Entry)
	if err != nil {
		return fmt.Errorf("entry %q: %w", entry.DN, err)
	}
	if len(r.batch) == restoreEntries || r.size+size > restoreBytes {
		if err := r.flush(ctx); err != nil {
			return err
		}
	}
	r.batch = append(r.batch, add)
	r.size += size
	r.entries++
	return nil
}

// Finish stores the last entries and returns the number of all.
func (r *Restore) Finish(ctx context.Context) (int, error) {
	if r.entries == 0 {
		return 0, ErrNothingToRestore
	}
	if r.top == r.base { // The start must not create the base entries that someone deleted.
		r.batch = append(r.batch, replica.Set{Name: baseEntriesName, Value: []byte(r.base)})
	}
	return r.entries, r.flush(ctx)
}

func (r *Restore) flush(ctx context.Context) error {
	batch := r.batch
	r.batch, r.size = nil, 0
	if len(batch) == 0 || r.write(ctx, batch) == nil {
		return nil
	}
	// The answer does not tell which entry is wrong, so they go one by one.
	for _, operation := range batch {
		err := r.write(ctx, operation)
		if add, isAdd := operation.(replica.Add); isAdd && err != nil {
			return fmt.Errorf("entry %q: %w", add.Entry.DN, err)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func (r *Restore) write(ctx context.Context, operation replica.Operation) error {
	return backendError(r.backend.store.WriteTree(ctx, func() (replica.Operation, error) { return operation, nil }))
}

// prepare returns the form in which the entry is stored.
func (r *Restore) prepare(entry *Entry) (add replica.Add, err error) {
	b := r.backend
	name, err := b.entryName(entry.DN)
	if err != nil {
		return add, err
	}
	if err := b.resolveNames(&request{Entry: entry}); err != nil {
		return add, err
	}
	if err := b.restoreOwnValues(entry); err != nil {
		return add, err
	}
	if entry, err = b.completeEntry(entry, name); err != nil {
		return add, err
	}
	// The policy holds for a user who chooses a password, not for a backup.
	if err := b.protectEntry(entry, b.rootDN); err != nil {
		return add, err
	}
	if err := b.checkEntry(entry); err != nil {
		return add, err
	}
	stored := convertToStorageEntry(entry)
	stored.Key = name.Key()
	id, valid := replica.EntryUUID(stored)
	if !valid {
		return add, fmt.Errorf("%w: %s", ErrInvalidValue, AttrEntryUUID)
	}
	if r.seen[id] {
		return add, ErrSameUUID
	}
	r.seen[id] = true
	if r.top == "" {
		r.top = stored.Key
	}
	return replica.Add{Entry: stored, Top: r.top == stored.Key}, nil
}

// restoreOwnValues checks the values that only a server writes, and adds those that a
// backup of another server does not have.
func (b *ObaBackend) restoreOwnValues(entry *Entry) error {
	for _, name := range slices.Sorted(maps.Keys(entry.Attributes)) {
		at := b.typeOf(name)
		switch {
		case slices.Contains(derivedAttributes, name):
			delete(entry.Attributes, name)
		case !at.IsReadOnly():
		case !slices.Contains(restoredAttributes, name):
			return fmt.Errorf("%w: %s", ErrReadOnlyAttribute, at.Name)
		case !b.isOwnValue(at, name, entry.Attributes[name]):
			return fmt.Errorf("%w: %s", ErrInvalidValue, at.Name)
		}
	}
	created := NewEntry(entry.DN)
	SetOperationalAttrs(created, OpAdd, "")
	if len(passwordsOf(entry)) > 0 {
		created.SetAttribute(attrPasswordChanged, FormatTimestamp(b.now()))
	}
	for name, values := range created.Attributes {
		if _, given := entry.Attributes[name]; !given {
			entry.Attributes[name] = values
		}
	}
	return nil
}

// isOwnValue tells if a server can have written the values.
func (b *ObaBackend) isOwnValue(at *schema.AttributeType, name string, values []string) bool {
	if name == attrPasswordHistory {
		return !slices.ContainsFunc(values, func(value string) bool {
			_, valid := historyHash(value)
			return !valid
		})
	}
	if len(values) != 1 || !b.attributeTypes().HasSyntax(at, []byte(values[0])) {
		return false
	}
	return name != attrPasswordChanged || !ParseTimestamp(values[0]).IsZero()
}
