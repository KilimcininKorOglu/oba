package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	oldOrigin = "https://old.example.com"
	newOrigin = "https://new.example.com"
)

// liveServer is a running server that was started with a config file.
type liveServer struct {
	*LDAPServer
	t          *testing.T
	configFile string
	logLevel   string
	stopped    chan error
	tlsAddress string
	certs      [2][]byte // The first certificate is in use at the start.
	client     *http.Client
	users      int
}

// startLiveServer starts a server in the way of the serve command.
func startLiveServer(t *testing.T) *liveServer {
	t.Helper()
	return startLiveServerWith(t, "")
}

// startLiveServerWith starts a server with the --log-level flag.
func startLiveServerWith(t *testing.T, logLevel string) *liveServer {
	t.Helper()
	dir := t.TempDir()
	l := &liveServer{t: t, configFile: filepath.Join(dir, "config.yaml"), tlsAddress: freeAddr(t), client: &http.Client{Timeout: 10 * time.Second}}
	for i := range l.certs {
		certPEM, keyPEM := generateValidTestCert(t)
		block, _ := pem.Decode(certPEM)
		l.certs[i] = block.Bytes
		testutil.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("cert%d.pem", i)), certPEM, 0o600))
		testutil.NoError(t, os.WriteFile(filepath.Join(dir, fmt.Sprintf("key%d.pem", i)), keyPEM, 0o600))
	}
	testutil.NoError(t, os.WriteFile(l.configFile, fmt.Appendf(nil, `server:
  address: %q
  tlsAddress: %q
  tlsCert: "%[3]s/cert0.pem"
  tlsKey: "%[3]s/key0.pem"
  maxConnections: 100
directory:
  baseDN: "dc=example,dc=com"
  rootDN: %[4]q
  rootPassword: %[5]q
storage:
  dataDir: "%[3]s/data"
logging:
  level: "error"
security:
  allowPlaintextBind: true
  rateLimit:
    enabled: false
    maxAttempts: 5
    lockoutDuration: 15m
  passwordPolicy:
    enabled: false
    minLength: 10
rest:
  enabled: true
  address: %[6]q
  jwtSecret: "live-config-test-secret-of-sufficient-length"
  tokenTTL: 24h
  rateLimit: 1000
  corsOrigins: [%[7]q]
`, freeAddr(t), l.tlsAddress, dir, rootDN, rootPW, freeAddr(t), oldOrigin), 0o600))

	l.logLevel = logLevel
	l.start()
	t.Cleanup(l.stop)
	return l
}

func (l *liveServer) start() {
	l.t.Helper()
	opts := &serveOptions{configFile: l.configFile, logLevel: l.logLevel}
	srv := testutil.Must(newServer(testutil.Must(opts.loadConfig())(l.t), opts.configFile, opts.loadConfig))(l.t)
	l.LDAPServer, l.stopped = srv, make(chan error, 1)
	go func() { l.stopped <- srv.Start() }()
	waitFor(l.t, "the REST API answers", func() bool {
		resp, err := l.client.Get(l.url("/health"))
		return err == nil && resp.Body.Close() == nil
	})
}

func (l *liveServer) stop() {
	l.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	testutil.NoError(l.t, l.Stop(ctx))
	testutil.NoError(l.t, <-l.stopped)
}

func (l *liveServer) url(path string) string {
	return "http://" + l.config.REST.Address + "/api/v1" + path
}

// send sends a request of the administrator and returns the answer and its body.
func (l *liveServer) send(method, path, body string, header ...string) (*http.Response, string) {
	l.t.Helper()
	req := testutil.Must(http.NewRequest(method, l.url(path), strings.NewReader(body)))(l.t)
	req.SetBasicAuth(rootDN, rootPW)
	for i := 0; i < len(header); i += 2 {
		req.Header.Set(header[i], header[i+1])
	}
	resp := testutil.Must(l.client.Do(req))(l.t)
	defer testutil.Close(l.t, resp.Body)
	return resp, string(testutil.Must(io.ReadAll(resp.Body))(l.t))
}

func (l *liveServer) login(dn, password string) *http.Response {
	l.t.Helper()
	body := testutil.Must(json.Marshal(map[string]string{"dn": dn, "password": password}))(l.t)
	resp, _ := l.send(http.MethodPost, "/auth/bind", string(body))
	return resp
}

// changesOwnPassword tells if a user can set the password. The policy does not
// bind the administrator.
func (l *liveServer) changesOwnPassword(password string) bool {
	l.t.Helper()
	dn, added := l.addUser(userSecret)
	testutil.Equal(l.t, "user added", added, true)
	rule := `{"index":0,"rule":{"target":"` + dn + `","subject":"self","rights":["read","write"]}}`
	resp, body := l.send(http.MethodPost, "/acl/rules", rule)
	testutil.Equal(l.t, "rule added: "+body, resp.StatusCode, http.StatusCreated)

	req := testutil.Must(http.NewRequest(http.MethodPatch, l.url("/entries/"+url.PathEscape(dn)),
		strings.NewReader(`{"changes":[{"operation":"replace","attribute":"userPassword","values":["`+password+`"]}]}`)))(l.t)
	req.SetBasicAuth(dn, userSecret)
	resp = testutil.Must(l.client.Do(req))(l.t)
	testutil.NoError(l.t, resp.Body.Close())
	return resp.StatusCode == http.StatusOK
}

