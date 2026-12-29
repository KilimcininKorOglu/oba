package rest

import (
	"encoding/base64"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// ask sends a request with an Authorization header.
func ask(t *testing.T, s *Server, method, path, authorization, body string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	if authorization != "" {
		r.Header.Set("Authorization", authorization)
	}
	rec := httptest.NewRecorder()
	s.router.ServeHTTP(rec, r)
	return rec
}

func basicValue(dn, password string) string {
	return base64.StdEncoding.EncodeToString([]byte(dn + ":" + password))
}

// RFC 9110, 15.5.2: each 401 has a challenge. RFC 6750, 3.1: a refused token
// gives invalid_token. A Basic challenge would open the login window of a browser.
func TestUnauthorizedHasAChallenge(t *testing.T) {
	s := newAccessTestServer(t)
	const plain, badToken = `Bearer realm="oba"`, `Bearer realm="oba", error="invalid_token"`
	gone := "Bearer " + testutil.Must(s.auth.generateToken("uid=gone,ou=users,dc=example,dc=com"))(t)
	for _, tt := range []struct {
		name, method, path, authorization, body, challenge string
	}{
		{"no login", "GET", entryPath(accessTestBob), "", "", plain},
		{"wrong token", "GET", entryPath(accessTestBob), "Bearer x.y.z", "", badToken},
		{"token of a deleted user", "GET", entryPath(accessTestBob), gone, "", badToken},
		{"wrong password", "GET", entryPath(accessTestBob), "Basic " + basicValue(accessTestBob, "wrong"), "", plain},
		{"unknown scheme", "GET", entryPath(accessTestBob), "Digest x", "", plain},
		{"wrong password at the login", "POST", "/api/v1/auth/bind", "", loginBody(accessTestBob, "wrong"), plain},
	} {
		rec := ask(t, s, tt.method, tt.path, tt.authorization, tt.body)
		testutil.Equal(t, tt.name+": status", rec.Code, http.StatusUnauthorized)
		testutil.Equal(t, tt.name+": challenge", rec.Header().Get("WWW-Authenticate"), tt.challenge)
	}
	allowed := ask(t, s, "GET", "/api/v1/health", "", "")
	testutil.Equal(t, "challenge of a good answer", allowed.Header().Get("WWW-Authenticate"), "")
}

// RFC 9110, 11.1: the case of the scheme does not count, and more than one space
// can follow it.
func TestSchemeIgnoresCase(t *testing.T) {
	s := newAccessTestServer(t)
	token := testutil.Must(s.auth.generateToken(accessTestBob))(t)
	password := basicValue(accessTestBob, accessTestSecret)
	for _, authorization := range []string{
		"bearer " + token, "BEARER " + token, "Bearer  " + token, "basic " + password, "BASIC " + password,
	} {
		rec := ask(t, s, "GET", entryPath(accessTestBob), authorization, "")
		testutil.Equal(t, "status with "+authorization[:8], rec.Code, http.StatusOK)
	}
}

// RFC 7519, 4.1.4: a token is no longer good at the second of its exp claim.
func TestTokenEndsAtItsExpiration(t *testing.T) {
	s := newAccessTestServer(t)
	s.auth.SetTokenTTL(0)
	ended := testutil.Must(s.auth.generateToken(accessTestBob))(t)
	if _, err := s.auth.ValidateToken(ended); !errors.Is(err, ErrTokenExpired) {
		t.Errorf("token that ends now: %v, want %v", err, ErrTokenExpired)
	}
}

// A server that has no key yet cannot tell if a token is good. A 401 would make
// the client drop it.
func TestMissingKeyIsNoWrongLogin(t *testing.T) {
	s := newAccessTestServer(t)
	token := testutil.Must(s.auth.generateToken(accessTestBob))(t)
	s.auth.tokenKey = FixedTokenKey("")
	rec := ask(t, s, "GET", entryPath(accessTestBob), "Bearer "+token, "")
	testutil.Equal(t, "status", rec.Code, http.StatusServiceUnavailable)
	testutil.Equal(t, "challenge", rec.Header().Get("WWW-Authenticate"), "")
}
