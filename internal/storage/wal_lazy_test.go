package storage

import (
	"bytes"
	"errors"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// writeLazyWAL writes a lazy commit for each payload, calls finish and returns
// the path and the file size after each commit.
func writeLazyWAL(t *testing.T, finish func(wal *WAL) error, payloads ...string) (string, []int64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.wal")
	wal, err := OpenWAL(path)
	testutil.NoError(t, err)
	var ends []int64
	for i, payload := range payloads {
		record := NewWALRecord(0, uint64(i+1), WALCommitLazy)
		record.NewData = []byte(payload)
		_, err := wal.Append(record)
		testutil.NoError(t, err)
		ends = append(ends, wal.size+int64(len(wal.buffer)))
	}
	testutil.NoError(t, finish(wal))
	testutil.NoError(t, wal.Close())
	return path, ends
}

// The disk can write the third record and not the second one before a crash.
// Nobody relied on either, so the log must open with the first one.
func TestOpenWALDropsUnsyncedRecordsAfterHole(t *testing.T) {
	path, ends := writeLazyWAL(t, func(*WAL) error { return nil }, "first", "second", "third")
	damaged := readTestFile(t, path)
	clear(damaged[ends[0]+WALRecordLengthSize : ends[1]])
	writeTestFile(t, path, damaged)

	wal := openTestWAL(t, path)
	checkPayloads(t, wal, "first")
	testutil.Equal(t, "size", wal.size, ends[0])
}

// After a sync the records are confirmed, so damage in them must stop the start.
func TestOpenWALRefusesDamageInSyncedRecords(t *testing.T) {
	commit := func(wal *WAL) error {
		record := NewWALRecord(0, 9, WALCommit)
		record.NewData = []byte("synced commit")
		_, err := wal.AppendSync(record)
		return err
	}
	for name, finish := range map[string]func(*WAL) error{"SyncMarked": (*WAL).SyncMarked, "AppendSync": commit} {
		path, ends := writeLazyWAL(t, finish, "first", "second", "third")
		damaged := readTestFile(t, path)
		damaged[ends[1]-1] ^= 0x7F
		writeTestFile(t, path, damaged)

		if _, err := OpenWAL(path); !errors.Is(err, ErrWALCorrupted) {
			t.Errorf("%s: OpenWAL = %v, want ErrWALCorrupted", name, err)
		}
		if !bytes.Equal(readTestFile(t, path), damaged) {
			t.Errorf("%s: the refused open changed the file", name)
		}
	}
}

// Repeated syncs without new records must not make the log longer.
func TestSyncWithoutNewRecordsWritesNothing(t *testing.T) {
	wal := openTestWAL(t, filepath.Join(t.TempDir(), "test.wal"))
	_, err := wal.Append(NewWALRecord(0, 1, WALCommitLazy))
	testutil.NoError(t, err)
	testutil.NoError(t, wal.SyncMarked())
	size := wal.size
	testutil.NoError(t, wal.SyncMarked())
	testutil.Equal(t, "size after the second sync", wal.size, size)
}

// A failed sync can lose records, although the next sync succeeds. So the log
// must refuse everything after it.
func TestWALStopsAfterFailedSync(t *testing.T) {
	wal := openTestWAL(t, filepath.Join(t.TempDir(), "test.wal"))
	_, err := wal.Append(NewWALRecord(0, 1, WALCommitLazy))
	testutil.NoError(t, err)
	testutil.NoError(t, wal.flushBuffer())
	file := wal.file
	testutil.NoError(t, file.Close())
	if err := wal.SyncMarked(); !errors.Is(err, ErrWALFailed) {
		t.Errorf("Sync = %v, want ErrWALFailed", err)
	}

	reopened := openTestWAL(t, wal.path)
	wal.file = reopened.file // The disk works again.
	if err := wal.SyncMarked(); !errors.Is(err, ErrWALFailed) {
		t.Errorf("second Sync = %v, want ErrWALFailed", err)
	}
	wal.closed = true // The other log closes the file.
}