// addUser adds a new user and tells if the server accepts the entry.
func (l *liveServer) addUser(password string) (string, bool) {
	l.t.Helper()
	l.users++
	uid := fmt.Sprintf("user%d", l.users)
	dn := "uid=" + uid + "," + usersDN
	resp, _ := l.send(http.MethodPost, "/entries", `{"dn":"`+dn+`","attributes":{"objectClass":["inetOrgPerson"],"uid":["`+
		uid+`"],"cn":["`+uid+`"],"sn":["`+uid+`"],"userPassword":["`+password+`"]}}`)
	return dn, resp.StatusCode == http.StatusCreated
}

// editFile replaces a line of the config file, as an administrator does.
func (l *liveServer) editFile(oldText, newText string) {
	l.t.Helper()
	before := string(testutil.Must(os.ReadFile(l.configFile))(l.t))
	after := strings.Replace(before, oldText, newText, 1)
	if before == after {
		l.t.Fatalf("the config file does not hold %q", oldText)
	}
	testutil.NoError(l.t, os.WriteFile(l.configFile, []byte(after), 0o600))
}

func (l *liveServer) allowedOrigin(origin string) bool {
	l.t.Helper()
	resp, _ := l.send(http.MethodGet, "/health", "", "Origin", origin)
	return resp.Header.Get("Access-Control-Allow-Origin") == origin
}

func (l *liveServer) limitsRequests() bool {
	l.t.Helper()
	for range 20 {
		if resp, _ := l.send(http.MethodGet, "/health", ""); resp.StatusCode == http.StatusTooManyRequests {
			return true
		}
	}
	return false
}

// locksAccounts tells if a user cannot log in after two wrong passwords.
func (l *liveServer) locksAccounts() bool {
	l.t.Helper()
	dn, added := l.addUser(userSecret)
	testutil.Equal(l.t, "user added", added, true)
	for range 2 {
		testutil.Equal(l.t, "login with a wrong password", l.login(dn, "wrong").StatusCode, http.StatusUnauthorized)
	}
	return l.login(dn, userSecret).StatusCode != http.StatusOK
}

func (l *liveServer) servesCert(cert []byte) bool {
	l.t.Helper()
	conn := testutil.Must(tls.Dial("tcp", l.tlsAddress, &tls.Config{InsecureSkipVerify: true}))(l.t) // The test compares the certificate.
	defer testutil.Close(l.t, conn)
	return bytes.Equal(conn.ConnectionState().PeerCertificates[0].Raw, cert)
}

// settingChange is a setting that can change while the server runs. A %s stands
// for the directory of the config file.
type settingChange struct {
	name             string
	section, patch   string
	oldText, newText string
	applied          func(*liveServer) bool
}

func (c settingChange) patchIn(dir string) string { return strings.ReplaceAll(c.patch, "%s", dir) }

var settingChanges = []settingChange{
	{
		"log level", "logging", `{"level":"warn"}`, `level: "error"`, `level: "warn"`,
		func(l *liveServer) bool { return l.logger.GetLevel() == logging.LevelWarn },
	},
	{
		"CORS origins", "rest", `{"corsOrigins":["` + newOrigin + `"]}`, oldOrigin, newOrigin,
		func(l *liveServer) bool { return l.allowedOrigin(newOrigin) && !l.allowedOrigin(oldOrigin) },
	},
	{
		"REST rate limit", "rest", `{"rateLimit":3}`, "rateLimit: 1000", "rateLimit: 3",
		(*liveServer).limitsRequests,
	},
	{
		"token TTL", "rest", `{"tokenTTL":"1h"}`, "tokenTTL: 24h", "tokenTTL: 1h",
		func(l *liveServer) bool { return l.login(rootDN, rootPW).Cookies()[0].MaxAge == 3600 },
	},
	{
		"account lockout", "security.ratelimit", `{"enabled":true,"maxAttempts":2}`,
		"enabled: false\n    maxAttempts: 5", "enabled: true\n    maxAttempts: 2",
		(*liveServer).locksAccounts,
	},
	{
		"password policy", "security.passwordpolicy", `{"enabled":true}`,
		"enabled: false\n    minLength", "enabled: true\n    minLength",
		func(l *liveServer) bool { return !l.changesOwnPassword("Short-1") },
	},
	{
		"TLS certificate", "server", `{"tlsCert":"%s/cert1.pem","tlsKey":"%s/key1.pem"}`,
		"cert0.pem\"\n  tlsKey: \"%s/key0.pem", "cert1.pem\"\n  tlsKey: \"%s/key1.pem",
		func(l *liveServer) bool { return l.servesCert(l.certs[1]) && !l.servesCert(l.certs[0]) },
	},
}

