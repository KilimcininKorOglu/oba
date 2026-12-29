package main

import (
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const usersDN = "ou=users,dc=example,dc=com"

var freeAddr = testutil.FreeAddr

// waitFor fails the test when ok does not become true.
func waitFor(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for deadline := time.Now().Add(15 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("timeout: %s", what)
		}
	}
}

// directoryConfig is the configuration of a server for dc=example,dc=com.
func directoryConfig() *config.Config {
	cfg := config.DefaultConfig()
	cfg.Directory = config.DirectoryConfig{BaseDN: "dc=example,dc=com", RootDN: rootDN, RootPassword: rootPW}
	cfg.Logging.Level = "error"
	cfg.Security.AllowPlaintextBind = true
	return cfg
}

// newDataDir returns the data directory of a stopped server with ou=users.
func newDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	testutil.NoError(t, testutil.Must(newOfflineServer(directoryConfig(), dir))(t).discard())
	return dir
}
