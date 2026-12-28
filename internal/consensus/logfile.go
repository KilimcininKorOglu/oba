package consensus

import (
	"errors"
	"fmt"
	"os"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
)

// LogFile keeps the term, the vote and the log of a node on the disk. It is not
// safe for concurrent use.
type LogFile struct {
	path string
	file *os.File
	salt logSalt
	size int

	// failed is the first write error. Nobody knows what is on the disk after
	// it, so the node must stop and read the file again.
	failed error
}

// CreateLog creates or replaces the log file at path.
func CreateLog(path string, stored *Stored) (*LogFile, error) {
	l := &LogFile{path: path}
	if err := l.Replace(stored); err != nil {
		return nil, err
	}
	return l, nil
}

// OpenLog opens the log file at path and returns its content. The caller adds
// the position of the data to it.
func OpenLog(path string) (*LogFile, *Stored, error) {
	content, err := os.ReadFile(path) // #nosec G304 -- the path comes from the configuration
	if err != nil {
		return nil, nil, err
	}
	stored, salt, torn, err := readLogFile(content)
	if err != nil {
		return nil, nil, fmt.Errorf("%s: %w", path, err)
	}
	if torn {
		l, err := CreateLog(path, stored)
		return l, stored, err
	}
	l := &LogFile{path: path, salt: salt, size: len(content)}
	if err := l.open(); err != nil {
		return nil, nil, err
	}
	// The process can have stopped between a write and its sync. The node acts on
	// what it read, so that must be on the disk.
	if err := l.file.Sync(); err != nil {
		return nil, nil, errors.Join(err, l.file.Close())
	}
	return l, stored, nil
}

func (l *LogFile) open() error {
	file, err := fsutil.OpenFile(l.path, os.O_WRONLY|os.O_APPEND)
	if err != nil {
		return err
	}
	l.file = file
	return nil
}

// Size returns the size of the file in bytes.
func (l *LogFile) Size() int { return l.size }

// Append stores the state and the entries of work and syncs them.
func (l *LogFile) Append(work *Work) error {
	if work.HardState == nil && len(work.Entries) == 0 {
		return nil
	}
	if l.failed != nil {
		return l.failed
	}
	record, err := l.salt.record(l.size, logChange(work))
	if err != nil {
		return err
	}
	if _, err := l.file.Write(record); err != nil {
		return l.fail(err)
	}
	if err := l.file.Sync(); err != nil {
		return l.fail(err)
	}
	l.size += len(record)
	return nil
}

func (l *LogFile) fail(err error) error {
	l.failed = fmt.Errorf("write the consensus log: %w", err)
	return l.failed
}

// Replace replaces the whole file by one that holds only stored.
func (l *LogFile) Replace(stored *Stored) error {
	if l.failed != nil {
		return l.failed
	}
	content, salt, err := newLogFile(stored)
	if err != nil {
		return err
	}
	if l.file != nil { // Windows cannot replace an open file.
		if err := l.file.Close(); err != nil {
			return l.fail(err)
		}
		l.file = nil
	}
	if err := fsutil.WriteFile(l.path, content); err != nil {
		return l.fail(err)
	}
	if err := l.open(); err != nil {
		return l.fail(err)
	}
	l.salt, l.size = salt, len(content)
	return nil
}

// Close closes the file.
func (l *LogFile) Close() error {
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	if l.failed == nil {
		l.failed = os.ErrClosed
	}
	return err
}