// docs/operations.md promises that these settings change without a restart,
// through the config file and through the REST API.
func TestSettingsChangeWithoutRestart(t *testing.T) {
	for _, tt := range settingChanges {
		for _, source := range []string{"REST API", "config file"} {
			t.Run(tt.name+" by "+source, func(t *testing.T) {
				t.Parallel()
				l := startLiveServer(t)
				testutil.Equal(t, "applied before the change", tt.applied(l), false)
				dir := filepath.Dir(l.configFile)
				if source == "REST API" {
					l.patch(tt.section, tt.patchIn(dir))
				} else {
					l.editFile(strings.ReplaceAll(tt.oldText, "%s", dir), strings.ReplaceAll(tt.newText, "%s", dir))
				}
				waitFor(t, "the change takes effect", func() bool { return tt.applied(l) })
			})
		}
	}
}

// The API must show the configuration that the server uses, and a save must not
// write back the values from before an edit of the file.
func TestAPIKnowsFileChanges(t *testing.T) {
	l := startLiveServer(t)
	l.editFile(`level: "error"`, `level: "warn"`)
	waitFor(t, "the change takes effect", func() bool { return l.logger.GetLevel() == logging.LevelWarn })

	_, body := l.send(http.MethodGet, "/config/logging", "")
	if !strings.Contains(body, `"level":"warn"`) {
		t.Errorf("the API shows %s, want the level warn", body)
	}
	resp, body := l.send(http.MethodPost, "/config/save", "")
	testutil.Equal(t, "save: "+body, resp.StatusCode, http.StatusOK)
	saved := testutil.Must((&serveOptions{configFile: l.configFile}).loadConfig())(t)
	testutil.Equal(t, "saved level", saved.Logging.Level, "warn")
}

// A change through the API is in the file at once, so a restart keeps it.
func TestAPIChangeIsInTheFile(t *testing.T) {
	l := startLiveServer(t)
	resp, body := l.send(http.MethodPatch, "/config/rest", `{"rateLimit":500}`)
	testutil.Equal(t, "status, "+body, resp.StatusCode, http.StatusOK)
	if !strings.Contains(body, `"saved":true`) {
		t.Errorf("answer = %s, want saved", body)
	}
	saved := testutil.Must((&serveOptions{configFile: l.configFile}).loadConfig())(t)
	testutil.Equal(t, "saved rate limit", saved.REST.RateLimit, 500)
}

// A flag overrides the config file, also when the file is read again.
func TestFlagStaysAfterFileEdit(t *testing.T) {
	l := startLiveServerWith(t, "warn")
	l.editFile(`level: "error"`, `level: "debug"`)
	l.editFile("tokenTTL: 24h", "tokenTTL: 1h")
	waitFor(t, "the change takes effect", func() bool { return l.restServer.GetTokenTTL() == time.Hour })
	testutil.Equal(t, "log level", l.logger.GetLevel(), logging.LevelWarn)
}

// The last of several quick changes must win.
func TestLastConfigChangeWins(t *testing.T) {
	l := startLiveServer(t)
	for range 20 {
		for _, level := range []string{"debug", "error"} {
			resp, body := l.send(http.MethodPatch, "/config/logging", `{"level":"`+level+`"}`)
			testutil.Equal(t, "status, "+body, resp.StatusCode, http.StatusOK)
		}
		testutil.Equal(t, "level when the API has answered", l.logger.GetLevel(), logging.LevelError)
	}
}

// A user who the administrator hides with a new rule is hidden for LDAP too.
func TestRuleFromAPIAppliesToLDAP(t *testing.T) {
	l := startLiveServer(t)
	alice, _ := l.addUser(userSecret)
	bob, _ := l.addUser(userSecret)
	addRule := func(rule string) {
		resp, body := l.send(http.MethodPost, "/acl/rules", `{"index":0,"rule":`+rule+`}`)
		testutil.Equal(t, "status, "+body, resp.StatusCode, http.StatusCreated)
	}
	seesBob := func() bool {
		entries, _ := connectAs(t, l.LDAPServer, alice, userSecret).search(searchOptions{})
		_, found := entries[bob]
		return found
	}

	testutil.Equal(t, "bob is visible without a rule", seesBob(), false)
	addRule(`{"target":"dc=example,dc=com","subject":"authenticated","rights":["read","search"]}`)
	testutil.Equal(t, "bob is visible with a rule", seesBob(), true)
	addRule(`{"target":"` + bob + `","subject":"*","rights":["read","search"],"deny":true}`)
	testutil.Equal(t, "bob is visible with a deny rule", seesBob(), false)
	resp, _ := l.send(http.MethodGet, "/entries/"+url.PathEscape(bob), "")
	testutil.Equal(t, "the administrator still sees bob", resp.StatusCode, http.StatusOK)
}
