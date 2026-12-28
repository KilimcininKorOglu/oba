package storage

import (
	"path/filepath"
	"testing"
)

// openUnflushableWAL returns a WAL with one buffered record that cannot reach
// the file, because the file is closed.
func openUnflushableWAL(t *testing.T) *WAL {
	t.Helper()
	wal, err := OpenWAL(filepath.Join(t.TempDir(), "test.wal"))
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	if _, err := wal.Append(NewWALRecord(0, 1, WALBegin)); err != nil {
		t.Fatalf("Append: %v", err)
	}
	if err := wal.file.Close(); err != nil {
		t.Fatalf("close WAL file: %v", err)
	}
	return wal
}

// A reader of the WAL must learn that records are missing, or it takes a
// partial log for a complete one.
func TestWALIteratorReportsFailedFlush(t *testing.T) {
	iter := openUnflushableWAL(t).Iterator(1)
	if iter.Next() {
		t.Error("Next() = true for a WAL that could not be flushed")
	}
	if iter.Error() == nil {
		t.Error("Error() = nil, want the flush error")
	}
}

func TestRecoveryStopsOnFailedFlush(t *testing.T) {
	pm, err := OpenPageManager(filepath.Join(t.TempDir(), "test.db"), DefaultOptions())
	if err != nil {
		t.Fatalf("OpenPageManager: %v", err)
	}
	t.Cleanup(func() {
		if err := pm.Close(); err != nil {
			t.Errorf("close page manager: %v", err)
		}
	})
	if err := NewRecovery(openUnflushableWAL(t), pm).Recover(); err == nil {
		t.Error("Recover() = nil, want the flush error")
	}
}
