package rest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// The access checks look at the path from its start, so another spelling of an
// admin path must not reach a handler. A user who is no admin asks here.
func TestSpellingsOfAdminPaths(t *testing.T) {
	s := newAccessTestServer(t)
	alice := requestsOf(t, s, bulkTestDN)
	for _, path := range []string{"/api/v1/config", "/api/v1/acl", "/api/v1/logs", "/api/v1/activities", "/api/v1/schema"} {
		for spelling, want := range map[string]int{
			path:              http.StatusForbidden,
			path + "/":        http.StatusForbidden,
			"/%61" + path[2:]: http.StatusForbidden,
			"/" + path:        http.StatusNotFound,
			"//" + path:       http.StatusNotFound,
			strings.Replace(path, "/v1/", "//v1/", 1): http.StatusNotFound,
			strings.Replace(path, "/v1/", "/v1//", 1): http.StatusNotFound,
		} {
			status, body := alice.send(http.MethodGet, "http://oba.example.com"+spelling, "")
			if status != want {
				t.Errorf("GET %s = %d %.80s, want %d", spelling, status, body, want)
			}
		}
	}
	status, _ := requestsOf(t, s, cookieTestRootDN).send(http.MethodGet, "/api/v1/activities/", "")
	testutil.Equal(t, "status for the admin", status, http.StatusOK)
}
