package rest

import (
	"encoding/csv"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/acl"
	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// decode sends a request that must succeed and returns its JSON answer.
func (a *accessTest) decode(method, path, body string) map[string]any {
	a.t.Helper()
	status, text := a.send(method, path, body)
	testutil.Equal(a.t, method+" "+path+" "+text, status/100, 2)
	var answer map[string]any
	testutil.NoError(a.t, json.Unmarshal([]byte(text), &answer))
	return answer
}

func loginBody(dn, password string) string {
	return `{"dn":"` + dn + `","password":"` + password + `"}`
}

// A browser sends an OPTIONS request without a token before it changes
// something from another origin. Without a good answer it never sends the change.
func TestPreflightIsAnswered(t *testing.T) {
	s := newAccessTestServer(t)
	s.SetCORSOrigins([]string{"https://app.example.com"})
	for _, tt := range []struct {
		path, origin string
		status       int
		allowed      string
	}{
		{"/api/v1/config/logging", "https://app.example.com", http.StatusNoContent, "https://app.example.com"},
		{entryPath(accessTestBob), "https://app.example.com", http.StatusNoContent, "https://app.example.com"},
		{"/api/v1/config/logging", "https://evil.example.com", http.StatusNoContent, ""},
		{"/api/v1/no-such-path", "https://app.example.com", http.StatusNotFound, "https://app.example.com"},
	} {
		r := httptest.NewRequest(http.MethodOptions, tt.path, nil)
		r.Header.Set("Origin", tt.origin)
		r.Header.Set("Access-Control-Request-Method", http.MethodPatch)
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, r)
		testutil.Equal(t, tt.path+" for "+tt.origin, rec.Code, tt.status)
		testutil.Equal(t, "allowed origin of "+tt.path, rec.Header().Get("Access-Control-Allow-Origin"), tt.allowed)
		methods := strings.Split(rec.Header().Get("Access-Control-Allow-Methods"), ", ")
		testutil.Equal(t, "PATCH is allowed on "+tt.path, slices.Contains(methods, http.MethodPatch), tt.allowed != "")
	}
}

func TestStatsCountWhatHappened(t *testing.T) {
	s := newAccessTestServer(t)
	root, anonymous := requestsOf(t, s, cookieTestRootDN), &accessTest{t: t, server: s}
	section := func(stats map[string]any, name string) map[string]any {
		values, ok := stats[name].(map[string]any)
		testutil.Equal(t, "stats hold "+name, ok, true)
		return values
	}
	before := root.decode(http.MethodGet, "/api/v1/stats", "")

	root.decode(http.MethodPost, "/api/v1/entries", "{"+carolBody+"}")
	root.decode(http.MethodPatch, entryPath(accessTestCarol), replaceBody("cn", "Carol Smith"))
	root.decode(http.MethodGet, "/api/v1/search?baseDN=dc%3Dexample%2Cdc%3Dcom", "")
	root.decode(http.MethodPost, "/api/v1/compare", `{"dn":"`+accessTestBob+`","attribute":"cn","value":"Bob"}`)
	root.decode(http.MethodPost, entryPath(accessTestCarol)+"/disable", "")
	status, _ := anonymous.send(http.MethodPost, "/api/v1/auth/bind", loginBody(accessTestBob, "wrong"))
	testutil.Equal(t, "wrong password", status, http.StatusUnauthorized)

	after := root.decode(http.MethodGet, "/api/v1/stats", "")
	for _, tt := range []struct {
		section, field string
		grows          float64
	}{
		{"operations", "adds", 1},
		{"operations", "searches", 1},
		{"operations", "compares", 1},
		{"operations", "deletes", 0},
		{"storage", "entryCount", 1},
		{"security", "disabledAccounts", 1},
		{"security", "failedLogins24h", 1},
		{"security", "lockedAccounts", 0},
	} {
		old, okOld := section(before, tt.section)[tt.field].(float64)
		now, okNow := section(after, tt.section)[tt.field].(float64)
		testutil.Equal(t, tt.field+" is a number", okOld && okNow, true)
		testutil.Equal(t, tt.section+"."+tt.field+" grows by", now-old, tt.grows)
	}

	status, _ = anonymous.send(http.MethodGet, "/api/v1/stats", "")
	testutil.Equal(t, "stats without a login", status, http.StatusUnauthorized)
}

