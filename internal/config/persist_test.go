package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/value"
)

const persistFile = `# The directory of the test.
directory:
  baseDN: "dc=example,dc=com"
  rootDN: "cn=admin,dc=example,dc=com"
  rootPassword: "${OBA_TEST_SECRET}"

logging:
  # Use debug only for a short time.
  level: "info"

security:
  rateLimit:
    enabled: true
    maxAttempts: 3

rest:
  corsOrigins:
    - "https://a.example.com"
    # The test panel.
    - "https://b.example.com"
  rateLimit: 200
`

// newFileManager returns a manager for a config file with the content.
func newFileManager(t *testing.T, content string) (*ConfigManager, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "config.yaml")
	testutil.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return NewConfigManager(testutil.Must(loadValidConfig(path))(t), path), path
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	return string(testutil.Must(os.ReadFile(path))(t))
}

// A change must be in the file at once, or the next start loses it. The file
// belongs to the administrator: comments, secrets that come from the environment
// and other lines stay as they are.
func TestChangeIsSavedInItsLine(t *testing.T) {
	t.Setenv("OBA_TEST_SECRET", "a-secret-from-the-environment")
	tests := map[string]struct {
		section, key     string
		value            any
		oldText, newText string
	}{
		"value":       {"logging", "level", "debug", `level: "info"`, `level: "debug"`},
		"nested":      {"security.ratelimit", "maxAttempts", 7.0, "maxAttempts: 3", "maxAttempts: 7"},
		"new key":     {"security.ratelimit", "lockoutDuration", "10m", "maxAttempts: 3\n", "maxAttempts: 3\n    lockoutDuration: 10m0s\n"},
		"new section": {"server", "maxConnections", 50.0, "  rateLimit: 200\n", "  rateLimit: 200\nserver:\n  maxConnections: 50\n"},
		"new nested section": {
			"security.passwordpolicy", "minLength", 12.0,
			"    maxAttempts: 3\n", "    maxAttempts: 3\n  passwordPolicy:\n    minLength: 12\n",
		},
		"list": {
			"rest", "corsOrigins", []any{"https://c.example.com"},
			persistFile[strings.Index(persistFile, "  corsOrigins:"):strings.Index(persistFile, "  rateLimit: 200")],
			"  corsOrigins: [\"https://c.example.com\"]\n",
		},
		"same value": {"logging", "level", "info", "", ""},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			manager, path := newFileManager(t, persistFile)
			testutil.NoError(t, manager.UpdateSection(tt.section, map[string]any{tt.key: tt.value}))
			testutil.Equal(t, "file", readFile(t, path), strings.Replace(persistFile, tt.oldText, tt.newText, 1))
			testutil.Equal(t, "root password", testutil.Must(LoadConfig(path))(t).Directory.RootPassword, "a-secret-from-the-environment")
		})
	}
}

// A value that would change other lines of the file must not reach it.
func TestHostileValueStaysOutOfTheFile(t *testing.T) {
	t.Setenv("OBA_TEST_SECRET", "a-secret-from-the-environment")
	for _, origin := range []string{
		"https://x.example.com\"]\ndirectory:\n  rootPassword: \"owned",
		"${OBA_TEST_SECRET}",
		"both \" and '",
	} {
		manager, path := newFileManager(t, persistFile)
		err := manager.UpdateSection("rest", map[string]any{"corsOrigins": []any{origin}})
		saved := testutil.Must(LoadConfig(path))(t)
		if err == nil {
			testutil.Equal(t, "saved origin", saved.REST.CORSOrigins[0], origin)
			continue
		}
		if !errors.Is(err, ErrNotSaved) {
			t.Errorf("%q: error = %v, want ErrNotSaved", origin, err)
		}
		testutil.Equal(t, "file", readFile(t, path), persistFile)
	}
}

// The caller must learn that the file does not show an active change.
func TestUnsavedChangeIsReported(t *testing.T) {
	broken := strings.Replace(persistFile, `level: "info"`, `level: "loud"`, 1)
	for name, damage := range map[string]func(path string) error{
		"missing file": os.Remove,
		"invalid file": func(path string) error { return os.WriteFile(path, []byte(broken), 0o600) },
	} {
		t.Run(name, func(t *testing.T) {
			manager, path := newFileManager(t, persistFile)
			testutil.NoError(t, damage(path))
			if err := manager.UpdateSection("rest", map[string]any{"rateLimit": 5.0}); !errors.Is(err, ErrNotSaved) {
				t.Errorf("error = %v, want ErrNotSaved", err)
			}
			testutil.Equal(t, "active rate limit", manager.GetConfig().REST.RateLimit, 5)
			if data, err := os.ReadFile(path); err == nil {
				testutil.Equal(t, "file", string(data), broken)
			}
		})
	}
}

