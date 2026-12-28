package engine

import (
	"errors"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// begin starts a transaction that only reads and ends with the test.
func begin(t *testing.T, db *ObaDB) any {
	t.Helper()
	tx := testutil.Must(db.Begin())(t)
	t.Cleanup(func() { testutil.NoError(t, db.Rollback(tx)) })
	return tx
}

// photoIn returns the photo of an entry as tx sees it, or "none".
func photoIn(t *testing.T, db *ObaDB, tx any, dn string) string {
	t.Helper()
	entry, err := db.Get(tx, dn)
	if errors.Is(err, ErrEntryNotFound) {
		return "none"
	}
	testutil.NoError(t, err)
	return string(entry.GetAttribute("jpegphoto")[0])
}

// A transaction sees the database as it was at Begin (snapshot isolation), also
// after later commits and a garbage collection, and however many transactions
// ran before it.
func TestTransactionKeepsItsSnapshot(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	const changed, deleted, added = "uid=changed,dc=example,dc=com", "uid=deleted,dc=example,dc=com", "uid=added,dc=example,dc=com"
	putPhoto(t, db, changed, []byte("old"))
	putPhoto(t, db, deleted, []byte("old"))
	for range 20 {
		testutil.NoError(t, storage.View(db, func(any) error { return nil }))
	}
	reader := begin(t, db)

	putPhoto(t, db, changed, []byte("middle"))
	putPhoto(t, db, changed, []byte("new"))
	deleteTestEntry(t, db, deleted)
	putPhoto(t, db, added, []byte("new"))
	testutil.NoError(t, db.Compact())

	testutil.Equal(t, "changed entry", photoIn(t, db, reader, changed), "old")
	testutil.Equal(t, "deleted entry", photoIn(t, db, reader, deleted), "old")
	testutil.Equal(t, "added entry", photoIn(t, db, reader, added), "none")

	later := begin(t, db)
	testutil.Equal(t, "changed entry, later", photoIn(t, db, later, changed), "new")
	testutil.Equal(t, "deleted entry, later", photoIn(t, db, later, deleted), "none")
	testutil.Equal(t, "added entry, later", photoIn(t, db, later, added), "new")
}
