package main

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/consensus"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/replica"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// noNetwork is the network of a server that no other server can reach.
type noNetwork struct{}

func (noNetwork) Send(consensus.Member, consensus.Message) {}

func (noNetwork) SendSnapshot(context.Context, consensus.Member, consensus.Message, io.WriterTo) error {
	return errors.New("no network")
}

// newMemberDir returns the data directory of a stopped member of a cluster.
func newMemberDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	db := testutil.Must(engine.Open(dir, storage.DefaultEngineOptions()))(t)
	store := testutil.Must(replica.Open(db, backend.NewChangeFeed(), consensus.Config{
		ID: 1, LogPath: filepath.Join(dir, replica.LogFileName), Transport: noNetwork{}, Logger: logging.NewNop(),
		Bootstrap: consensus.Members{{ID: 1, Addr: "one.example.com:4445"}, {ID: 2, Addr: "two.example.com:4445"}},
		Heartbeat: replica.DefaultHeartbeat, SnapshotInterval: replica.DefaultSnapshotInterval,
	}))(t)
	testutil.NoError(t, store.Close())
	testutil.NoError(t, db.Close())
	return dir
}

// docs/cluster-design.md, Commands on the Data Directory: a local change of a
// cluster member would make the servers different.
func TestUserCommandRefusesMemberOfCluster(t *testing.T) {
	args := []string{"-dn", cliUserDN, "-data-dir", newMemberDir(t)}
	for name, run := range map[string]func(*userCmdImpl) int{
		"add":    func(u *userCmdImpl) int { return u.userAddCmdImpl(args) },
		"delete": func(u *userCmdImpl) int { return u.userDeleteCmdImpl(args) },
		"lock":   func(u *userCmdImpl) int { return u.userLockCmdImpl(args) },
	} {
		code, stderr := runUserCommand(t, run)
		testutil.Equal(t, name, code, 1)
		testutil.Equal(t, name+" names the API: "+stderr, strings.Contains(stderr, "REST API"), true)
	}
}

func TestUserAddNeedsTheParent(t *testing.T) {
	dir := newDataDir(t)
	const dn = "uid=lost,ou=team,ou=users,dc=example,dc=com"
	code, stderr := runUserCommand(t, func(u *userCmdImpl) int { return u.userAddCmdImpl([]string{"-dn", dn, "-data-dir", dir}) })
	testutil.Equal(t, "add: "+stderr, code, 1)
	srv := testutil.Must(newOfflineServer(directoryConfig(), dir))(t)
	entry := testutil.Must(srv.backend.GetEntry(dn))(t)
	testutil.Equal(t, "the entry exists", entry != nil, false)
	testutil.NoError(t, srv.discard())
}

// RFC 4514: the command reads a name in every spelling. The user gets the value
// without escapes, and each other spelling names the same user.
func TestUserAddReadsEscapedNames(t *testing.T) {
	dir := newDataDir(t)
	add := func(dn string) (int, string) {
		return runUserCommand(t, func(u *userCmdImpl) int { return u.userAddCmdImpl([]string{"-dn", dn, "-data-dir", dir}) })
	}
	code, stderr := add(`CN=Smith\2C Ann,` + usersDN)
	testutil.Equal(t, "add: "+stderr, code, 0)
	for _, dn := range []string{`cn=smith\, ann,` + usersDN, "cn=x,," + usersDN, "nosuchtype=x," + usersDN, " "} {
		code, _ = add(dn)
		testutil.Equal(t, "add "+dn, code, 1)
	}

	srv := testutil.Must(newOfflineServer(directoryConfig(), dir))(t)
	entry := testutil.Must(srv.backend.GetEntry(`cn=smith\, ann,` + usersDN))(t)
	testutil.Equal(t, "DN", entry.DN, `CN=Smith\2C Ann,`+usersDN)
	testutil.Equal(t, "sn", string(entry.Attributes["sn"][0]), "Smith, Ann")
	below := testutil.Must(srv.backend.As(rootDN).Search(t.Context(), backend.SearchRequest{BaseDN: usersDN, Scope: storage.ScopeOneLevel}))(t)
	testutil.Equal(t, "users", len(below), 1)
	testutil.NoError(t, srv.discard())
}

// docs/security.md: an administrator can unlock an account with the command, also
// one that failed logins have locked.
func TestUserUnlockClearsFailedLogins(t *testing.T) {
	dir := newDataDir(t)
	args := []string{"-dn", cliUserDN, "-data-dir", dir}
	code, stderr := runUserCommand(t, func(u *userCmdImpl) int { return u.userAddCmdImpl(args) })
	testutil.Equal(t, "add: "+stderr, code, 0)

	cfg := directoryConfig()
	cfg.Security.RateLimit.Enabled = true
	cfg.Security.RateLimit.MaxAttempts = 1
	cfg.Security.RateLimit.LockoutDuration = time.Hour
	srv := testutil.Must(newOfflineServer(cfg, dir))(t)
	srv.backend.RecordAuthFailure(cliUserDN)
	waitFor(t, "the lock is stored", func() bool { return len(testutil.Must(srv.store.Login(cliUserDN))(t)) > 0 })
	testutil.NoError(t, srv.discard())

	unlock := func(u *userCmdImpl) int { return u.userUnlockCmdImpl(args) }
	code, stderr = runUserCommand(t, unlock)
	testutil.Equal(t, "unlock: "+stderr, code, 0)
	srv = testutil.Must(newOfflineServer(cfg, dir))(t)
	testutil.Equal(t, "locked after the unlock", srv.backend.IsAccountLocked(cliUserDN), false)
	testutil.NoError(t, srv.discard())
	code, _ = runUserCommand(t, unlock)
	testutil.Equal(t, "unlock without a lock", code, 1)
}

// A restore brings back the content of the backup. The log of the directory holds
// later changes, which must not come back.
func TestRestoreOverNewerData(t *testing.T) {
	dir, file := newDataDir(t), filepath.Join(t.TempDir(), "full.bak")
	const second = "uid=second," + usersDN
	add := func(dn string) {
		code, stderr := runUserCommand(t, func(u *userCmdImpl) int { return u.userAddCmdImpl([]string{"-dn", dn, "-data-dir", dir}) })
		testutil.Equal(t, "add: "+stderr, code, 0)
	}
	add(cliUserDN)
	testutil.Equal(t, "backup", backupCmd([]string{"-output", file, "-data-dir", dir, "-no-timestamp"}), 0)
	add(second)
	testutil.Equal(t, "restore", restoreCmd([]string{"-input", file, "-data-dir", dir, "-verify"}), 0)

	srv := testutil.Must(newOfflineServer(directoryConfig(), dir))(t)
	testutil.Equal(t, "first user", testutil.Must(srv.backend.GetEntry(cliUserDN))(t) != nil, true)
	testutil.Equal(t, "second user", testutil.Must(srv.backend.GetEntry(second))(t) != nil, false)
	testutil.NoError(t, srv.discard())
	add(second) // The restored data takes changes again.
}
