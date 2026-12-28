package main

import (
	"bytes"
	"context"
	"path/filepath"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/fsutil"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

// blockCacheDir puts a file in place of the cache directory, so that closing
// the database in dir fails.
func blockCacheDir(t *testing.T, dir string) {
	t.Helper()
	if err := fsutil.WriteFile(filepath.Join(dir, engine.CacheDir), nil); err != nil {
		t.Fatalf("block cache directory: %v", err)
	}
}

// newOfflineServer creates a server that opens no port.
func newOfflineServer(cfg *config.Config, dataDir string) (*LDAPServer, error) {
	cfg.Server.Address = ""
	cfg.Server.TLSAddress = ""
	cfg.Storage.DataDir = dataDir
	return NewServer(cfg)
}

// A command that could not close the database must not report a success.
func TestUserCommandReportsFailedClose(t *testing.T) {
	dir := t.TempDir()
	blockCacheDir(t, dir)

	var stdout, stderr bytes.Buffer
	impl := &userCmdImpl{stdout: &stdout, stderr: &stderr, openDB: engine.Open}
	code := impl.userAddCmdImpl([]string{"-dn", "uid=test,dc=example,dc=com", "-data-dir", dir})

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want no success message", stdout.String())
	}
	if stderr.Len() == 0 {
		t.Error("stderr is empty, want the close error")
	}
}

func TestStopReportsFailedClose(t *testing.T) {
	dir := t.TempDir()
	srv, err := newOfflineServer(config.DefaultConfig(), dir)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	blockCacheDir(t, dir)
	if err := srv.Stop(context.Background()); err == nil {
		t.Error("Stop() = nil, want the close error of the database")
	}
}

// A rule with an unknown right must stop the server. Loaded without its rights,
// it would no longer grant or deny what its author wrote.
func TestNewServerRefusesUnknownACLRight(t *testing.T) {
	dir := t.TempDir()
	cfg := config.DefaultConfig()
	cfg.ACL.Rules = []config.ACLRuleConfig{{
		Target:  "*",
		Subject: "authenticated",
		Rights:  []string{"raed"},
	}}
	if _, err := newOfflineServer(cfg, dir); err == nil {
		t.Fatal("NewServer() = nil, want an error for the unknown right")
	}

	// The refused server must have released the database.
	srv, err := newOfflineServer(config.DefaultConfig(), dir)
	if err != nil {
		t.Fatalf("NewServer after the refusal: %v", err)
	}
	if err := srv.discard(); err != nil {
		t.Errorf("discard: %v", err)
	}
}
