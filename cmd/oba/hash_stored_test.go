package main

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const presetHash = "{SHA256}pmWkWSBCL51Bfkhn79xPuKBKHz//H6B+mY6G9/eieuM=" // Password: 123

// oldUser returns a user as a version without hashing stored it.
func oldUser(dn string, passwords ...string) *storage.Entry {
	entry := storage.NewEntry(dn)
	entry.SetStringAttribute("objectclass", "inetOrgPerson")
	entry.SetStringAttribute("sn", "Smith")
	entry.SetStringAttribute("modifytimestamp", "20240101000000Z")
	values := make([][]byte, len(passwords))
	for i, password := range passwords {
		values[i] = []byte(password)
	}
	entry.SetAttribute("userpassword", values)
	return entry
}

func storedAttribute(t *testing.T, srv *LDAPServer, dn, name string) []string {
	t.Helper()
	entry := testutil.Must(srv.backend.GetEntry(dn))(t)
	if entry == nil {
		return nil
	}
	return toStrings(entry.GetAttribute(name))
}

func checkHashedUsers(t *testing.T, srv *LDAPServer) {
	t.Helper()
	waitFor(t, "all passwords are hashes", func() bool {
		return !slices.ContainsFunc(
			slices.Concat(storedAttribute(t, srv, aliceDN, "userpassword"), storedAttribute(t, srv, bobDN, "userpassword")),
			func(value string) bool { return strings.Contains(value, "secret") })
	})
	testutil.NoError(t, srv.backend.Bind(aliceDN, "Alice-secret-1"))
	testutil.NoError(t, srv.backend.Bind(aliceDN, "Second-secret-2"))
	testutil.NoError(t, srv.backend.Bind(bobDN, "Bob-secret-1"))
	testutil.NoError(t, srv.backend.Bind(carolDN, "123"))
	if err := srv.backend.Bind(aliceDN, "wrong"); err == nil {
		t.Error("a wrong password logs in")
	}
	if got := storedAttribute(t, srv, carolDN, "userpassword"); !slices.Equal(got, []string{presetHash}) {
		t.Errorf("password of carol = %v, want the old hash", got)
	}
	// No user changed the entry.
	if got := storedAttribute(t, srv, aliceDN, "modifytimestamp"); !slices.Equal(got, []string{"20240101000000Z"}) {
		t.Errorf("modifyTimestamp = %v, want the old value", got)
	}
}

func oldUsers() []*storage.Entry {
	return []*storage.Entry{
		oldUser(aliceDN, "Alice-secret-1", "Second-secret-2"),
		oldUser(bobDN, "{CLEARTEXT}Bob-secret-1"),
		oldUser(carolDN, presetHash),
	}
}

func TestStartHashesStoredPasswords(t *testing.T) {
	dir := t.TempDir()
	db := testutil.Must(engine.Open(dir, storage.DefaultEngineOptions()))(t)
	testutil.NoError(t, storage.Update(db, func(tx any) error {
		for _, user := range oldUsers() {
			if err := db.Put(tx, user); err != nil {
				return err
			}
		}
		return nil
	}))
	testutil.NoError(t, db.Close())

	srv := testutil.Must(newOfflineServer(directoryConfig(), dir))(t)
	testutil.NoError(t, srv.Start())
	checkHashedUsers(t, srv)
	testutil.NoError(t, srv.Stop(context.Background()))
}
