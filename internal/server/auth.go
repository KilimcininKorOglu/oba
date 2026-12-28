// Package server provides the LDAP server implementation.
package server

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

// Password scheme prefixes as defined in RFC 3112 and common LDAP implementations.
const (
	// SchemeSSHA is the salted SHA-1 scheme prefix.
	SchemeSSHA = "{SSHA}"
	// SchemeSHA is the plain SHA-1 scheme prefix.
	SchemeSHA = "{SHA}"
	// SchemeSSHA256 is the salted SHA-256 scheme prefix.
	SchemeSSHA256 = "{SSHA256}"
	// SchemeSHA256 is the plain SHA-256 scheme prefix.
	SchemeSHA256 = "{SHA256}"
	// SchemeSSHA512 is the salted SHA-512 scheme prefix.
	SchemeSSHA512 = "{SSHA512}"
	// SchemeSHA512 is the plain SHA-512 scheme prefix.
	SchemeSHA512 = "{SHA512}"
	// SchemeCleartext indicates a cleartext password (for testing only).
	SchemeCleartext = "{CLEARTEXT}"
)

// Password verification errors.
var (
	// ErrInvalidPasswordFormat is returned when the stored password format is invalid.
	ErrInvalidPasswordFormat = errors.New("auth: invalid password format")
	// ErrUnsupportedScheme is returned when the password scheme is not supported.
	ErrUnsupportedScheme = errors.New("auth: unsupported password scheme")
	// ErrPasswordMismatch is returned when the password does not match.
	ErrPasswordMismatch = errors.New("auth: password mismatch")
)

// VerifyPassword verifies a plaintext password against a stored password hash.
// The stored password should be in the format {SCHEME}base64-encoded-hash.
// Supported schemes: {SHA256}, {SSHA256}, {SHA512}, {SSHA512}, {PBKDF2-SHA512}, {CLEARTEXT}.
// Returns nil if the password matches, or an error otherwise.
func VerifyPassword(plaintext string, stored string) error {
	if stored == "" {
		return ErrInvalidPasswordFormat
	}

	scheme, encodedHash, found := cutScheme(stored)
	if !found {
		// No scheme prefix - treat as cleartext for backward compatibility
		return verifyCleartext(plaintext, stored)
	}

	switch scheme {
	case SchemeCleartext:
		// Cleartext comparison (for testing only)
		return verifyCleartext(plaintext, encodedHash)

	case SchemeSHA256:
		return verifySHA256(plaintext, encodedHash)

	case SchemeSSHA256:
		return verifySSHA256(plaintext, encodedHash)

	case SchemeSHA512:
		return verifySHA512(plaintext, encodedHash)

	case SchemeSSHA512:
		return verifySSHA512(plaintext, encodedHash)

	case SchemePBKDF2SHA512:
		return verifyPBKDF2(plaintext, encodedHash)

	default:
		return ErrUnsupportedScheme
	}
}

func verifyCleartext(plaintext, stored string) error {
	if subtle.ConstantTimeCompare([]byte(plaintext), []byte(stored)) == 1 {
		return nil
	}
	return ErrPasswordMismatch
}

// HashPassword creates a password hash using the specified scheme.
// Supported schemes: {SHA256}, {SSHA256}, {SHA512}, {SSHA512}, {PBKDF2-SHA512}, {CLEARTEXT}.
// For salted schemes, a random salt is generated.
func HashPassword(plaintext string, scheme string) (string, error) {
	scheme = strings.ToUpper(scheme)

	switch scheme {
	case SchemeCleartext:
		return SchemeCleartext + plaintext, nil

	case SchemeSHA256:
		return hashSHA256(plaintext), nil

	case SchemeSSHA256:
		return hashSSHA256(plaintext)

	case SchemeSHA512:
		return hashSHA512(plaintext), nil

	case SchemeSSHA512:
		return hashSSHA512(plaintext)

	case SchemePBKDF2SHA512:
		return hashPBKDF2(plaintext)

	default:
		return "", ErrUnsupportedScheme
	}
}

// verifySHA256 verifies a password against a SHA-256 hash in base64 or in
// hexadecimal, which earlier versions of "oba user" wrote.
func verifySHA256(plaintext, encodedHash string) error {
	decode := base64.StdEncoding.DecodeString
	if len(encodedHash) == hex.EncodedLen(sha256.Size) {
		decode = hex.DecodeString
	}
	storedHash, err := decode(encodedHash)
	if err != nil {
		return ErrInvalidPasswordFormat
	}

	if len(storedHash) != sha256.Size {
		return ErrInvalidPasswordFormat
	}

	computedHash := sha256.Sum256([]byte(plaintext))
	if subtle.ConstantTimeCompare(computedHash[:], storedHash) == 1 {
		return nil
	}
	return ErrPasswordMismatch
}

