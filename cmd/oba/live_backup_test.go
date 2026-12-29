package main

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/ldap"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/backup-restore.md: the backup of a running server has every change that the
// server confirmed before.
func TestBackupOfARunningServer(t *testing.T) {
	cfg := directoryConfig()
	cfg.Storage.DataDir = t.TempDir()
	srv := testutil.Must(newOfflineServer(cfg, cfg.Storage.DataDir))(t)
	root := connectAs(t, srv, rootDN, rootPW)
	const count = 20
	for i := range count {
		uid := fmt.Sprintf("user%d", i)
		testutil.Equal(t, "add "+uid, root.add("uid="+uid+","+usersDN, userAttributes(uid)), ldap.ResultSuccess)
	}
	testutil.Equal(t, "delete", root.delete("uid=user0,"+usersDN), ldap.ResultSuccess)
	file := filepath.Join(t.TempDir(), "full.bak")
	testutil.Equal(t, "backup", backupCmd([]string{"-data-dir", cfg.Storage.DataDir, "-output", file, "-no-timestamp"}), 0)
	testutil.NoError(t, srv.discard())

	restored := t.TempDir()
	testutil.Equal(t, "restore", restoreCmd([]string{"-data-dir", restored, "-input", file, "-verify"}), 0)
	srv = testutil.Must(newOfflineServer(directoryConfig(), restored))(t)
	for i := range count {
		dn := fmt.Sprintf("uid=user%d,%s", i, usersDN)
		testutil.Equal(t, dn+" in the backup", testutil.Must(srv.backend.GetEntry(dn))(t) != nil, i > 0)
	}
	testutil.NoError(t, srv.discard())
}
