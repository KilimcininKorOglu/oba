package replica

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// openStore starts a store on a new database. The server shows its content.
func openStore(t *testing.T, bootstrap consensus.Members) (*Store, *server) {
	t.Helper()
	s := &server{t: t, dir: t.TempDir()}
	db := testutil.Must(engine.Open(s.dir, storage.DefaultEngineOptions()))(t)
	t.Cleanup(func() { testutil.NoError(t, db.Close()) })
	store := testutil.Must(Open(db, s, consensus.Config{
		ID: 1, LogPath: filepath.Join(s.dir, "consensus.log"), Transport: silent{}, Logger: nodeLog{t},
		Bootstrap: bootstrap, Heartbeat: 5 * time.Millisecond, SnapshotInterval: 100,
	}))(t)
	t.Cleanup(func() { testutil.NoError(t, store.Close()) })
	s.Machine = store.Machine
	return store, s
}

// silent is a network that loses everything.
type silent struct{ alone }

func (silent) Send(consensus.Member, consensus.Message) {}

func write(store *Store, name string, operation Operation) error {
	return store.Write(context.Background(), name, func() (Operation, error) { return operation, nil })
}

func fill(t *testing.T, store *Store) {
	t.Helper()
	for _, add := range []Add{{Entry: newEntry(base), Top: true}, {Entry: newEntry(users)}, {Entry: newEntry(groups)}, {Entry: user("alice")}} {
		testutil.NoError(t, write(store, add.Entry.DN, add))
	}
}

// Two clients that change one entry at the same time must not lose a change of
// the other one, also while the tree moves.
func TestConcurrentWritesLoseNothing(t *testing.T) {
	store, s := openStore(t, consensus.Members{{ID: 1, Addr: "one.example.com:4445"}})
	fill(t, store)
	const clients, rounds = 8, 25
	add := func() (Operation, error) {
		entry, err := store.db.Get(nil, alice)
		if err != nil {
			return nil, err
		}
		count := 0
		if values := entry.GetAttribute("count"); len(values) > 0 {
			if count, err = strconv.Atoi(string(values[0])); err != nil {
				return nil, err
			}
		}
		entry.SetStringAttribute("count", strconv.Itoa(count+1))
		return Modify{Entry: entry}, nil
	}
	var wg sync.WaitGroup
	for range clients {
		wg.Go(func() {
			for range rounds {
				if err := store.Write(t.Context(), alice, add); err != nil {
					t.Error(err)
				}
			}
		})
	}
	wg.Go(func() {
		for i := range rounds {
			// Move{DN: x, to x} stores the entry that build read.
			err := store.WriteTree(t.Context(), func() (Operation, error) {
				entry, err := store.db.Get(nil, alice)
				if err != nil {
					return nil, err
				}
				entry.SetStringAttribute("moves", strconv.Itoa(i+1))
				return Move{DN: alice, Entry: entry}, nil
			})
			if err != nil {
				t.Error(err)
			}
		}
	})
	wg.Wait()
	want := fmt.Sprintf("count=%d;entrydn=%s;moves=%d;uid=alice;", clients*rounds, alice, rounds)
	testutil.Equal(t, "alice", s.content()[alice], want)
}

// Equal writes are different requests. Only a repeated request has no effect.
func TestEqualWritesAllCount(t *testing.T) {
	store, s := openStore(t, consensus.Members{{ID: 1, Addr: "one.example.com:4445"}})
	fill(t, store)
	bob := user("bob").DN
	for range 2 {
		testutil.NoError(t, write(store, bob, Add{Entry: user("bob")}))
		testutil.NoError(t, write(store, bob, Delete{DN: bob}))
	}
	testutil.Equal(t, "bob", s.content()[bob], "")
}

func TestFailedWritesChangeNothing(t *testing.T) {
	store, s := openStore(t, consensus.Members{{ID: 1, Addr: "one.example.com:4445"}})
	fill(t, store)
	before := s.content()
	denied := errors.New("denied")
	err := store.Write(t.Context(), alice, func() (Operation, error) { return Delete{DN: alice}, denied })
	testutil.Equal(t, "error of the check", err, denied)
	if err := write(store, alice, Add{Entry: user("alice")}); !errors.Is(err, Exists) {
		t.Errorf("error %v, want Exists", err)
	}
	testutil.Equal(t, "content is the same", maps.Equal(before, s.content()), true)

	// The lock is free again after both.
	testutil.NoError(t, write(store, alice, Delete{DN: alice}))
}

// Without a majority a write ends with an error and has no effect.
func TestWriteWithoutLeader(t *testing.T) {
	store, s := openStore(t, consensus.Members{{ID: 1, Addr: "one.example.com:4445"}, {ID: 2, Addr: "two.example.com:4445"}})
	ctx, cancel := context.WithTimeout(t.Context(), 300*time.Millisecond)
	defer cancel()
	err := store.Write(ctx, base, func() (Operation, error) {
		t.Error("the change was checked without a leader")
		return Add{Entry: newEntry(base), Top: true}, nil
	})
	if !errors.Is(err, ErrUnavailable) {
		t.Errorf("error %v, want ErrUnavailable", err)
	}
	testutil.Equal(t, "content", len(s.content()), 0)
}

func TestWriteAfterClose(t *testing.T) {
	store, _ := openStore(t, consensus.Members{{ID: 1, Addr: "one.example.com:4445"}})
	fill(t, store)
	testutil.NoError(t, store.Close())
	if err := write(store, alice, Delete{DN: alice}); !errors.Is(err, ErrUnavailable) {
		t.Errorf("error %v, want ErrUnavailable", err)
	}
}