// verifySSHA256 verifies a password against a salted SHA-256 hash.
func verifySSHA256(plaintext, encodedHash string) error {
	storedData, err := base64.StdEncoding.DecodeString(encodedHash)
	if err != nil {
		return ErrInvalidPasswordFormat
	}

	// SSHA256 format: hash (32 bytes) + salt (variable length, typically 8-16 bytes)
	if len(storedData) <= sha256.Size {
		return ErrInvalidPasswordFormat
	}

	storedHash := storedData[:sha256.Size]
	salt := storedData[sha256.Size:]

	// Compute hash: SHA256(password + salt)
	h := sha256.New()
	h.Write([]byte(plaintext))
	h.Write(salt)
	computedHash := h.Sum(nil)

	if subtle.ConstantTimeCompare(computedHash, storedHash) == 1 {
		return nil
	}
	return ErrPasswordMismatch
}

// verifySHA512 verifies a password against a SHA-512 hash.
func verifySHA512(plaintext, encodedHash string) error {
	storedHash, err := base64.StdEncoding.DecodeString(encodedHash)
	if err != nil {
		return ErrInvalidPasswordFormat
	}

	if len(storedHash) != sha512.Size {
		return ErrInvalidPasswordFormat
	}

	computedHash := sha512.Sum512([]byte(plaintext))
	if subtle.ConstantTimeCompare(computedHash[:], storedHash) == 1 {
		return nil
	}
	return ErrPasswordMismatch
}

// verifySSHA512 verifies a password against a salted SHA-512 hash.
func verifySSHA512(plaintext, encodedHash string) error {
	storedData, err := base64.StdEncoding.DecodeString(encodedHash)
	if err != nil {
		return ErrInvalidPasswordFormat
	}

	// SSHA512 format: hash (64 bytes) + salt (variable length, typically 8-16 bytes)
	if len(storedData) <= sha512.Size {
		return ErrInvalidPasswordFormat
	}

	storedHash := storedData[:sha512.Size]
	salt := storedData[sha512.Size:]

	// Compute hash: SHA512(password + salt)
	h := sha512.New()
	h.Write([]byte(plaintext))
	h.Write(salt)
	computedHash := h.Sum(nil)

	if subtle.ConstantTimeCompare(computedHash, storedHash) == 1 {
		return nil
	}
	return ErrPasswordMismatch
}

// hashSHA256 creates a SHA-256 hash of the password.
func hashSHA256(plaintext string) string {
	hash := sha256.Sum256([]byte(plaintext))
	return SchemeSHA256 + base64.StdEncoding.EncodeToString(hash[:])
}

// hashSSHA256 creates a salted SHA-256 hash of the password.
func hashSSHA256(plaintext string) (string, error) {
	salt, err := generateSalt(16)
	if err != nil {
		return "", err
	}

	h := sha256.New()
	h.Write([]byte(plaintext))
	h.Write(salt)
	hash := h.Sum(nil)

	data := make([]byte, len(hash)+len(salt))
	copy(data, hash)
	copy(data[len(hash):], salt)

	return SchemeSSHA256 + base64.StdEncoding.EncodeToString(data), nil
}

// hashSHA512 creates a SHA-512 hash of the password.
func hashSHA512(plaintext string) string {
	hash := sha512.Sum512([]byte(plaintext))
	return SchemeSHA512 + base64.StdEncoding.EncodeToString(hash[:])
}

// hashSSHA512 creates a salted SHA-512 hash of the password.
func hashSSHA512(plaintext string) (string, error) {
	salt, err := generateSalt(16)
	if err != nil {
		return "", err
	}

	h := sha512.New()
	h.Write([]byte(plaintext))
	h.Write(salt)
	hash := h.Sum(nil)

	data := make([]byte, len(hash)+len(salt))
	copy(data, hash)
	copy(data[len(hash):], salt)

	return SchemeSSHA512 + base64.StdEncoding.EncodeToString(data), nil
}

// generateSalt generates a cryptographically random salt of the specified length.
func generateSalt(length int) ([]byte, error) {
	salt := make([]byte, length)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return salt, nil
}

// GenerateSaltSecure generates a cryptographically secure random salt.
func GenerateSaltSecure(length int) ([]byte, error) {
	salt := make([]byte, length)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}
	return salt, nil
}

// PasswordAttribute is the standard LDAP attribute name for user passwords.
const PasswordAttribute = "userPassword"