func TestLockStatusFollowsTheLockout(t *testing.T) {
	s := newAccessTestServer(t)
	s.backend.SetRateLimitConfig(true, 2, time.Hour)
	root, anonymous := requestsOf(t, s, cookieTestRootDN), &accessTest{t: t, server: s}
	locked := func() any { return root.decode(http.MethodGet, entryPath(accessTestBob)+"/lock-status", "")["locked"] }
	login := func(password string) int {
		status, _ := anonymous.send(http.MethodPost, "/api/v1/auth/bind", loginBody(accessTestBob, password))
		return status
	}

	testutil.Equal(t, "locked at the start", locked(), any(false))
	login("wrong")
	testutil.Equal(t, "locked after one wrong password", locked(), any(false))
	login("wrong")
	testutil.Equal(t, "locked after two wrong passwords", locked(), any(true))
	if status := login(accessTestSecret); status == http.StatusOK {
		t.Error("a locked account can log in")
	}
	root.decode(http.MethodPost, entryPath(accessTestBob)+"/unlock", "")
	testutil.Equal(t, "locked after the unlock", locked(), any(false))
	testutil.Equal(t, "login after the unlock", login(accessTestSecret), http.StatusOK)

	status, _ := anonymous.send(http.MethodGet, entryPath(accessTestBob)+"/lock-status", "")
	testutil.Equal(t, "lock status without a login", status, http.StatusUnauthorized)
}

// Each account follows the rules of its own request, so one that the caller may not
// read tells nothing about itself and does not stop the others.
func TestLockStatusOfManyAccounts(t *testing.T) {
	const path = "/api/v1/lock-status"
	s := newAccessTestServer(t)
	s.backend.SetRateLimitConfig(true, 1, time.Hour)
	root, bob, anonymous := requestsOf(t, s, cookieTestRootDN), requestsOf(t, s, accessTestBob), &accessTest{t: t, server: s}
	anonymous.send(http.MethodPost, "/api/v1/auth/bind", loginBody(accessTestBob, "wrong"))
	rules := acl.NewConfig()
	rules.Rules = []*acl.ACL{acl.NewACL("ou=users,dc=example,dc=com", "self", acl.Read)}
	s.backend.SetAccessPolicy(testutil.Must(acl.NewManager(&acl.ManagerConfig{EmbeddedConfig: rules}))(t))

	missing := "uid=none,ou=users,dc=example,dc=com"
	body := string(testutil.Must(json.Marshal(map[string][]string{"dns": {accessTestBob, bulkTestDN, "x", missing}}))(t))
	for name, tt := range map[string]struct {
		client *accessTest
		want   []AccountLock
	}{
		"administrator": {root, []AccountLock{{DN: accessTestBob, Locked: true}, {DN: bulkTestDN}, {DN: "x", Error: "invalid_dn"}, {DN: missing}}},
		"user": {bob, []AccountLock{{DN: accessTestBob, Locked: true}, {DN: bulkTestDN, Error: "insufficient_access"},
			{DN: "x", Error: "invalid_dn"}, {DN: missing, Error: "insufficient_access"}}},
	} {
		status, answer := tt.client.send(http.MethodPost, path, body)
		testutil.Equal(t, name+": status", status, http.StatusOK)
		var got struct{ Accounts []AccountLock }
		testutil.NoError(t, json.Unmarshal([]byte(answer), &got))
		if !slices.Equal(got.Accounts, tt.want) {
			t.Errorf("%s: accounts = %+v, want %+v", name, got.Accounts, tt.want)
		}
	}

	many := string(testutil.Must(json.Marshal(map[string][]string{"dns": make([]string, 1001)}))(t))
	for _, wrong := range []string{"{}", `{"dns":"x"}`, many} {
		status, _ := root.send(http.MethodPost, path, wrong)
		testutil.Equal(t, "status of a wrong request", status, http.StatusBadRequest)
	}
	status, _ := anonymous.send(http.MethodPost, path, body)
	testutil.Equal(t, "status without a login", status, http.StatusUnauthorized)
}

