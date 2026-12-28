package server

import (
	"crypto/pbkdf2"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// SchemePBKDF2SHA512 is the scheme prefix of PBKDF2 with HMAC-SHA-512. The value
// has the format of the OpenLDAP pw-pbkdf2 module: iterations$salt$key.
const SchemePBKDF2SHA512 = "{PBKDF2-SHA512}"

const (
	// pbkdf2Iterations is the number that OWASP recommends for this scheme.
	pbkdf2Iterations = 210_000

	// maxPBKDF2Iterations limits the work that a stored value can ask for,
	// because a user can store the hash of the own password.
	maxPBKDF2Iterations = 1_000_000

	pbkdf2SaltSize = 16
)

// pbkdf2Encoding is base64 without padding and with "." in the place of "+".
var pbkdf2Encoding = base64.NewEncoding(
	"ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789./").WithPadding(base64.NoPadding)

// ProtectPassword returns the form in which a password is stored. It hashes plain
// text and keeps a value that already is a hash which VerifyPassword can check.
// It refuses every other value with a scheme, because nobody could log in with it.
func ProtectPassword(value string) (string, error) {
	if value == "" {
		return "", ErrInvalidPasswordFormat
	}
	scheme, rest, found := cutScheme(value)
	if !found {
		return HashPassword(value, SchemePBKDF2SHA512)
	}
	if scheme == SchemeCleartext {
		return HashPassword(rest, SchemePBKDF2SHA512)
	}
	// The comparison of a hash that can be checked ends without a match.
	if err := VerifyPassword("", value); err != nil && !errors.Is(err, ErrPasswordMismatch) {
		return "", err
	}
	return value, nil
}

// IsHashedPassword tells if a stored password has a scheme other than plain text.
func IsHashedPassword(value string) bool {
	scheme, _, found := cutScheme(value)
	return found && scheme != SchemeCleartext
}

// cutScheme splits a stored password into its scheme in uppercase and the rest.
func cutScheme(value string) (scheme, rest string, found bool) {
	end := strings.Index(value, "}")
	if end == -1 || !strings.HasPrefix(value, "{") {
		return "", value, false
	}
	return strings.ToUpper(value[:end+1]), value[end+1:], true
}

func hashPBKDF2(plaintext string) (string, error) {
	salt, err := generateSalt(pbkdf2SaltSize)
	if err != nil {
		return "", err
	}
	key, err := pbkdf2.Key(sha512.New, plaintext, salt, pbkdf2Iterations, sha512.Size)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%s%d$%s$%s", SchemePBKDF2SHA512, pbkdf2Iterations,
		pbkdf2Encoding.EncodeToString(salt), pbkdf2Encoding.EncodeToString(key)), nil
}

func verifyPBKDF2(plaintext, encoded string) error {
	parts := strings.Split(encoded, "$")
	if len(parts) != 3 {
		return ErrInvalidPasswordFormat
	}
	iterations, iterErr := strconv.Atoi(parts[0])
	salt, saltErr := pbkdf2Encoding.DecodeString(parts[1])
	want, keyErr := pbkdf2Encoding.DecodeString(parts[2])
	if errors.Join(iterErr, saltErr, keyErr) != nil {
		return ErrInvalidPasswordFormat
	}
	if iterations < 1 || iterations > maxPBKDF2Iterations || len(want) != sha512.Size {
		return ErrInvalidPasswordFormat
	}

	key, err := pbkdf2.Key(sha512.New, plaintext, salt, iterations, len(want))
	if err != nil {
		return err
	}
	if subtle.ConstantTimeCompare(key, want) != 1 {
		return ErrPasswordMismatch
	}
	return nil
}
