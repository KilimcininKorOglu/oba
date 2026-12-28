package fsutil

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
)

// FileMode is the permission of every file Oba creates.
const FileMode os.FileMode = 0o600

// DirMode is the permission of every directory Oba creates.
const DirMode os.FileMode = 0o750

// MkdirAll creates path and its missing parents with DirMode.
func MkdirAll(path string) error {
	return os.MkdirAll(path, DirMode)
}

// Create creates or truncates the file at path for writing with FileMode.
// Use it only for a new file; replace an existing file with WriteFile.
func Create(path string) (*os.File, error) {
	return OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_TRUNC)
}

// OpenFile opens path with flag and FileMode. When flag opens the file for
// writing and the file already exists with group or other permission bits,
// OpenFile narrows its mode to FileMode.
func OpenFile(path string, flag int) (*os.File, error) {
	f, err := os.OpenFile(path, flag, FileMode) // #nosec G304 -- callers pass paths from operator configuration
	if err != nil {
		return nil, err
	}
	if flag&(os.O_WRONLY|os.O_RDWR) == 0 {
		return f, nil
	}
	if err := narrowMode(f); err != nil {
		return nil, errors.Join(fmt.Errorf("narrow mode of %s: %w", path, err), f.Close())
	}
	return f, nil
}

// WriteFile atomically replaces the file at path with FileMode. The new content
// is the concatenation of data.
func WriteFile(path string, data ...[]byte) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	if err := writeAndSync(tmp, data); err != nil {
		return errors.Join(err, os.Remove(tmpPath))
	}
	if err := os.Rename(tmpPath, path); err != nil {
		return errors.Join(err, os.Remove(tmpPath))
	}
	return syncDir(filepath.Dir(path))
}

// writeAndSync writes data to f, sets FileMode, syncs and closes f.
func writeAndSync(f *os.File, data [][]byte) error {
	for _, part := range data {
		if _, err := f.Write(part); err != nil {
			return errors.Join(err, f.Close())
		}
	}
	if err := f.Chmod(FileMode); err != nil {
		return errors.Join(err, f.Close())
	}
	if err := f.Sync(); err != nil {
		return errors.Join(err, f.Close())
	}
	return f.Close()
}
