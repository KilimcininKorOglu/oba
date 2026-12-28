package rest

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const adminTestSecret = "a-secret-that-no-answer-may-hold"

const adminTestACL = `version: 1
defaultPolicy: deny
rules:
  - target: "dc=example,dc=com"
    subject: "authenticated"
    rights: [read, search]
  - target: "ou=users,dc=example,dc=com"
    subject: "self"
    rights: [write]
    attributes: [mail]
`

const validRuleBody = `{"rule":{"target":"*","subject":"authenticated","rights":["all"]}}`

// adminTest is a server whose access rules and configuration come from files.
type adminTest struct {
	*Server
	t          *testing.T
	aclFile    string
	configFile string
	root       *accessTest
	alice      *accessTest
}

func newAdminTest(t *testing.T) *adminTest {
	t.Helper()
	s, dir := newAccessTestServer(t), t.TempDir()
	a := &adminTest{Server: s, t: t, aclFile: filepath.Join(dir, "acl.yaml"), configFile: filepath.Join(dir, "config.yaml")}
	a.write(a.aclFile, adminTestACL)
	manager := testutil.Must(acl.NewManager(&acl.ManagerConfig{FilePath: a.aclFile}))(t)
	s.backend.SetAccessPolicy(manager)
	s.SetACLManager(manager)

	cfg := config.DefaultConfig()
	cfg.Directory.BaseDN, cfg.Directory.RootDN = "dc=example,dc=com", cookieTestRootDN
	cfg.Directory.RootPassword, cfg.REST.JWTSecret, cfg.REST.InternalSecret = adminTestSecret, adminTestSecret, adminTestSecret
	a.write(a.configFile, cfg.YAML())
	s.SetConfigManager(config.NewConfigManager(cfg, a.configFile))
	a.root, a.alice = requestsOf(t, s, cookieTestRootDN), requestsOf(t, s, bulkTestDN)
	return a
}

func (a *adminTest) write(path, content string) {
	a.t.Helper()
	testutil.NoError(a.t, os.WriteFile(path, []byte(content), 0o600))
}

func (a *adminTest) read(path string) string {
	a.t.Helper()
	return string(testutil.Must(os.ReadFile(path))(a.t))
}

// get returns the answer to a request of the administrator.
func (a *adminTest) get(path string) map[string]any {
	a.t.Helper()
	status, body := a.root.send(http.MethodGet, path, "")
	testutil.Equal(a.t, "status of "+path, status, http.StatusOK)
	var answer map[string]any
	testutil.NoError(a.t, json.Unmarshal([]byte(body), &answer))
	return answer
}

// change sends a request of the administrator that must succeed.
func (a *adminTest) change(method, path, body string) {
	a.t.Helper()
	if status, answer := a.root.send(method, path, body); status/100 != 2 {
		a.t.Fatalf("%s %s = %d %s", method, path, status, answer)
	}
}

// settings holds everything that an administrator can change.
func (a *adminTest) settings() []any {
	a.t.Helper()
	return []any{
		a.get("/api/v1/acl")["defaultPolicy"], a.get("/api/v1/acl/rules"), a.get("/api/v1/config"),
		a.read(a.aclFile), a.read(a.configFile),
	}
}

func (a *adminTest) checkUnchanged(before []any) {
	a.t.Helper()
	if after := a.settings(); !reflect.DeepEqual(before, after) {
		a.t.Errorf("the settings changed from %v to %v", before, after)
	}
}

// canSeeBob tells if a normal user finds another user.
func (a *adminTest) canSeeBob() bool {
	a.t.Helper()
	status, _ := a.alice.send(http.MethodGet, entryPath(accessTestBob), "")
	return status == http.StatusOK
}

