package replica

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// uuidOf returns the text and the binary form of the n-th test ID.
func uuidOf(n int) (string, UUID) {
	return fmt.Sprintf("00000000-0000-4000-8000-%012x", n), UUID{6: 0x40, 8: 0x80, 14: byte(n >> 8), 15: byte(n)}
}

// numbered returns an entry with the n-th ID.
func numbered(n int, dn string, attributes ...string) *storage.Entry {
	text, _ := uuidOf(n)
	return newEntry(dn, append(attributes, uuidAttribute, text)...)
}

func changed(n int, before, after schema.Key) ChangedEntry {
	_, id := uuidOf(n)
	return ChangedEntry{ID: id, Before: before, After: after}
}

// history returns the history of the server and the place of the last change of each
// entry, as a reader gets them.
func (s *server) readHistory() (found History, places map[string]uint64) {
	s.t.Helper()
	places = make(map[string]uint64)
	testutil.NoError(s.t, s.ReadHistory(func(tx any, history History) error {
		found = history
		entries := s.db.SearchByDN(tx, "", storage.ScopeSubtree)
		defer entries.Close()
		for entries.Next() {
			index, err := ChangeIndex(entries.Entry())
			if err != nil {
				return err
			}
			places[entries.Entry().DN] = index
		}
		return entries.Error()
	}))
	return found, places
}

func (s *server) checkSince(index uint64, want ...ChangedEntry) {
	s.t.Helper()
	history, _ := s.readHistory()
	got, complete := history.Since(index)
	testutil.Equal(s.t, fmt.Sprintf("history reaches back to %d", index), complete, true)
	if len(got) != len(want) || len(want) > 0 && !reflect.DeepEqual(got, want) {
		s.t.Errorf("changes after %d = %v, want %v", index, got, want)
	}
}

// docs/cluster-design.md, "Recent Changes".
func TestHistoryHoldsEachChange(t *testing.T) {
	s := newServer(t)
	staff, bob := "ou=staff,"+base, "uid=bob,"+users
	s.accept(
		Add{Entry: numbered(1, base), Top: true}, // 1, the origin
		Add{Entry: numbered(2, users)},           // 2
		Add{Entry: numbered(3, alice)},           // 3
		Batch{Add{Entry: numbered(4, bob)}, Modify{Entry: numbered(3, alice, "mail", "a@example.com")}}, // 4
		Move{DN: users, Entry: numbered(2, staff)},                                                      // 5
		Delete{DN: "uid=alice," + staff},                                                                // 6
		Set{Name: "acl", Value: []byte("rules")},                                                        // 7
	)
	testutil.Equal(t, "refused", s.send(Add{Entry: numbered(9, "uid=bob,"+staff)}), Exists) // 8

	history, places := s.readHistory()
	testutil.Equal(t, "origin", history.Origin, idOf(1))
	testutil.Equal(t, "position", history.Position, 8)
	if want := map[string]uint64{base: 1, staff: 5, "uid=bob," + staff: 5}; !reflect.DeepEqual(places, want) {
		t.Errorf("places = %v, want %v", places, want)
	}
	gone := changed(3, schema.Key("uid=alice,"+staff), "")
	s.checkSince(3,
		changed(4, "", schema.Key(bob)), changed(3, alice, alice),
		changed(2, users, schema.Key(staff)), changed(3, alice, schema.Key("uid=alice,"+staff)),
		changed(4, schema.Key(bob), schema.Key("uid=bob,"+staff)), gone)
	s.checkSince(5, gone)
	s.checkSince(6)
	s.checkSince(8)
}

// A server gets the content from the log or from another server. A client must get
// the same answer from each.
func TestHistoryIsEqualOnEachServer(t *testing.T) {
	s := newServer(t)
	s.keptChanges = 4
	s.accept(Add{Entry: numbered(1, base), Top: true}, Add{Entry: numbered(2, users)}, Add{Entry: numbered(3, alice)})
	for range 5 {
		s.accept(Modify{Entry: numbered(3, alice)})
	}
	history, places := s.readHistory()

	other := newServer(t)
	other.accept(Add{Entry: numbered(7, "dc=other"), Top: true})
	other.takeFrom(s)
	testutil.NoError(t, s.Sync())
	for name, server := range map[string]*server{"another server": other, "after a crash": s.crash()} {
		got, gotPlaces := server.readHistory()
		if !reflect.DeepEqual(got, history) || !reflect.DeepEqual(gotPlaces, places) {
			t.Errorf("%s: history %+v with %v, want %+v with %v", name, got, gotPlaces, history, places)
		}
	}
}

