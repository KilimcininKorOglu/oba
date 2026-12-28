//go:build !windows

package fsutil

import (
	"os"
	"path/filepath"
	"testing"
)

// modeOf returns the permission bits of path.
func modeOf(t *testing.T, path string) os.FileMode {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	return info.Mode().Perm()
}

// TestCreateOwnerOnly checks that a new file is not readable by group or others.
func TestCreateOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.oba")

	f, err := Create(path)
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if got := modeOf(t, path); got != 0o600 {
		t.Errorf("mode = %o, want 600", got)
	}
}

// TestOpenFileNarrowsExistingMode checks that opening a world-readable file
// left by an older release for writing removes the group and other bits.
func TestOpenFileNarrowsExistingMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "wal.oba")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("seed mode: %v", err)
	}

	f, err := OpenFile(path, os.O_RDWR)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if got := modeOf(t, path); got != 0o600 {
		t.Errorf("mode = %o, want 600", got)
	}
}

// TestOpenFileReadOnlyKeepsMode checks that a read-only open never changes
// the mode of a file, so read-only mode works on files the process does not own.
func TestOpenFileReadOnlyKeepsMode(t *testing.T) {
	path := filepath.Join(t.TempDir(), "data.oba")
	if err := os.WriteFile(path, []byte("x"), 0o644); err != nil {
		t.Fatalf("seed file: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("seed mode: %v", err)
	}

	f, err := OpenFile(path, os.O_RDONLY)
	if err != nil {
		t.Fatalf("OpenFile: %v", err)
	}
	if err := f.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}

	if got := modeOf(t, path); got != 0o644 {
		t.Errorf("mode = %o, want 644 unchanged", got)
	}
}

// TestWriteFileReplacesWithOwnerOnlyMode checks that WriteFile replaces the
// content of a world-readable file, narrows its mode, and leaves no temp file.
func TestWriteFileReplacesWithOwnerOnlyMode(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("old: true\n"), 0o644); err != nil {
		t.Fatalf("seed file: %v", err)
	}

	if err := WriteFile(path, []byte("new: true\n")); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read back: %v", err)
	}
	if string(data) != "new: true\n" {
		t.Errorf("content = %q, want %q", data, "new: true\n")
	}
	if got := modeOf(t, path); got != 0o600 {
		t.Errorf("mode = %o, want 600", got)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 {
		t.Errorf("directory holds %d entries, want only the target", len(entries))
	}
}

// TestWriteFileMissingDirKeepsNothing checks that a failed write reports the
// error and creates no file.
func TestWriteFileMissingDirKeepsNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "missing", "config.yaml")

	if err := WriteFile(path, []byte("x")); err == nil {
		t.Fatal("WriteFile into a missing directory returned nil")
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Errorf("stat after failed write = %v, want not-exist", err)
	}
}

// TestMkdirAllOwnerAndGroupOnly checks that new directories deny other users.
func TestMkdirAllOwnerAndGroupOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "a", "b")

	if err := MkdirAll(path); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	if got := modeOf(t, path); got&0o007 != 0 {
		t.Errorf("mode = %o, want no other bits", got)
	}
}
