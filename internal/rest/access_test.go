package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

const (
	accessTestBob    = "uid=bob,ou=users,dc=example,dc=com"
	accessTestCarol  = "uid=carol,ou=users,dc=example,dc=com"
	accessTestSecret = "User-secret-1"
)

// accessTest sends requests of one user through the whole middleware stack.
type accessTest struct {
	t      *testing.T
	server *Server
	token  string
}

// newAccessTestServer returns a server with the users alice and bob and with the
// rules 1 to 3 of acl.example.yaml.
func newAccessTestServer(t *testing.T) *Server {
	t.Helper()
	h := newBulkTestHandlers(t)
	addTestEntry(t, h, accessTestBob, map[string][]string{
		"objectclass": {"inetOrgPerson"}, "uid": {"bob"}, "cn": {"Bob"}, "sn": {"Smith"},
		"userpassword": {accessTestSecret},
	})

	rules := acl.NewConfig()
	rules.Rules = []*acl.ACL{
		acl.NewACL("dc=example,dc=com", "authenticated", acl.Read|acl.Search),
		acl.NewACL("ou=users,dc=example,dc=com", "self", acl.Read|acl.Write).WithAttributes("userPassword", "mail"),
	}
	manager := testutil.Must(acl.NewManager(&acl.ManagerConfig{EmbeddedConfig: rules}))(t)
	h.auth.backend.SetAccessPolicy(manager)

	s := NewServer(&ServerConfig{
		TokenKey: FixedTokenKey("access-test-jwt-secret-of-sufficient-length"), TokenTTL: time.Hour,
		AdminDNs: []string{cookieTestRootDN},
	}, h.auth.backend, logging.NewNop())
	t.Cleanup(s.handlers.StopAudit)
	return s
}

func requestsOf(t *testing.T, s *Server, dn string) *accessTest {
	t.Helper()
	return &accessTest{t: t, server: s, token: testutil.Must(s.auth.generateToken(dn))(t)}
}

// send returns the status and the body of the answer.
func (a *accessTest) send(method, path, body string) (int, string) {
	a.t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if a.token != "" {
		r.Header.Set("Authorization", "Bearer "+a.token)
	}
	rec := httptest.NewRecorder()
	a.server.router.ServeHTTP(rec, r)
	return rec.Code, rec.Body.String()
}

func entryPath(dn string) string { return "/api/v1/entries/" + url.PathEscape(dn) }

func replaceBody(attribute, value string) string {
	return `{"changes":[{"operation":"replace","attribute":"` + attribute + `","values":["` + value + `"]}]}`
}

const carolBody = `"dn":"` + accessTestCarol + `","attributes":{"objectClass":["inetOrgPerson"],
	"uid":["carol"],"cn":["Carol"],"sn":["Smith"],"userPassword":["` + accessTestSecret + `"]}`

// Every write endpoint must obey the rules that LDAP obeys.
func TestUserCannotChangeOtherEntries(t *testing.T) {
	s := newAccessTestServer(t)
	alice := requestsOf(t, s, bulkTestDN)
	for _, tt := range []struct{ name, method, path, body string }{
		{"add", http.MethodPost, "/api/v1/entries", "{" + carolBody + "}"},
		{"cn", http.MethodPatch, entryPath(accessTestBob), replaceBody("cn", "Mallory")},
		{"password", http.MethodPatch, entryPath(accessTestBob), replaceBody("userPassword", "Mallory-1")},
		{"delete", http.MethodDelete, entryPath(accessTestBob), ""},
		{"move", http.MethodPost, entryPath(accessTestBob) + "/move", `{"newRDN":"uid=robert","deleteOldRDN":true}`},
		{"disable", http.MethodPost, entryPath(accessTestBob) + "/disable", ""},
		{"enable", http.MethodPost, entryPath(accessTestBob) + "/enable", ""},
		{"unlock", http.MethodPost, entryPath(accessTestBob) + "/unlock", ""},
		{"own cn", http.MethodPatch, entryPath(bulkTestDN), replaceBody("cn", "Mallory")},
		{"missing entry", http.MethodDelete, entryPath(accessTestCarol), ""},
		{"compare", http.MethodPost, "/api/v1/compare", `{"dn":"` + accessTestBob + `","attribute":"cn","value":"Bob"}`},
	} {
		t.Run(tt.name, func(t *testing.T) {
			status, body := alice.send(tt.method, tt.path, tt.body)
			testutil.Equal(t, "status", status, http.StatusForbidden)
			var answer ErrorResponse
			testutil.NoError(t, json.Unmarshal([]byte(body), &answer))
			testutil.Equal(t, "error", answer.Error, "insufficient_access")
		})
	}

	status, body := alice.send(http.MethodPost, "/api/v1/bulk", `{"operations":[
		{"operation":"add",`+carolBody+`},
		{"operation":"modify","dn":"`+accessTestBob+`",`+strings.TrimPrefix(replaceBody("cn", "Mallory"), "{")+`,
		{"operation":"delete","dn":"`+accessTestBob+`"}]}`)
	testutil.Equal(t, "bulk status", status, http.StatusBadRequest)
	testutil.Equal(t, "refused bulk operations", strings.Count(body, `"resultCode":50`), 3)

	root := s.handlers.backend.As(cookieTestRootDN)
	bob := testutil.Must(root.Get(accessTestBob))(t)
	testutil.Equal(t, "cn of bob", bob.GetFirstAttribute("cn"), "Bob")
	testutil.Equal(t, "bob is disabled", bob.HasAttribute("obaDisabled"), false)
	testutil.Equal(t, "cn of alice", testutil.Must(root.Get(bulkTestDN))(t).GetFirstAttribute("cn"), "Alice")
	if _, err := root.Get(accessTestCarol); err == nil {
		t.Error("carol was added")
	}
	testutil.NoError(t, s.auth.backend.Bind(accessTestBob, accessTestSecret))
}

