package rest

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/config"
	"github.com/KilimcininKorOglu/oba/internal/storage"
	"github.com/KilimcininKorOglu/oba/internal/storage/engine"
)

const (
	cookieTestRootDN = "cn=admin,dc=example,dc=com"
	cookieTestRootPW = "secret"
)

// newCookieTestHandlers builds handlers over a real engine with a root account.
func newCookieTestHandlers(t *testing.T) *Handlers {
	t.Helper()

	eng, err := engine.Open(t.TempDir(), storage.DefaultEngineOptions())
	if err != nil {
		t.Fatalf("open engine: %v", err)
	}
	t.Cleanup(func() {
		if err := eng.Close(); err != nil {
			t.Errorf("close engine: %v", err)
		}
	})

	be := backend.NewBackend(eng, &config.Config{
		Directory: config.DirectoryConfig{
			BaseDN:       "dc=example,dc=com",
			RootDN:       cookieTestRootDN,
			RootPassword: "{CLEARTEXT}" + cookieTestRootPW,
		},
	})
	auth := NewAuthenticator(be, "cookie-test-jwt-secret-of-sufficient-length", time.Hour)
	h := NewHandlers(be, auth, "")
	t.Cleanup(h.StopAudit)
	return h
}

// tokenCookie returns the oba_token cookie the response set, or fails the test.
func tokenCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == "oba_token" {
			return c
		}
	}
	t.Fatalf("response set no oba_token cookie; headers: %v", rec.Header())
	return nil
}

// TestLoginCookieSecureOverPlainHTTP checks that the session cookie carries
// Secure even when the request reached the server without TLS, as it does
// behind a TLS-terminating proxy.
func TestLoginCookieSecureOverPlainHTTP(t *testing.T) {
	h := newCookieTestHandlers(t)

	body, err := json.Marshal(BindRequest{DN: cookieTestRootDN, Password: cookieTestRootPW})
	if err != nil {
		t.Fatalf("marshal bind request: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/bind", bytes.NewReader(body))
	rec := httptest.NewRecorder()

	h.HandleBind(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("bind status = %d, want %d; body: %s", rec.Code, http.StatusOK, rec.Body.String())
	}
	c := tokenCookie(t, rec)
	if !c.Secure {
		t.Error("login cookie lacks Secure on a plain-HTTP request")
	}
	if !c.HttpOnly {
		t.Error("login cookie lacks HttpOnly")
	}
	if c.SameSite != http.SameSiteStrictMode {
		t.Errorf("login cookie SameSite = %v, want Strict", c.SameSite)
	}
}

// TestLogoutCookieSecure checks that the cookie which clears the session also
// carries Secure, so browsers accept it as a replacement of the Secure login cookie.
func TestLogoutCookieSecure(t *testing.T) {
	h := newCookieTestHandlers(t)

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/logout", nil)
	rec := httptest.NewRecorder()

	h.HandleLogout(rec, req)

	c := tokenCookie(t, rec)
	if !c.Secure {
		t.Error("logout cookie lacks Secure")
	}
	if c.MaxAge >= 0 {
		t.Errorf("logout cookie MaxAge = %d, want negative (delete)", c.MaxAge)
	}
}
