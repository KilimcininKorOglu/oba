package rest

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/KilimcininKorOglu/oba/internal/logging"
	"github.com/KilimcininKorOglu/oba/internal/schema"
)

type bindDNKey struct{}

// BindDN retrieves the authenticated DN from context.
func BindDN(r *http.Request) string {
	dn, _ := r.Context().Value(bindDNKey{}).(string)
	return dn
}

// loggingResponseWriter wraps ResponseWriter and captures user from context
type loggingResponseWriter struct {
	http.ResponseWriter
	statusCode int
	user       string
	writeErr   error // First failed write of the body
}

func (w *loggingResponseWriter) WriteHeader(code int) {
	w.statusCode = code
	w.ResponseWriter.WriteHeader(code)
}

func (w *loggingResponseWriter) Write(data []byte) (int, error) {
	n, err := w.ResponseWriter.Write(data)
	if err != nil && w.writeErr == nil {
		w.writeErr = err
	}
	return n, err
}

// Unwrap gives http.ResponseController access to Flush.
func (w *loggingResponseWriter) Unwrap() http.ResponseWriter {
	return w.ResponseWriter
}

// SetUser sets the user for logging
func (w *loggingResponseWriter) SetUser(user string) {
	w.user = user
}

// LoggingMiddleware logs HTTP requests.
// Note: Detailed audit logs are written by handlers. This middleware only logs errors.
func LoggingMiddleware(logger logging.Logger) Middleware {
	restLogger := logger.WithSource("rest")
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			wrapped := &loggingResponseWriter{ResponseWriter: w, statusCode: http.StatusOK}
			next.ServeHTTP(wrapped, r)

			// Skip logging for health/readiness endpoints (HAProxy spam prevention)
			if strings.HasSuffix(r.URL.Path, "/health") || strings.HasSuffix(r.URL.Path, "/ready") {
				return
			}

			logFailedRequest(restLogger, wrapped, r)
		})
	}
}

// logFailedRequest logs an error status (4xx, 5xx) and a failed write of the
// body. Successful operations are logged by handlers.
func logFailedRequest(logger logging.Logger, w *loggingResponseWriter, r *http.Request) {
	if w.user != "" {
		logger = logger.WithUser(w.user)
	}
	if w.statusCode >= 400 {
		logger.Warn(fmt.Sprintf("request failed: %s %s (status=%d)", r.Method, r.URL.Path, w.statusCode),
			"method", r.Method,
			"path", r.URL.Path,
			"status", w.statusCode,
			"remoteAddr", r.RemoteAddr,
		)
	}
	if w.writeErr != nil {
		logger.Warn("response write failed",
			"error", w.writeErr.Error(),
			"method", r.Method,
			"path", r.URL.Path,
			"remoteAddr", r.RemoteAddr,
		)
	}
}

// CORSMiddleware handles CORS headers. It asks for the allowed origins at each
// request, because they can change at runtime. An empty list turns CORS off.
func CORSMiddleware(allowedOrigins func() []string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origins := allowedOrigins()
			if len(origins) == 0 {
				next.ServeHTTP(w, r)
				return
			}

			if origin := r.Header.Get("Origin"); origin != "" {
				allowOrigin(w.Header(), origins, origin)
			}

			if r.Method == http.MethodOptions {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

// allowOrigin sets the CORS headers when origins holds the origin.
func allowOrigin(header http.Header, origins []string, origin string) {
	switch {
	case slices.Contains(origins, "*"):
		header.Set("Access-Control-Allow-Origin", "*")
	case slices.Contains(origins, origin):
		header.Set("Access-Control-Allow-Origin", origin)
		header.Set("Access-Control-Allow-Credentials", "true")
	default:
		return
	}
	header.Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
	header.Set("Access-Control-Allow-Headers", "Content-Type, Authorization")
	header.Set("Access-Control-Max-Age", "86400")
}

// RecoveryMiddleware recovers from panics.
func RecoveryMiddleware(logger logging.Logger) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					logger.Error("panic recovered", "error", err, "path", r.URL.Path)
					writeError(w, http.StatusInternalServerError, "internal_error", "internal server error")
				}
			}()

			next.ServeHTTP(w, r)
		})
	}
}

