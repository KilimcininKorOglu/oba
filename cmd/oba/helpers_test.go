package main

import (
	"errors"
	"net"
	"os"
	"strconv"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const usersDN = "ou=users,dc=example,dc=com"

var lastPort atomic.Uint32

// freeAddr returns a local address that no one listens on, each time another
// one. The ports are below the range from which the system takes the ports of
// outgoing connections. Otherwise a connection could take the port before the
// server starts, or while it restarts.
func freeAddr(t *testing.T) string {
	t.Helper()
	const first, count = 20000, 12000
	for range count {
		port := first + (uint32(os.Getpid())+lastPort.Add(1))%count
		addr := net.JoinHostPort("127.0.0.1", strconv.FormatUint(uint64(port), 10))
		listener, err := net.Listen("tcp", addr)
		if errors.Is(err, syscall.EADDRINUSE) {
			continue
		}
		testutil.NoError(t, err)
		testutil.NoError(t, listener.Close())
		return addr
	}
	t.Fatal("no free port")
	return ""
}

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
	return cfg
}

// newDataDir returns the data directory of a stopped server with ou=users.
func newDataDir(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	testutil.NoError(t, testutil.Must(newOfflineServer(directoryConfig(), dir))(t).discard())
	return dir
}
