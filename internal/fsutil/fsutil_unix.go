//go:build !windows

package fsutil

import (
	"errors"
	"os"
)

// narrowMode removes group and other permission bits from the open file f.
func narrowMode(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.Mode().Perm()&^FileMode == 0 {
		return nil
	}
	return f.Chmod(info.Mode().Perm() & FileMode)
}

// syncDir flushes the directory entry changes of dir to disk.
func syncDir(dir string) error {
	d, err := os.Open(dir) // #nosec G304 -- dir is the parent of a path from operator configuration
	if err != nil {
		return err
	}
	if err := d.Sync(); err != nil {
		return errors.Join(err, d.Close())
	}
	return d.Close()
}
