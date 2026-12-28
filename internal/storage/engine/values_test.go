package engine

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const positionName = "position"

// checkValue fails the test when the committed value is not want. An empty want
// means that there is no value.
func checkValue(t *testing.T, db *ObaDB, name, want string) {
	t.Helper()
	value, exists, err := db.Value(nil, name)
	testutil.NoError(t, err)
	testutil.Equal(t, name+" exists", exists, want != "")
	testutil.Equal(t, name, string(value), want)
}

// putAt stores an entry and the position in one transaction.
func putAt(db *ObaDB, position int) func(tx any) error {
	return func(tx any) error {
		dn := fmt.Sprintf("uid=user%d,dc=example,dc=com", position)
		return errors.Join(
			db.Put(tx, newPhotoEntry(dn, nil)),
			db.SetValue(tx, positionName, fmt.Appendf(nil, "%d", position)),
		)
	}
}

// commitLazily runs fn in a transaction that is committed without a sync.
func commitLazily(t *testing.T, db *ObaDB, fn func(tx any) error) {
	t.Helper()
	tx, err := db.Begin()
	testutil.NoError(t, err)
	if err := fn(tx); err != nil {
		t.Fatalf("change: %v", errors.Join(err, db.Rollback(tx)))
	}
	testutil.NoError(t, db.CommitLazy(tx))
}

func TestValueChangesWithItsTransaction(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	testutil.NoError(t, storage.Update(db, putAt(db, 1)))
	checkValue(t, db, positionName, "1")

	tx, err := db.Begin()
	testutil.NoError(t, err)
	testutil.NoError(t, putAt(db, 2)(tx))
	inside, _, err := db.Value(tx, positionName)
	testutil.NoError(t, err)
	testutil.Equal(t, "value inside the transaction", string(inside), "2")
	checkValue(t, db, positionName, "1")

	testutil.NoError(t, db.Rollback(tx))
	checkValue(t, db, positionName, "1")
	if err := db.SetValue(tx, positionName, []byte("3")); err == nil {
		t.Error("SetValue after the end of the transaction succeeded")
	}
	checkValue(t, db, positionName, "1")
}

func TestValuesAreNoEntries(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	testutil.NoError(t, storage.Update(db, func(tx any) error {
		return errors.Join(db.SetValue(tx, "request/1", []byte("a")), db.SetValue(tx, "request/2", nil), db.SetValue(tx, "other", []byte("b")))
	}))
	testutil.Equal(t, "entries found", len(storedPhotos(t, db)), 0)
	testutil.Equal(t, "entries counted", db.Stats().EntryCount, 0)

	found, err := db.Values("request/")
	testutil.NoError(t, err)
	testutil.Equal(t, "values with the prefix", len(found), 2)
	testutil.Equal(t, "request/1", string(found["request/1"]), "a")
}

// Values must survive a crash and a checkpoint like entries do, also encrypted.
func TestValuesSurviveCrashAndCheckpoint(t *testing.T) {
	opts := storage.DefaultEngineOptions().WithEncryptionKey(newTestKey(t))
	dir := t.TempDir()
	db := openTestDB(t, dir, opts)
	testutil.NoError(t, storage.Update(db, func(tx any) error {
		return errors.Join(putAt(db, 1)(tx), db.SetValue(tx, "gone", []byte("x")), db.SetValue(tx, "empty", nil))
	}))
	testutil.NoError(t, storage.Update(db, func(tx any) error { return db.DeleteValue(tx, "gone") }))

	check := func(when string) {
		t.Run(when, func(t *testing.T) {
			after := openTestDB(t, crashCopy(t, dir), opts)
			checkValue(t, after, positionName, "1")
			checkValue(t, after, "gone", "")
			_, exists, err := after.Value(nil, "empty")
			testutil.NoError(t, err)
			testutil.Equal(t, "an empty value exists", exists, true)
		})
	}
	check("after a commit")
	testutil.NoError(t, db.Checkpoint())
	check("after a checkpoint")
}

// A crash may cost lazy commits, but the database must hold the first ones in
// order, each with the entry and the position that belong together. The cuts
// stand for every state that an interrupted write can leave.
func TestCrashKeepsFirstLazyCommits(t *testing.T) {
	const synced, last = 3, 6
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	for position := 1; position <= synced; position++ {
		commitLazily(t, db, putAt(db, position))
	}
	testutil.NoError(t, db.Sync())
	syncedSize := walSize(t, dir)
	for position := synced + 1; position <= last; position++ {
		commitLazily(t, db, putAt(db, position))
	}
	closeTestDB(t, db) // Writes the rest of the log.

	seen := map[int]bool{}
	for size := syncedSize; size <= walSize(t, dir); size += 7 {
		crashed := crashCopy(t, dir)
		testutil.NoError(t, os.Truncate(filepath.Join(crashed, WALFileName), size))
		seen[checkPosition(t, crashed, synced)] = true
	}
	for position := synced; position < last; position++ {
		if !seen[position] {
			t.Errorf("no cut left the database at position %d", position)
		}
	}
}

func walSize(t *testing.T, dir string) int64 {
	t.Helper()
	info, err := os.Stat(filepath.Join(dir, WALFileName))
	testutil.NoError(t, err)
	return info.Size()
}

// checkPosition opens the database and returns its position. The entries must
// be exactly those up to the position, which must be at least atLeast.
func checkPosition(t *testing.T, dir string, atLeast int) int {
	t.Helper()
	db, err := Open(dir, storage.DefaultEngineOptions())
	testutil.NoError(t, err)
	defer closeTestDB(t, db)

	value, _, err := db.Value(nil, positionName)
	testutil.NoError(t, err)
	var position int
	_, err = fmt.Sscan(string(value), &position)
	testutil.NoError(t, err)
	if position < atLeast {
		t.Errorf("the database is at position %d, want at least %d", position, atLeast)
	}
	want := make(map[string][]byte)
	for i := 1; i <= position; i++ {
		want[fmt.Sprintf("uid=user%d,dc=example,dc=com", i)] = nil
	}
	checkContent(t, db, want)
	return position
}
