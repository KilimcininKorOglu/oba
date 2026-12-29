package backend

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/filter"
	"github.com/KilimcininKorOglu/oba/internal/password"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// These tests check "Age and History of Passwords" in docs/ldap-design.md.

const passwordAge = 90 * 24 * time.Hour

// newAgingDirectory returns a directory with a policy and the function that moves its
// clock. Users can change their own password.
func newAgingDirectory(t *testing.T, policy password.Policy) (b *ObaBackend, wait func(time.Duration)) {
	t.Helper()
	b = newSecuredDirectory(t, acl.NewACL(testUsersDN, "self", acl.Write|acl.Compare|acl.Search|acl.Read))
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	b.now = func() time.Time { return now }
	policy.Enabled = true
	b.SetPasswordPolicy(&policy)
	testutil.NoError(t, b.Add(newUser(testCarolDN, "carol")))
	return b, func(age time.Duration) { now = now.Add(age) }
}

func checkError(t *testing.T, what string, got, want error) {
	t.Helper()
	if !errors.Is(got, want) {
		t.Errorf("%s: error = %v, want %v", what, got, want)
	}
}

func TestPasswordExpires(t *testing.T) {
	b, wait := newAgingDirectory(t, password.Policy{MaxAge: passwordAge})
	wait(passwordAge)
	testutil.NoError(t, b.Bind(testCarolDN, testUserPW))
	wait(time.Second)
	checkError(t, "right password", b.Bind(testCarolDN, testUserPW), ErrPasswordExpired)
	checkError(t, "wrong password", b.Bind(testCarolDN, "wrong"), ErrInvalidCredentials)
	testutil.Equal(t, "compare", testutil.Must(b.As(testCarolDN).Compare(testCarolDN, "userPassword", testUserPW))(t), false)
	testutil.NoError(t, b.Bind(testRootDN, testRootPW))
	testutil.NoError(t, b.CheckAccount(testCarolDN)) // A token or a certificate is no password.

	// A change of another attribute does not make the password younger.
	testutil.NoError(t, b.Modify(testCarolDN, setCN))
	checkError(t, "after another change", b.Bind(testCarolDN, testUserPW), ErrPasswordExpired)

	b.SetPasswordPolicy(&password.Policy{MaxAge: passwordAge})
	testutil.NoError(t, b.Bind(testCarolDN, testUserPW)) // The policy is off.
}

// A policy that comes later must know the age of the passwords from before.
func TestAgeCountsWithoutPolicy(t *testing.T) {
	b, wait := newAgingDirectory(t, password.Policy{})
	b.SetPasswordPolicy(nil)
	wait(time.Hour)
	testutil.NoError(t, b.ModifyWithBindDN(testCarolDN, []Modification{change(ModReplace, "userPassword", "Other-1")}, testRootDN))
	b.SetPasswordPolicy(&password.Policy{Enabled: true, MaxAge: passwordAge})
	wait(passwordAge)
	testutil.NoError(t, b.Bind(testCarolDN, "Other-1"))
	wait(time.Second)
	checkError(t, "old password", b.Bind(testCarolDN, "Other-1"), ErrPasswordExpired)
}

// The users from before the server kept the time must not lose their access at once.
func TestPasswordOfUnknownAgeDoesNotExpire(t *testing.T) {
	b, wait := newAgingDirectory(t, password.Policy{MaxAge: passwordAge})
	key := testutil.Must(b.entryName(testCarolDN))(t).Key()
	testutil.NoError(t, b.modifyEntry(t.Context(), b.store, key, func(entry *Entry) error {
		entry.DeleteAttribute(attrPasswordChanged)
		return nil
	}))
	wait(2 * passwordAge)
	testutil.NoError(t, b.Bind(testCarolDN, testUserPW))
}

