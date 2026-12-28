package rest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// RFC 4513, 5.1.1: a bind without a name is anonymous. It is no login, so it must
// not give a token.
func TestLoginNeedsNameAndPassword(t *testing.T) {
	s := newAccessTestServer(t)
	nobody := &accessTest{t: t, server: s}
	for _, body := range []string{
		`{"dn":"","password":""}`,
		`{"dn":"","password":"x"}`,
		`{"dn":" ","password":"x"}`,
		`{"dn":"` + cookieTestRootDN + `","password":""}`,
		`{"dn":"` + accessTestBob + `","password":""}`,
	} {
		status, answer := nobody.send(http.MethodPost, "/api/v1/auth/bind", body)
		if status != http.StatusUnauthorized || strings.Contains(answer, "token") {
			t.Errorf("login with %s = %d %s, want a refusal", body, status, answer)
		}
	}
	r := httptest.NewRequest(http.MethodGet, "/api/v1/stats", nil)
	r.SetBasicAuth("", "")
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, r)
	testutil.Equal(t, "basic auth without a name", rec.Code, http.StatusUnauthorized)
}
