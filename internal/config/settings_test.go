package config

import (
	"reflect"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// newTestManager returns a manager with the default config and a channel that
// receives each config the update callback gets.
func newTestManager() (*ConfigManager, <-chan *Config) {
	manager := NewConfigManager(DefaultConfig(), "")
	updates := make(chan *Config, 1)
	manager.SetOnUpdate(func(_, changed *Config) { updates <- changed })
	return manager, updates
}

func waitForUpdate(t *testing.T, updates <-chan *Config) *Config {
	t.Helper()
	select {
	case changed := <-updates:
		return changed
	case <-time.After(10 * time.Second):
		t.Fatal("the update callback did not run")
		return nil
	}
}

func TestUpdateSectionRefusesInvalidValues(t *testing.T) {
	tests := map[string]struct {
		section string
		data    map[string]any
	}{
		"unknown section":      {"no-such-section", map[string]any{"level": "debug"}},
		"read-only section":    {"storage", map[string]any{"dataDir": "/tmp"}},
		"invalid duration":     {"server", map[string]any{"readTimeout": "soon"}},
		"empty duration":       {"rest", map[string]any{"tokenTTL": ""}},
		"fraction":             {"server", map[string]any{"maxConnections": 1.5}},
		"text for a number":    {"rest", map[string]any{"rateLimit": "many"}},
		"text for a boolean":   {"security.passwordpolicy", map[string]any{"enabled": "maybe"}},
		"null":                 {"server", map[string]any{"tlsCert": nil}},
		"object":               {"logging", map[string]any{"level": map[string]any{}}},
		"list with a number":   {"rest", map[string]any{"corsOrigins": []any{"https://example.com", 1.0}}},
		"value out of range":   {"server", map[string]any{"maxConnections": -1.0}},
		"valid with invalid":   {"logging", map[string]any{"format": "text", "level": "loud"}},
		"number for log level": {"logging", map[string]any{"level": 5.0}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			manager := NewConfigManager(DefaultConfig(), "")
			if err := manager.UpdateSection(tt.section, tt.data); err == nil {
				t.Error("UpdateSection() = nil, want an error")
			}
			if !reflect.DeepEqual(manager.GetConfig(), DefaultConfig()) {
				t.Error("a refused update changed the config")
			}
		})
	}
}

func TestCheckUpdateChangesNothing(t *testing.T) {
	manager := NewConfigManager(DefaultConfig(), "")
	testutil.NoError(t, manager.CheckUpdate("logging", map[string]string{"level": "debug"}))
	if err := manager.CheckUpdate("logging", map[string]string{"level": "loud"}); err == nil {
		t.Error("CheckUpdate() of an invalid level = nil, want an error")
	}
	testutil.Equal(t, "log level", manager.GetConfig().Logging.Level, DefaultConfig().Logging.Level)
}

func TestUpdateSectionAppliesValues(t *testing.T) {
	manager, updates := newTestManager()
	testutil.NoError(t, manager.UpdateSection("Security.PasswordPolicy", map[string]any{
		"enabled":      true,
		"minLength":    14.0,
		"maxAge":       "90d",
		"historyCount": 3.0,
	}))

	policy := waitForUpdate(t, updates).Security.PasswordPolicy
	testutil.Equal(t, "enabled", policy.Enabled, true)
	testutil.Equal(t, "minLength", policy.MinLength, 14)
	testutil.Equal(t, "maxAge", policy.MaxAge, 90*24*time.Hour)
	testutil.Equal(t, "historyCount", policy.HistoryCount, 3)
}

// TestReplicatedListCanBeCleared proves that an empty origin list reaches the
// other nodes too.
func TestReplicatedListCanBeCleared(t *testing.T) {
	manager := NewConfigManager(DefaultConfig(), "")
	for _, origins := range [][]any{{"https://a.example.com", "https://b.example.com"}, {}} {
		values := testutil.Must(ToStringMap(map[string]any{"corsOrigins": origins}))(t)
		testutil.NoError(t, manager.ApplyFromRaft("rest", values))
		testutil.Equal(t, "origin count", len(manager.GetConfig().REST.CORSOrigins), len(origins))
	}
}

// TestRestoreConfigSnapshot proves that a snapshot carries what the cluster
// changed and nothing from the config file of one node, reaches the running
// server and leaves the config that readers hold unchanged.
func TestRestoreConfigSnapshot(t *testing.T) {
	file := DefaultConfig()
	file.Server.MaxConnections, file.Server.TLSKey = 12, "/source/server.key"
	source := NewConfigManager(file, "")
	testutil.NoError(t, source.ApplyFromRaft("REST", map[string]string{"rateLimit": "77", "tokenTTL": "2h"}))
	testutil.NoError(t, source.ApplyFromRaft("server", map[string]string{"tlsCert": "/source/server.crt"}))
	snapshot := testutil.Must(source.GetConfigSnapshot())(t)

	target, updates := newTestManager()
	held := target.GetConfig()
	testutil.NoError(t, target.RestoreConfigSnapshot(snapshot))

	restored := waitForUpdate(t, updates)
	testutil.Equal(t, "rate limit", restored.REST.RateLimit, 77)
	testutil.Equal(t, "token TTL", restored.REST.TokenTTL, 2*time.Hour)
	testutil.Equal(t, "certificate from the cluster", restored.Server.TLSCert, "/source/server.crt")
	testutil.Equal(t, "key of this node", restored.Server.TLSKey, held.Server.TLSKey)
	testutil.Equal(t, "connections of this node", restored.Server.MaxConnections, held.Server.MaxConnections)
	testutil.Equal(t, "version", target.GetVersion(), source.GetVersion())
	testutil.Equal(t, "next snapshot", string(testutil.Must(target.GetConfigSnapshot())(t)), string(snapshot))
	if !reflect.DeepEqual(held, DefaultConfig()) {
		t.Error("the restore changed the config that a reader holds")
	}
}
