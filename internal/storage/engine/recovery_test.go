package engine

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/crypto"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

const testDN = "uid=test,dc=example,dc=com"

func openTestDB(t *testing.T, dir string, opts storage.EngineOptions) *ObaDB {
	t.Helper()
	db, err := Open(dir, opts)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { closeTestDB(t, db) })
	return db
}

func closeTestDB(t *testing.T, db *ObaDB) {
	t.Helper()
	if err := db.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
}

func newPhotoEntry(dn string, photo []byte) *storage.Entry {
	entry := storage.NewEntry(dn)
	entry.SetAttribute("jpegphoto", [][]byte{photo})
	entry.SetStringAttribute("uid", uidOf(dn))
	return entry
}

// uidOf returns the value of the first RDN.
func uidOf(dn string) string {
	rdn, _, _ := bytes.Cut([]byte(dn), []byte(","))
	_, value, _ := bytes.Cut(rdn, []byte("="))
	return string(value)
}

// putPhoto stores the entry dn with the given photo in one transaction.
func putPhoto(t *testing.T, db *ObaDB, dn string, photo []byte) {
	t.Helper()
	err := storage.Update(db, func(tx any) error {
		return db.Put(tx, newPhotoEntry(dn, photo))
	})
	if err != nil {
		t.Fatalf("put %s: %v", dn, err)
	}
}

func deleteTestEntry(t *testing.T, db *ObaDB, dn string) {
	t.Helper()
	if err := storage.Update(db, func(tx any) error { return db.Delete(tx, dn) }); err != nil {
		t.Fatalf("delete %s: %v", dn, err)
	}
}

func testPhoto(size int, fill byte) []byte {
	return bytes.Repeat([]byte{fill}, size)
}

// storedPhotos returns the photo of every entry that a subtree search finds.
func storedPhotos(t *testing.T, db *ObaDB) map[string][]byte {
	t.Helper()
	photos := make(map[string][]byte)
	iter := db.SearchByDN(nil, "", storage.ScopeSubtree)
	defer iter.Close()
	for iter.Next() {
		entry := iter.Entry()
		photos[entry.DN] = bytes.Join(entry.GetAttribute("jpegphoto"), nil)
	}
	if err := iter.Error(); err != nil {
		t.Fatalf("search: %v", err)
	}
	return photos
}

// checkContent fails the test when the database does not hold exactly the
// given entries, by search, by DN and in the uid index.
func checkContent(t *testing.T, db *ObaDB, want map[string][]byte) {
	t.Helper()
	got := storedPhotos(t, db)
	if len(got) != len(want) {
		t.Errorf("found %d entries, want %d", len(got), len(want))
	}
	for dn, photo := range want {
		if !bytes.Equal(got[dn], photo) {
			t.Errorf("%s: photo has %d bytes, want %d", dn, len(got[dn]), len(photo))
		}
		if _, err := db.Get(nil, dn); err != nil {
			t.Errorf("Get(%s): %v", dn, err)
		}
		checkUIDIndex(t, db, uidOf(dn), 1)
	}
}

func checkUIDIndex(t *testing.T, db *ObaDB, uid string, want int) {
	t.Helper()
	refs, err := db.indexManager.Search("uid", []byte(uid))
	if err != nil {
		t.Errorf("search uid %s in the index: %v", uid, err)
	}
	if len(refs) != want {
		t.Errorf("the index holds uid %s %d times, want %d", uid, len(refs), want)
	}
}

// crashCopy returns a copy of the files of an open database, as a killed
// process leaves them.
func crashCopy(t *testing.T, dir string) string {
	t.Helper()
	target := t.TempDir()
	if err := os.CopyFS(target, os.DirFS(dir)); err != nil {
		t.Fatalf("copy database: %v", err)
	}
	return target
}

func manyEntries(n int) map[string][]byte {
	entries := make(map[string][]byte, n)
	for i := range n {
		entries[fmt.Sprintf("uid=user%d,ou=people,dc=example,dc=com", i)] = []byte{byte(i)}
	}
	return entries
}

