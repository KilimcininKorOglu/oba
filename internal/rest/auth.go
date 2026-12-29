package rest

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/backend"
	"github.com/KilimcininKorOglu/oba/internal/replica"
)

// loginError tells what is wrong with the credentials of a request. Any other
// error of a login can be a fault of the server.
type loginError string

func (e loginError) Error() string { return string(e) }

// Auth errors.
const (
	ErrInvalidToken = loginError("rest: invalid token")
	ErrTokenExpired = loginError("rest: token expired")
)

// JWTClaims represents JWT claims.
type JWTClaims struct {
	DN        string `json:"dn"`
	IssuedAt  int64  `json:"iat"`
	ExpiresAt int64  `json:"exp"`
}

// Authenticator handles authentication.
type Authenticator struct {
	backend  *backend.ObaBackend
	tokenKey TokenKey
	tokenTTL time.Duration
	mu       sync.RWMutex
}

// TokenKey returns the key that signs the tokens. It is empty while there is none.
type TokenKey func() ([]byte, error)

// FixedTokenKey returns a key that never changes.
func FixedTokenKey(secret string) TokenKey {
	return func() ([]byte, error) { return []byte(secret), nil }
}

// NewAuthenticator creates a new authenticator.
func NewAuthenticator(be *backend.ObaBackend, tokenKey TokenKey, tokenTTL time.Duration) *Authenticator {
	return &Authenticator{
		backend:  be,
		tokenKey: tokenKey,
		tokenTTL: tokenTTL,
	}
}

// SetTokenTTL updates the token TTL at runtime.
func (a *Authenticator) SetTokenTTL(ttl time.Duration) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.tokenTTL = ttl
}

// GetTokenTTL returns the current token TTL.
func (a *Authenticator) GetTokenTTL() time.Duration {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.tokenTTL
}

// Authenticate validates credentials and returns a JWT token.
func (a *Authenticator) Authenticate(dn, password string) (string, error) {
	if err := a.checkPassword(dn, password); err != nil {
		return "", err
	}
	return a.generateToken(dn)
}

// checkPassword checks the credentials and counts the result for the lockout of
// the account. Every password check of the REST API goes through it. The backend
// accepts an empty DN as an anonymous bind, which is no login.
func (a *Authenticator) checkPassword(dn, password string) error {
	if strings.TrimSpace(dn) == "" {
		return backend.ErrInvalidCredentials
	}
	if a.backend.IsAccountLocked(dn) {
		return backend.ErrAccountLocked
	}
	err := a.backend.Bind(dn, password)
	switch {
	case err == nil:
		a.backend.RecordAuthSuccess(dn)
	case !errors.Is(err, backend.ErrPasswordExpired): // An expired password is no wrong one.
		a.backend.RecordAuthFailure(dn)
	}
	return err
}

// credentials returns the scheme of the request in lower case (RFC 9110, 11.1)
// and what follows it. The token cookie counts as a bearer token.
func credentials(r *http.Request) (scheme, value string) {
	if header := r.Header.Get("Authorization"); header != "" {
		scheme, value, _ = strings.Cut(header, " ")
		return strings.ToLower(scheme), strings.TrimLeft(value, " ")
	}
	if cookie, err := r.Cookie("oba_token"); err == nil && cookie.Value != "" {
		return "bearer", cookie.Value
	}
	return "", ""
}

// identify returns the DN of the user who sent the request. It accepts a bearer
// token, the token cookie or basic authentication.
func (a *Authenticator) identify(r *http.Request) (string, error) {
	switch scheme, value := credentials(r); scheme {
	case "":
		return "", loginError("missing authorization header")
	case "bearer":
		return a.checkToken(value)
	case "basic":
		return a.checkBasic(r)
	default:
		return "", loginError("unsupported authorization type")
	}
}

func (a *Authenticator) checkToken(token string) (string, error) {
	claims, err := a.ValidateToken(token)
	if err != nil {
		return "", err
	}
	return claims.DN, a.backend.CheckAccount(claims.DN)
}

