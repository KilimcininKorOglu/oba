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

// slowStore can hold its changes and refuse them like a server without a leader.
type slowStore struct {
	Store
	hold    chan struct{} // A change waits until it is closed.
	changes atomic.Int64
	down    atomic.Bool
}

func (s *slowStore) Submit(ctx context.Context, kind string, change []byte) ([]byte, error) {
	if s.hold != nil {
		<-s.hold
	}
	if s.down.Load() {
		return nil, replica.ErrUnavailable
	}
	s.changes.Add(1)
	return s.Store.Submit(ctx, kind, change)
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

// docs/cluster-design.md, promise 1: logins go on without a leader. The good login
// counts as soon as a leader is back, and failures after it start at one.
func TestSuccessfulLoginWithoutALeader(t *testing.T) {
	b := newDirectory(t)
	failLogins(b, testAliceDN, 2)
	b.loginWriter.Wait()
	store := withSlowStore(b)
	store.hold = make(chan struct{})
	b.RecordAuthSuccess(testAliceDN) // This would hang.
	failLogins(b, testAliceDN, 1)
	testutil.Equal(t, "locked on this server", b.IsAccountLocked(testAliceDN), false)
	close(store.hold)

	other := restarted(b)
	failLogins(other, testAliceDN, 1)
	testutil.Equal(t, "locked after 2 of 3 attempts", other.IsAccountLocked(testAliceDN), false)
	failLogins(other, testAliceDN, 1)
	testutil.Equal(t, "locked after 3 of 3 attempts", other.IsAccountLocked(testAliceDN), true)
}

// A good login can come while the failures before it are on their way to the
// store. It must still make them void.
func TestSuccessfulLoginDuringAWrite(t *testing.T) {
	recent := newRecentLogins()
	recent.fail("alice", loginState{}, 3)
	name, sent, _ := recent.next()
	recent.succeed(name)
	recent.stored(name, sent)
	left := recent.get(name)
	testutil.Equal(t, "state after the write", left.over(sent.State), loginState{})
	recent.stored(name, left)
	testutil.Equal(t, "names in memory", len(recent.all()), 0)
}

// Two servers that each count less than the limit must lock the account together.
func TestAttemptsOnTwoServersCountTogether(t *testing.T) {
	b := newDirectory(t)
	other := restarted(b)
	for _, server := range []*ObaBackend{b, other} {
		server.store = &slowStore{Store: server.store, hold: make(chan struct{})}
		failLogins(server, testAliceDN, 2)
		testutil.Equal(t, "locked by one server", server.IsAccountLocked(testAliceDN), false)
	}
	for _, server := range []*ObaBackend{b, other} {
		close(server.store.(*slowStore).hold)
		server.loginWriter.Wait()
	}
	testutil.Equal(t, "locked", restarted(b).IsAccountLocked(testAliceDN), true)
}

// An unlock removes both locks or none.
func TestUnlockIsOneChange(t *testing.T) {
	b := newDirectory(t)
	failLogins(b, testAliceDN, 3)
	b.loginWriter.Wait()
	testutil.NoError(t, b.Modify(testAliceDN, []Modification{change(ModReplace, AccountLockedAttribute, "20260101000000Z")}))
	before := b.store.(*testStore).Status().Applied
	testutil.NoError(t, b.UnlockAccount(testAliceDN, testRootDN))
	testutil.Equal(t, "commands", b.store.(*testStore).Status().Applied-before, 1)
	testutil.Equal(t, "locked", testutil.Must(restarted(b).LockStatus(testAliceDN))(t), false)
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
	testutil.Equal(t, "accounts in memory", b.recent.get(keyOf(t, b, testAliceDN)), recentLogin{})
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
	testutil.Equal(t, "names in memory", len(b.recent.all()), maxRecentNames)
	testutil.Equal(t, "changes", store.changes.Load(), 0)

	b.recent = newRecentLogins()
	long := "uid=" + strings.Repeat("a", engine.MaxDNSize) + ",dc=example,dc=com"
	for _, dn := range []string{long, "no-dn", "=a,dc=b", "", "uid=a,,dc=b"} {
		b.RecordAuthFailure(dn)
		if count := len(b.recent.all()); count != 0 {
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
		return replica.SetLogin{Key: keyOf(t, b, testAliceDN), State: []byte("{")}, nil
	}))
	testutil.Equal(t, "locked", b.IsAccountLocked(testAliceDN), true)
}

// An administrator can delete ou=groups. The next start must not bring it back.
func TestDeletedBaseEntryStaysDeleted(t *testing.T) {
	b := newDirectory(t)
	const groups = "ou=groups,dc=example,dc=com"
	testutil.NoError(t, b.Delete(groups))
	testutil.NoError(t, restarted(b).CreateBaseEntries(t.Context(), testBaseDN))
	if _, err := b.getEntry(groups); !errors.Is(err, ErrEntryNotFound) {
		t.Errorf("the deleted entry: %v, want %v", err, ErrEntryNotFound)
	}
}
