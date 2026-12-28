package config

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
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

// The caller must learn that a change is active but lost at the next start.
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

// An edit of one line must not undo what the cluster has set.
func TestFileEditKeepsReplicatedSettings(t *testing.T) {
	manager, path := newFileManager(t, persistFile)
	testutil.NoError(t, manager.ApplyFromRaft("rest", map[string]string{"rateLimit": "77"}))
	edited := strings.Replace(persistFile, `level: "info"`, `level: "warn"`, 1)
	testutil.NoError(t, os.WriteFile(path, []byte(edited), 0o600))
	testutil.NoError(t, manager.ReloadEdits())
	testutil.Equal(t, "log level", manager.GetConfig().Logging.Level, "warn")
	testutil.Equal(t, "rate limit", manager.GetConfig().REST.RateLimit, 77)

	testutil.NoError(t, manager.Reload())
	testutil.Equal(t, "rate limit after a full reload", manager.GetConfig().REST.RateLimit, 200)
}

// A save must not put a value of the environment into the file.
func TestSaveKeepsSecretReference(t *testing.T) {
	t.Setenv("OBA_TEST_SECRET", "a-secret-from-the-environment")
	manager, path := newFileManager(t, persistFile)
	testutil.NoError(t, manager.ApplyFromRaft("logging", map[string]string{"level": "warn"}))
	testutil.NoError(t, manager.SaveToFile())
	testutil.Equal(t, "file", readFile(t, path), strings.Replace(persistFile, `level: "info"`, `level: "warn"`, 1))
}
