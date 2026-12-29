package rest

import (
	"context"
	"net/http"
	"net/url"
	"slices"
	"strings"
)

// Route represents a single route.
type Route struct {
	Method  string
	Pattern string
	Handler http.HandlerFunc
}

// Router is a simple HTTP router.
type Router struct {
	routes     []Route
	middleware []Middleware
	notFound   http.HandlerFunc
}

// Middleware is a function that wraps an http.Handler.
type Middleware func(http.Handler) http.Handler

// NewRouter creates a new router.
func NewRouter() *Router {
	return &Router{
		routes:   make([]Route, 0),
		notFound: defaultNotFound,
	}
}

// Use adds middleware to the router.
func (r *Router) Use(mw Middleware) {
	r.middleware = append(r.middleware, mw)
}

// Handle registers a route.
func (r *Router) Handle(method, pattern string, handler http.HandlerFunc) {
	r.routes = append(r.routes, Route{
		Method:  method,
		Pattern: pattern,
		Handler: handler,
	})
}

// GET registers a GET route.
func (r *Router) GET(pattern string, handler http.HandlerFunc) {
	r.Handle(http.MethodGet, pattern, handler)
}

// POST registers a POST route.
func (r *Router) POST(pattern string, handler http.HandlerFunc) {
	r.Handle(http.MethodPost, pattern, handler)
}

// PUT registers a PUT route.
func (r *Router) PUT(pattern string, handler http.HandlerFunc) {
	r.Handle(http.MethodPut, pattern, handler)
}

// PATCH registers a PATCH route.
func (r *Router) PATCH(pattern string, handler http.HandlerFunc) {
	r.Handle(http.MethodPatch, pattern, handler)
}

// DELETE registers a DELETE route.
func (r *Router) DELETE(pattern string, handler http.HandlerFunc) {
	r.Handle(http.MethodDelete, pattern, handler)
}

// OPTIONS registers an OPTIONS route.
func (r *Router) OPTIONS(pattern string, handler http.HandlerFunc) {
	r.Handle(http.MethodOptions, pattern, handler)
}

// ServeHTTP implements http.Handler.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	handler, params := r.find(req)
	if handler == nil {
		r.notFound(w, req)
		return
	}
	for _, v := range slices.Backward(r.middleware) {
		handler = v(handler)
	}
	handler.ServeHTTP(w, req.WithContext(withParams(req.Context(), params)))
}

// find returns the handler of the request and the parameters in its path. A
// browser asks with OPTIONS before it sends a request to another origin. No
// route answers that, but the CORS middleware does.
func (r *Router) find(req *http.Request) (http.Handler, map[string]string) {
	for _, route := range r.routes {
		if route.Method != req.Method && req.Method != http.MethodOptions {
			continue
		}
		params, ok := matchPattern(route.Pattern, req.URL.EscapedPath())
		if !ok {
			continue
		}
		if route.Method != req.Method {
			return r.notFound, params
		}
		return route.Handler, params
	}
	return nil, nil
}

type paramsKey struct{}

func withParams(ctx context.Context, params map[string]string) context.Context {
	return context.WithValue(ctx, paramsKey{}, params)
}

// Param returns a parameter of the path, decoded. Do not decode it again: the
// value itself can hold a percent sign (RFC 3986, 2.4).
func Param(r *http.Request, name string) string {
	params, ok := r.Context().Value(paramsKey{}).(map[string]string)
	if !ok {
		return ""
	}
	return params[name]
}

// matchPattern matches a URL pattern with path parameters. The path is in its
// escaped form and is decoded after the split, so a parameter can hold a slash.
// The path can end with one slash more than the pattern. All other slashes count,
// because the access checks of the middleware compare the start of the path.
func matchPattern(pattern, path string) (map[string]string, bool) {
	patternParts := strings.Split(pattern, "/")
	pathParts := strings.Split(strings.TrimSuffix(path, "/"), "/")

	if len(patternParts) != len(pathParts) {
		return nil, false
	}

	params := make(map[string]string)

	for i, part := range patternParts {
		value, err := url.PathUnescape(pathParts[i])
		if err != nil {
			return nil, false
		}
		if strings.HasPrefix(part, "{") && strings.HasSuffix(part, "}") {
			paramName := part[1 : len(part)-1]
			params[paramName] = value
		} else if part != value {
			return nil, false
		}
	}

	return params, true
}

func defaultNotFound(w http.ResponseWriter, r *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "endpoint not found")
}