func putAll(t *testing.T, db *ObaDB, entries map[string][]byte) {
	t.Helper()
	err := storage.Update(db, func(tx any) error {
		for dn, photo := range entries {
			if err := db.Put(tx, newPhotoEntry(dn, photo)); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("put entries: %v", err)
	}
}

// Every committed change must survive a killed process, whatever the number
// and the size of the entries are.
func TestCommittedChangesSurviveCrash(t *testing.T) {
	want := manyEntries(300)
	for name, size := range map[string]int{"small": 10, "page": 4000, "over": 4096, "double": 8100, "large": 100_000} {
		want["uid="+name+",dc=example,dc=com"] = testPhoto(size, 'a')
	}
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	putAll(t, db, want)

	putPhoto(t, db, "uid=large,dc=example,dc=com", testPhoto(90_000, 'b'))
	want["uid=large,dc=example,dc=com"] = testPhoto(90_000, 'b')
	deleteTestEntry(t, db, "uid=small,dc=example,dc=com")
	delete(want, "uid=small,dc=example,dc=com")

	after := openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions())
	checkContent(t, after, want)
	checkUIDIndex(t, after, "small", 0)
}

func TestCleanReopenKeepsEntriesAndIndexes(t *testing.T) {
	want := manyEntries(300)
	want[testDN] = testPhoto(20_000, 'a')
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	putAll(t, db, want)
	closeTestDB(t, db)

	db = openTestDB(t, dir, storage.DefaultEngineOptions())
	if !db.indexesFit {
		t.Error("a clean close must not cost an index rebuild")
	}
	checkContent(t, db, want)
}

// A transaction that never committed must leave no trace after a crash.
func TestOpenTransactionIsGoneAfterCrash(t *testing.T) {
	want := map[string][]byte{testDN: testPhoto(10, 'a')}
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	putAll(t, db, want)

	tx, err := db.Begin()
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	if err := db.Put(tx, newPhotoEntry("uid=open,dc=example,dc=com", nil)); err != nil {
		t.Fatalf("Put: %v", err)
	}
	if err := db.Delete(tx, testDN); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	// A checkpoint during the transaction must not store its changes either.
	if err := db.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}

	after := openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions())
	checkContent(t, after, want)
	checkUIDIndex(t, after, "open", 0)
	if err := db.Rollback(tx); err != nil {
		t.Fatalf("Rollback: %v", err)
	}
}

// A rollback must restore the search result and the indexes, not only Get.
func TestRollbackRestoresTreeAndIndexes(t *testing.T) {
	want := map[string][]byte{
		testDN:                         testPhoto(10, 'a'),
		"uid=gone,dc=example,dc=com":   testPhoto(10, 'a'),
		"uid=change,dc=example,dc=com": testPhoto(10, 'a'),
	}
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	putAll(t, db, want)

	refused := errors.New("refused")
	err := storage.Update(db, func(tx any) error {
		changed := newPhotoEntry("uid=change,dc=example,dc=com", testPhoto(10, 'b'))
		changed.SetStringAttribute("uid", "changed")
		return errors.Join(
			db.Put(tx, newPhotoEntry("uid=new,dc=example,dc=com", nil)),
			db.Delete(tx, "uid=gone,dc=example,dc=com"),
			db.Put(tx, changed),
			refused,
		)
	})
	if err == nil || err.Error() != refused.Error() {
		t.Fatalf("Update = %v, want only the refusal", err)
	}

	checkContent(t, db, want)
	checkUIDIndex(t, db, "new", 0)
	checkUIDIndex(t, db, "changed", 0)
	closeTestDB(t, db)
	checkContent(t, openTestDB(t, dir, storage.DefaultEngineOptions()), want)
}

// A commit that does not reach the disk must be reported, must not be visible
// and must not block the entry.
func TestFailedCommitIsRolledBack(t *testing.T) {
	want := map[string][]byte{testDN: testPhoto(10, 'a')}
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	putAll(t, db, want)

	err := storage.Update(db, func(tx any) error {
		return db.Put(tx, newPhotoEntry(testDN, make([]byte, storage.MaxWALDataSize+1)))
	})
	if !errors.Is(err, storage.ErrWALDataTooLarge) {
		t.Fatalf("Update = %v, want ErrWALDataTooLarge", err)
	}
	checkContent(t, db, want)

	putPhoto(t, db, testDN, testPhoto(10, 'c'))
	checkContent(t, db, map[string][]byte{testDN: testPhoto(10, 'c')})
}

