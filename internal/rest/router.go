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
	protection []Middleware
}

// Middleware is a function that wraps an http.Handler.
type Middleware func(http.Handler) http.Handler

// NewRouter creates a new router.
func NewRouter() *Router {
	return &Router{}
}

// Use adds middleware that sees every request.
func (r *Router) Use(mw Middleware) {
	r.middleware = append(r.middleware, mw)
}

// Protect adds middleware that runs after the one of Use and only before a
// route. An answer of the router itself, such as 404, shows no data and needs no
// login.
func (r *Router) Protect(mw Middleware) {
	r.protection = append(r.protection, mw)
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

// ServeHTTP implements http.Handler. No answer may stay in a cache, because each
// one depends on the rights of the user and on the present data.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	handler, params := r.find(req)
	wrap(handler, r.middleware).ServeHTTP(w, req.WithContext(withParams(req.Context(), params)))
}

func wrap(handler http.Handler, middleware []Middleware) http.Handler {
	for _, mw := range slices.Backward(middleware) {
		handler = mw(handler)
	}
	return handler
}

// find returns the handler of the request and the parameters in its path. A GET
// route also answers HEAD: net/http sends the header and drops the content
// (RFC 9110, 9.3.2).
func (r *Router) find(req *http.Request) (http.Handler, map[string]string) {
	var methods []string // The methods of the path, without the one of the request.
	for _, route := range r.routes {
		params, ok := matchPattern(route.Pattern, req.URL.EscapedPath())
		if !ok {
			continue
		}
		if route.Method == req.Method || (route.Method == http.MethodGet && req.Method == http.MethodHead) {
			return wrap(route.Handler, r.protection), params
		}
		methods = append(methods, route.Method)
	}
	if len(methods) == 0 {
		return http.HandlerFunc(notFound), nil
	}
	return r.withoutRoute(methods), nil
}

// withoutRoute answers a request for a path that has routes only for the other
// methods. It tells which ones, and OPTIONS asks for nothing else (RFC 9110,
// 9.1 and 9.3.7). A browser sends OPTIONS before a request to another origin.
func (r *Router) withoutRoute(methods []string) http.Handler {
	if slices.Contains(methods, http.MethodGet) {
		methods = append(methods, http.MethodHead)
	}
	allow := strings.Join(append(methods, http.MethodOptions), ", ")
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		w.Header().Set("Allow", allow)
		switch {
		case req.Method == http.MethodOptions:
			w.WriteHeader(http.StatusNoContent)
		case r.implements(req.Method):
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed", "this endpoint allows only "+allow)
		default:
			writeError(w, http.StatusNotImplemented, "not_implemented", "unknown method")
		}
	})
}

// implements tells if any path has the method.
func (r *Router) implements(method string) bool {
	return method == http.MethodHead || slices.ContainsFunc(r.routes, func(route Route) bool {
		return route.Method == method
	})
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

func notFound(w http.ResponseWriter, _ *http.Request) {
	writeError(w, http.StatusNotFound, "not_found", "endpoint not found")
}
