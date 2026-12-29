package rest

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/password"
	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// docs/REST_API.md: the right password that is too old gets its own error, and it does
// not lock the account. A token from before keeps working.
func TestLoginWithExpiredPassword(t *testing.T) {
	s := newAccessTestServer(t)
	s.auth.backend.SetRateLimitConfig(true, 2, time.Hour)
	s.auth.backend.SetPasswordPolicy(&password.Policy{Enabled: true, MaxAge: time.Nanosecond}) // Every password is too old.
	nobody := &accessTest{t: t, server: s}
	login := func(secret string) (int, string) {
		return nobody.send(http.MethodPost, "/api/v1/auth/bind", `{"dn":"`+accessTestBob+`","password":"`+secret+`"}`)
	}
	for range 3 {
		status, answer := login(accessTestSecret)
		if status != http.StatusUnauthorized || !strings.Contains(answer, `"password_expired"`) {
			t.Errorf("login = %d %s, want password_expired", status, answer)
		}
	}
	if status, answer := login("wrong"); status != http.StatusUnauthorized || !strings.Contains(answer, `"invalid_credentials"`) {
		t.Errorf("wrong password = %d %s, want invalid_credentials", status, answer)
	}

	r := httptest.NewRequest(http.MethodGet, entryPath(accessTestBob), nil)
	r.SetBasicAuth(accessTestBob, accessTestSecret)
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, r)
	if rec.Code != http.StatusUnauthorized || !strings.Contains(rec.Body.String(), "the password has expired") {
		t.Errorf("basic auth = %d %s, want the reason", rec.Code, rec.Body)
	}

	status, _ := requestsOf(t, s, accessTestBob).send(http.MethodGet, entryPath(accessTestBob), "")
	testutil.Equal(t, "request with a token", status, http.StatusOK)
}
