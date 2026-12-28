package engine

import (
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

const cacheTestDN = "uid=test,dc=example,dc=com"

func openCacheTestDB(t *testing.T, dir string) *ObaDB {
	t.Helper()
	db, err := Open(dir, storage.DefaultEngineOptions())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return db
}

func putCacheTestEntry(t *testing.T, db *ObaDB) {
	t.Helper()
	err := storage.Update(db, func(tx any) error {
		entry := storage.NewEntry(cacheTestDN)
		entry.SetStringAttribute("cn", "Test User")
		return db.Put(tx, entry)
	})
	if err != nil {
		t.Fatalf("put entry: %v", err)
	}
}

// The caches are optional, so a failed cache write must be reported but must
// not cost any data.
func TestFailedCacheSaveIsReportedAndKeepsData(t *testing.T) {
	dir := t.TempDir()
	db := openCacheTestDB(t, dir)
	putCacheTestEntry(t, db)

	// A file in place of the cache directory makes every cache write fail.
	if err := fsutil.WriteFile(filepath.Join(dir, CacheDir), nil); err != nil {
		t.Fatalf("block cache directory: %v", err)
	}
	if err := db.Checkpoint(); err == nil {
		t.Error("Checkpoint() = nil, want the cache error")
	}
	if err := db.Close(); err == nil {
		t.Error("Close() = nil, want the cache error")
	}

	db = openCacheTestDB(t, dir)
	err := storage.View(db, func(tx any) error {
		_, err := db.Get(tx, cacheTestDN)
		return err
	})
	if err != nil {
		t.Errorf("entry lost after a failed cache write: %v", err)
	}
	if err := db.Close(); err == nil {
		t.Error("second Close() = nil, want the cache error")
	}
}
