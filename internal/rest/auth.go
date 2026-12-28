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

// Auth errors.
var (
	ErrInvalidToken = errors.New("rest: invalid token")
	ErrTokenExpired = errors.New("rest: token expired")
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
	if err := a.backend.Bind(dn, password); err != nil {
		a.backend.RecordAuthFailure(dn)
		return err
	}
	a.backend.RecordAuthSuccess(dn)
	return nil
}

// identify returns the DN of the user who sent the request. It accepts a bearer
// token, the token cookie or basic authentication.
func (a *Authenticator) identify(r *http.Request) (string, error) {
	header := r.Header.Get("Authorization")
	if header == "" {
		if cookie, err := r.Cookie("oba_token"); err == nil && cookie.Value != "" {
			header = "Bearer " + cookie.Value
		}
	}
	if header == "" {
		return "", errors.New("missing authorization header")
	}

	if token, found := strings.CutPrefix(header, "Bearer "); found {
		claims, err := a.ValidateToken(token)
		if err != nil {
			return "", err
		}
		return claims.DN, a.backend.CheckAccount(claims.DN)
	}
	if !strings.HasPrefix(header, "Basic ") {
		return "", errors.New("unsupported authorization type")
	}
	dn, password, ok := r.BasicAuth()
	if !ok {
		return "", errors.New("invalid basic auth")
	}
	if err := a.checkPassword(dn, password); err != nil {
		return "", errors.New("invalid credentials")
	}
	return dn, nil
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

	if time.Now().Unix() > claims.ExpiresAt {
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