// The rules and the configuration decide who may do what, so only the
// administrator may read or change them.
func TestSettingsAreOnlyForAdmins(t *testing.T) {
	a := newAdminTest(t)
	before := a.settings()
	anonymous := &accessTest{t: t, server: a.Server}
	for _, tt := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/v1/acl", ""},
		{http.MethodGet, "/api/v1/acl/rules", ""},
		{http.MethodGet, "/api/v1/acl/rules/0", ""},
		{http.MethodPost, "/api/v1/acl/rules", validRuleBody},
		{http.MethodPut, "/api/v1/acl/rules/0", `{"target":"*","subject":"*","rights":["all"]}`},
		{http.MethodDelete, "/api/v1/acl/rules/0", ""},
		{http.MethodPut, "/api/v1/acl/default", `{"policy":"allow"}`},
		{http.MethodPost, "/api/v1/acl/reload", ""},
		{http.MethodPost, "/api/v1/acl/save", ""},
		{http.MethodPost, "/api/v1/acl/validate", `{}`},
		{http.MethodGet, "/api/v1/config", ""},
		{http.MethodGet, "/api/v1/config/rest", ""},
		{http.MethodPatch, "/api/v1/config/logging", `{"level":"debug"}`},
		{http.MethodPost, "/api/v1/config/reload", ""},
		{http.MethodPost, "/api/v1/config/save", ""},
		{http.MethodPost, "/api/v1/config/validate", `{}`},
		{http.MethodPost, "/api/v1/cluster/repair/uid", `{}`},
		{http.MethodGet, "/api/v1/logs/stats", ""},
		{http.MethodGet, "/api/v1/logs/archives/stats", ""},
		{http.MethodPost, "/api/v1/logs/archive", ""},
	} {
		status, _ := a.alice.send(tt.method, tt.path, tt.body)
		testutil.Equal(t, "user: "+tt.method+" "+tt.path, status, http.StatusForbidden)
		status, _ = anonymous.send(tt.method, tt.path, tt.body)
		testutil.Equal(t, "anonymous: "+tt.method+" "+tt.path, status, http.StatusUnauthorized)
	}
	a.checkUnchanged(before)
}

// The login page needs the base DN before the login, and nothing else.
func TestPublicConfigHoldsOnlyTheBaseDN(t *testing.T) {
	a := newAdminTest(t)
	status, body := (&accessTest{t: t, server: a.Server}).send(http.MethodGet, "/api/v1/config/public", "")
	testutil.Equal(t, "status", status, http.StatusOK)
	testutil.Equal(t, "body", strings.TrimSpace(body), `{"baseDN":"dc=example,dc=com"}`)
}

func TestInvalidRuleChangesAreRefused(t *testing.T) {
	a := newAdminTest(t)
	before := a.settings()
	rule := func(target, subject, scope, right string) string {
		return `{"target":"` + target + `","subject":"` + subject + `","scope":"` + scope + `","rights":["` + right + `"]}`
	}
	const rules = "/api/v1/acl/rules"
	for name, tt := range map[string]struct{ method, path, body string }{
		"add without target":     {http.MethodPost, rules, `{"rule":` + rule("", "*", "", "read") + `}`},
		"add without subject":    {http.MethodPost, rules, `{"rule":` + rule("*", "", "", "read") + `}`},
		"add without rights":     {http.MethodPost, rules, `{"rule":{"target":"*","subject":"*"}}`},
		"add unknown right":      {http.MethodPost, rules, `{"rule":` + rule("*", "*", "", "fly") + `}`},
		"add unknown scope":      {http.MethodPost, rules, `{"rule":` + rule("*", "*", "galaxy", "read") + `}`},
		"add broken JSON":        {http.MethodPost, rules, `{"rule":`},
		"update without target":  {http.MethodPut, rules + "/0", rule("", "*", "", "read")},
		"update unknown right":   {http.MethodPut, rules + "/0", rule("*", "*", "", "fly")},
		"update after the end":   {http.MethodPut, rules + "/2", rule("*", "*", "", "all")},
		"update before start":    {http.MethodPut, rules + "/-1", rule("*", "*", "", "all")},
		"update a word":          {http.MethodPut, rules + "/first", rule("*", "*", "", "all")},
		"delete after the end":   {http.MethodDelete, rules + "/2", ""},
		"delete before start":    {http.MethodDelete, rules + "/-1", ""},
		"delete a word":          {http.MethodDelete, rules + "/first", ""},
		"delete a huge number":   {http.MethodDelete, rules + "/99999999999999999999", ""},
		"unknown default policy": {http.MethodPut, "/api/v1/acl/default", `{"policy":"maybe"}`},
		"empty default policy":   {http.MethodPut, "/api/v1/acl/default", `{}`},
	} {
		status, body := a.root.send(tt.method, tt.path, tt.body)
		if status != http.StatusBadRequest && status != http.StatusNotFound {
			t.Errorf("%s: %d %s, want a refusal", name, status, body)
		}
	}
	a.checkUnchanged(before)
}

