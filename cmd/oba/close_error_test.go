package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/storage"
)

var errClose = errors.New("the disk is full")

// failingClose is a database that closes with an error.
type failingClose struct {
	storage.StorageEngine
}

func (db failingClose) Close() error {
	return errors.Join(errClose, db.StorageEngine.Close())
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
	var stdout, stderr bytes.Buffer
	impl := &userCmdImpl{
		stdout: &stdout,
		stderr: &stderr,
		openDB: func(cfg *config.Config) (openedDB, error) {
			db, err := openEngine(cfg)
			return openedDB{db.ObaDB, func() error { return errors.Join(errClose, db.close()) }}, err
		},
	}
	code := impl.userAddCmdImpl([]string{"-dn", cliUserDN, "-data-dir", newDataDir(t)})

	if code != 1 {
		t.Errorf("exit code = %d, want 1", code)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want no success message", stdout.String())
	}
	if !strings.Contains(stderr.String(), errClose.Error()) {
		t.Errorf("stderr = %q, want the close error", stderr.String())
	}
}

func TestStopReportsFailedClose(t *testing.T) {
	srv, err := newOfflineServer(config.DefaultConfig(), t.TempDir())
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	if err := srv.Start(); err != nil {
		t.Fatalf("Start: %v", err)
	}

	srv.engine = failingClose{srv.engine}
	if err := srv.Stop(context.Background()); !errors.Is(err, errClose) {
		t.Errorf("Stop() = %v, want the close error of the database", err)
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
