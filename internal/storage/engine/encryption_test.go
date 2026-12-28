package engine

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/crypto"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const testPassword = "secret123"

// putPasswordEntries stores one entry with testPassword for each DN.
func putPasswordEntries(t *testing.T, db *ObaDB, dns ...string) {
	t.Helper()
	err := storage.Update(db, func(tx any) error {
		for _, dn := range dns {
			entry := storage.NewEntry(dn)
			entry.SetStringAttribute("userpassword", testPassword)
			if err := db.Put(tx, entry); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		t.Fatalf("put %v: %v", dns, err)
	}
}

// checkPasswordEntry fails unless the entry dn is stored with testPassword.
func checkPasswordEntry(t *testing.T, db *ObaDB, dn string) {
	t.Helper()
	txn, err := db.Begin()
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	defer testutil.Run(t, func() error { return db.Rollback(txn) })

	entry, err := db.Get(txn, dn)
	if err != nil {
		t.Fatalf("Get(%s): %v", dn, err)
	}
	values := entry.GetAttribute("userpassword")
	if entry.DN != dn || len(values) != 1 || string(values[0]) != testPassword {
		t.Errorf("Get(%s) = %s with passwords %q", dn, entry.DN, values)
	}
}

// checkNoPlaintext fails when a file below dir holds testPassword.
func checkNoPlaintext(t *testing.T, dir string) {
	t.Helper()
	err := filepath.WalkDir(dir, func(path string, file os.DirEntry, err error) error {
		if err != nil || file.IsDir() {
			return err
		}
		data, err := os.ReadFile(path)
		if bytes.Contains(data, []byte(testPassword)) {
			t.Errorf("%s holds the plaintext password", path)
		}
		return err
	})
	if err != nil {
		t.Fatalf("read %s: %v", dir, err)
	}
}

func TestObaDBEncryption(t *testing.T) {
	dir := t.TempDir()
	opts := storage.DefaultEngineOptions().WithEncryptionKey(newTestKey(t))

	db := openTestDB(t, dir, opts)
	if !db.IsEncrypted() {
		t.Error("IsEncrypted() = false, want true")
	}
	putPasswordEntries(t, db, testDN)
	checkPasswordEntry(t, db, testDN)
	checkNoPlaintext(t, dir)

	closeTestDB(t, db)
	checkNoPlaintext(t, dir)
	checkPasswordEntry(t, openTestDB(t, dir, opts), testDN)
}

func TestObaDBRefusesWrongKey(t *testing.T) {
	dir := t.TempDir()
	rightKey := storage.DefaultEngineOptions().WithEncryptionKey(newTestKey(t))
	db := openTestDB(t, dir, rightKey)
	putPasswordEntries(t, db, testDN)
	closeTestDB(t, db)

	wrongKey := storage.DefaultEngineOptions().WithEncryptionKey(newTestKey(t))
	if db, err := Open(dir, wrongKey); err == nil {
		closeTestDB(t, db)
		t.Fatal("Open with a wrong key succeeded")
	}

	// The refused start must not damage the data.
	checkPasswordEntry(t, openTestDB(t, dir, rightKey), testDN)
}

func TestObaDBNoEncryption(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions())
	if db.IsEncrypted() {
		t.Error("IsEncrypted() = true, want false")
	}
	putPasswordEntries(t, db, testDN)
	checkPasswordEntry(t, db, testDN)
}

func TestObaDBEncryptionKeyFile(t *testing.T) {
	keyFile := filepath.Join(t.TempDir(), "encryption.key")
	if err := crypto.SaveKeyToFile(newTestKey(t), keyFile); err != nil {
		t.Fatalf("SaveKeyToFile: %v", err)
	}
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions().WithEncryptionKeyFile(keyFile))
	if !db.IsEncrypted() {
		t.Error("IsEncrypted() = false, want true")
	}
}

func TestObaDBEncryptionIterator(t *testing.T) {
	db := openTestDB(t, t.TempDir(), storage.DefaultEngineOptions().WithEncryptionKey(newTestKey(t)))
	want := map[string]bool{
		"cn=user1,dc=example,dc=com": true,
		"cn=user2,dc=example,dc=com": true,
		"cn=user3,dc=example,dc=com": true,
	}
	for dn := range want {
		putPasswordEntries(t, db, dn)
	}

	txn, err := db.Begin()
	if err != nil {
		t.Fatalf("Begin: %v", err)
	}
	defer testutil.Run(t, func() error { return db.Rollback(txn) })
	iter := db.SearchByDN(txn, "dc=example,dc=com", storage.ScopeSubtree)
	defer iter.Close()
	for iter.Next() {
		dn := iter.Entry().DN
		if !want[dn] {
			t.Errorf("unexpected or repeated entry %s", dn)
		}
		delete(want, dn)
	}
	if err := iter.Error(); err != nil {
		t.Errorf("iterator: %v", err)
	}
	if len(want) != 0 {
		t.Errorf("the search did not return %v", want)
	}
}
