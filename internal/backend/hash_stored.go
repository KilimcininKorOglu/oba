package backend

import (
	"context"
	"errors"
	"fmt"

	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// HashStoredPasswords replaces every password that an earlier version stored in
// plain text with its hash, and returns the number of changed entries. The users
// keep their passwords. A run that ends early is finished by the next one.
func (b *ObaBackend) HashStoredPasswords(ctx context.Context) (int, error) {
	var dns []string
	err := b.scan("", storage.ScopeSubtree, func(stored *storage.Entry) error {
		if holdsPlainPassword(convertFromStorageEntry(stored)) {
			dns = append(dns, normalizeDN(stored.DN))
		}
		return ctx.Err()
	})
	if err != nil {
		return 0, err
	}

	for i, dn := range dns {
		if err := ctx.Err(); err != nil {
			return i, err
		}
		if err := b.hashPasswordsOf(dn); err != nil {
			return i, fmt.Errorf("hash the password of %s: %w", dn, err)
		}
	}
	return len(dns), nil
}

// hashPasswordsOf hashes the plain passwords of one entry. It reads the entry
// again, because a client can have changed or deleted it since the scan. The
// operational attributes stay, because no user changed the entry.
func (b *ObaBackend) hashPasswordsOf(dn string) error {
	defer b.locks.lock(dn)()
	entry, err := b.getEntry(dn)
	if errors.Is(err, ErrEntryNotFound) {
		return nil
	}
	if err != nil || !holdsPlainPassword(entry) {
		return err
	}

	for name, values := range entry.Attributes {
		if !isPasswordAttribute(name) {
			continue
		}
		hashes := make([]string, len(values))
		for i, value := range values {
			hashes[i] = value
			if plain, ok := plainPassword(value); ok {
				if hashes[i], err = server.HashPassword(plain, server.SchemePBKDF2SHA512); err != nil {
					return err
				}
			}
		}
		entry.Attributes[name] = hashes
	}
	return b.put(convertToStorageEntry(entry))
}

func holdsPlainPassword(entry *Entry) bool {
	for name, values := range entry.Attributes {
		if !isPasswordAttribute(name) {
			continue
		}
		for _, value := range values {
			if _, ok := plainPassword(value); ok {
				return true
			}
		}
	}
	return false
}

// plainPassword returns the password of a value in plain text. An empty value is
// none, because nobody can log in with it.
func plainPassword(value string) (string, bool) {
	plain, ok := server.PlainPassword(value)
	return plain, ok && plain != ""
}