func TestExpiredUserSetsNewPassword(t *testing.T) {
	b, wait := newAgingDirectory(t, password.Policy{MaxAge: passwordAge})
	wait(2 * passwordAge)
	fresh := "Fresh-secret-1"
	checkUnchanged(t, b, func() {
		for name, tt := range map[string]struct {
			dn, old string
			want    error
		}{
			"wrong old password": {testCarolDN, "wrong", ErrInvalidCredentials},
			"no old password":    {testCarolDN, "", ErrInvalidCredentials},
			"unknown user":       {"uid=nobody," + testUsersDN, testUserPW, ErrInvalidCredentials},
			"no DN":              {"carol", testUserPW, ErrInvalidCredentials},
			"nobody":             {"", testUserPW, ErrInvalidCredentials},
			"root":               {testRootDN, testRootPW, ErrEntryNotFound},
		} {
			_, err := b.ChangePasswordOf(tt.dn, tt.old, &fresh)
			checkError(t, name, err, tt.want)
		}
	})
	testutil.Must(b.ChangePasswordOf(testCarolDN, testUserPW, &fresh))(t)
	testutil.NoError(t, b.Bind(testCarolDN, fresh))
	checkError(t, "old password", b.Bind(testCarolDN, testUserPW), ErrInvalidCredentials)
}

// The old password opens no closed account, and guesses lock it like failed logins.
func TestChangeWithoutLoginObeysTheAccount(t *testing.T) {
	fresh := "Fresh-secret-1"
	b, _ := newAgingDirectory(t, password.Policy{})
	testutil.NoError(t, b.Modify(testCarolDN, []Modification{change(ModAdd, "obaDisabled", "TRUE")}))
	checkUnchanged(t, b, func() {
		_, err := b.ChangePasswordOf(testCarolDN, testUserPW, &fresh)
		checkError(t, "disabled account", err, ErrInvalidCredentials)
		for range 3 {
			_, err := b.ChangePasswordOf(testAliceDN, "wrong", &fresh)
			checkError(t, "guess", err, ErrInvalidCredentials)
		}
		_, err = b.ChangePasswordOf(testAliceDN, testUserPW, &fresh)
		checkError(t, "locked account", err, ErrAccountLocked)
	})
}

func TestUsedPasswordIsRefused(t *testing.T) {
	b, _ := newAgingDirectory(t, password.Policy{HistoryCount: 2})
	set := func(user, value string) error {
		return b.As(user).Modify(testCarolDN, []Modification{change(ModReplace, "userPassword", value)})
	}
	refused := func(values ...string) {
		t.Helper()
		checkUnchanged(t, b, func() {
			for _, value := range values {
				checkError(t, value, set(testCarolDN, value), ErrPasswordRefused)
			}
		})
	}
	refused(testUserPW)
	testutil.NoError(t, set(testCarolDN, "Second-2"))
	testutil.NoError(t, set(testCarolDN, "Third-3"))
	refused(testUserPW, "Second-2", "Third-3", "{CLEARTEXT}Second-2")

	// A wrong old password hides that the new one is a used one.
	used := "Second-2"
	wrong := "wrong"
	_, err := b.As(testCarolDN).ChangePassword(testCarolDN, &wrong, &used)
	checkError(t, "wrong old password", err, ErrInvalidCredentials)

	testutil.NoError(t, set(testCarolDN, "Fourth-4"))
	testutil.NoError(t, set(testCarolDN, testUserPW)) // Only two old ones are kept.
	refused("Fourth-4", "Third-3")
	testutil.NoError(t, set(testRootDN, "Fourth-4")) // The policy does not hold for root.

	stored := testutil.Must(b.getEntry(testCarolDN))(t).GetAttribute("pwdHistory")
	testutil.Equal(t, "old passwords", len(stored), 2)
	for _, value := range stored {
		// draft-behera-ldap-password-policy-11, 5.3.5.
		if !strings.HasPrefix(value, "20260101000000Z#1.3.6.1.4.1.1466.115.121.1.40#") || !strings.Contains(value, "#{PBKDF2-SHA512}") {
			t.Errorf("old password = %q, want the time, the syntax, the length and a hash", value)
		}
	}
}

// A user could else delete the password first and then take it again.
func TestDeletedPasswordIsUsed(t *testing.T) {
	b, _ := newAgingDirectory(t, password.Policy{HistoryCount: 1})
	carol := b.As(testCarolDN)
	testutil.NoError(t, carol.Modify(testCarolDN, []Modification{change(ModDelete, "userPassword")}))
	checkError(t, "deleted password", carol.Modify(testCarolDN, []Modification{change(ModAdd, "userPassword", testUserPW)}), ErrPasswordRefused)
	testutil.Equal(t, "stored passwords", len(storedPasswords(t, b, testCarolDN)), 0)
	testutil.NoError(t, carol.Modify(testCarolDN, []Modification{change(ModAdd, "userPassword", "Second-2")}))
}

