package server

import (
	"errors"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// The hash comes from an independent PBKDF2 implementation, in the format of the
// OpenLDAP pw-pbkdf2 module: iterations$salt$key in base64 with "." for "+".
const foreignHash = "{PBKDF2-SHA512}1000$c2FsdHNhbHRzYWx0c2FsdA$" +
	"2IVLzDcUS76iY9.wBooZzkS5Z0mI6ikZPfMieFfR1eV/GJiiRzyvvz4ne7tBn8OJ1hxZyCz95QPNeLP3ykzMiQ"

func TestProtectPasswordHashesPlainText(t *testing.T) {
	for _, value := range []string{"secret", "{CLEARTEXT}secret", "{cleartext}secret"} {
		stored := testutil.Must(ProtectPassword(value))(t)
		if !strings.HasPrefix(stored, "{PBKDF2-SHA512}210000$") || strings.Contains(stored, "secret") {
			t.Errorf("ProtectPassword(%q) = %q", value, stored)
		}
		testutil.NoError(t, VerifyPassword("secret", stored))
		if err := VerifyPassword("Secret", stored); !errors.Is(err, ErrPasswordMismatch) {
			t.Errorf("wrong password: %v, want a mismatch", err)
		}
	}
}

func TestProtectPasswordUsesANewSaltEachTime(t *testing.T) {
	first := testutil.Must(ProtectPassword("secret"))(t)
	second := testutil.Must(ProtectPassword("secret"))(t)
	if first == second {
		t.Errorf("two hashes of one password are equal: %s", first)
	}
}

func TestProtectPasswordKeepsHashes(t *testing.T) {
	for _, scheme := range []string{SchemeSHA256, SchemeSSHA256, SchemeSHA512, SchemeSSHA512, SchemePBKDF2SHA512} {
		hash := testutil.Must(HashPassword("secret", scheme))(t)
		testutil.Equal(t, scheme, testutil.Must(ProtectPassword(hash))(t), hash)
	}
}

// A value that looks like a hash but cannot be checked would lock the user out.
func TestProtectPasswordRefusesUnusableHashes(t *testing.T) {
	for _, value := range []string{
		"",
		"{CLEARTEXT}",
		"{SSHA}W6ph5Mm5Pz8GgiULbPgzG37mj9g=",
		"{CRYPT}$6$salt$hash",
		"{SHA256}not-base64",
		"{SSHA512}c2hvcnQ=",
		"{PBKDF2-SHA512}",
		"{PBKDF2-SHA512}0$c2FsdA$a2V5",
		"{PBKDF2-SHA512}-1$c2FsdA$a2V5",
		"{PBKDF2-SHA512}4000000000$c2FsdA$a2V5",
		"{PBKDF2-SHA512}1000$c2FsdA$",
		"{PBKDF2-SHA512}1000$c2FsdA",
	} {
		if stored, err := ProtectPassword(value); err == nil {
			t.Errorf("ProtectPassword(%q) = %q, want an error", value, stored)
		}
	}
}

func TestVerifyForeignPBKDF2(t *testing.T) {
	testutil.NoError(t, VerifyPassword("secret", foreignHash))
}

// Earlier versions of "oba user" wrote the SHA-256 hash in hexadecimal.
func TestVerifyHexadecimalSHA256(t *testing.T) {
	const stored = "{SHA256}2bb80d537b1da3e38bd30361aa855686bde0eacd7162fef6a25fe97bf527a25b"
	testutil.NoError(t, VerifyPassword("secret", stored))
	if err := VerifyPassword("other", stored); !errors.Is(err, ErrPasswordMismatch) {
		t.Errorf("wrong password: %v, want a mismatch", err)
	}
}