// The panel shows the owner of the session, and only the server can read the cookie.
func TestWhoAmIReadsTheSession(t *testing.T) {
	s := newAccessTestServer(t)
	const path = "/api/v1/auth/whoami"
	testutil.Equal(t, "owner", requestsOf(t, s, accessTestBob).decode(http.MethodGet, path, "")["dn"], any(accessTestBob))

	token := requestsOf(t, s, accessTestBob).token
	for value, want := range map[string]int{token: http.StatusOK, token + "x": http.StatusUnauthorized, "": http.StatusUnauthorized} {
		r := httptest.NewRequest(http.MethodGet, path, nil)
		r.AddCookie(&http.Cookie{Name: "oba_token", Value: value})
		rec := httptest.NewRecorder()
		s.router.ServeHTTP(rec, r)
		testutil.Equal(t, "status with a cookie", rec.Code, want)
	}
}

// newLogServer returns a server with a log store and what its administrator
// sends. The two entries hold the characters that have a meaning in CSV.
func newLogServer(t *testing.T) (*accessTest, *logging.LogStore) {
	t.Helper()
	s := newAccessTestServer(t)
	store := testutil.Must(logging.NewLogStore(logging.LogStoreConfig{
		Enabled: true, DBPath: t.TempDir(), MaxEntries: 100, ArchiveDir: t.TempDir(), Compress: true,
	}))(t)
	t.Cleanup(func() { testutil.Close(t, store) })
	logger := logging.New(logging.Config{Level: "error", Format: "json", Output: "stderr"})
	logger.SetStore(store)
	s.handlers.SetLogger(logger)
	testutil.NoError(t, store.Write("error", hostileMessage, "ldap", "bob", "r-1", nil))
	testutil.NoError(t, store.Write("info", "plain", "rest", "", "r-2", nil))
	return requestsOf(t, s, cookieTestRootDN), store
}

const hostileMessage = "a \"quoted\", split\nmessage"

func TestLogExportFormats(t *testing.T) {
	root, _ := newLogServer(t)
	for format, contentType := range map[string]string{
		"json": "application/json", "csv": "text/csv", "jsonl": "application/x-ndjson",
	} {
		t.Run(format, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/api/v1/logs/export?level=error&format="+format, nil)
			r.Header.Set("Authorization", "Bearer "+root.token)
			rec := httptest.NewRecorder()
			root.server.router.ServeHTTP(rec, r)
			testutil.Equal(t, "status", rec.Code, http.StatusOK)
			testutil.Equal(t, "content type", rec.Header().Get("Content-Type"), contentType)
			testutil.Equal(t, "messages", strings.Join(exportedMessages(t, format, rec.Body.String()), "|"), hostileMessage)
		})
	}
}

// RFC 4180, 2: each line ends with CRLF. docs/REST_API.md: the export names the user
// and all fields, and a spreadsheet runs no text of a stranger as a formula.
func TestLogExportCSV(t *testing.T) {
	root, store := newLogServer(t)
	testutil.NoError(t, store.Write("warn", "login failed", "rest", "=HYPERLINK(1)", "", nil))
	testutil.NoError(t, store.Write("warn", "m", "ldap", "cn=ayşe", "r-3", map[string]any{"dn": "ou=a,b"}))

	_, text := root.send(http.MethodGet, "/api/v1/logs/export?format=csv", "")
	testutil.Equal(t, "lines without CR", strings.Count(text, "\n")-strings.Count(text, "\r\n"), 0)
	rows := testutil.Must(csv.NewReader(strings.NewReader(text)).ReadAll())(t)
	testutil.Equal(t, "columns", strings.Join(rows[0], ","), "id,timestamp,level,message,request_id,node,source,user,fields")
	cells := make(map[string]string)
	for _, row := range rows[1:] {
		cells[row[7]] = row[8]
	}
	testutil.Equal(t, "fields", cells["cn=ayşe"], `{"dn":"ou=a,b"}`)
	_, harmless := cells["'=HYPERLINK(1)"]
	_, formula := cells["=HYPERLINK(1)"]
	testutil.Equal(t, "user of the failed login as text", harmless && !formula, true)
}

