package main

import (
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// stderrOf returns what run writes to the standard error output.
func stderrOf(t *testing.T, run func()) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "stderr")
	file := testutil.Must(os.Create(path))(t)
	original := os.Stderr
	os.Stderr = file
	defer func() { os.Stderr = original }()
	run()
	testutil.Close(t, file)
	return string(testutil.Must(os.ReadFile(path))(t))
}

// A PID of 0 or below addresses a group of processes, so the command must not
// signal it.
func TestReloadRefusesInvalidPIDFile(t *testing.T) {
	for name, content := range map[string]string{
		"empty": "", "text": "oba", "zero": "0", "process group": "-99999999", "too large": "99999999999999999999",
		"two numbers": "12 13",
	} {
		t.Run(name, func(t *testing.T) {
			pidFile := filepath.Join(t.TempDir(), "oba.pid")
			testutil.NoError(t, os.WriteFile(pidFile, []byte(content), 0o600))
			code := 0
			stderr := stderrOf(t, func() { code = reloadCmd([]string{"-pid-file", pidFile, "acl"}) })
			testutil.Equal(t, "exit code", code, 1)
			if !strings.Contains(stderr, "invalid PID") {
				t.Errorf("message = %q, want invalid PID", stderr)
			}
		})
	}
}

func TestReloadRefusesWrongUse(t *testing.T) {
	missing := filepath.Join(t.TempDir(), "oba.pid")
	for want, args := range map[string][]string{
		"component name required": {},
		"unknown component":       {"config"},
		"PID file not found":      {"-pid-file", missing, "acl"},
	} {
		code := 0
		stderr := stderrOf(t, func() { code = reloadCmd(args) })
		testutil.Equal(t, "exit code for "+want, code, 1)
		if !strings.Contains(stderr, want) {
			t.Errorf("message = %q, want %q", stderr, want)
		}
	}
}

// The command reaches the process that wrote the PID file.
func TestReloadSignalsServer(t *testing.T) {
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGHUP)
	defer signal.Stop(signals)

	cfg := config.DefaultConfig()
	cfg.Server.PIDFile = filepath.Join(t.TempDir(), "oba.pid")
	srv := testutil.Must(newOfflineServer(cfg, t.TempDir()))(t)
	t.Cleanup(func() { testutil.NoError(t, srv.discard()) })
	testutil.NoError(t, srv.writePIDFile())
	testutil.Equal(t, "PID file", string(testutil.Must(os.ReadFile(cfg.Server.PIDFile))(t)), strconv.Itoa(os.Getpid()))

	testutil.Equal(t, "exit code", reloadCmd([]string{"-pid-file", cfg.Server.PIDFile, "acl"}), 0)
	select {
	case <-signals:
	case <-time.After(5 * time.Second):
		t.Fatal("the server process got no signal")
	}

	testutil.NoError(t, srv.removePIDFile())
	if _, err := os.Stat(cfg.Server.PIDFile); !os.IsNotExist(err) {
		t.Errorf("stat after the remove = %v, want a missing file", err)
	}
	testutil.NoError(t, srv.removePIDFile())
}

// SIGHUP loads the rules again and keeps the old ones when the file is broken.
func TestSIGHUPReloadsRules(t *testing.T) {
	cfg := config.DefaultConfig()
	cfg.Logging.Level = "error"
	cfg.ACLFile = filepath.Join(t.TempDir(), "acl.yaml")
	write := func(rules ...string) {
		text := "defaultPolicy: deny\nrules:\n"
		for _, right := range rules {
			text += "  - target: \"*\"\n    subject: \"*\"\n    rights: [" + right + "]\n"
		}
		testutil.NoError(t, os.WriteFile(cfg.ACLFile, []byte(text), 0o600))
	}
	write("read")
	srv := testutil.Must(newOfflineServer(cfg, t.TempDir()))(t)
	t.Cleanup(func() { testutil.NoError(t, srv.discard()) })

	write("read", "search")
	srv.handleSIGHUP()
	testutil.Equal(t, "rules after the reload", len(srv.aclManager.GetRules()), 2)
	write("fly")
	srv.handleSIGHUP()
	testutil.Equal(t, "rules after a broken file", len(srv.aclManager.GetRules()), 2)
}

func TestReloadHelpNamesTheComponent(t *testing.T) {
	testutil.Equal(t, "exit code", reloadCmd([]string{"-h"}), 0)
	var text strings.Builder
	testutil.NoError(t, printReloadUsage(io.Writer(&text)))
	if !strings.Contains(text.String(), "acl") {
		t.Errorf("the help does not name the component acl: %s", text.String())
	}
}