// The administrator edits the file while another one uses the API. Both changes
// must hold, in the server and in the file.
func TestAPIChangeKeepsUnseenEdit(t *testing.T) {
	manager, path := newFileManager(t, persistFile)
	edited := strings.Replace(persistFile, "rateLimit: 200", "rateLimit: 300", 1)
	testutil.NoError(t, os.WriteFile(path, []byte(edited), 0o600))
	testutil.NoError(t, manager.UpdateSection("logging", map[string]any{"level": "debug"}))
	testutil.NoError(t, manager.ReloadEdits())

	for name, config := range map[string]*Config{"server": manager.GetConfig(), "file": testutil.Must(LoadConfig(path))(t)} {
		testutil.Equal(t, "rate limit of the "+name, config.REST.RateLimit, 300)
		testutil.Equal(t, "log level of the "+name, config.Logging.Level, "debug")
	}
}

// startWith returns the manager of a server that starts with the config file.
func startWith(t *testing.T, path string, store value.Store) *ConfigManager {
	t.Helper()
	manager := NewConfigManager(testutil.Must(loadValidConfig(path))(t), path)
	testutil.NoError(t, manager.Attach(store))
	return manager
}

func writeConfig(t *testing.T, path, content string) {
	t.Helper()
	testutil.NoError(t, os.WriteFile(path, []byte(content), 0o600))
}

// docs/cluster-design.md: after the first change through the API every start uses
// the stored value. A single server takes an edit of its file as a change, also
// one from the time when it did not run.
func TestStoredSettingsSurviveRestart(t *testing.T) {
	limit := func(value string) string {
		return strings.Replace(persistFile, "rateLimit: 200", "rateLimit: "+value, 1)
	}
	for name, tt := range map[string]struct {
		lostFile string // The file has this content after the change.
		want     int
	}{
		"saved file":            {want: 77},
		"file without the save": {lostFile: "other setting", want: 77},
		"edit while stopped":    {lostFile: limit("300"), want: 300},
	} {
		t.Run(name, func(t *testing.T) {
			store := &value.Memory{}
			_, path := newFileManager(t, persistFile)
			manager := startWith(t, path, store)
			if tt.lostFile == "other setting" {
				// The server cannot save, because the file is gone for a moment.
				testutil.NoError(t, os.Remove(path))
				tt.lostFile = strings.Replace(persistFile, `level: "info"`, `level: "warn"`, 1)
			}
			if err := manager.UpdateSection("rest", map[string]any{"rateLimit": 77.0}); err != nil && !errors.Is(err, ErrNotSaved) {
				t.Fatalf("UpdateSection: %v", err)
			}
			if tt.lostFile != "" {
				writeConfig(t, path, tt.lostFile)
			}
			for range 2 {
				testutil.Equal(t, "rate limit after a restart", startWith(t, path, store).GetConfig().REST.RateLimit, tt.want)
			}
		})
	}
}

// The files of a cluster can differ, so an edit has no effect on a setting that
// the cluster stored. The other settings still come from the file.
func TestFileEditKeepsStoredSettingsOfCluster(t *testing.T) {
	store := clusterStore{&value.Memory{}}
	_, path := newFileManager(t, persistFile)
	manager := startWith(t, path, store)
	testutil.NoError(t, manager.UpdateSection("rest", map[string]any{"rateLimit": 77.0}))
	testutil.Equal(t, "file", readFile(t, path), persistFile)

	edited := strings.Replace(persistFile, `level: "info"`, `level: "warn"`, 1)
	writeConfig(t, path, strings.Replace(edited, "rateLimit: 200", "rateLimit: 300", 1))
	for name, reload := range map[string]func() error{"edit": manager.ReloadEdits, "full reload": manager.Reload} {
		testutil.NoError(t, reload())
		testutil.Equal(t, "log level after the "+name, manager.GetConfig().Logging.Level, "warn")
		testutil.Equal(t, "rate limit after the "+name, manager.GetConfig().REST.RateLimit, 77)
	}

	// The old file must not win only because the other servers are gone.
	alone := startWith(t, path, store.Memory)
	testutil.Equal(t, "rate limit of the last server", alone.GetConfig().REST.RateLimit, 77)
	testutil.NoError(t, alone.Reload())
	testutil.Equal(t, "rate limit after its full reload", alone.GetConfig().REST.RateLimit, 300)
}

// A save must not put a value of the environment into the file.
func TestSaveKeepsSecretReference(t *testing.T) {
	t.Setenv("OBA_TEST_SECRET", "a-secret-from-the-environment")
	_, path := newFileManager(t, persistFile)
	manager := startWith(t, path, clusterStore{&value.Memory{}})
	testutil.NoError(t, manager.UpdateSection("logging", map[string]any{"level": "warn"}))
	testutil.NoError(t, manager.SaveToFile())
	testutil.Equal(t, "file", readFile(t, path), strings.Replace(persistFile, `level: "info"`, `level: "warn"`, 1))
}
