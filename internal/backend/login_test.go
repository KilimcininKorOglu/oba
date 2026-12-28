package backend

import (
	"errors"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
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

	db := testutil.Must(engine.Open(t.TempDir(), storage.DefaultEngineOptions()))(t)
	t.Cleanup(func() { testutil.Close(t, db) })
	b := NewBackend(db, cfg)
	testutil.NoError(t, b.CreateBaseEntries(cfg.Directory.BaseDN))
	testutil.NoError(t, b.Add(newUser(testAliceDN, "alice")))
	testutil.NoError(t, b.Add(newUser(testBobDN, "bob")))
	return b
}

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
	fake.SetAttribute("objectClass", "device")
	fake.SetAttribute("userPassword", "fake-secret")
	testutil.NoError(t, b.Add(fake))
	for _, dn := range []string{testRootDN, spacedRootDN} {
		if err := b.Bind(dn, "fake-secret"); !errors.Is(err, ErrInvalidCredentials) {
			t.Errorf("Bind(%q) with the password of the entry = %v, want invalid credentials", dn, err)
		}
	}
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
