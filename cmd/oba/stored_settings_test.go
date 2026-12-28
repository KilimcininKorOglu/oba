package main

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const storedTestACL = `defaultPolicy: deny
rules:
  - target: "ou=users,dc=example,dc=com"
    subject: "authenticated"
    rights: [read]
`

// aclServer starts a server whose rules come from an ACL file, again and again on
// the same data.
type aclServer struct {
	t            *testing.T
	dir, dataDir string
	file         string // Empty when the rules are in the main config file.
}

func newACLServer(t *testing.T) *aclServer {
	t.Helper()
	dir := t.TempDir()
	s := &aclServer{t: t, dir: dir, dataDir: t.TempDir(), file: filepath.Join(dir, "acl.yaml")}
	s.edit(storedTestACL)
	return s
}

func (s *aclServer) edit(content string) {
	s.t.Helper()
	testutil.NoError(s.t, os.WriteFile(s.file, []byte(content), 0o600))
}

// run starts the server, calls fn and stops the server.
func (s *aclServer) run(fn func(*LDAPServer)) {
	s.t.Helper()
	cfg := directoryConfig()
	cfg.ACLFile = s.file
	srv := testutil.Must(newOfflineServer(cfg, s.dataDir))(s.t)
	waitFor(s.t, "the server is ready", func() bool { return srv.store.Status().Ready })
	fn(srv)
	testutil.NoError(s.t, srv.discard())
}

// checkRules starts the server and compares the number of its rules.
func (s *aclServer) checkRules(name string, want int) {
	s.t.Helper()
	s.run(func(srv *LDAPServer) { testutil.Equal(s.t, "rules "+name, len(srv.aclManager.GetRules()), want) })
}

func newTestRule() acl.Change {
	return acl.InsertRule(acl.NewACL("dc=example,dc=com", "authenticated", acl.Search), -1)
}

// docs/cluster-design.md, Settings and Access Rules: every restart uses the
// stored rules, and an edit of the file is a change also while the server is
// stopped.
func TestStoredRulesSurviveRestart(t *testing.T) {
	s := newACLServer(t)
	s.checkRules("of the file", 1)
	s.run(func(srv *LDAPServer) { testutil.NoError(t, srv.aclManager.Change(newTestRule())) })
	s.checkRules("after a change", 2)
	s.edit("defaultPolicy: deny\nrules: []\n")
	s.checkRules("after an edit of the stopped server's file", 0)
}

// Rules of the main config file have no file to which the server writes changes.
func TestRulesWithoutFileSurviveRestart(t *testing.T) {
	s := &aclServer{t: t, dataDir: t.TempDir()}
	s.checkRules("of the config", 0)
	s.run(func(srv *LDAPServer) { testutil.NoError(t, srv.aclManager.Change(newTestRule())) })
	s.checkRules("after a change", 1)
}

func TestRulesWithoutWritableFileSurviveRestart(t *testing.T) {
	s := newACLServer(t)
	s.run(func(srv *LDAPServer) {
		testutil.NoError(t, os.Chmod(s.dir, 0o500)) // No new file can take the place of the old one.
		defer func() { testutil.NoError(t, os.Chmod(s.dir, 0o700)) }()
		if err := srv.aclManager.Change(newTestRule()); !errors.Is(err, acl.ErrNotSaved) {
			t.Errorf("Change() = %v, want %v", err, acl.ErrNotSaved)
		}
	})
	testutil.Equal(t, "ACL file", string(testutil.Must(os.ReadFile(s.file))(t)), storedTestACL)
	s.checkRules("after the restart", 2)
}

// The log must not grow with each start. Raft itself needs one entry for each new
// leader.
func TestRestartStoresNothing(t *testing.T) {
	s := newACLServer(t)
	commit := func() (index uint64) {
		s.run(func(srv *LDAPServer) { index = srv.store.Status().Commit })
		return index
	}
	first := commit()
	testutil.Equal(t, "new entries", commit()-first, 1)
}

// makeReadOnly stops the server from replacing its config file.
func (l *liveServer) makeReadOnly(readOnly bool) {
	l.t.Helper()
	mode := os.FileMode(0o700)
	if readOnly {
		mode = 0o500
	}
	testutil.NoError(l.t, os.Chmod(filepath.Dir(l.configFile), mode))
}

func (l *liveServer) patch(section, body string) string {
	l.t.Helper()
	resp, answer := l.send(http.MethodPatch, "/config/"+section, body)
	testutil.Equal(l.t, "status, "+answer, resp.StatusCode, http.StatusOK)
	return answer
}

// A stored setting must reach the part of the server that uses it, also after a
// restart whose config file holds the old value.
func TestStoredSettingsAreAppliedAtStart(t *testing.T) {
	for _, tt := range settingChanges {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			l := startLiveServer(t)
			l.makeReadOnly(true)
			defer l.makeReadOnly(false)
			if answer := l.patch(tt.section, tt.patchIn(filepath.Dir(l.configFile))); !strings.Contains(answer, `"saved":false`) {
				t.Errorf("answer = %s, want that the file is behind", answer)
			}
			l.stop()
			l.start()
			testutil.Equal(t, "applied after the restart", tt.applied(l), true)
		})
	}
}

func TestEditOfStoppedServerIsAChange(t *testing.T) {
	l := startLiveServer(t)
	l.patch("rest", `{"rateLimit":500}`)
	l.patch("logging", `{"level":"warn"}`)
	l.stop()
	l.editFile("rateLimit: 500", "rateLimit: 700")
	l.start()
	testutil.Equal(t, "edited rate limit", l.restServer.GetRateLimit(), 700)
	testutil.Equal(t, "changed level", l.config.Logging.Level, "warn")
}
