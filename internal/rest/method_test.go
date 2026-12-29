package rest

import (
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// over sends a request through a real HTTP server, because only that one drops
// the content of an answer to HEAD.
func (a *accessTest) over(server *httptest.Server, method, path, body string) (*http.Response, string) {
	a.t.Helper()
	r := testutil.Must(http.NewRequest(method, server.URL+path, strings.NewReader(body)))(a.t)
	if a.token != "" {
		r.Header.Set("Authorization", "Bearer "+a.token)
	}
	answer := testutil.Must(server.Client().Do(r))(a.t)
	content := testutil.Must(io.ReadAll(answer.Body))(a.t)
	testutil.NoError(a.t, answer.Body.Close())
	return answer, string(content)
}

func newHTTPServer(t *testing.T, s *Server) *httptest.Server {
	t.Helper()
	server := httptest.NewServer(s.router)
	t.Cleanup(server.Close)
	return server
}

// RFC 9110: 15.5.6 (405 with Allow), 9.1 (501 for an unknown method) and 9.3.7
// (OPTIONS). An entry has no PUT, see docs/REST_API.md, "Modify Entry".
func TestMethodsOfAPath(t *testing.T) {
	s := newAccessTestServer(t)
	server := newHTTPServer(t, s)
	root, anonymous := requestsOf(t, s, cookieTestRootDN), &accessTest{t: t, server: s}
	entry := []string{"DELETE", "GET", "HEAD", "OPTIONS", "PATCH"}
	for _, tt := range []struct {
		user         *accessTest
		method, path string
		status       int
		allow        []string
	}{
		{root, "PUT", entryPath(accessTestBob), http.StatusMethodNotAllowed, entry},
		{anonymous, "PUT", entryPath(accessTestBob), http.StatusMethodNotAllowed, entry},
		{root, "HEAD", "/api/v1/bulk", http.StatusMethodNotAllowed, []string{"OPTIONS", "POST"}},
		{root, "DELETE", "/api/v1/health", http.StatusMethodNotAllowed, []string{"GET", "HEAD", "OPTIONS"}},
		{root, "PROPFIND", entryPath(accessTestBob), http.StatusNotImplemented, entry},
		{root, "get", entryPath(accessTestBob), http.StatusNotImplemented, entry},
		{anonymous, "OPTIONS", entryPath(accessTestBob), http.StatusNoContent, entry},
		{root, "PUT", "/api/v1/no-such-path", http.StatusNotFound, nil},
		{root, "PUT", "/api/v1/acl/default", http.StatusServiceUnavailable, nil}, // This server has no ACL manager.
	} {
		answer, _ := tt.user.over(server, tt.method, tt.path, replaceBody("cn", "Changed"))
		what := tt.method + " " + tt.path
		testutil.Equal(t, what, answer.StatusCode, tt.status)
		var allow []string
		if header := answer.Header.Get("Allow"); header != "" {
			allow = strings.Split(header, ", ")
			slices.Sort(allow)
		}
		if !slices.Equal(allow, tt.allow) {
			t.Errorf("%s: Allow = %v, want %v", what, allow, tt.allow)
		}
	}
	if got := storedValues(t, s.handlers, accessTestBob, "cn"); !slices.Equal(got, []string{"Bob"}) {
		t.Errorf("cn after the refused requests = %q, want Bob", got)
	}
}

// OPTIONS answers also while CORS is off.
func TestOptionsWithoutCORS(t *testing.T) {
	s := newAccessTestServer(t)
	s.SetCORSOrigins(nil)
	anonymous := &accessTest{t: t, server: s}
	answer, _ := anonymous.over(newHTTPServer(t, s), http.MethodOptions, "/api/v1/bulk", "")
	testutil.Equal(t, "status", answer.StatusCode, http.StatusNoContent)
	testutil.Equal(t, "Allow", answer.Header.Get("Allow"), "POST, OPTIONS")
}

// RFC 9110, 9.3.2: HEAD is GET without the content. It needs the same login and
// rights.
func TestHeadIsGetWithoutContent(t *testing.T) {
	s := newAccessTestServer(t)
	server := newHTTPServer(t, s)
	root, anonymous := requestsOf(t, s, cookieTestRootDN), &accessTest{t: t, server: s}
	for _, tt := range []struct {
		user *accessTest
		path string
	}{
		{root, entryPath(accessTestBob)},
		{root, entryPath(accessTestCarol)},
		{root, "/api/v1/search?baseDN=dc%3Dexample%2Cdc%3Dcom"},
		{root, "/api/v1/search"},
		{requestsOf(t, s, bulkTestDN), "/api/v1/config"},
		{anonymous, "/api/v1/health"},
		{anonymous, entryPath(accessTestBob)},
	} {
		get, _ := tt.user.over(server, http.MethodGet, tt.path, "")
		head, content := tt.user.over(server, http.MethodHead, tt.path, "")
		testutil.Equal(t, "status of HEAD "+tt.path, head.StatusCode, get.StatusCode)
		testutil.Equal(t, "type of HEAD "+tt.path, head.Header.Get("Content-Type"), get.Header.Get("Content-Type"))
		testutil.Equal(t, "content of HEAD "+tt.path, content, "")
	}
}

// A request that no route takes must not pass by the rate limit.
func TestRateLimitCountsEveryRequest(t *testing.T) {
	for _, tt := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/no-such-path"},
		{http.MethodPut, entryPath(accessTestBob)},
		{http.MethodOptions, "/api/v1/bulk"},
	} {
		s := newAccessTestServer(t)
		s.SetRateLimit(1)
		anonymous := &accessTest{t: t, server: s}
		first, _ := anonymous.send(tt.method, tt.path, "")
		second, _ := anonymous.send(tt.method, tt.path, "")
		if first == http.StatusTooManyRequests || second != http.StatusTooManyRequests {
			t.Errorf("%s %s = %d and then %d, want 429 only for the second", tt.method, tt.path, first, second)
		}
	}
}

// RFC 9111, 5.2.2.5: directory data and tokens stay in no cache.
func TestAnswersAreNotCached(t *testing.T) {
	s := newAccessTestServer(t)
	root := requestsOf(t, s, cookieTestRootDN)
	server := newHTTPServer(t, s)
	for _, path := range []string{entryPath(accessTestBob), "/api/v1/search/stream?baseDN=dc%3Dexample%2Cdc%3Dcom", "/api/v1/no-such-path"} {
		answer, _ := root.over(server, http.MethodGet, path, "")
		testutil.Equal(t, "Cache-Control of "+path, answer.Header.Get("Cache-Control"), "no-store")
	}
	login, _ := root.over(server, http.MethodPost, "/api/v1/auth/bind", loginBody(accessTestBob, accessTestSecret))
	testutil.Equal(t, "Cache-Control of the login", login.Header.Get("Cache-Control"), "no-store")
}
