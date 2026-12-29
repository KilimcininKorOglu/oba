package backend

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	repairUsers  = ",ou=users,dc=example,dc=com"
	repairGroups = ",ou=groups,dc=example,dc=com"
)

// looseStore holds entries in memory and, unlike the real store, accepts a
// duplicate uid. The repair is about such entries.
type looseStore struct {
	storage.Reader
	entries map[string]*storage.Entry
	service replica.Service
}

func (s *looseStore) Data() storage.Reader                     { return s }
func (s *looseStore) Schema() *schema.Schema                   { return schema.Default() }
func (s *looseStore) Handle(_ string, service replica.Service) { s.service = service }

func (s *looseStore) Submit(ctx context.Context, _ string, change []byte) ([]byte, error) {
	return nil, s.service.Run(ctx, s, change)
}

func (s *looseStore) Write(_ context.Context, _ string, build func() (replica.Operation, error)) error {
	operation, err := build()
	if err != nil {
		return err
	}
	switch o := operation.(type) {
	case replica.Modify:
		s.entries[o.Entry.DN] = o.Entry
	case replica.Delete:
		if s.entries[o.DN] == nil {
			return replica.NotFound
		}
		delete(s.entries, o.DN)
	default:
		return fmt.Errorf("the repair must not use %T", operation)
	}
	return nil
}

func (s *looseStore) WriteTree(context.Context, func() (replica.Operation, error)) error {
	return errors.New("the repair must not move entries")
}

func (s *looseStore) Try(func(any, func(replica.Operation) error) error) error {
	return errors.New("the repair must not use a transaction")
}

func (s *looseStore) ReadHistory(func(any, replica.History) error) error {
	return errors.New("the repair must not read the history")
}

func (s *looseStore) Value(string) ([]byte, bool, error)     { return nil, false, nil }
func (s *looseStore) Login(schema.Key) ([]byte, error)       { return nil, nil }
func (s *looseStore) Logins() (map[schema.Key][]byte, error) { return nil, nil }
func (s *looseStore) Begin() (any, error)                    { return s, nil }
func (s *looseStore) Rollback(any) error                     { return nil }

func (s *looseStore) GetKey(_ any, key schema.Key) (*storage.Entry, error) {
	for _, entry := range s.entries {
		if entry.Key == key {
			return entry.Clone(), nil
		}
	}
	return nil, engine.ErrEntryNotFound
}

// SearchByFilter returns all entries, because the repair always reads all.
func (s *looseStore) SearchByFilter(any, string, storage.Scope, *filter.Filter) storage.Iterator {
	return &sliceIterator{entries: slices.Collect(maps.Values(s.entries))}
}

type sliceIterator struct {
	entries []*storage.Entry
	current *storage.Entry
}

func (it *sliceIterator) Next() bool {
	if len(it.entries) == 0 {
		return false
	}
	it.current, it.entries = it.entries[0], it.entries[1:]
	return true
}

func (it *sliceIterator) Entry() *storage.Entry { return it.current }
func (it *sliceIterator) Error() error          { return nil }
func (it *sliceIterator) Close()                {}

func newRepairBackend(t *testing.T) *ObaBackend {
	t.Helper()
	return newLooseBackend(t, []looseEntry{
		// A uid is only valid below ou=users.
		{"cn=staff" + repairGroups, "staff", "groupofnames"},
		// The uid does not match the RDN.
		{"uid=bob" + repairUsers, "robert", "inetorgperson"},
		// Two entries have the uid alice, and one has it in its RDN.
		{"uid=alice" + repairUsers, "alice", "inetorgperson"},
		{"cn=alice" + repairUsers, "alice", "inetorgperson"},
		// The uid of the first entry must become carol, but the second entry has
		// that uid, so the repair deletes the first. The third entry then is the
		// only one with the uid dave.
		{"uid=carol" + repairUsers, "dave", "inetorgperson"},
		{"cn=carol" + repairUsers, "carol", "inetorgperson"},
		{"cn=dave" + repairUsers, "dave", "inetorgperson"},
	})
}

type looseEntry struct{ dn, uid, class string }

func newLooseBackend(t *testing.T, entries []looseEntry) *ObaBackend {
	t.Helper()
	db := &looseStore{entries: make(map[string]*storage.Entry)}
	for _, e := range entries {
		entry := storage.NewEntry(e.dn)
		entry.Key = testutil.Must(schema.Default().ParseDN(e.dn))(t).Key()
		entry.SetStringAttribute("uid", e.uid)
		entry.SetStringAttribute("objectclass", e.class)
		entry.SetStringAttribute("cn", e.uid)
		if e.class == "groupofnames" {
			entry.SetStringAttribute("member", "uid=alice"+repairUsers)
		} else {
			entry.SetStringAttribute("sn", e.uid)
		}
		db.entries[e.dn] = entry
	}
	return NewBackend(db, NewChangeFeed(), nil)
}