func TestHistoryHoldsInTransactions(t *testing.T) {
	b, _ := newAgingDirectory(t, password.Policy{HistoryCount: 3})
	commit := func(values ...string) error {
		transaction := &Transaction{}
		for _, value := range values {
			testutil.NoError(t, b.As(testCarolDN).Within(transaction).Modify(testCarolDN, []Modification{change(ModReplace, "userPassword", value)}))
		}
		return transaction.Commit(t.Context())
	}
	for _, values := range [][]string{{"Second-2", testUserPW}, {"Second-2", "Second-2"}} {
		checkUnchanged(t, b, func() {
			err := commit(values...)
			checkError(t, "used password", err, ErrPasswordRefused)
			failed, isStep := errors.AsType[*replica.StepError](err)
			testutil.Equal(t, "the second change failed", isStep && failed.Step == 1, true)
		})
	}
	testutil.NoError(t, commit("Second-2", "Third-3"))
	testutil.NoError(t, b.Bind(testCarolDN, "Third-3"))
	checkError(t, "used password", commit("Second-2"), ErrPasswordRefused)
}

// The draft, section 10: the old passwords need the protection of the password.
func TestNobodySeesOldPasswords(t *testing.T) {
	b, _ := newAgingDirectory(t, password.Policy{HistoryCount: 2})
	testutil.NoError(t, b.Modify(testCarolDN, []Modification{change(ModReplace, "userPassword", "Second-2")}))
	history := testutil.Must(b.getEntry(testCarolDN))(t).GetAttribute("pwdHistory")
	testutil.Equal(t, "old passwords", len(history), 1)

	for _, user := range []string{testRootDN, testCarolDN} {
		s := b.As(user).WithExtras(Extras{Before: CopyRequest{Wanted: true, Attributes: []string{"+", "pwdHistory"}}, After: CopyRequest{Wanted: true, Attributes: []string{"+"}}})
		testutil.NoError(t, s.Modify(testCarolDN, []Modification{change(ModReplace, "description", user)}))
		for _, entry := range []*Entry{testutil.Must(s.Get(testCarolDN))(t), s.Copies().Before, s.Copies().After} {
			testutil.Equal(t, "the entry has its other attributes", entry.HasAttribute("pwdChangedTime"), true)
			testutil.Equal(t, "the entry shows old passwords", entry.HasAttribute("pwdHistory"), false)
		}
		for _, name := range []string{"pwdHistory", "1.3.6.1.4.1.42.2.27.8.1.20"} {
			for _, f := range []*filter.Filter{filter.NewPresentFilter(name), equality(name, history[0])} {
				testutil.Equal(t, "entries by old passwords", len(foundDNs(t, b.As(user), subtree("", f))), 0)
			}
			_, err := b.As(user).Compare(testCarolDN, name, history[0])
			checkError(t, "compare", err, ErrNoSuchAttribute)
			checkError(t, "write", b.As(user).Modify(testCarolDN, []Modification{change(ModDelete, name)}), ErrReadOnlyAttribute)
		}
	}
}

// An earlier version stored plain text. The history must not keep it.
func TestHistoryTakesNoPlainText(t *testing.T) {
	b, _ := newAgingDirectory(t, password.Policy{HistoryCount: 2})
	hash := testutil.Must(server.HashPassword("Old-1", server.SchemePBKDF2SHA512))(t)
	entry := NewEntry(testCarolDN)
	b.notePasswordChange([]string{"Plain-1", hash}, entry)
	history := entry.GetAttribute("pwdHistory")
	testutil.Equal(t, "old passwords", len(history), 1)
	kept, valid := historyHash(history[0])
	testutil.Equal(t, "the hash is kept", valid && kept == hash, true)
	testutil.Equal(t, "plain text", slices.ContainsFunc(history, func(value string) bool { return strings.Contains(value, "Plain-1") }), false)
}
