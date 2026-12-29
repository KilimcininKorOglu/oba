package backend

import (
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	testRootDN   = "cn=admin,dc=example,dc=com"
	testRootPW   = "root-secret"
	testAliceDN  = "uid=alice,ou=users,dc=example,dc=com"
	testBobDN    = "uid=bob,ou=users,dc=example,dc=com"
	testUserPW   = "Alice-secret-1"
	spacedRootDN = "CN=Admin, DC=Example , DC=Com"
	spacedAlice  = "uid=Alice , ou=Users,dc=example, dc=com"
)

// newDirectory returns a backend on a real database with the base entries and
// the users alice and bob.
func newDirectory(t *testing.T) *ObaBackend {
	t.Helper()
	cfg := config.DefaultConfig()
	cfg.Directory.BaseDN = "dc=example,dc=com"
	cfg.Directory.RootDN = testRootDN
	cfg.Directory.RootPassword = testRootPW
	cfg.Security.RateLimit.Enabled = true
	cfg.Security.RateLimit.MaxAttempts = 3
	cfg.Security.RateLimit.LockoutDuration = time.Hour
	cfg.Security.PasswordPolicy.Enabled = false

	b := newEmptyStore(t).backend(cfg)
	testutil.NoError(t, b.CreateBaseEntries(t.Context(), cfg.Directory.BaseDN))
	hash := testutil.Must(testUserHash())(t)
	for uid, dn := range map[string]string{"alice": testAliceDN, "bob": testBobDN} {
		user := newUser(dn, uid)
		user.SetAttribute("userPassword", hash)
		testutil.NoError(t, b.Add(user))
	}
	return b
}

// testUserHash hashes the password once, because each hash is slow on purpose.
var testUserHash = sync.OnceValues(func() (string, error) {
	return server.HashPassword(testUserPW, server.SchemePBKDF2SHA512)
})

func newUser(dn, uid string) *Entry {
	entry := NewEntry(dn)
	entry.SetAttribute("objectClass", "inetOrgPerson")
	entry.SetAttribute("uid", uid)
	entry.SetAttribute("cn", uid)
	entry.SetAttribute("sn", uid)
	entry.SetAttribute("userPassword", testUserPW)
	return entry
}

// Spaces around the parts of a DN have no meaning (RFC 4514). Another spelling
// must not lead to another account.
func TestLoginSpellingsNameOneAccount(t *testing.T) {
	b := newDirectory(t)
	testutil.NoError(t, b.Bind(spacedRootDN, testRootPW))
	testutil.NoError(t, b.Bind(spacedAlice, testUserPW))

	// A stored entry with the DN of the root account must not log in as root.
	fake := NewEntry(testRootDN)
	fake.SetAttribute("objectClass", "device", "simpleSecurityObject")
	fake.SetAttribute("userPassword", "fake-secret")
	testutil.NoError(t, b.Add(fake))
	for _, dn := range []string{testRootDN, spacedRootDN} {
		if err := b.Bind(dn, "fake-secret"); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("Bind(%q) with the password of the entry = %v, want invalid credentials", dn, err)
		}
	}
}

// The answer to a failed login does not tell which accounts exist (OWASP
// Authentication Cheat Sheet): neither by its error nor by its duration.
func TestFailedLoginsLookAlike(t *testing.T) {
	b := newDirectory(t)
	noPassword := newUser("uid=carol,ou=users,dc=example,dc=com", "carol")
	noPassword.DeleteAttribute("userPassword")
	testutil.NoError(t, b.Add(noPassword))
	testutil.NoError(t, b.Modify(testBobDN, []Modification{
		{Type: ModReplace, Attribute: AccountDisabledAttribute, Values: []string{"TRUE"}},
	}))

	durations := make(map[string]time.Duration)
	for _, dn := range []string{testAliceDN, testBobDN, noPassword.DN, "uid=nobody,ou=users,dc=example,dc=com"} {
		start := time.Now()
		if err := b.Bind(dn, "wrong"); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("Bind(%q) = %v, want invalid credentials", dn, err)
		}
		durations[dn] = time.Since(start)
	}
	for dn, duration := range durations {
		if duration < durations[testAliceDN]/4 {
			t.Errorf("login of %q took %v, a wrong password takes %v", dn, duration, durations[testAliceDN])
		}
	}

	if err := b.Bind(testBobDN, testUserPW); !errors.Is(err, ErrAccountDisabled) {
		t.Errorf("login of the disabled account = %v, want %v", err, ErrAccountDisabled)
	}
}

// docs/security.md: "oba user lock" keeps a compromised account out. The command
// sets pwdAccountLockedTime.
func TestAdministrativeLockRefusesLogin(t *testing.T) {
	b := newDirectory(t)
	testutil.NoError(t, b.Modify(testAliceDN, []Modification{
		{Type: ModReplace, Attribute: "pwdAccountLockedTime", Values: []string{"20260101000000Z"}},
	}))
	if err := b.Bind(testAliceDN, testUserPW); !errors.Is(err, ErrAccountLocked) {
		t.Errorf("login of the locked account = %v, want %v", err, ErrAccountLocked)
	}
	if err := b.Bind(testAliceDN, "wrong"); !errors.Is(err, ErrInvalidCredentials) {
		t.Errorf("login with a wrong password = %v, want %v", err, ErrInvalidCredentials)
	}
	testutil.Equal(t, "lock status", testutil.Must(b.LockStatus(testAliceDN))(t), true)

	testutil.NoError(t, b.UnlockAccount(testAliceDN, testRootDN))
	testutil.Equal(t, "lock status after the unlock", testutil.Must(b.LockStatus(testAliceDN))(t), false)
	testutil.NoError(t, b.Bind(testAliceDN, testUserPW))
}

func TestLockoutCountsEverySpelling(t *testing.T) {
	b := newDirectory(t)
	for _, dn := range []string{testAliceDN, spacedAlice, "UID=ALICE,OU=USERS,DC=EXAMPLE,DC=COM"} {
		b.RecordAuthFailure(dn)
	}
	testutil.Equal(t, "locked", b.IsAccountLocked(testAliceDN), true)
	testutil.Equal(t, "locked with spaces", b.IsAccountLocked(spacedAlice), true)
	testutil.Equal(t, "another account", b.IsAccountLocked(testBobDN), false)
}
