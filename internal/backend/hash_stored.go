package backend

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/KilimcininKorOglu/oba/internal/schema"
	"github.com/KilimcininKorOglu/oba/internal/server"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// HashStoredPasswords replaces every password that an earlier version stored in
// plain text with its hash, and returns the number of changed entries. The users
// keep their passwords. A run that ends early is finished by the next one.
func (b *ObaBackend) HashStoredPasswords(ctx context.Context) (int, error) {
	var found []*storage.Entry
	err := b.scan(schema.DN{}, storage.ScopeSubtree, nil, func(stored *storage.Entry) error {
		if holdsPlainPassword(convertFromStorageEntry(stored)) {
			found = append(found, &storage.Entry{DN: stored.DN, Key: stored.Key})
		}
		return ctx.Err()
	})
	if err != nil {
		return 0, err
	}

	for i, entry := range found {
		if err := ctx.Err(); err != nil {
			return i, err
		}
		if err := b.hashPasswordsOf(ctx, entry.Key); err != nil {
			return i, fmt.Errorf("hash the password of %s: %w", entry.DN, err)
		}
	}
	return len(found), nil
}

// hashPasswordsOf hashes the plain passwords of one entry. It reads the entry
// again, because a client can have changed or deleted it since the scan. The
// operational attributes stay, because no user changed the entry.
func (b *ObaBackend) hashPasswordsOf(ctx context.Context, key schema.Key) error {
	err := b.modifyEntry(ctx, b.store, key, func(entry *Entry) error {
		if !holdsPlainPassword(entry) {
			return errUnchanged
		}
		return hashPlainPasswords(entry)
	})
	if errors.Is(err, ErrEntryNotFound) {
		return nil
	}
	return err
}

func hashPlainPasswords(entry *Entry) error {
	for name, values := range entry.Attributes {
		if !isPasswordAttribute(name) {
			continue
		}
		hashes := slices.Clone(values)
		for i, value := range values {
			plain, ok := plainPassword(value)
			if !ok {
				continue
			}
			hash, err := server.HashPassword(plain, server.SchemePBKDF2SHA512)
			if err != nil {
				return err
			}
			hashes[i] = hash
		}
		entry.Attributes[name] = hashes
	}
	return nil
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
