package backup

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// testDB is a page file with a WAL, and the managers that back it up.
type testDB struct {
	dir         string
	pages       *storage.PageManager
	wal         *storage.WAL
	full        *BackupManager
	incremental *IncrementalBackupManager
}

func newTestDB(t *testing.T) *testDB {
	t.Helper()
	dir := t.TempDir()
	pages, _ := openTestPages(t)
	wal := testutil.Must(storage.OpenWAL(filepath.Join(dir, "wal.oba")))(t)
	t.Cleanup(func() { testutil.Close(t, wal) })
	return &testDB{
		dir:         dir,
		pages:       pages,
		wal:         wal,
		full:        NewBackupManager(pages),
		incremental: NewIncrementalBackupManager(pages, wal, filepath.Join(dir, "metadata")),
	}
}

// change writes the text to count new pages and logs the change of each page.
func (db *testDB) change(t *testing.T, count int, text string) []storage.PageID {
	t.Helper()
	var ids []storage.PageID
	for range count {
		id := testutil.Must(db.pages.AllocatePage(storage.PageTypeData))(t)
		page := testutil.Must(db.pages.ReadPage(id))(t)
		copy(page.Data, text)
		testutil.NoError(t, db.pages.WritePage(page))
		testutil.Must(db.wal.Append(storage.NewWALUpdateRecord(0, 1, id, 0, nil, []byte(text))))(t)
		ids = append(ids, id)
	}
	testutil.NoError(t, db.wal.Sync())
	return ids
}

// backUpFull makes a full backup and records it as the base of the next
// incremental backup.
func (db *testDB) backUpFull(t *testing.T, name string, compress bool) (string, *BackupStats) {
	t.Helper()
	path := filepath.Join(db.dir, name)
	stats := testutil.Must(db.full.Backup(&BackupOptions{OutputPath: path, Format: FormatNative, Compress: compress}))(t)
	testutil.NoError(t, db.incremental.RecordFullBackup(db.wal.CurrentLSN(), path))
	return path, stats
}

func (db *testDB) backUpChanges(t *testing.T, name string, compress bool) (string, *BackupStats) {
	t.Helper()
	path := filepath.Join(db.dir, name)
	opts := &BackupOptions{OutputPath: path, Format: FormatNative, Compress: compress}
	return path, testutil.Must(db.incremental.IncrementalBackup(opts))(t)
}

// damage writes a copy of the file with one changed byte.
func damage(t *testing.T, path string, offset int) string {
	t.Helper()
	data := testutil.Must(os.ReadFile(path))(t)
	data[offset] ^= 0xFF
	damaged := path + ".damaged"
	testutil.NoError(t, os.WriteFile(damaged, data, 0o600))
	return damaged
}
