package fsutil

import (
	"os"
	"path/filepath"
)

// Staged is the new content of a file, held in a temporary file in the same
// directory. [Commit] puts it in place and Discard drops it.
type Staged struct {
	*os.File
	target string
	closed bool
	done   bool
}

// Stage starts a new version of the file at path. The file at path does not
// change before Commit.
func Stage(path string) (*Staged, error) {
	f, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return nil, err
	}
	return &Staged{File: f, target: path}, nil
}

// Commit syncs all files first and then renames each one over its target, so a
// failed write changes no target. On an error it discards the files that are
// not in place yet.
func Commit(files ...*Staged) error {
	if err := commit(files); err != nil {
		return join(err, Discard(files...))
	}
	return nil
}

func commit(files []*Staged) error {
	for _, s := range files {
		if err := s.finish(); err != nil {
			return err
		}
	}
	for _, s := range files {
		if err := os.Rename(s.Name(), s.target); err != nil {
			return err
		}
		s.done = true
		if err := syncDir(filepath.Dir(s.target)); err != nil {
			return err
		}
	}
	return nil
}

// Discard closes and removes the temporary files. It skips a file that is
// already in place.
func Discard(files ...*Staged) error {
	var err error
	for _, s := range files {
		err = join(err, s.Discard())
	}
	return err
}

// Discard closes and removes the temporary file. It does nothing when the file
// is already in place or discarded.
func (s *Staged) Discard() error {
	if s.done {
		return nil
	}
	s.done = true
	return join(s.close(), os.Remove(s.Name()))
}

// finish sets FileMode, flushes the file to disk and closes it.
func (s *Staged) finish() error {
	if err := s.Chmod(FileMode); err != nil {
		return err
	}
	if err := s.Sync(); err != nil {
		return err
	}
	return s.close()
}

// close closes the file once.
func (s *Staged) close() error {
	if s.closed {
		return nil
	}
	s.closed = true
	return s.Close()
}
