package backend

import (
	"cmp"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/KilimcininKorOglu/oba/internal/password"
	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/server"
)

// ErrPasswordRefused is returned when a new password breaks the password policy
// or has a form with which nobody could log in.
var ErrPasswordRefused = errors.New("backend: password refused")

var errHashNotAllowed = errors.New("the password policy cannot check a hash")

// isPasswordAttribute tells if the attribute holds passwords.
func isPasswordAttribute(name string) bool { return standardType(name) == PasswordAttribute }

// standardType returns the type of an attribute in lower case, for any name of the
// type. An option, such as ";x-old", does not change the type (RFC 4512, 2.5).
// It asks the standard schema, so no other schema can turn the protection off.
func standardType(name string) string {
	base, _, _ := strings.Cut(name, ";")
	at := schema.Default().GetAttributeType(strings.TrimSpace(base))
	if at == nil {
		return ""
	}
	return strings.ToLower(at.Name)
}

// protectPasswords checks new passwords against the password policy and returns
// the hashes to store. Only the root account can store a finished hash while a
// policy is enabled, because a hash can hide a weak password.
func (b *ObaBackend) protectPasswords(values []string, bindDN string) ([]string, error) {
	hashes := make([]string, len(values))
	for i, value := range values {
		if err := b.checkPasswordPolicy(value, bindDN); err != nil {
			return nil, fmt.Errorf("%w: %w", ErrPasswordRefused, err)
		}
		hash, err := b.takeHash(value)
		if err != nil {
			return nil, fmt.Errorf("%w: %w", ErrPasswordRefused, err)
		}
		hashes[i] = hash
	}
	return hashes, nil
}

// checkPasswordPolicy checks a new password that the user bindDN sets.
func (b *ObaBackend) checkPasswordPolicy(value, bindDN string) error {
	policy := b.GetPasswordPolicy()
	if policy == nil || !policy.Enabled || b.isRoot(bindDN) {
		return nil
	}
	plain, ok := server.PlainPassword(value)
	if !ok {
		return errHashNotAllowed
	}
	return policy.Validate(plain)
}

// protectEntry replaces the passwords of a new entry with their hashes.
func (b *ObaBackend) protectEntry(entry *Entry, bindDN string) error {
	for name, values := range entry.Attributes {
		if !isPasswordAttribute(name) {
			continue
		}
		hashes, err := b.protectPasswords(values, bindDN)
		if err != nil {
			return err
		}
		entry.Attributes[name] = hashes
	}
	return nil
}

// protectChanges returns the changes with hashes in the place of new passwords.
// A deleted password stays as it is, because the stored hash has another salt.
func (b *ObaBackend) protectChanges(changes []Modification, bindDN string) ([]Modification, error) {
	protected := slices.Clone(changes)
	for i, change := range protected {
		if change.Type == ModDelete || !isPasswordAttribute(change.Attribute) {
			continue
		}
		hashes, err := b.protectPasswords(change.Values, bindDN)
		if err != nil {
			return nil, err
		}
		protected[i].Values = hashes
	}
	return protected, nil
}

// ChangePassword gives the user dn a new password, which replaces all others. It
// needs the right to write userPassword. An old password must be right, or else
// nothing changes. Without a new password it generates one and returns it. Both
// are plain passwords, also when they look like a hash.
func (s *Session) ChangePassword(dn string, oldPassword, newPassword *string) (generated string, err error) {
	if newPassword == nil {
		policy := cmp.Or(s.backend.GetPasswordPolicy(), new(password.Policy))
		if generated, err = policy.Generate(); err != nil {
			return "", err
		}
		newPassword = &generated
	}
	changes := []Modification{{
		Type: ModReplace, Attribute: PasswordAttribute, Values: []string{server.SchemeCleartext + *newPassword},
	}}
	r := request{Action: modifyAction, DN: dn, Changes: changes}
	if oldPassword != nil {
		// The leader checks the old password in the same step in which it stores the
		// new one.
		check := Modification{Type: ModDelete, Attribute: PasswordAttribute, Values: []string{server.SchemeCleartext + *oldPassword}}
		r.Changes, r.guess = append([]Modification{check}, changes...), true
	}
	if err := s.submit(r); err != nil {
		return "", err
	}
	return generated, nil
}

// permitGuess checks a change that tells if a password is right. A locked account
// takes none.
func (s *Session) permitGuess(r *request) error {
	if !r.guess {
		return nil
	}
	if err := s.permitModify(r.DN, r.Changes); err != nil {
		return err
	}
	if s.backend.IsAccountLocked(r.DN) {
		return ErrAccountLocked
	}
	return nil
}

// deletePassword removes the stored passwords that value names, either as the
// stored text or as the plain password, and tells if there was one.
func deletePassword(entry *Entry, name, value string) bool {
	plain := strings.TrimPrefix(value, server.SchemeCleartext)
	found := false
	for _, stored := range slices.Clone(entry.GetAttribute(name)) {
		if stored == value || server.VerifyPassword(plain, stored) == nil {
			entry.DeleteAttributeValue(name, stored)
			found = true
		}
	}
	return found
}
