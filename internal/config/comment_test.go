package config

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// YAML 1.2, 6.6: a comment can follow a value on its line and is no part of it.
func TestCommentAfterValueIsIgnored(t *testing.T) {
	t.Setenv("OBA_TEST_SECRET", "pass # word")
	config := testutil.Must(ParseConfig([]byte(`
directory:                       # section
  baseDN: "dc=a #1,dc=com"       # quoted
  rootPassword: ${OBA_TEST_SECRET} # from the environment
logging:
  level: debug # text
  store:
    enabled: true   # switch
    maxEntries: 500 # number
    maxAge: 7d	# duration
rest:
  corsOrigins: ["https://a.example.com"] # inline list
cluster:
  peers: # list
    - id: 1 # item
      addr: "node1:4445" # field
`)))(t)

	testutil.Equal(t, "baseDN", config.Directory.BaseDN, "dc=a #1,dc=com")
	testutil.Equal(t, "password", config.Directory.RootPassword, "pass # word")
	testutil.Equal(t, "level", config.Logging.Level, "debug")
	testutil.Equal(t, "store enabled", config.Logging.Store.Enabled, true)
	testutil.Equal(t, "maxEntries", config.Logging.Store.MaxEntries, 500)
	testutil.Equal(t, "maxAge", config.Logging.Store.MaxAge, 7*24*time.Hour)
	if want := []string{"https://a.example.com"}; !slices.Equal(config.REST.CORSOrigins, want) {
		t.Errorf("corsOrigins = %q, want %q", config.REST.CORSOrigins, want)
	}
	if want := []PeerConfig{{ID: 1, Addr: "node1:4445"}}; !slices.Equal(config.Cluster.Peers, want) {
		t.Errorf("peers = %v, want %v", config.Cluster.Peers, want)
	}
}

// The file belongs to the administrator, so a change of a value keeps the
// comment beside it.
func TestChangeKeepsCommentOfItsLine(t *testing.T) {
	t.Setenv("OBA_TEST_SECRET", "a-secret-from-the-environment")
	content := strings.Replace(persistFile, "maxAttempts: 3", "maxAttempts: 3  # note", 1)
	manager, path := newFileManager(t, content)
	testutil.NoError(t, manager.UpdateSection("security.ratelimit", map[string]any{"maxAttempts": 7.0}))
	testutil.Equal(t, "file", readFile(t, path), strings.Replace(content, "maxAttempts: 3", "maxAttempts: 7", 1))
}
