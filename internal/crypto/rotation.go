package crypto

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// KeyRotator handles encryption key rotation for ObaDB.
type KeyRotator struct {
	oldKey *EncryptionKey
	newKey *EncryptionKey
}

// NewKeyRotator creates a new key rotator.
func NewKeyRotator(oldKey, newKey *EncryptionKey) *KeyRotator {
	return &KeyRotator{
		oldKey: oldKey,
		newKey: newKey,
	}
}

// RotateFile re-encrypts a single file with the new key. The file is replaced
// atomically, so after a failure it still holds the data under the old key.
func (kr *KeyRotator) RotateFile(path string) error {
	data, err := os.ReadFile(path) // #nosec G304 -- path is a file of the operator's data directory
	if err != nil {
		return fmt.Errorf("read file: %w", err)
	}

	ciphertext, err := kr.ReEncryptData(data)
	if err != nil {
		return fmt.Errorf("re-encrypt: %w", err)
	}

	if err := fsutil.WriteFile(path, ciphertext); err != nil {
		return fmt.Errorf("write file: %w", err)
	}
	return nil
}

// RotateDirectory re-encrypts all files in a directory.
func (kr *KeyRotator) RotateDirectory(dir string, pattern string) error {
	matches, err := filepath.Glob(filepath.Join(dir, pattern))
	if err != nil {
		return err
	}

	for _, path := range matches {
		info, err := os.Stat(path)
		if err != nil {
			return fmt.Errorf("rotate %s: %w", path, err)
		}
		if info.IsDir() {
			continue
		}

		if err := kr.RotateFile(path); err != nil {
			return fmt.Errorf("rotate %s: %w", path, err)
		}
	}

	return nil
}

// ReEncryptData re-encrypts data from old key to new key.
func (kr *KeyRotator) ReEncryptData(ciphertext []byte) ([]byte, error) {
	plaintext, err := kr.oldKey.Decrypt(ciphertext)
	if err != nil {
		return nil, err
	}
	return kr.newKey.Encrypt(plaintext)
}

// GenerateNewKey generates a new encryption key and saves it to a file.
func GenerateNewKey(path string) error {
	key, err := GenerateKey()
	if err != nil {
		return err
	}
	return SaveKeyToFile(key, path)
}
