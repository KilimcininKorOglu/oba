package logging

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/storage"
)

// fakeCluster is a leader that records every write.
type fakeCluster struct {
	put []string
}

func (f *fakeCluster) PutLog(entry *storage.Entry) error {
	f.put = append(f.put, entry.DN)
	return nil
}
func (f *fakeCluster) DeleteLogs(uint64) error { return nil }
func (f *fakeCluster) DropLogs(uint64) error   { return nil }
func (f *fakeCluster) IsLeader() bool          { return true }
func (f *fakeCluster) LeaderAddr() string      { return "" }
func (f *fakeCluster) NodeID() uint64          { return 1 }
func (f *fakeCluster) Term() uint64            { return 1 }
func (f *fakeCluster) LeaderReady() bool       { return true }

func (f *fakeCluster) ForwardLog([]byte) (bool, error) {
	return false, errors.New("a leader does not forward")
}

func openStore(t *testing.T, cfg LogStoreConfig) *LogStore {
	t.Helper()
	cfg.Enabled = true
	cfg.DBPath = filepath.Join(t.TempDir(), "logdb")
	store, err := NewLogStore(cfg)
	if err != nil {
		t.Fatalf("NewLogStore: %v", err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Errorf("close: %v", err)
		}
	})
	return store
}

func writeLogs(t *testing.T, store *LogStore, count int) {
	t.Helper()
	for i := range count {
		if err := store.Write("info", fmt.Sprintf("message %d", i), "test", "", "", nil); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}
}

func countLogs(t *testing.T, store *LogStore, opts QueryOptions) int {
	t.Helper()
	_, total, err := store.Query(opts)
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	return total
}

// TestFailedArchiveKeepsEntries checks that entries above the limit are only
// deleted once they are in an archive.
func TestFailedArchiveKeepsEntries(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "archive")
	store := openStore(t, LogStoreConfig{MaxEntries: 2, ArchiveDir: dir})
	writeLogs(t, store, 3) // The limit and all but one of a batch of 2.

	if err := os.Remove(dir); err != nil {
		t.Fatal(err)
	}
	if err := store.Write("info", "one too many", "test", "", "", nil); err == nil {
		t.Error("the failed archive was not reported")
	}
	if got := countLogs(t, store, QueryOptions{}); got != 4 {
		t.Errorf("store holds %d entries, want all 4", got)
	}
}

// A standalone server moves old entries in groups of the documented size, a tenth
// of the limit but at least 100, and not each line into a file of its own.
func TestArchiveFileHoldsGroup(t *testing.T) {
	const limit, batch = 200, 100
	dir := t.TempDir()
	store := openStore(t, LogStoreConfig{MaxEntries: limit, ArchiveDir: dir})
	check := func(when string, wantStored, wantFiles int) {
		t.Helper()
		files, err := os.ReadDir(dir)
		if err != nil {
			t.Fatal(err)
		}
		if got := countLogs(t, store, QueryOptions{}); got != wantStored || len(files) != wantFiles {
			t.Errorf("%s: %d entries and %d archives, want %d and %d", when, got, len(files), wantStored, wantFiles)
		}
	}

	writeLogs(t, store, limit+batch-1)
	check("before the group is full", limit+batch-1, 0)
	writeLogs(t, store, 1)
	check("with a full group", limit, 1)
	writeLogs(t, store, batch)
	check("with the next group", limit, 2)

	// The count starts again after the store is empty.
	if err := store.Clear(); err != nil {
		t.Fatal(err)
	}
	writeLogs(t, store, limit+batch-1)
	check("after a clear", limit+batch-1, 2)
}

// TestTrimmedEntriesStayInArchives checks that no entry is lost when several
// archives cover the same second.
func TestTrimmedEntriesStayInArchives(t *testing.T) {
	const count = 8
	store := openStore(t, LogStoreConfig{
		MaxEntries: 1, ArchiveDir: t.TempDir(), Compress: true,
	})
	writeLogs(t, store, count)

	if got := countLogs(t, store, QueryOptions{}); got != 1 {
		t.Errorf("store holds %d entries, want 1", got)
	}
	if got := countLogs(t, store, QueryOptions{IncludeArchive: true}); got != count {
		t.Errorf("store and archives hold %d entries, want %d", got, count)
	}
}

func TestArchiveQueryFiltersRequestID(t *testing.T) {
	store := openStore(t, LogStoreConfig{ArchiveDir: t.TempDir()})
	for _, id := range []string{"a", "b"} {
		if err := store.Write("info", "message", "test", "", id, nil); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := store.ArchiveNow(); err != nil {
		t.Fatalf("ArchiveNow: %v", err)
	}

	if got := countLogs(t, store, QueryOptions{IncludeArchive: true, RequestID: "a"}); got != 1 {
		t.Errorf("found %d entries for one request, want 1", got)
	}
}

// TestCleanupOldArchives checks that the cleanup ends and removes only the
// archives beyond the retention period.
func TestCleanupOldArchives(t *testing.T) {
	archive, err := NewLogArchive(ArchiveConfig{Enabled: true, ArchiveDir: t.TempDir(), RetainDays: 7})
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	for _, ts := range []time.Time{now, now.AddDate(0, 0, -30)} {
		if _, err := archive.Archive([]LogEntry{{Timestamp: ts}}); err != nil {
			t.Fatal(err)
		}
	}

	deadline := time.AfterFunc(5*time.Second, func() { panic("cleanup did not end") })
	deleted, err := archive.CleanupOldArchives()
	deadline.Stop()
	if err != nil || deleted != 1 {
		t.Errorf("cleanup = %d, %v; want 1 deleted", deleted, err)
	}

	left, err := archive.ListArchives()
	if err != nil {
		t.Fatal(err)
	}
	if len(left) != 1 || left[0].EndTime.Before(now.AddDate(0, 0, -7)) {
		t.Errorf("archives left = %v, want only the recent one", left)
	}
}

// TestClusterClearKeepsIDs checks that an ID is never used twice in cluster
// mode: the state machine drops an entry whose ID it already holds.
func TestClusterClearKeepsIDs(t *testing.T) {
	store := openStore(t, LogStoreConfig{})
	cluster := &fakeCluster{}
	store.SetClusterWriter(cluster)

	writeLogs(t, store, 1)
	if err := store.Clear(); err != nil {
		t.Fatalf("clear: %v", err)
	}
	writeLogs(t, store, 1)

	seen := map[string]bool{}
	for _, dn := range cluster.put {
		if dn != "ou=logs" && seen[dn] {
			t.Errorf("%s was written twice", dn)
		}
		seen[dn] = true
	}
}

// TestUnencodableFieldKeepsEntry checks that a field JSON cannot hold does not
// make the stored entry unreadable.
func TestUnencodableFieldKeepsEntry(t *testing.T) {
	store := openStore(t, LogStoreConfig{})
	fields := map[string]any{"channel": make(chan int), "name": "kept"}
	if err := store.Write("info", "message", "test", "", "", fields); err != nil {
		t.Fatalf("write: %v", err)
	}

	entries, _, err := store.Query(QueryOptions{})
	if err != nil {
		t.Fatalf("query: %v", err)
	}
	if len(entries) != 1 || entries[0].Fields["name"] != "kept" {
		t.Errorf("entries = %+v, want one with the field name=kept", entries)
	}
}
