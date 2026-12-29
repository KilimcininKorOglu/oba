package engine

import (
	"errors"
	"fmt"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

func userDN(cn string) string { return "cn=" + cn + ",ou=users,dc=example,dc=com" }

func putUID(db *ObaDB, tx any, dn, uid string) error {
	entry := storage.NewEntry(dn)
	entry.SetStringAttribute("uid", uid)
	return db.Put(tx, entry)
}

// saveUID writes the entry in its own transaction.
func saveUID(db *ObaDB, dn, uid string) error {
	return storage.Update(db, func(tx any) error { return putUID(db, tx, dn, uid) })
}

// checkRefused checks that the entry cannot get the uid and is not stored.
func checkRefused(t *testing.T, db *ObaDB, dn, uid string) {
	t.Helper()
	if err := saveUID(db, dn, uid); !errors.Is(err, ErrUIDNotUnique) {
		t.Errorf("%s with uid %q: got %v, want ErrUIDNotUnique", dn, uid, err)
	}
	if _, err := db.Get(nil, dn); !errors.Is(err, ErrEntryNotFound) {
		t.Errorf("%s after the refusal: got %v, want ErrEntryNotFound", dn, err)
	}
}

// Two users never have the same uid, in any spelling that LDAP treats as equal.
// Entries outside ou=users can repeat it.
func TestUIDUniqueAmongUsers(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	testutil.NoError(t, saveUID(db, "cn=service,dc=example,dc=com", "alice"))
	testutil.NoError(t, saveUID(db, userDN("a"), "alice"))
	testutil.NoError(t, saveUID(db, userDN("a"), "Alice"))
	testutil.NoError(t, saveUID(db, "cn=other,dc=example,dc=com", "alice"))
	for _, uid := range []string{"alice", "ALICE", " alice "} {
		checkRefused(t, db, userDN("b"), uid)
	}

	closeTestDB(t, db)
	db = openTestDB(t, dir, storage.DefaultEngineOptions())
	checkRefused(t, db, userDN("b"), "alice")
}

// saveUIDs writes an entry with several uids, the last one with an option.
func saveUIDs(db *ObaDB, dn string, uids ...string) error {
	entry := storage.NewEntry(dn)
	last := len(uids) - 1
	for _, uid := range uids[:last] {
		entry.Attributes["uid"] = append(entry.Attributes["uid"], []byte(uid))
	}
	entry.SetStringAttribute("uid;x-old", uids[last])
	return storage.Update(db, func(tx any) error { return db.Put(tx, entry) })
}

// docs/cluster-design.md: every value of uid belongs to one user, not only the first.
func TestEveryUIDValueIsUnique(t *testing.T) {
	dir := t.TempDir()
	db := openTestDB(t, dir, storage.DefaultEngineOptions())
	testutil.NoError(t, saveUIDs(db, userDN("a"), "alice", "asmith", "oldalice"))
	check := func() {
		t.Helper()
		for _, uid := range []string{"alice", "ASMITH", " oldalice "} {
			checkRefused(t, db, userDN("b"), uid)
			for _, uids := range [][]string{{"bob", uid, "bold"}, {"bob", uid}} {
				if err := saveUIDs(db, userDN("b"), uids...); !errors.Is(err, ErrUIDNotUnique) {
					t.Errorf("uids %q: got %v, want ErrUIDNotUnique", uids, err)
				}
			}
		}
		// The refused entries take none of their other uids.
		testutil.NoError(t, saveUIDs(db, userDN("c"), "bob", "bold"))
		testutil.NoError(t, storage.Update(db, func(tx any) error { return db.Delete(tx, userDN("c")) }))
	}
	check()
	closeTestDB(t, db)
	db = openTestDB(t, dir, storage.DefaultEngineOptions())
	check()

	// Only the uid that the user gives up is free.
	testutil.NoError(t, saveUIDs(db, userDN("a"), "alice", "oldalice"))
	checkRefused(t, db, userDN("b"), "oldalice")
	testutil.NoError(t, saveUID(db, userDN("b"), "asmith"))
}

// A uid is free again when its user is gone or has another one, and taken again
// when that change is rolled back.
func TestUIDFreeAfterChange(t *testing.T) {
	changes := map[string]func(db *ObaDB, tx any) error{
		"delete": func(db *ObaDB, tx any) error { return db.Delete(tx, userDN("a")) },
		"rename": func(db *ObaDB, tx any) error { return putUID(db, tx, userDN("a"), "new") },
	}
	for name, change := range changes {
		t.Run(name, func(t *testing.T) {
			db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
			testutil.NoError(t, saveUID(db, userDN("a"), "alice"))

			// The same transaction can give the uid to another user.
			tx := testutil.Must(db.Begin())(t)
			testutil.NoError(t, change(db, tx))
			testutil.NoError(t, putUID(db, tx, userDN("b"), "alice"))
			testutil.NoError(t, db.Rollback(tx))
			checkRefused(t, db, userDN("b"), "alice")

			testutil.NoError(t, storage.Update(db, func(tx any) error { return change(db, tx) }))
			testutil.NoError(t, saveUID(db, userDN("b"), "alice"))
			checkRefused(t, db, userDN("c"), "alice")
		})
	}
}

// Of two transactions that are open at the same time, only one gets the uid.
func TestUIDInOpenTransactions(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	first, second := testutil.Must(db.Begin())(t), testutil.Must(db.Begin())(t)
	refused := func(when string, tx any) {
		t.Helper()
		if err := putUID(db, tx, userDN("b"), "alice"); !errors.Is(err, ErrUIDNotUnique) {
			t.Errorf("%s: got %v, want ErrUIDNotUnique", when, err)
		}
	}

	testutil.NoError(t, putUID(db, first, userDN("a"), "alice"))
	refused("same transaction", first)
	refused("other transaction", second)
	testutil.NoError(t, db.Commit(first))
	// The second one started before the commit and still must see the uid.
	refused("after the commit", second)
	testutil.NoError(t, db.Commit(second))

	if _, err := db.Get(nil, userDN("b")); !errors.Is(err, ErrEntryNotFound) {
		t.Errorf("refused user: got %v, want ErrEntryNotFound", err)
	}
}

// Users that come and go must not fill the memory with their old names.
func TestUIDNamesOfDeletedUsersGo(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	testutil.NoError(t, saveUID(db, userDN("stays"), "stays"))
	testutil.NoError(t, storage.Update(db, func(tx any) error {
		for i := range 2*minUIDSweep + 1 {
			if err := putUID(db, tx, userDN("guest"), fmt.Sprintf("guest%d", i)); err != nil {
				return err
			}
		}
		return db.Delete(tx, userDN("guest"))
	}))
	if got := len(db.uids.dns); got > minUIDSweep+1 {
		t.Errorf("%d names in memory for one user", got)
	}
	checkRefused(t, db, userDN("b"), "stays")
}
