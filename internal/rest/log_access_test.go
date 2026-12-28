package rest

import (
	"net/http"
	"slices"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// The logs hold the actions and the addresses of every user.
func TestLogsAreOnlyForAdmins(t *testing.T) {
	s := newAccessTestServer(t)
	alice, root := requestsOf(t, s, bulkTestDN), requestsOf(t, s, cookieTestRootDN)
	for _, endpoint := range []struct{ method, path string }{
		{http.MethodGet, "/api/v1/logs"},
		{http.MethodDelete, "/api/v1/logs"},
		{http.MethodGet, "/api/v1/logs/export"},
		{http.MethodGet, "/api/v1/logs/archives"},
		{http.MethodPost, "/api/v1/logs/archives/cleanup"},
		{http.MethodGet, "/api/v1/activities"},
	} {
		name := endpoint.method + " " + endpoint.path
		status, _ := alice.send(endpoint.method, endpoint.path, "")
		testutil.Equal(t, "user: "+name, status, http.StatusForbidden)
		status, _ = root.send(endpoint.method, endpoint.path, "")
		if slices.Contains([]int{http.StatusUnauthorized, http.StatusForbidden}, status) {
			t.Errorf("admin: %s = %d, want access", name, status)
		}
	}
}