func TestCheckpointShrinksWALAndKeepsEntries(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	for i := range 20 {
		putPhoto(t, db, testDN, testPhoto(50_000, byte(i)))
	}
	putPhoto(t, db, "uid=gone,dc=example,dc=com", nil)
	deleteTestEntry(t, db, "uid=gone,dc=example,dc=com")
	if err := db.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	info, err := os.Stat(filepath.Join(dir, WALFileName))
	if err != nil {
		t.Fatalf("stat WAL: %v", err)
	}
	if info.Size() > 60_000 {
		t.Errorf("the WAL has %d bytes after a checkpoint of one 50 KB entry", info.Size())
	}

	putPhoto(t, db, "uid=later,dc=example,dc=com", []byte("x"))
	after := openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions())
	checkContent(t, after, map[string][]byte{
		testDN:                        testPhoto(50_000, 19),
		"uid=later,dc=example,dc=com": []byte("x"),
	})
}

func TestPeriodicCheckpointShrinksWAL(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions().WithCheckpointInterval(20*time.Millisecond))
	for range 20 {
		putPhoto(t, db, testDN, testPhoto(50_000, 'a'))
	}
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		info, err := os.Stat(filepath.Join(dir, WALFileName))
		if err != nil {
			t.Fatalf("stat WAL: %v", err)
		}
		if info.Size() < 60_000 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the WAL still has %d bytes", info.Size())
		}
	}
	checkContent(t, db, map[string][]byte{testDN: testPhoto(50_000, 'a')})
}

// A checkpoint that runs between two commits must not drop either of them.
func TestCheckpointsKeepConcurrentCommits(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions().WithCheckpointInterval(time.Millisecond))

	const writers, perWriter = 4, 20
	want := make(map[string][]byte)
	var group sync.WaitGroup
	for w := range writers {
		for i := range perWriter {
			want[fmt.Sprintf("uid=w%d-%d,dc=example,dc=com", w, i)] = []byte("x")
		}
		group.Go(func() {
			for i := range perWriter {
				dn := fmt.Sprintf("uid=w%d-%d,dc=example,dc=com", w, i)
				err := storage.Update(db, func(tx any) error {
					return db.Put(tx, newPhotoEntry(dn, []byte("x")))
				})
				if err != nil {
					t.Errorf("put %s: %v", dn, err)
				}
			}
		})
	}
	group.Wait()
	checkContent(t, openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions()), want)
}

func TestClearAllSurvivesCrash(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	putAll(t, db, manyEntries(20))
	if err := db.ClearAll(); err != nil {
		t.Fatalf("ClearAll: %v", err)
	}
	checkContent(t, db, nil)
	checkUIDIndex(t, db, "user1", 0)

	putPhoto(t, db, testDN, nil)
	want := map[string][]byte{testDN: nil}
	checkContent(t, db, want)
	checkContent(t, openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions()), want)
}

func TestReadOnlyOpenReadsEntriesAndWritesNothing(t *testing.T) {
	want := manyEntries(50)
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	putAll(t, db, want)
	crashed := crashCopy(t, dir)
	before := readFiles(t, crashed)

	reader := openTestDB(t, crashed, storage.DefaultEngineOptions().WithReadOnly(true))
	got := storedPhotos(t, reader)
	if len(got) != len(want) {
		t.Errorf("found %d entries, want %d", len(got), len(want))
	}
	closeTestDB(t, reader)
	for name, content := range readFiles(t, crashed) {
		if !bytes.Equal(content, before[name]) {
			t.Errorf("a read-only open changed %s", name)
		}
	}
}

func readFiles(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	files := make(map[string][]byte)
	for _, name := range []string{DataFileName, IndexFileName, WALFileName} {
		content, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatalf("read %s: %v", name, err)
		}
		files[name] = content
	}
	return files
}

func newTestKey(t *testing.T) []byte {
	t.Helper()
	key, err := crypto.GenerateKey()
	if err != nil {
		t.Fatalf("GenerateKey: %v", err)
	}
	return key
}

func TestEncryptedEntriesSurviveCrash(t *testing.T) {
	opts := storage.DefaultEngineOptions().WithEncryptionKey(newTestKey(t))
	want := map[string][]byte{testDN: testPhoto(20_000, 'a')}
	dir := t.TempDir()
	db := openTestDB(t, dir, opts)
	putAll(t, db, want)
	checkContent(t, openTestDB(t, crashCopy(t, dir), opts), want)
}

