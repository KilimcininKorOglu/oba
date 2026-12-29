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

// isPasswordAttribute tells if the attribute holds passwords, by any name of its
// type. An option, such as ";x-old", does not change the type (RFC 4512, 2.5).
// It asks the standard schema, so no other schema can turn the protection off.
func isPasswordAttribute(name string) bool {
	base, _, _ := strings.Cut(name, ";")
	at := schema.Default().GetAttributeType(strings.TrimSpace(base))
	return at != nil && strings.EqualFold(at.Name, PasswordAttribute)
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
		hash, err := server.ProtectPassword(value)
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
	if err := s.locateDN(dn); errors.Is(err, ErrReferral) {
		return "", err
	}
	if newPassword == nil {
		policy := cmp.Or(s.backend.GetPasswordPolicy(), password.DisabledPolicy())
		if generated, err = policy.Generate(); err != nil {
			return "", err
		}
		newPassword = &generated
	}
	changes := []Modification{{
		Type: ModReplace, Attribute: PasswordAttribute, Values: []string{server.SchemeCleartext + *newPassword},
	}}
	if oldPassword == nil {
		err = s.Modify(dn, changes)
	} else {
		err = s.replacePassword(dn, *oldPassword, changes)
	}
	if err != nil {
		return "", err
	}
	return generated, nil
}

// replacePassword makes the changes when oldPassword is right. A wrong one counts
// as a failed login, because the answer tells the same.
func (s *Session) replacePassword(dn, oldPassword string, changes []Modification) error {
	if err := s.permitModify(dn, changes); err != nil {
		return err
	}
	if s.backend.IsAccountLocked(dn) {
		return ErrAccountLocked
	}
	// The leader checks the old password in the same step in which it stores the
	// new one.
	check := Modification{Type: ModDelete, Attribute: PasswordAttribute, Values: []string{server.SchemeCleartext + oldPassword}}
	err := s.Modify(dn, append([]Modification{check}, changes...))
	if errors.Is(err, ErrNoSuchAttribute) {
		s.backend.RecordAuthFailure(dn)
		return ErrInvalidCredentials
	}
	return err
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
