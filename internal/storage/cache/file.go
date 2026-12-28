package cache

import (
	"io"
	"os"
	"path/filepath"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// WriteFile writes cache data to a file atomically.
func WriteFile(path string, cacheType uint8, data []byte, entryCount, lastTxID uint64) error {
	// Ensure directory exists
	if err := fsutil.MkdirAll(filepath.Dir(path)); err != nil {
		return err
	}

	header := NewHeader(cacheType, entryCount, lastTxID, data)
	return fsutil.WriteFile(path, header.Serialize(), data)
}

// ReadFile reads cache data from a file.
// Returns the data and header if valid, or an error if cache is missing/stale/corrupt.
func ReadFile(path string, expectedType uint8, expectedTxID uint64) ([]byte, *Header, error) {
	// Open file
	f, err := os.Open(path) // #nosec G304 -- fixed file name in the operator's data directory
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()

	// Read header
	headerBuf := make([]byte, HeaderSize)
	if _, err := io.ReadFull(f, headerBuf); err != nil {
		return nil, nil, err
	}

	// Parse header
	header := &Header{}
	if err := header.Deserialize(headerBuf); err != nil {
		return nil, nil, err
	}

	// Validate header CRC
	if err := header.ValidateHeaderCRC(headerBuf); err != nil {
		return nil, nil, err
	}

	// Validate header fields
	if err := header.Validate(expectedType, expectedTxID); err != nil {
		return nil, nil, err
	}

	// Read data
	data := make([]byte, header.DataLength)
	if _, err := io.ReadFull(f, data); err != nil {
		return nil, nil, err
	}

	// Validate data CRC
	if err := header.ValidateDataCRC(data); err != nil {
		return nil, nil, err
	}

	return data, header, nil
}

// Exists checks if a cache file exists.
func Exists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// Remove removes a cache file.
func Remove(path string) error {
	return os.Remove(path)
}
