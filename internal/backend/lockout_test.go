package backend

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const testNobodyDN = "uid=nobody,ou=users,dc=example,dc=com"

// slowStore can hold its writes and refuse them like a server without a leader.
type slowStore struct {
	Store
	hold   chan struct{} // A write waits until it is closed.
	writes atomic.Int64
	down   atomic.Bool
}

func (s *slowStore) Write(ctx context.Context, name string, build func() (replica.Operation, error)) error {
	if s.hold != nil {
		<-s.hold
	}
	if s.down.Load() {
		return replica.ErrUnavailable
	}
	s.writes.Add(1)
	return s.Store.Write(ctx, name, build)
}

func withSlowStore(b *ObaBackend) *slowStore {
	store := &slowStore{Store: b.store}
	b.store = store
	return store
}

func failLogins(b *ObaBackend, dn string, count int) {
	for range count {
		b.RecordAuthFailure(dn)
	}
}

func lockedCount(t *testing.T, b *ObaBackend) int {
	t.Helper()
	return testutil.Must(b.GetLockedAccountCount())(t)
}

// restarted returns a second backend on the same database. It has only what is
// stored, like the server after a restart and like another member.
func restarted(b *ObaBackend) *ObaBackend {
	b.loginWriter.Wait()
	cfg := config.DefaultConfig()
	cfg.Directory.RootDN = testRootDN
	cfg.Directory.RootPassword = testRootPW
	enabled, attempts, duration := b.GetRateLimitConfig()
	cfg.Security.RateLimit.Enabled = enabled
	cfg.Security.RateLimit.MaxAttempts = attempts
	cfg.Security.RateLimit.LockoutDuration = duration
	return NewBackend(b.store, NewChangeFeed(), cfg)
}

// docs/cluster-design.md: a client cannot get more attempts by a restart or by
// asking another member.
func TestLockIsKnownToEveryServer(t *testing.T) {
	b := newDirectory(t)
	for _, dn := range []string{testAliceDN, testRootDN} {
		failLogins(b, dn, 2)
		other := restarted(b)
		testutil.Equal(t, "locked after 2 of 3 attempts", other.IsAccountLocked(dn), false)
		failLogins(other, dn, 1)
		testutil.Equal(t, "locked at once", other.IsAccountLocked(dn), true)
		other.loginWriter.Wait()
		testutil.Equal(t, "locked on the first server", b.IsAccountLocked(dn), true)
	}
	testutil.Equal(t, "locked accounts", lockedCount(t, restarted(b)), 2)

	testutil.NoError(t, b.UnlockAccount(testAliceDN, testRootDN))
	testutil.NoError(t, b.UnlockAccount(testRootDN, testRootDN))
	testutil.Equal(t, "locked accounts after the unlock", lockedCount(t, restarted(b)), 0)
}

func TestSuccessfulLoginStartsTheCountAgain(t *testing.T) {
	b := newDirectory(t)
	failLogins(b, testAliceDN, 2)
	b.loginWriter.Wait()
	b.RecordAuthSuccess(testAliceDN)
	failLogins(b, testAliceDN, 2)
	b.loginWriter.Wait()
	testutil.Equal(t, "locked", b.IsAccountLocked(testAliceDN), false)
}

func TestLockEndsAfterItsDuration(t *testing.T) {
	b := newDirectory(t)
	b.SetRateLimitConfig(true, 1, 200*time.Millisecond)
	for _, dn := range []string{testAliceDN, testNobodyDN} {
		failLogins(b, dn, 1)
		testutil.Equal(t, "locked", b.IsAccountLocked(dn), true)
	}
	b.loginWriter.Wait()
	time.Sleep(210 * time.Millisecond)
	testutil.Equal(t, "locked accounts", lockedCount(t, b), 0)
	testutil.Equal(t, "locked", b.IsAccountLocked(testAliceDN), false)
	testutil.Equal(t, "unknown name locked", b.IsAccountLocked(testNobodyDN), false)
}