// storedUIDs returns the uid of every stored entry by its DN.
func storedUIDs(t *testing.T, b *ObaBackend) map[string]string {
	t.Helper()
	uids := make(map[string]string)
	for _, entry := range testutil.Must(b.Search("", int(storage.ScopeSubtree), nil))(t) {
		uids[entry.DN] = entry.GetFirstAttribute("uid")
	}
	return uids
}

func TestRepairUIDUniqueness(t *testing.T) {
	b := newRepairBackend(t)

	report := testutil.Must(b.RepairUIDUniqueness(false, "cn=admin,dc=example,dc=com"))(t)

	want := map[string]string{
		"cn=staff" + repairGroups: "",
		"uid=bob" + repairUsers:   "bob",
		"uid=alice" + repairUsers: "alice",
		"cn=carol" + repairUsers:  "carol",
		"cn=dave" + repairUsers:   "dave",
	}
	if got := storedUIDs(t, b); !maps.Equal(got, want) {
		t.Errorf("entries after the repair = %v, want %v", got, want)
	}
	testutil.Equal(t, "ScannedEntries", report.ScannedEntries, 7)
	testutil.Equal(t, "UIDEntries", report.UIDEntries, 7)
	testutil.Equal(t, "DuplicateUIDs", report.DuplicateUIDs, 1)
	testutil.Equal(t, "Fixed", report.Fixed, 4)
	testutil.Equal(t, "Failed", report.Failed, 0)
}

// docs/cluster-design.md: the rule holds for every value of uid. An entry may have
// more uids than the one of its name, and a second uid can be a duplicate too.
func TestRepairReadsEveryUID(t *testing.T) {
	b := newLooseBackend(t, []looseEntry{
		{"uid=alice" + repairUsers, "asmith", "inetorgperson"},
		{"uid=bob" + repairUsers, "bob", "inetorgperson"},
		{"cn=robert" + repairUsers, "robert", "inetorgperson"},
		{"cn=staff" + repairGroups, "staff", "groupofnames"},
	})
	entries := b.data.(*looseStore).entries
	add := func(dn, name, value string) {
		entries[dn].Attributes[name] = append(entries[dn].Attributes[name], []byte(value))
	}
	add("uid=alice"+repairUsers, "uid", "alice")
	add("cn=robert"+repairUsers, "uid;x-old", "Bob")
	add("cn=staff"+repairGroups, "uid;x-old", "team")

	report := testutil.Must(b.RepairUIDUniqueness(false, "cn=admin,dc=example,dc=com"))(t)

	testutil.Equal(t, "entries", len(entries), 3)
	alice := entries["uid=alice"+repairUsers]
	testutil.Equal(t, "uids of alice", fmt.Sprintf("%s", alice.Attributes["uid"]), "[asmith alice]")
	testutil.Equal(t, "bob stays", entries["uid=bob"+repairUsers] != nil, true)
	staff := entries["cn=staff"+repairGroups]
	testutil.Equal(t, "uids of the group", staff.HasAttribute("uid") || staff.HasAttribute("uid;x-old"), false)
	testutil.Equal(t, "Fixed", report.Fixed, 2)
	testutil.Equal(t, "Failed", report.Failed, 0)
}

// A dry run must announce exactly what the repair then does, and change nothing.
func TestRepairUIDUniquenessDryRun(t *testing.T) {
	b := newRepairBackend(t)
	before := storedUIDs(t, b)

	planned := testutil.Must(b.RepairUIDUniqueness(true, ""))(t)

	if after := storedUIDs(t, b); !maps.Equal(after, before) {
		t.Errorf("entries after the dry run = %v, want %v", after, before)
	}
	testutil.Equal(t, "Fixed", planned.Fixed, 0)

	done := testutil.Must(b.RepairUIDUniqueness(false, ""))(t)
	testutil.Equal(t, "DuplicateUIDs", planned.DuplicateUIDs, done.DuplicateUIDs)
	if len(planned.Actions) != len(done.Actions) {
		t.Fatalf("planned %d actions, but the repair did %d", len(planned.Actions), len(done.Actions))
	}
	for i, action := range done.Actions {
		testutil.Equal(t, "planned as applied", planned.Actions[i].Applied, false)
		want := *action
		want.Applied = false
		testutil.Equal(t, "planned action", *planned.Actions[i], want)
	}
}