// The wrong key must be refused and must not cost the entries.
func TestWrongKeyKeepsDatabase(t *testing.T) {
	opts := storage.DefaultEngineOptions().WithEncryptionKey(newTestKey(t))
	want := map[string][]byte{testDN: testPhoto(10, 'a')}
	dir := t.TempDir()
	db := openTestDB(t, dir, opts)
	putAll(t, db, want)
	closeTestDB(t, db)
	before := readFiles(t, dir)

	for name, wrong := range map[string]storage.EngineOptions{
		"other key": storage.DefaultEngineOptions().WithEncryptionKey(newTestKey(t)),
		"no key":    storage.DefaultEngineOptions(),
	} {
		if db, err := Open(dir, wrong); err == nil {
			t.Errorf("%s: Open succeeded", name)
			closeTestDB(t, db)
		}
		if !bytes.Equal(readFiles(t, dir)[WALFileName], before[WALFileName]) {
			t.Fatalf("%s: the refused open changed the WAL", name)
		}
	}
	checkContent(t, openTestDB(t, dir, opts), want)
}

// makeLegacy turns the closed database in dir into one of a version without
// images: a WAL without entries, and the entries in the cache files.
func makeLegacy(t *testing.T, dir string, entries map[string][]byte) {
	t.Helper()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	putAll(t, db, entries)

	walPath := filepath.Join(t.TempDir(), WALFileName)
	wal, err := storage.OpenWAL(walPath)
	if err != nil {
		t.Fatalf("OpenWAL: %v", err)
	}
	for _, recordType := range []storage.WALType{storage.WALBegin, storage.WALCommit} {
		if _, err := wal.Append(storage.NewWALRecord(0, 1, recordType)); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}
	lsn := wal.CurrentLSN()
	cacheDir := filepath.Join(dir, CacheDir)
	err = errors.Join(
		wal.Close(),
		db.radixTree.SaveCache(filepath.Join(cacheDir, RadixCacheFileName), lsn),
		db.versionStore.SaveCache(filepath.Join(cacheDir, EntryCacheFileName), lsn),
		db.Close(),
		os.Rename(walPath, filepath.Join(dir, WALFileName)),
	)
	if err != nil {
		t.Fatalf("make legacy database: %v", err)
	}
}

func TestLegacyDatabaseIsUpgraded(t *testing.T) {
	want := manyEntries(200)
	want[testDN] = testPhoto(20_000, 'a')
	dir := t.TempDir()
	makeLegacy(t, dir, want)

	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	checkContent(t, db, want)
	for _, name := range []string{RadixCacheFileName, EntryCacheFileName} {
		if _, err := os.Stat(filepath.Join(dir, CacheDir, name)); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("stat %s = %v, want no file", name, err)
		}
	}
	checkContent(t, openTestDB(t, crashCopy(t, dir), storage.DefaultEngineOptions()), want)
}

// Without its caches, an old database has the entries that fit one page.
func TestLegacyDatabaseWithoutCacheIsUpgraded(t *testing.T) {
	want := manyEntries(5)
	dir := t.TempDir()
	makeLegacy(t, dir, want)
	if err := os.RemoveAll(filepath.Join(dir, CacheDir)); err != nil {
		t.Fatalf("remove cache: %v", err)
	}
	checkContent(t, openTestDB(t, dir, storage.DefaultEngineOptions()), want)
}

// A damaged index file after a crash is rebuilt, because it holds no data of
// its own.
func TestDamagedIndexIsRebuiltAfterCrash(t *testing.T) {
	want := manyEntries(50)
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	putAll(t, db, want)
	crashed := crashCopy(t, dir)
	if err := os.WriteFile(filepath.Join(crashed, IndexFileName), []byte("damaged"), 0o600); err != nil {
		t.Fatalf("damage index: %v", err)
	}
	checkContent(t, openTestDB(t, crashed, storage.DefaultEngineOptions()), want)
}

func TestReadChangeRefusesDamagedData(t *testing.T) {
	valid := []byte{changePut, 1, 2, 'd', 'n', 3, 'a', 'b', 'c'}
	if _, _, err := readChange(valid); err != nil {
		t.Fatalf("readChange(valid) = %v", err)
	}
	damaged := map[string][]byte{
		"unknown operation": {7, 1, 0, 0},
		"huge length":       {changePut, 1, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0x01},
	}
	for end := range len(valid) {
		damaged[fmt.Sprintf("cut at %d", end)] = valid[:end]
	}
	for name, data := range damaged {
		if _, _, err := readChange(data); !errors.Is(err, storage.ErrWALCorrupted) {
			t.Errorf("%s: readChange = %v, want ErrWALCorrupted", name, err)
		}
	}
}
