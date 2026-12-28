package backend

import (
	"context"
	"errors"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/storage/radix"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// testStore is a new database with its real replicated log.
type testStore struct {
	*replica.Store
	t    *testing.T
	feed *ChangeFeed
}

func newEmptyStore(t *testing.T) *testStore {
	t.Helper()
	dir := t.TempDir()
	db := testutil.Must(engine.Open(dir, storage.DefaultEngineOptions()))(t)
	t.Cleanup(func() { testutil.Close(t, db) })
	feed := NewChangeFeed()
	store := testutil.Must(replica.OpenSingle(db, feed, dir, logging.NewNop()))(t)
	t.Cleanup(func() { testutil.Close(t, store) })
	return &testStore{Store: store, t: t, feed: feed}
}

// newTestStore returns a store with ou=users.
func newTestStore(t *testing.T) *testStore {
	t.Helper()
	s := newEmptyStore(t)
	s.put(storage.NewEntry("ou=users,dc=example,dc=com"))
	return s
}

func (s *testStore) backend(cfg *config.Config) *ObaBackend {
	b := NewBackend(s, s.feed, cfg)
	s.t.Cleanup(b.Close)
	return b
}

// put stores an entry without the checks of the backend and creates the parents
// that are missing.
func (s *testStore) put(entry *storage.Entry) {
	s.t.Helper()
	parent := testutil.Must(radix.GetParentDN(entry.DN))(s.t)
	if parent != "" {
		if _, exists := s.get(parent); !exists {
			s.put(storage.NewEntry(parent))
		}
	}
	var operation replica.Operation = replica.Add{Entry: entry, Top: parent == ""}
	if _, exists := s.get(entry.DN); exists {
		operation = replica.Modify{Entry: entry}
	}
	testutil.NoError(s.t, s.Write(context.Background(), entry.DN, func() (replica.Operation, error) { return operation, nil }))
}

func (s *testStore) get(dn string) (*storage.Entry, bool) {
	s.t.Helper()
	entry, err := s.Data().Get(nil, dn)
	if errors.Is(err, engine.ErrEntryNotFound) {
		return nil, false
	}
	testutil.NoError(s.t, err)
	return entry, true
}

// Every answer of the log must reach the client with a meaning.
func TestEveryRefusalHasAnError(t *testing.T) {
	for refusal := replica.Accepted + 1; refusal.Known(); refusal++ {
		if err := backendError(refusal); err == nil || errors.Is(err, refusal) != (refusal == replica.TooLarge) {
			t.Errorf("%v gives the error %v", refusal, err)
		}
	}
}

// The access rules have their own function for the name of an entry. When it names
// another entry than the database does, a rule protects the wrong one.
func TestDatabaseAndRulesUseOneName(t *testing.T) {
	matcher := acl.NewMatcher()
	for _, dn := range []string{
		"uid=a,dc=b", " UID = A , DC=B ", `cn=smith\, a,dc=b`, `cn=a\2cb,dc=b`, "cn=a+sn=b,dc=c",
		`cn=\ a,dc=b`, `cn=a\ ,dc=b`, `cn=a\`, "cn=a=b,dc=c", "cn=a,,dc=b", ",cn=a", "cn=a,", "a", "=a", "cn=", `cn=\=a,dc=b`,
		"cn=İ,dc=b", "cn=\xff,dc=b", "cn=a\x00,dc=b", "cn=a\t,dc=b",
	} {
		written, err := writtenDN(dn)
		if err != nil {
			// A read of an invalid DN must find nothing, so its name must not be one
			// that a write can store.
			if name := normalizeDN(dn); name != dn {
				t.Errorf("the invalid DN %q reads %q", dn, name)
			}
			continue
		}
		testutil.Equal(t, "name for the rules", matcher.NormalizeDN(dn), written)
		testutil.Equal(t, "name of the stored name", normalizeDN(written), written)

		parent := testutil.Must(radix.GetParentDN(written))(t)
		rule := acl.NewACL(parent, "*", acl.Read)
		if parent != "" && !matcher.MatchesTarget(rule, dn) {
			t.Errorf("a rule for %q does not hold for %q below it", parent, dn)
		}
		if below := matcher.MatchesTarget(acl.NewACL("dc=other", "*", acl.Read), dn); below {
			t.Errorf("a rule for dc=other holds for %q", dn)
		}
	}
	// The comma is a part of the value, so this entry is not below dc=b.
	if matcher.MatchesTarget(acl.NewACL("dc=b", "*", acl.Read), `cn=a\,dc=b`) {
		t.Error("a rule for dc=b holds for a value that contains it")
	}
}
