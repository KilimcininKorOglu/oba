package logging

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/configuration.md, logging.store.maxAge: older entries move to the archive,
// or are deleted without one. 0 means no limit.
func TestAgedEntriesLeaveTheDatabase(t *testing.T) {
	const maxAge, old, recent = time.Hour, 3, 2
	for _, tt := range []struct {
		name                        string
		maxAge                      time.Duration
		archive                     bool
		wantStored, wantWithArchive int
	}{
		{"with an archive", maxAge, true, recent, old + recent},
		{"without an archive", maxAge, false, recent, recent},
		{"without a limit", 0, true, old + recent, old + recent},
	} {
		t.Run(tt.name, func(t *testing.T) {
			cfg := LogStoreConfig{MaxAge: tt.maxAge}
			if tt.archive {
				cfg.ArchiveDir = t.TempDir()
			}
			store := openStore(t, cfg)
			writeLogs(t, store, old)
			limit := time.Now()
			writeLogs(t, store, recent)

			for range 2 { // A second run finds nothing more to move.
				testutil.NoError(t, store.ApplyRetention(limit.Add(maxAge)))
				testutil.Equal(t, "entries in the database", countLogs(t, store, QueryOptions{}), tt.wantStored)
				testutil.Equal(t, "entries with the archive", countLogs(t, store, QueryOptions{IncludeArchive: true}), tt.wantWithArchive)
			}
		})
	}
}

// An entry leaves the database only once it is in an archive.
func TestAgedEntriesStayWithoutTheirArchive(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "archive")
	store := openStore(t, LogStoreConfig{MaxAge: time.Hour, ArchiveDir: dir})
	writeLogs(t, store, 3)
	testutil.NoError(t, os.Remove(dir))
	if err := store.ApplyRetention(time.Now().Add(2 * time.Hour)); err == nil {
		t.Error("the failed archive was not reported")
	}
	testutil.Equal(t, "entries in the database", countLogs(t, store, QueryOptions{}), 3)
}

// docs/configuration.md, logging.store.retainDays: the age of an archive is that of
// its newest entry. 0 keeps every archive.
func TestOldArchivesAreDeleted(t *testing.T) {
	for _, tt := range []struct{ retainDays, daysLater, want int }{
		{30, 29, 1},
		{30, 31, 0},
		{0, 5000, 1},
	} {
		store := openStore(t, LogStoreConfig{ArchiveDir: t.TempDir(), RetainDays: tt.retainDays})
		writeLogs(t, store, 1)
		testutil.Must(store.ArchiveNow())(t)
		testutil.NoError(t, store.ApplyRetention(time.Now().AddDate(0, 0, tt.daysLater)))
		testutil.Equal(t, "archives", len(testutil.Must(store.ListArchives())(t)), tt.want)
	}
}
