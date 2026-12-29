package backend

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/server"
)

// The state of a password in its entry. See "Age and History of Passwords" in
// docs/ldap-design.md.
const (
	attrPasswordChanged = "pwdchangedtime"
	attrPasswordHistory = "pwdhistory"
)

// ErrPasswordExpired is returned for a login with the right password when it is
// older than the policy allows.
var ErrPasswordExpired = errors.New("backend: the password has expired")

var errPasswordReused = errors.New("the user had this password before")

// isPasswordHistory tells if the attribute holds the hashes of old passwords.
func isPasswordHistory(name string) bool { return standardType(name) == attrPasswordHistory }

// isSecret tells if nobody may read or search the attribute.
func isSecret(name string) bool { return isPasswordAttribute(name) || isPasswordHistory(name) }

// passwordsOf returns the stored passwords of the entry.
func passwordsOf(entry *Entry) []string {
	var passwords []string
	for _, name := range slices.Sorted(maps.Keys(entry.Attributes)) {
		if isPasswordAttribute(name) {
			passwords = append(passwords, entry.Attributes[name]...)
		}
	}
	return passwords
}

// historyCount returns how many old passwords the policy forbids.
func (b *ObaBackend) historyCount() int {
	policy := b.GetPasswordPolicy()
	if policy == nil || !policy.Enabled {
		return 0
	}
	return policy.HistoryCount
}

// notePasswordChange brings the state of the password up to date when the entry has
// other passwords than before.
func (b *ObaBackend) notePasswordChange(before []string, entry *Entry) {
	after := passwordsOf(entry)
	isIn := func(passwords []string) func(string) bool {
		return func(password string) bool { return slices.Contains(passwords, password) }
	}
	removed := slices.DeleteFunc(slices.Clone(before), isIn(after))
	added := slices.DeleteFunc(slices.Clone(after), isIn(before))
	if len(removed) == 0 && len(added) == 0 {
		return
	}

	now := FormatTimestamp(b.now())
	if len(added) > 0 {
		entry.SetAttribute(attrPasswordChanged, now)
	}
	history := slices.Clone(entry.GetAttribute(attrPasswordHistory))
	for _, hash := range removed {
		// An earlier version stored plain text, which the history must not keep.
		if _, isPlain := server.PlainPassword(hash); !isPlain {
			history = append(history, historyValue(now, hash))
		}
	}
	history = lastOf(history, b.historyCount())
	if len(history) == 0 {
		entry.DeleteAttribute(attrPasswordHistory)
		return
	}
	entry.SetAttribute(attrPasswordHistory, history...)
}

func lastOf(values []string, count int) []string {
	return values[max(0, len(values)-count):]
}

// historyValue returns a value of pwdHistory:
// time "#" syntaxOID "#" length "#" data.
func historyValue(time, hash string) string {
	return fmt.Sprintf("%s#%s#%d#%s", time, schema.SyntaxOctetString, len(hash), hash)
}

// historyHash returns the hash in a value of pwdHistory.
func historyHash(value string) (hash string, valid bool) {
	parts := strings.SplitN(value, "#", 4)
	if len(parts) != 4 || ParseTimestamp(parts[0]).IsZero() || parts[1] != schema.SyntaxOctetString {
		return "", false
	}
	hash = parts[3]
	_, isPlain := server.PlainPassword(hash)
	return hash, parts[2] == strconv.Itoa(len(hash)) && !isPlain
}

// usedPasswords returns the hashes of the passwords that the user cannot take again.
func (b *ObaBackend) usedPasswords(entry *Entry) []string {
	count := b.historyCount()
	if count == 0 {
		return nil
	}
	used := passwordsOf(entry)
	for _, value := range lastOf(entry.GetAttribute(attrPasswordHistory), count) {
		if hash, valid := historyHash(value); valid {
			used = append(used, hash)
		}
	}
	return used
}

// passwordTests remembers the slow comparisons of a plain password with a hash.
type passwordTests map[[2]string]bool

func (t passwordTests) matches(plain, hash string) bool {
	result, known := t[[2]string{plain, hash}]
	if !known {
		result = server.VerifyPassword(plain, hash) == nil
		t[[2]string{plain, hash}] = result
	}
	return result
}

// newPasswords are the plain passwords of a change that must not be used ones.
type newPasswords struct {
	plain []string
	tests passwordTests
}

// policedPasswords returns the plain passwords of the changes. The policy does not
// hold for the root account.
func (b *ObaBackend) policedPasswords(changes []Modification, bindDN string) newPasswords {
	passwords := newPasswords{tests: b.tests}
	if passwords.tests == nil {
		passwords.tests = make(passwordTests)
	}
	if b.isRoot(bindDN) {
		return passwords
	}
	for _, value := range (&request{Changes: changes}).newPasswords() {
		if plain, ok := server.PlainPassword(value); ok {
			passwords.plain = append(passwords.plain, plain)
		}
	}
	return passwords
}

// prepare makes all comparisons with the stored entry, which is not locked yet. The
// result comes from checkReuse later. A missing entry has nothing to compare.
func (p newPasswords) prepare(b *ObaBackend, key schema.Key) error {
	if len(p.plain) == 0 || b.historyCount() == 0 {
		return nil
	}
	stored, err := b.getStored(key)
	if errors.Is(err, ErrEntryNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, hash := range b.usedPasswords(convertFromStorageEntry(stored)) {
		for _, plain := range p.plain {
			p.tests.matches(plain, hash)
		}
	}
	return nil
}

// checkReuse refuses the passwords that the entry had before the change.
func (p newPasswords) checkReuse(used []string) error {
	for _, hash := range used {
		for _, plain := range p.plain {
			if p.tests.matches(plain, hash) {
				return fmt.Errorf("%w: %w", ErrPasswordRefused, errPasswordReused)
			}
		}
	}
	return nil
}

// passwordExpired returns ErrPasswordExpired when the password of the entry is too
// old.
func (b *ObaBackend) passwordExpired(entry *Entry) error {
	policy, changed := b.GetPasswordPolicy(), entry.GetFirstAttribute(attrPasswordChanged)
	if policy == nil || changed == "" || !policy.IsExpired(ParseTimestamp(changed), b.now()) {
		return nil
	}
	return ErrPasswordExpired
}

// ChangePasswordOf is Session.ChangePassword for a user who is not logged in. The old
// password takes the place of the login, and it can be an expired one.
func (b *ObaBackend) ChangePasswordOf(dn, oldPassword string, newPassword *string) (generated string, err error) {
	if dn == "" {
		return "", ErrInvalidCredentials
	}
	if b.IsAccountLocked(dn) {
		return "", ErrAccountLocked
	}
	if err := b.Bind(dn, oldPassword); err != nil && !errors.Is(err, ErrPasswordExpired) {
		b.RecordAuthFailure(dn)
		return "", ErrInvalidCredentials
	}
	return b.As(dn).ChangePassword(dn, &oldPassword, newPassword)
}
