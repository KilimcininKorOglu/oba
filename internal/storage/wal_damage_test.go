package storage

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// writeTestWAL writes one synced commit record for each payload and returns the
// path and the file size after each record.
func writeTestWAL(t *testing.T, payloads ...string) (string, []int64) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "test.wal")
	wal, err := OpenWAL(path)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	var ends []int64
	for i, payload := range payloads {
		record := NewWALRecord(0, uint64(i+1), WALCommit)
		record.NewData = []byte(payload)
		if _, err := wal.AppendSync(record); err != nil {
			t.Fatalf("AppendSync: %v", err)
		}
		ends = append(ends, wal.size)
	}
	if err := wal.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	return path, ends
}

func readTestFile(t *testing.T, path string) []byte {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return content
}

func writeTestFile(t *testing.T, path string, content []byte) {
	t.Helper()
	if err := os.WriteFile(path, content, 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// walPayloads returns the data of all records in the log.
func walPayloads(t *testing.T, wal *WAL) []string {
	t.Helper()
	var payloads []string
	records := wal.Iterator(0)
	for records.Next() {
		record, err := records.Record()
		if err != nil {
			t.Fatalf("Record: %v", err)
		}
		payloads = append(payloads, string(record.NewData))
	}
	if err := records.Error(); err != nil {
		t.Fatalf("iterate: %v", err)
	}
	return payloads
}

func checkPayloads(t *testing.T, wal *WAL, want ...string) {
	t.Helper()
	got := walPayloads(t, wal)
	if len(got) != len(want) {
		t.Fatalf("the log holds %q, want %q", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("record %d = %q, want %q", i, got[i], want[i])
		}
	}
}

func openTestWAL(t *testing.T, path string) *WAL {
	t.Helper()
	wal, err := OpenWAL(path)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	t.Cleanup(func() {
		if err := wal.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})
	return wal
}

// An interrupted write leaves a part of the last record. Only that record goes.
func TestOpenWALDropsTornTail(t *testing.T) {
	path, ends := writeTestWAL(t, "first", "second", "third")
	whole := readTestFile(t, path)

	for end := ends[1] + 1; end < ends[2]; end++ {
		writeTestFile(t, path, whole[:end])
		wal := openTestWAL(t, path)
		checkPayloads(t, wal, "first", "second")
		if wal.size != ends[1] {
			t.Errorf("cut at %d: size = %d, want %d", end, wal.size, ends[1])
		}
	}

	// The file can also have its new length before it has the content.
	zeros := append(bytes.Clone(whole[:ends[1]]), make([]byte, ends[2]-ends[1])...)
	writeTestFile(t, path, zeros)
	checkPayloads(t, openTestWAL(t, path), "first", "second")

	halfWritten := bytes.Clone(whole)
	clear(halfWritten[ends[2]-3:])
	writeTestFile(t, path, halfWritten)
	checkPayloads(t, openTestWAL(t, path), "first", "second")
}

// Damage before a later commit is no torn write. Dropping the rest would lose
// committed transactions.
func TestOpenWALRefusesDamageInTheMiddle(t *testing.T) {
	path, ends := writeTestWAL(t, "first", "second", "third")
	whole := readTestFile(t, path)

	for name, offset := range map[string]int64{
		"first record":     10,
		"length of second": ends[0] + 2,
		"data of second":   ends[1] - 1,
	} {
		damaged := bytes.Clone(whole)
		damaged[offset] ^= 0x7F
		writeTestFile(t, path, damaged)

		if _, err := OpenWAL(path); !errors.Is(err, ErrWALCorrupted) {
			t.Errorf("%s: OpenWAL = %v, want ErrWALCorrupted", name, err)
		}
		if !bytes.Equal(readTestFile(t, path), damaged) {
			t.Errorf("%s: the refused open changed the file", name)
		}
	}
}

func TestReadOnlyWALNeverChangesTheFile(t *testing.T) {
	path, ends := writeTestWAL(t, "first", "second")
	torn := readTestFile(t, path)[:ends[1]-1]
	writeTestFile(t, path, torn)

	wal, err := OpenWALReadOnly(path, nil)
	if err != nil {
		t.Fatalf("OpenWALReadOnly: %v", err)
	}
	checkPayloads(t, wal, "first")
	if _, err := wal.AppendSync(NewWALRecord(0, 1, WALCommit)); !errors.Is(err, ErrWALReadOnly) {
		t.Errorf("AppendSync = %v, want ErrWALReadOnly", err)
	}
	if err := wal.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if !bytes.Equal(readTestFile(t, path), torn) {
		t.Error("the read-only log changed the file")
	}
}

func rewriteRecords(payloads ...string) func(func(*WALRecord) bool) {
	return func(yield func(*WALRecord) bool) {
		for _, payload := range payloads {
			record := NewWALRecord(0, 0, WALCommit)
			record.NewData = []byte(payload)
			if !yield(record) {
				return
			}
		}
	}
}

func TestRewriteReplacesContentAndKeepsLSNOrder(t *testing.T) {
	path, _ := writeTestWAL(t, "first", "second", "third")
	wal := openTestWAL(t, path)
	before := wal.CurrentLSN()

	if err := wal.Rewrite(rewriteRecords("image")); err != nil {
		t.Fatalf("Rewrite: %v", err)
	}
	record := NewWALRecord(0, 1, WALCommit)
	record.NewData = []byte("later")
	lsn, err := wal.AppendSync(record)
	if err != nil {
		t.Fatalf("AppendSync: %v", err)
	}
	if lsn <= before {
		t.Errorf("LSN after Rewrite = %d, want more than %d", lsn, before)
	}
	checkPayloads(t, wal, "image", "later")
	checkPayloads(t, openTestWAL(t, path), "image", "later")
}

// A rewrite that fails must leave the old log in place and usable.
func TestFailedRewriteKeepsLog(t *testing.T) {
	path, _ := writeTestWAL(t, "first", "second")
	wal := openTestWAL(t, path)
	tooLarge := func(yield func(*WALRecord) bool) {
		record := NewWALRecord(0, 0, WALCommit)
		record.NewData = make([]byte, MaxWALDataSize+1)
		yield(record)
	}
	if err := wal.Rewrite(tooLarge); !errors.Is(err, ErrWALDataTooLarge) {
		t.Fatalf("Rewrite = %v, want ErrWALDataTooLarge", err)
	}
	checkPayloads(t, openTestWAL(t, path), "first", "second")

	files, err := os.ReadDir(filepath.Dir(path))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	if len(files) != 1 {
		t.Errorf("the failed rewrite left %d files, want 1", len(files))
	}
}

// When a commit cannot be written and cannot be taken back, no later commit may
// succeed: it would make the refused one durable too.
func TestWALStopsAfterUnrecoverableWrite(t *testing.T) {
	path, _ := writeTestWAL(t, "first")
	wal, err := OpenWAL(path)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	if err := wal.file.Close(); err != nil {
		t.Fatalf("close file: %v", err)
	}
	for range 2 {
		if _, err := wal.AppendSync(NewWALRecord(0, 1, WALCommit)); !errors.Is(err, ErrWALFailed) {
			t.Errorf("AppendSync = %v, want ErrWALFailed", err)
		}
	}
	checkPayloads(t, openTestWAL(t, path), "first")
}
