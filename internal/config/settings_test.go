package config

import (
	"reflect"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
	"github.com/KilimcininKorOglu/oba/internal/value"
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
			testutil.Equal(t, "stored size", len(testutil.Must(manager.store.Value())(t)), 0)
		})
	}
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

// clusterStore is the store of a server that has other members.
type clusterStore struct{ *value.Memory }

func (clusterStore) SoleServer() uint64 { return 0 }

// A change on one server reaches the others with nothing else from its config
// file, and leaves the config that readers hold unchanged.
func TestClusterSharesOnlyChangedSettings(t *testing.T) {
	store := clusterStore{&value.Memory{}}
	file := DefaultConfig()
	file.Server.MaxConnections = 12
	source := NewConfigManager(file, "")
	testutil.NoError(t, source.Attach(store))
	target, updates := newTestManager()
	testutil.NoError(t, target.Attach(store))
	held := target.GetConfig()

	testutil.NoError(t, source.UpdateSection("REST", map[string]any{"rateLimit": 77.0, "tokenTTL": "2h", "corsOrigins": []any{}}))
	testutil.NoError(t, target.Refresh())
	changed := waitForUpdate(t, updates)
	testutil.Equal(t, "rate limit", changed.REST.RateLimit, 77)
	testutil.Equal(t, "token TTL", changed.REST.TokenTTL, 2*time.Hour)
	testutil.Equal(t, "origin count", len(changed.REST.CORSOrigins), 0)
	testutil.Equal(t, "connections of this server", changed.Server.MaxConnections, held.Server.MaxConnections)
	if !reflect.DeepEqual(held, DefaultConfig()) {
		t.Error("the change is in the config that a reader holds")
	}

	// The second server changes another setting and must keep the first change.
	testutil.NoError(t, target.UpdateSection("logging", map[string]any{"level": "debug"}))
	testutil.NoError(t, source.Refresh())
	testutil.Equal(t, "log level", source.GetConfig().Logging.Level, "debug")
	testutil.Equal(t, "rate limit after both changes", source.GetConfig().REST.RateLimit, 77)
}
