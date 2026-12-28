package backend

import (
	"maps"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	repairUsers  = ",ou=users,dc=example,dc=com"
	repairGroups = ",ou=groups,dc=example,dc=com"
)

// newRepairBackend uses the mock engine, because the real engine refuses the
// duplicate uid that only an old database can hold.
func newRepairBackend(t *testing.T) *ObaBackend {
	t.Helper()
	db := newMockStorageEngine()

	entries := []struct{ dn, uid, class string }{
		// A uid is only valid below ou=users.
		{"cn=staff" + repairGroups, "staff", "groupofnames"},
		// The uid does not match the RDN.
		{"uid=bob" + repairUsers, "robert", "person"},
		// Two entries have the uid alice, and one has it in its RDN.
		{"uid=alice" + repairUsers, "alice", "person"},
		{"cn=alice" + repairUsers, "alice", "person"},
		// The uid of the first entry must become carol, but the second entry has
		// that uid, so the repair deletes the first. The third entry then is the
		// only one with the uid dave.
		{"uid=carol" + repairUsers, "dave", "person"},
		{"cn=carol" + repairUsers, "carol", "person"},
		{"cn=dave" + repairUsers, "dave", "account"},
	}
	for _, e := range entries {
		entry := storage.NewEntry(e.dn)
		entry.SetStringAttribute("uid", e.uid)
		entry.SetStringAttribute("objectclass", e.class)
		testutil.NoError(t, db.Put(nil, entry))
	}
	return NewBackend(db, nil)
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