// RateLimitMiddleware limits request rate per IP. It asks for the limit at each
// request, because it can change at runtime. Zero turns the limit off.
func RateLimitMiddleware(requestsPerSecond func() int) Middleware {
	clients := &rateLimiter{buckets: make(map[string]*tokenBucket), lastEviction: time.Now()}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			limit := requestsPerSecond()
			if limit > 0 && !clients.allow(getClientIP(r), limit) {
				w.Header().Set("Retry-After", "1")
				writeError(w, http.StatusTooManyRequests, "rate_limited", "too many requests")
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}

const (
	evictionInterval = time.Minute
	bucketIdleTime   = 5 * time.Minute
)

// rateLimiter holds one token bucket for each client.
type rateLimiter struct {
	mu           sync.Mutex
	buckets      map[string]*tokenBucket
	lastEviction time.Time
}

type tokenBucket struct {
	tokens     float64
	lastAccess time.Time
}

// allow takes one of the limit tokens that the client gets each second.
func (l *rateLimiter) allow(client string, limit int) bool {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := time.Now()
	l.evict(now)
	bucket, ok := l.buckets[client]
	if !ok {
		bucket = &tokenBucket{tokens: float64(limit), lastAccess: now}
		l.buckets[client] = bucket
	}
	elapsed := now.Sub(bucket.lastAccess).Seconds()
	bucket.tokens = min(float64(limit), bucket.tokens+elapsed*float64(limit))
	bucket.lastAccess = now

	if bucket.tokens < 1 {
		return false
	}
	bucket.tokens--
	return true
}

// evict forgets idle clients. The caller holds mu.
func (l *rateLimiter) evict(now time.Time) {
	if now.Sub(l.lastEviction) < evictionInterval {
		return
	}
	l.lastEviction = now
	for client, bucket := range l.buckets {
		if now.Sub(bucket.lastAccess) > bucketIdleTime {
			delete(l.buckets, client)
		}
	}
}

func getClientIP(r *http.Request) string {
	ip := r.RemoteAddr
	if idx := strings.LastIndex(ip, ":"); idx != -1 {
		ip = ip[:idx]
	}
	return ip
}

// ConnectionTrackingMiddleware tracks active connections.
func ConnectionTrackingMiddleware(handlers *Handlers) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			handlers.IncrementConnections()
			defer handlers.DecrementConnections()
			next.ServeHTTP(w, r)
		})
	}
}

// AuthMiddleware validates JWT or Basic auth.
func AuthMiddleware(auth *Authenticator, excludePaths []string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			for _, path := range excludePaths {
				if strings.HasPrefix(r.URL.Path, path) {
					next.ServeHTTP(w, r)
					return
				}
			}

			bindDN, err := auth.identify(r)
			if err != nil {
				writeError(w, http.StatusUnauthorized, "unauthorized", err.Error())
				return
			}

			ctx := context.WithValue(r.Context(), bindDNKey{}, bindDN)

			// Set user on logging response writer if available
			if lrw, ok := w.(*loggingResponseWriter); ok {
				lrw.SetUser(bindDN)
			}

			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// dnParser reads a DN with the present schema.
type dnParser interface {
	ParseDN(dn string) (schema.DN, error)
}

// namesOneOf tells if dn is a spelling of one of the others. An invalid DN names
// nobody.
func namesOneOf(names dnParser, dn string, others []string) bool {
	name, err := names.ParseDN(dn)
	return err == nil && slices.ContainsFunc(others, func(other string) bool {
		otherName, err := names.ParseDN(other)
		return err == nil && otherName.Key() == name.Key()
	})
}

// AdminOnlyMiddleware restricts access to admin users only.
// adminDNs is a list of DNs that are considered admins.
// excludePaths are paths that should not require admin access even if they match adminPaths prefix.
func AdminOnlyMiddleware(names dnParser, adminDNs []string, adminPaths []string, excludePaths []string) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			excluded := slices.ContainsFunc(excludePaths, func(path string) bool {
				return r.URL.Path == path || strings.HasPrefix(r.URL.Path, path+"/")
			})
			requiresAdmin := slices.ContainsFunc(adminPaths, func(path string) bool {
				return strings.HasPrefix(r.URL.Path, path)
			})
			if excluded || !requiresAdmin {
				next.ServeHTTP(w, r)
				return
			}

			// Get authenticated DN from context
			bindDN := BindDN(r)
			if bindDN == "" {
				writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
				return
			}

			if !namesOneOf(names, bindDN, adminDNs) {
				writeError(w, http.StatusForbidden, "forbidden", "admin access required")
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
