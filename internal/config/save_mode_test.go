//go:build !windows

package config

import (
	"os"
	"path/filepath"
	"testing"
)

// TestSaveToFileHidesRootPassword checks that saving the config leaves the
// file, which holds rootPassword, readable by its owner only, also when an
// older release wrote it world-readable.
func TestSaveToFileHidesRootPassword(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("directory:\n"), 0o644); err != nil {
		t.Fatalf("seed config: %v", err)
	}
	if err := os.Chmod(path, 0o644); err != nil {
		t.Fatalf("seed mode: %v", err)
	}

	if err := NewConfigManager(DefaultConfig(), path).SaveToFile(); err != nil {
		t.Fatalf("SaveToFile: %v", err)
	}

	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Errorf("config mode = %o, want 600", got)
	}
}
