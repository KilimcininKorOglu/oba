package fsutil

import (
	"errors"
	"fmt"
	"io"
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
	return WriteFileFunc(path, func(f *os.File) error {
		for _, part := range data {
			if _, err := f.Write(part); err != nil {
				return err
			}
		}
		return nil
	})
}

// WriteFileFunc atomically replaces the file at path with FileMode. The new
// content is what write puts into f. When write fails, the file at path stays
// as it was.
func WriteFileFunc(path string, write func(f *os.File) error) error {
	s, err := Stage(path)
	if err != nil {
		return err
	}
	if err := write(s.File); err != nil {
		return join(err, s.Discard())
	}
	return Commit(s)
}

// Rename puts the file at oldPath in place of newPath and makes the change
// durable. Both paths are in the same directory.
func Rename(oldPath, newPath string) error {
	if err := os.Rename(oldPath, newPath); err != nil {
		return err
	}
	return syncDir(filepath.Dir(newPath))
}

// CloseInto closes c and adds a close error to *err. Defer it in a function
// with a named error result.
func CloseInto(err *error, c io.Closer) {
	*err = join(*err, c.Close())
}

// join returns err unchanged when second is nil, so comparisons with err still
// hold.
func join(err, second error) error {
	if second == nil {
		return err
	}
	return errors.Join(err, second)
}