// A rule that the administrator changes must decide the next request.
func TestRuleChangesTakeEffect(t *testing.T) {
	a := newAdminTest(t)
	testutil.Equal(t, "alice sees bob at the start", a.canSeeBob(), true)

	hideBob := `{"target":"` + accessTestBob + `","subject":"authenticated","rights":["read","search"],"deny":true}`
	a.change(http.MethodPost, "/api/v1/acl/rules", `{"rule":`+hideBob+`}`)
	testutil.Equal(t, "alice sees bob after a later rule", a.canSeeBob(), true)
	a.change(http.MethodDelete, "/api/v1/acl/rules/2", "")

	a.change(http.MethodPost, "/api/v1/acl/rules", `{"index":0,"rule":`+hideBob+`}`)
	testutil.Equal(t, "alice sees bob after a first rule", a.canSeeBob(), false)
	first := a.get("/api/v1/acl/rules/0")
	testutil.Equal(t, "target of the first rule", first["target"], any(accessTestBob))
	testutil.Equal(t, "default scope", first["scope"], any("subtree"))
	testutil.Equal(t, "rule count", a.get("/api/v1/acl/rules")["count"], any(3.0))

	a.change(http.MethodPut, "/api/v1/acl/rules/0", strings.Replace(hideBob, `"authenticated"`, `"anonymous"`, 1))
	testutil.Equal(t, "alice sees bob after the update", a.canSeeBob(), true)
	a.change(http.MethodPut, "/api/v1/acl/rules/0", hideBob)
	a.change(http.MethodDelete, "/api/v1/acl/rules/0", "")
	testutil.Equal(t, "alice sees bob after the delete", a.canSeeBob(), true)

	a.change(http.MethodDelete, "/api/v1/acl/rules/0", "")
	testutil.Equal(t, "alice sees bob without a rule", a.canSeeBob(), false)
	a.change(http.MethodPut, "/api/v1/acl/default", `{"policy":"allow"}`)
	testutil.Equal(t, "alice sees bob with the policy allow", a.canSeeBob(), true)
}

// saved sends a change of the administrator and tells if it is in the file.
func (a *adminTest) saved(method, path, body string) bool {
	a.t.Helper()
	status, text := a.root.send(method, path, body)
	if status/100 != 2 {
		a.t.Fatalf("%s %s = %d %s", method, path, status, text)
	}
	var answer struct {
		Saved     *bool
		SaveError string
	}
	testutil.NoError(a.t, json.Unmarshal([]byte(text), &answer))
	if answer.Saved == nil || *answer.Saved != (answer.SaveError == "") {
		a.t.Fatalf("%s %s: the answer %s must tell if the change is saved, and why not", method, path, text)
	}
	return *answer.Saved
}

// A change of the rules survives a restart without a further request.
func TestRuleChangesAreInTheFile(t *testing.T) {
	a := newAdminTest(t)
	a.write(a.aclFile, "# Rules of the company\n"+adminTestACL)
	a.change(http.MethodPost, "/api/v1/acl/reload", "")
	const rule = `{"target":"` + accessTestBob + `","subject":"*","scope":"base","rights":["write"],"attributes":["cn"],"deny":true}`
	for _, tt := range []struct{ method, path, body string }{
		{http.MethodPost, "/api/v1/acl/rules", `{"rule":` + rule + `}`},
		{http.MethodPut, "/api/v1/acl/rules/0", rule},
		{http.MethodDelete, "/api/v1/acl/rules/1", ""},
		{http.MethodPut, "/api/v1/acl/default", `{"policy":"allow"}`},
	} {
		testutil.Equal(t, tt.method+" "+tt.path+" is saved", a.saved(tt.method, tt.path, tt.body), true)
		rules, policy := a.get("/api/v1/acl/rules"), a.get("/api/v1/acl")["defaultPolicy"]
		a.change(http.MethodPost, "/api/v1/acl/reload", "")
		if reloaded := a.get("/api/v1/acl/rules"); !reflect.DeepEqual(rules, reloaded) {
			t.Errorf("%s %s: rules in the file = %v, want %v", tt.method, tt.path, reloaded, rules)
		}
		testutil.Equal(t, "policy in the file", a.get("/api/v1/acl")["defaultPolicy"], policy)
	}
	testutil.Equal(t, "the comment stays", strings.HasPrefix(a.read(a.aclFile), "# Rules of the company\n"), true)
}