// exportedMessages reads an export with a standard reader of its format.
func exportedMessages(t *testing.T, format, text string) []string {
	t.Helper()
	var messages []string
	if format == "csv" {
		rows := testutil.Must(csv.NewReader(strings.NewReader(text)).ReadAll())(t)
		column := slices.Index(rows[0], "message")
		for _, row := range rows[1:] {
			messages = append(messages, row[column])
		}
		return messages
	}

	var entries []logging.LogEntry
	if format == "jsonl" {
		for line := range strings.Lines(text) {
			var entry logging.LogEntry
			testutil.NoError(t, json.Unmarshal([]byte(line), &entry))
			entries = append(entries, entry)
		}
	} else {
		testutil.NoError(t, json.Unmarshal([]byte(text), &entries))
	}
	for _, entry := range entries {
		messages = append(messages, entry.Message)
	}
	return messages
}

// Archiving moves the entries: the log is empty after it, and a search that
// includes the archives still finds them.
func TestArchiveMovesLogs(t *testing.T) {
	root, _ := newLogServer(t)
	stats := root.decode(http.MethodGet, "/api/v1/logs/stats", "")
	testutil.Equal(t, "total", stats["total_entries"], any(2.0))
	levels, ok := stats["by_level"].(map[string]any)
	testutil.Equal(t, "counts by level", ok && levels["error"] == 1.0 && levels["info"] == 1.0, true)
	testutil.Equal(t, "archives before", root.decode(http.MethodGet, "/api/v1/logs/archives/stats", "")["archive_count"], any(0.0))

	archives, ok := root.decode(http.MethodPost, "/api/v1/logs/archive", "")["archives"].([]any)
	testutil.Equal(t, "the answer names the archive", ok && len(archives) == 1 && archives[0].(map[string]any)["count"] == 2.0, true)

	found := func(query string) any {
		return root.decode(http.MethodGet, "/api/v1/logs?search=plain"+query, "")["total_count"]
	}
	testutil.Equal(t, "found in the log", found(""), any(0.0))
	testutil.Equal(t, "found with the archives", found("&include_archive=true"), any(1.0))
	stats = root.decode(http.MethodGet, "/api/v1/logs/archives/stats", "")
	testutil.Equal(t, "archives", stats["archive_count"], any(1.0))
	testutil.Equal(t, "archived entries", stats["total_entries"], any(2.0))
}

// No client can write into the log.
func TestLogTakesNoForeignEntries(t *testing.T) {
	root, store := newLogServer(t)
	for _, path := range []string{"/api/v1/internal/log", "/api/v1/logs"} {
		if status, _ := root.send(http.MethodPost, path, `{"level":"error","message":"forged"}`); status/100 != 4 {
			t.Errorf("POST %s = %d, want a refusal", path, status)
		}
	}
	_, forged, err := store.Query(logging.QueryOptions{Search: "forged"})
	testutil.NoError(t, err)
	testutil.Equal(t, "forged entries", forged, 0)
}

func TestRepairUIDAnswers(t *testing.T) {
	s := newAccessTestServer(t)
	root := requestsOf(t, s, cookieTestRootDN)
	status, _ := root.send(http.MethodPost, "/api/v1/cluster/repair/uid?dryRun=maybe", "")
	testutil.Equal(t, "status of a wrong dryRun", status, http.StatusBadRequest)
	for _, query := range []string{"?dryRun=true", ""} {
		report := root.decode(http.MethodPost, "/api/v1/cluster/repair/uid"+query, "")
		testutil.Equal(t, "repairs of a healthy directory"+query, report["fixed"], any(0.0))
	}
}