func TestUserChangesOwnAllowedAttributes(t *testing.T) {
	s := newAccessTestServer(t)
	alice := requestsOf(t, s, bulkTestDN)
	status, _ := alice.send(http.MethodPatch, entryPath(bulkTestDN), replaceBody("mail", "alice@example.com"))
	testutil.Equal(t, "status", status, http.StatusOK)
	status, body := alice.send(http.MethodPatch, entryPath(bulkTestDN), replaceBody("userPassword", accessTestSecret))
	testutil.Equal(t, "status", status, http.StatusOK)
	if strings.Contains(strings.ToLower(body), "userpassword") {
		t.Errorf("the answer shows the password: %s", body)
	}
	testutil.NoError(t, s.auth.backend.Bind(bulkTestDN, accessTestSecret))
	own := testutil.Must(s.handlers.backend.As(cookieTestRootDN).Get(bulkTestDN))(t)
	testutil.Equal(t, "mail", own.GetFirstAttribute("mail"), "alice@example.com")
}

// No endpoint returns a password, not even to the administrator.
func TestAnswersHoldNoPassword(t *testing.T) {
	s := newAccessTestServer(t)
	base := "baseDN=" + url.QueryEscape("dc=example,dc=com")
	for _, dn := range []string{cookieTestRootDN, bulkTestDN} {
		user := requestsOf(t, s, dn)
		for _, path := range []string{
			entryPath(accessTestBob),
			"/api/v1/search?" + base,
			"/api/v1/search?attributes=userPassword&" + base,
			"/api/v1/search/stream?" + base,
		} {
			status, body := user.send(http.MethodGet, path, "")
			testutil.Equal(t, "status of "+path, status, http.StatusOK)
			if strings.Contains(strings.ToLower(body), "userpassword") || !strings.Contains(body, accessTestBob) {
				t.Errorf("%s for %s: want bob without a password, got %s", path, dn, body)
			}
		}
	}

	root := requestsOf(t, s, cookieTestRootDN)
	status, body := root.send(http.MethodPost, "/api/v1/entries", "{"+carolBody+"}")
	testutil.Equal(t, "add", status, http.StatusCreated)
	if strings.Contains(strings.ToLower(body), "userpassword") || !strings.Contains(body, "Carol") {
		t.Errorf("answer to the add = %s, want carol without a password", body)
	}
	status, body = root.send(http.MethodPost, "/api/v1/compare",
		`{"dn":"`+accessTestBob+`","attribute":"userPassword","value":"`+accessTestSecret+`"}`)
	testutil.Equal(t, "compare", status, http.StatusOK)
	testutil.Equal(t, "compare", strings.TrimSpace(body), `{"match":true}`)
}

// An entry that the user may not find looks like a missing entry.
func TestHiddenEntriesLookMissing(t *testing.T) {
	s := newAccessTestServer(t)
	s.auth.backend.SetAccessPolicy(testutil.Must(acl.NewManager(nil))(t))
	alice := requestsOf(t, s, bulkTestDN)
	for _, dn := range []string{accessTestBob, accessTestCarol} {
		status, _ := alice.send(http.MethodGet, entryPath(dn), "")
		testutil.Equal(t, "status for "+dn, status, http.StatusNotFound)
	}
	for _, scope := range []string{"base", "one", "sub"} {
		_, body := alice.send(http.MethodGet, "/api/v1/search?scope="+scope+"&baseDN="+url.QueryEscape("ou=users,dc=example,dc=com"), "")
		var found SearchResponse
		testutil.NoError(t, json.Unmarshal([]byte(body), &found))
		testutil.Equal(t, "entries in scope "+scope, found.TotalCount, 0)
	}
}