// A change must not destroy an edit of the file that the server could not load.
func TestRuleChangeKeepsUnloadedFileEdit(t *testing.T) {
	a := newAdminTest(t)
	edit := adminTestACL + "  - target: \"*\"\n    subject: \"*\"\n    rights: [fly]\n"
	a.write(a.aclFile, edit)
	testutil.Equal(t, "saved", a.saved(http.MethodDelete, "/api/v1/acl/rules/1", ""), false)
	testutil.Equal(t, "the file", a.read(a.aclFile), edit)
	testutil.Equal(t, "active rules", a.get("/api/v1/acl/rules")["count"], any(1.0))
}

// Rules of the config file have no file of their own, so the answer says that
// the change ends with the server.
func TestRuleChangeWithoutFileIsNotSaved(t *testing.T) {
	a := newAdminTest(t)
	a.SetACLManager(testutil.Must(acl.NewManager(&acl.ManagerConfig{EmbeddedConfig: acl.NewConfig()}))(t))
	testutil.Equal(t, "saved", a.saved(http.MethodPost, "/api/v1/acl/rules", validRuleBody), false)
	testutil.Equal(t, "active rules", a.get("/api/v1/acl/rules")["count"], any(1.0))
}

func TestBrokenRuleFileIsNotLoaded(t *testing.T) {
	a := newAdminTest(t)
	a.write(a.aclFile, "rules:\n  - target: \"*\"\n    subject: \"*\"\n    rights: [fly]\n")
	before := a.settings()
	status, _ := a.root.send(http.MethodPost, "/api/v1/acl/reload", "")
	testutil.Equal(t, "reload of a broken file", status, http.StatusInternalServerError)
	a.checkUnchanged(before)
}

func TestValidateACLReportsEachBrokenRule(t *testing.T) {
	a := newAdminTest(t)
	before := a.settings()
	validate := func(body string) (bool, string) {
		status, text := a.root.send(http.MethodPost, "/api/v1/acl/validate", body)
		testutil.Equal(t, "status", status, http.StatusOK)
		var answer struct {
			Valid  bool
			Errors []string
		}
		testutil.NoError(t, json.Unmarshal([]byte(text), &answer))
		return answer.Valid, strings.Join(answer.Errors, "\n")
	}

	good := `{"target":"*","subject":"*","rights":["read"]}`
	valid, problems := validate(`{"defaultPolicy":"deny","rules":[` + good + `]}`)
	testutil.Equal(t, "valid rules: "+problems, valid, true)

	for name, body := range map[string]string{
		"rule 1": `{"defaultPolicy":"deny","rules":[` + good + `,{"target":"*","rights":["read"]}]}`,
		"rule 0": `{"defaultPolicy":"deny","rules":[{"target":"*","subject":"*","rights":["fly"]}]}`,
		"policy": `{"defaultPolicy":"maybe","rules":[]}`,
	} {
		valid, problems = validate(body)
		if valid || !strings.Contains(strings.ToLower(problems), name) {
			t.Errorf("%s: valid = %v, errors = %q, want an error about %s", body, valid, problems, name)
		}
	}
	a.checkUnchanged(before)
}

func TestConfigAnswersHoldNoSecret(t *testing.T) {
	a := newAdminTest(t)
	for _, path := range []string{"", "/server", "/logging", "/security", "/rest", "/storage"} {
		status, body := a.root.send(http.MethodGet, "/api/v1/config"+path, "")
		testutil.Equal(t, "status of "+path, status, http.StatusOK)
		if strings.Contains(body, adminTestSecret) {
			t.Errorf("config%s holds a secret: %s", path, body)
		}
	}
	status, _ := a.root.send(http.MethodGet, "/api/v1/config/secrets", "")
	testutil.Equal(t, "unknown section", status, http.StatusNotFound)
}

