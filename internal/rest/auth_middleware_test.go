package rest

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/testutil"
)

// protected returns a handler behind the auth middleware. It answers with the
// DN of the authenticated user in a header.
func protected(h *Handlers) http.Handler {
	return AuthMiddleware(h.auth, []string{"/public/"})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Bind-DN", BindDN(r))
		w.WriteHeader(http.StatusNoContent)
	}))
}

func serve(handler http.Handler, path string, prepare func(*http.Request)) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	prepare(req)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	return rec
}

func basicAuth(password string) func(*http.Request) {
	return func(r *http.Request) { r.SetBasicAuth(cookieTestRootDN, password) }
}

func authHeader(value string) func(*http.Request) {
	return func(r *http.Request) { r.Header.Set("Authorization", value) }
}

func TestAuthMiddleware(t *testing.T) {
	h := newCookieTestHandlers(t)
	token := testutil.Must(h.auth.Authenticate(cookieTestRootDN, cookieTestRootPW))(t)
	handler := protected(h)

	tests := []struct {
		name    string
		path    string
		prepare func(*http.Request)
		status  int
		dn      string
	}{
		{"no credentials", "/entries", func(*http.Request) {}, http.StatusUnauthorized, ""},
		{"public path", "/public/health", func(*http.Request) {}, http.StatusNoContent, ""},
		{"token", "/entries", authHeader("Bearer " + token), http.StatusNoContent, cookieTestRootDN},
		{"token in the cookie", "/entries", func(r *http.Request) {
			r.AddCookie(&http.Cookie{Name: "oba_token", Value: token})
		}, http.StatusNoContent, cookieTestRootDN},
		{"changed token", "/entries", authHeader("Bearer " + token + "A"), http.StatusUnauthorized, ""},
		{"password", "/entries", basicAuth(cookieTestRootPW), http.StatusNoContent, cookieTestRootDN},
		{"wrong password", "/entries", basicAuth("wrong"), http.StatusUnauthorized, ""},
		{"basic without credentials", "/entries", authHeader("Basic !"), http.StatusUnauthorized, ""},
		{"unknown scheme", "/entries", authHeader("Digest x"), http.StatusUnauthorized, ""},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec := serve(handler, tt.path, tt.prepare)
			testutil.Equal(t, "status", rec.Code, tt.status)
			testutil.Equal(t, "authenticated DN", rec.Header().Get("X-Bind-DN"), tt.dn)
		})
	}
}

// The lockout stops password guessing. Basic authentication checks the same
// password as the login, so it must count failures and refuse a locked account.
func TestBasicAuthObeysLockout(t *testing.T) {
	h := newCookieTestHandlers(t)
	h.auth.backend.SetRateLimitConfig(true, 3, time.Hour)
	handler := protected(h)

	for range 3 {
		testutil.Equal(t, "status of a wrong password",
			serve(handler, "/entries", basicAuth("wrong")).Code, http.StatusUnauthorized)
	}
	testutil.Equal(t, "account is locked", h.backend.IsAccountLocked(cookieTestRootDN), true)
	testutil.Equal(t, "status of the right password on a locked account",
		serve(handler, "/entries", basicAuth(cookieTestRootPW)).Code, http.StatusUnauthorized)
}

func TestAdminOnlyMiddleware(t *testing.T) {
	h := newCookieTestHandlers(t)
	const user = "uid=alice,ou=users,dc=example,dc=com"
	admin := AdminOnlyMiddleware([]string{"CN=Admin,dc=example,dc=com"}, []string{"/config"}, []string{"/config/public"})
	handler := AuthMiddleware(h.auth, []string{"/config/anonymous"})(admin(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	})))
	adminToken := authHeader("Bearer " + testutil.Must(h.auth.generateToken(cookieTestRootDN))(t))
	spacedToken := authHeader("Bearer " + testutil.Must(h.auth.generateToken("cn=admin, dc=example, dc=com"))(t))
	userToken := authHeader("Bearer " + testutil.Must(h.auth.generateToken(user))(t))

	tests := []struct {
		name    string
		path    string
		prepare func(*http.Request)
		status  int
	}{
		{"admin", "/config", adminToken, http.StatusNoContent},
		{"admin who wrote spaces in the DN", "/config", spacedToken, http.StatusNoContent},
		{"user", "/config", userToken, http.StatusForbidden},
		{"user below an admin path", "/config/logging", userToken, http.StatusForbidden},
		{"user on an excluded path", "/config/public", userToken, http.StatusNoContent},
		{"user on a path that only starts like an excluded path", "/config/publicity", userToken, http.StatusForbidden},
		{"user on another path", "/entries", userToken, http.StatusNoContent},
		{"nobody", "/config/anonymous", func(*http.Request) {}, http.StatusUnauthorized},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			testutil.Equal(t, "status", serve(handler, tt.path, tt.prepare).Code, tt.status)
		})
	}
}
