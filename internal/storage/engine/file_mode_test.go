//go:build !windows

package engine

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// openAndClose opens the database at dir and closes it.
func openAndClose(t *testing.T, dir string) {
	t.Helper()
	db, err := Open(dir, storage.DefaultEngineOptions())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	if err := db.Close(); err != nil {
		t.Fatalf("close: %v", err)
	}
}

// TestOpenKeepsDatabaseFilesPrivate checks that the database files, which
// hold password hashes, are readable by their owner only, both when created
// and when an older release left them world-readable.
func TestOpenKeepsDatabaseFilesPrivate(t *testing.T) {
	files := []string{DataFileName, IndexFileName, WALFileName}
	dir := t.TempDir()

	check := func(stage string) {
		t.Helper()
		for _, name := range files {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("%s: stat %s: %v", stage, name, err)
			}
			if got := info.Mode().Perm(); got != 0o600 {
				t.Errorf("%s: %s mode = %o, want 600", stage, name, got)
			}
		}
	}

	openAndClose(t, dir)
	check("new database")

	for _, name := range files {
		if err := os.Chmod(filepath.Join(dir, name), 0o644); err != nil {
			t.Fatalf("widen %s: %v", name, err)
		}
	}
	openAndClose(t, dir)
	check("database from an older release")
}