func TestInvalidConfigChangesAreRefused(t *testing.T) {
	a := newAdminTest(t)
	before := a.settings()
	for _, tt := range []struct{ section, body string }{
		{"logging", `{"level":"loud"}`},
		{"logging", `{"level":null}`},
		{"logging", `{"level":{"a":"b"}}`},
		{"logging", `{"level":`},
		{"server", `{"maxConnections":"many"}`},
		{"server", `{"maxConnections":-1}`},
		{"server", `{"readTimeout":"soon"}`},
		{"server", `{"maxConnections":7,"readTimeout":"-1s"}`},
		{"security.ratelimit", `{"enabled":true,"maxAttempts":0}`},
		{"security.passwordpolicy", `{"enabled":"perhaps"}`},
		{"rest", `{"rateLimit":-5}`},
		{"rest", `{"tokenTTL":"0s"}`},
		{"rest", `{"tokenTTL":"-1h"}`},
		{"directory", `{"rootDN":"` + bulkTestDN + `"}`},
		{"nothing", `{}`},
	} {
		status, body := a.root.send(http.MethodPatch, "/api/v1/config/"+tt.section, tt.body)
		if status != http.StatusBadRequest {
			t.Errorf("%s %s: %d %s, want 400", tt.section, tt.body, status, body)
		}
	}
	a.checkUnchanged(before)
}

func TestConfigIsSavedAndReloaded(t *testing.T) {
	a := newAdminTest(t)
	a.change(http.MethodPatch, "/api/v1/config/logging", `{"level":"warn"}`)
	testutil.Equal(t, "level after the change", a.get("/api/v1/config/logging")["level"], any("warn"))
	a.change(http.MethodPost, "/api/v1/config/save", "")
	saved := testutil.Must(config.LoadConfig(a.configFile))(t)
	testutil.Equal(t, "saved level", saved.Logging.Level, "warn")
	testutil.Equal(t, "saved root DN", saved.Directory.RootDN, cookieTestRootDN)
	testutil.Equal(t, "saved root password", saved.Directory.RootPassword, adminTestSecret)

	saved.Logging.Level = "error"
	a.write(a.configFile, saved.YAML())
	a.change(http.MethodPost, "/api/v1/config/reload", "")
	testutil.Equal(t, "level after the reload", a.get("/api/v1/config/logging")["level"], any("error"))

	saved.Logging.Level = "loud"
	a.write(a.configFile, saved.YAML())
	before := a.settings()
	status, _ := a.root.send(http.MethodPost, "/api/v1/config/reload", "")
	testutil.Equal(t, "reload of an invalid file", status, http.StatusInternalServerError)
	a.checkUnchanged(before)
}

// The answer of GET /config is a valid request. A wrong value in it is not.
func TestValidateConfigReportsInvalidValues(t *testing.T) {
	a := newAdminTest(t)
	before := a.settings()
	_, current := a.root.send(http.MethodGet, "/api/v1/config", "")
	validate := func(body string) bool {
		status, text := a.root.send(http.MethodPost, "/api/v1/config/validate", body)
		testutil.Equal(t, "status", status, http.StatusOK)
		var answer struct {
			Valid  bool
			Errors []string
		}
		testutil.NoError(t, json.Unmarshal([]byte(text), &answer))
		testutil.Equal(t, "an invalid config has errors: "+text, answer.Valid, len(answer.Errors) == 0)
		return answer.Valid
	}

	testutil.Equal(t, "the current config is valid", validate(current), true)
	for _, change := range [][2]string{
		{`"level":"info"`, `"level":"loud"`},
		{`"maxConnections":10000`, `"maxConnections":-1`},
		{`"readTimeout":"30s"`, `"readTimeout":"soon"`},
		{`"pageSize":4096`, `"pageSize":1000`},
		{`"tokenTTL":"24h0m0s"`, `"tokenTTL":"later"`},
		{`"baseDN":"dc=example,dc=com"`, `"baseDN":"example"`},
	} {
		body := strings.Replace(current, change[0], change[1], 1)
		if body == current {
			t.Fatalf("the config does not hold %s: %s", change[0], current)
		}
		testutil.Equal(t, change[1]+" is valid", validate(body), false)
	}
	a.checkUnchanged(before)
}