// OWASP Authentication Cheat Sheet: nothing tells which accounts exist. The answer
// to a client must not wait for the store, because only an account is stored.
func TestFailedLoginDoesNotWaitForTheStore(t *testing.T) {
	b := newDirectory(t)
	store := withSlowStore(b)
	store.hold = make(chan struct{})
	for _, dn := range []string{testAliceDN, testNobodyDN} {
		failLogins(b, dn, 3) // This would hang.
		testutil.Equal(t, "locked: "+dn, b.IsAccountLocked(dn), true)
	}
	testutil.Equal(t, "locked accounts", lockedCount(t, b), 2)
	close(store.hold)
	b.loginWriter.Wait()
	testutil.Equal(t, "locked accounts after the write", lockedCount(t, b), 2)
	testutil.Equal(t, "accounts in memory", b.recent.get(testAliceDN), loginState{})
	testutil.Equal(t, "locked on every server", restarted(b).IsAccountLocked(testAliceDN), true)
}

// Anyone can send a login with a new name. It must not fill the log or the memory.
func TestGuessedNamesAreLimited(t *testing.T) {
	b := newDirectory(t)
	store := withSlowStore(b)
	for i := range maxRecentNames + 50 {
		b.RecordAuthFailure(fmt.Sprintf("uid=guess%d,dc=example,dc=com", i))
	}
	b.loginWriter.Wait()
	testutil.Equal(t, "names in memory", len(b.recent.states), maxRecentNames)
	testutil.Equal(t, "writes", store.writes.Load(), 0)

	long := "uid=" + strings.Repeat("a", engine.MaxDNSize) + ",dc=example,dc=com"
	for _, dn := range []string{long, "no-dn", "=a,dc=b"} {
		b.RecordAuthFailure(dn)
		if state := b.recent.get(normalizeDN(dn)); state != (loginState{}) {
			t.Errorf("the impossible name %.20q is counted", dn)
		}
	}
}

// docs/cluster-design.md: without a majority a server counts in its memory.
func TestLockoutWorksWithoutALeader(t *testing.T) {
	b := newDirectory(t)
	store := withSlowStore(b)
	store.down.Store(true)
	failLogins(b, testAliceDN, 3)
	b.loginWriter.Wait()
	testutil.Equal(t, "locked", b.IsAccountLocked(testAliceDN), true)
	if err := b.UnlockAccount(testBobDN, testRootDN); err != nil {
		t.Errorf("unlock of an account without a lock = %v", err)
	}

	// With the leader back, the next failed login stores all of them.
	store.down.Store(false)
	failLogins(b, testBobDN, 1)
	b.loginWriter.Wait()
	testutil.Equal(t, "locked on every server", restarted(b).IsAccountLocked(testAliceDN), true)

	store.down.Store(true)
	if err := b.UnlockAccount(testAliceDN, testRootDN); !errors.Is(err, replica.ErrUnavailable) {
		t.Errorf("unlock without a leader = %v, want %v", err, replica.ErrUnavailable)
	}
	testutil.Equal(t, "still locked", b.IsAccountLocked(testAliceDN), true)
}

// OWASP: a check that fails must not give access.
func TestUnreadableCountLocks(t *testing.T) {
	b := newDirectory(t)
	testutil.NoError(t, b.store.Write(context.Background(), testAliceDN, func() (replica.Operation, error) {
		return replica.SetLogin{DN: testAliceDN, State: []byte("{")}, nil
	}))
	testutil.Equal(t, "locked", b.IsAccountLocked(testAliceDN), true)
}

// An administrator can delete ou=groups. The next start must not bring it back.
func TestDeletedBaseEntryStaysDeleted(t *testing.T) {
	b := newDirectory(t)
	const groups = "ou=groups,dc=example,dc=com"
	testutil.NoError(t, b.Delete(groups))
	testutil.NoError(t, restarted(b).CreateBaseEntries(testBaseDN))
	if _, err := b.getEntry(groups); !errors.Is(err, ErrEntryNotFound) {
		t.Errorf("the deleted entry: %v, want %v", err, ErrEntryNotFound)
	}
}