func (a *Authenticator) checkBasic(r *http.Request) (string, error) {
	dn, password, ok := r.BasicAuth()
	if !ok {
		return "", loginError("invalid basic auth")
	}
	return dn, a.checkPassword(dn, password)
}

// refuseLogin answers a request whose user is not known. A fault of the server
// keeps its own status, because a client drops a good token after a 401.
func refuseLogin(w http.ResponseWriter, r *http.Request, err error) {
	status, code, message := mapBackendError(err)
	var problem loginError
	if status >= http.StatusInternalServerError && !errors.As(err, &problem) {
		writeError(w, status, code, message)
		return
	}
	expired := errors.Is(err, backend.ErrPasswordExpired) // Only its owner learns it.
	if !expired {
		message = err.Error()
	}
	switch scheme, _ := credentials(r); {
	case scheme == "bearer":
		w.Header().Set("WWW-Authenticate", bearerChallenge+`, error="invalid_token"`)
	case scheme == "basic" && !expired:
		message = "invalid credentials" // It does not tell if the account exists.
	}
	writeError(w, http.StatusUnauthorized, "unauthorized", message)
}

// generateToken creates a JWT token for the given DN.
func (a *Authenticator) generateToken(dn string) (string, error) {
	now := time.Now()
	ttl := a.GetTokenTTL()
	claims := JWTClaims{
		DN:        dn,
		IssuedAt:  now.Unix(),
		ExpiresAt: now.Add(ttl).Unix(),
	}

	header := map[string]string{
		"alg": "HS256",
		"typ": "JWT",
	}
	headerJSON, err := json.Marshal(header)
	if err != nil {
		return "", fmt.Errorf("failed to marshal header: %w", err)
	}
	headerB64 := base64.RawURLEncoding.EncodeToString(headerJSON)

	payloadJSON, err := json.Marshal(claims)
	if err != nil {
		return "", fmt.Errorf("failed to marshal claims: %w", err)
	}
	payloadB64 := base64.RawURLEncoding.EncodeToString(payloadJSON)

	message := headerB64 + "." + payloadB64
	signature, err := a.sign([]byte(message))
	if err != nil {
		return "", err
	}
	signatureB64 := base64.RawURLEncoding.EncodeToString(signature)

	return message + "." + signatureB64, nil
}

// ValidateToken validates a JWT token and returns the claims.
func (a *Authenticator) ValidateToken(token string) (*JWTClaims, error) {
	parts := splitToken(token)
	if len(parts) != 3 {
		return nil, ErrInvalidToken
	}

	message := parts[0] + "." + parts[1]
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrInvalidToken
	}

	expectedSig, err := a.sign([]byte(message))
	if err != nil {
		return nil, err
	}
	if !hmac.Equal(signature, expectedSig) {
		return nil, ErrInvalidToken
	}

	payloadJSON, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrInvalidToken
	}

	var claims JWTClaims
	if err := json.Unmarshal(payloadJSON, &claims); err != nil {
		return nil, ErrInvalidToken
	}

	if time.Now().Unix() >= claims.ExpiresAt { // RFC 7519, 4.1.4: "on or after".
		return nil, ErrTokenExpired
	}

	return &claims, nil
}

// sign refuses to work without a key, because everybody can sign with an empty one.
func (a *Authenticator) sign(message []byte) ([]byte, error) {
	key, err := a.tokenKey()
	if err != nil {
		return nil, err
	}
	if len(key) == 0 {
		return nil, fmt.Errorf("%w: no key for the tokens yet", replica.ErrUnavailable)
	}
	h := hmac.New(sha256.New, key)
	h.Write(message)
	return h.Sum(nil), nil
}

func splitToken(token string) []string {
	var parts []string
	start := 0
	for i := 0; i < len(token); i++ {
		if token[i] == '.' {
			parts = append(parts, token[start:i])
			start = i + 1
		}
	}
	parts = append(parts, token[start:])
	return parts
}