// The oldest commands go first and as a whole. The history must say that it is not
// complete, or a client would keep entries that are gone.
func TestHistoryKnowsWhatItLost(t *testing.T) {
	s := newServer(t)
	s.keptChanges = 3
	s.accept(Add{Entry: numbered(1, base), Top: true}, Add{Entry: numbered(2, users)}, // 1, 2
		Batch{Modify{Entry: numbered(2, users)}, Modify{Entry: numbered(1, base)}}, // 3
		Add{Entry: numbered(3, alice)})                                             // 4
	reaches := func(index uint64) bool {
		history, _ := s.readHistory()
		_, complete := history.Since(index)
		return complete
	}
	testutil.Equal(t, "back to 1", reaches(1), false)
	testutil.Equal(t, "back to 2", reaches(2), true)

	s.accept(Modify{Entry: numbered(3, alice)}) // 5
	testutil.Equal(t, "back to 2, with a part of command 3", reaches(2), false)
	s.checkSince(3, changed(3, "", alice), changed(3, alice, alice))

	change := Modify{Entry: numbered(1, base)}
	s.accept(Batch{change, change, change, change}) // 6, too large
	testutil.Equal(t, "back to 5", reaches(5), false)
	s.checkSince(6)
	stored := testutil.Must(s.db.Values(changePrefix))(t)
	testutil.Equal(t, "stored commands", len(stored), 0)
}

// A referral hides the entries below it, which do not change themselves.
func TestReferralWithChildrenStartsOtherData(t *testing.T) {
	s := newServer(t)
	s.accept(Add{Entry: numbered(1, base), Top: true}, Add{Entry: numbered(2, users)},
		Modify{Entry: numbered(2, users, "objectclass", "referral")}) // No children yet
	history, _ := s.readHistory()
	testutil.Equal(t, "origin", history.Origin, idOf(1))

	s.accept(Add{Entry: numbered(3, alice)}, Modify{Entry: numbered(2, users)}) // 4, 5
	history, _ = s.readHistory()
	testutil.Equal(t, "origin after the change", history.Origin, idOf(5))
	if _, complete := history.Since(4); complete {
		t.Error("the history of the other data goes on")
	}
}

// The positions of the log start again after a restore, so an old one means nothing.
func TestRestoreStartsOtherData(t *testing.T) {
	dir := t.TempDir()
	db := openDir(t, dir)
	s := &server{t: t}
	store := testutil.Must(OpenSingle(db, s, dir, nodeLog{t}))(t)
	testutil.NoError(t, write(store, base, Add{Entry: numbered(1, base), Top: true}))
	testutil.NoError(t, write(store, users, Add{Entry: numbered(2, users)}))
	before := store.history
	testutil.NoError(t, store.Close())
	testutil.NoError(t, db.Close())
	testutil.NoError(t, os.WriteFile(filepath.Join(dir, RestoredFileName), nil, 0o600))

	db = openDir(t, dir)
	store = testutil.Must(OpenSingle(db, s, dir, nodeLog{t}))(t)
	defer testutil.Close(t, db)
	defer testutil.Close(t, store)
	var after History
	testutil.NoError(t, store.ReadHistory(func(_ any, history History) error { after = history; return nil }))
	if after.Origin == before.Origin || after.Origin == (RequestID{}) {
		t.Errorf("origin after the restore = %x, before %x", after.Origin, before.Origin)
	}
	if changes, _ := after.Since(after.Position); len(changes) != 0 {
		t.Errorf("changes = %v, want none", changes)
	}
	testutil.NoError(t, write(store, alice, Add{Entry: numbered(3, alice)}))
	changes, complete := store.history.Since(after.Position)
	if want := []ChangedEntry{changed(3, "", alice)}; !complete || !reflect.DeepEqual(changes, want) {
		t.Errorf("changes = %v, %v, want %v", changes, complete, want)
	}
}

var _ consensus.StateMachine = (*Machine)(nil)
