// Package httpx is the HTTP side of the runtime: the router over net/http's ServeMux, handlers that return errors,
// the JSON envelope, request readers and the middlewares that are not about credentials (docs/go-rewrite/platform.md,
// sections 2 and 4).
//
// The chain, outermost first, as the Kotlin filters run:
//
//	node and health -> HTTP counter -> 2 MiB body limit -> security headers -> connection auth -> ITMO.ID auth ->
//	authorization -> recording hooks -> router
//
// Authorization runs before routing, so an anonymous caller gets 401 on an unknown route and only an authenticated
// one sees 404. The auth middlewares live in platform/auth; app composes the chain.
package httpx

import (
	"fmt"
	"log/slog"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
)

// HandlerFunc is a route handler. A returned error is answered through apierr.From: an *apierr.Error as it says,
// an expected unique conflict as 409, anything else as 500 with the details only in the log.
type HandlerFunc func(w http.ResponseWriter, r *http.Request) error

// Route is one registered route.
type Route struct {
	Method  string // GET
	Path    string // /api/users/{isu}
	Pattern string // GET /api/users/{isu}
	Module  string // the module that registered it
}

type core struct {
	mux     *http.ServeMux
	routes  []Route
	methods []string // the methods that have at least one route, in registration order
	log     *slog.Logger
}

// Router registers routes on a ServeMux and answers what the mux does not know the way Spring does: 404 and 405 in
// the envelope (405 with an Allow header listing the path's methods), no redirects for trailing slashes or unclean
// paths.
type Router struct {
	c      *core
	module string
}

// NewRouter is an empty router.
func NewRouter(log *slog.Logger) *Router {
	if log == nil {
		log = slog.Default()
	}
	return &Router{c: &core{mux: http.NewServeMux(), log: log}}
}

// For is the same router registering routes in the name of module.
func (r *Router) For(module string) *Router { return &Router{c: r.c, module: module} }

// Handle registers h for pattern, written as "METHOD /path" with {name} wildcards. A GET route also answers HEAD.
// A malformed pattern or a second registration of the same route panics at startup.
func (r *Router) Handle(pattern string, h HandlerFunc) {
	method, p, ok := strings.Cut(pattern, " ")
	if !ok || method == "" || !strings.HasPrefix(p, "/") || strings.Contains(p, " ") {
		panic(fmt.Sprintf("httpx: route %q is not \"METHOD /path\"", pattern))
	}
	if strings.HasSuffix(p, "/") || strings.Contains(p, "...}") || strings.Contains(p, "{$}") {
		panic(fmt.Sprintf("httpx: route %q: only exact paths with {name} segments are routed", pattern))
	}
	c := r.c
	c.mux.Handle(pattern, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		defer func() {
			if p := recover(); p != nil {
				if p == http.ErrAbortHandler {
					panic(p)
				}
				c.log.Error("handler panicked", "route", pattern, "panic", fmt.Sprint(p))
				c.answer(w, apierr.Internal())
			}
		}()
		if err := h(w, req); err != nil {
			c.fail(w, req, pattern, err)
		}
	}))
	c.routes = append(c.routes, Route{Method: method, Path: p, Pattern: pattern, Module: r.module})
	if !slices.Contains(c.methods, method) {
		c.methods = append(c.methods, method)
	}
}

// Routes lists the registered routes in registration order.
func (r *Router) Routes() []Route { return slices.Clone(r.c.routes) }

// Match is the pattern of the route that would serve req, or "" when there is none (an unknown path or a method the
// path does not have). The HTTP counter groups requests by it, also the ones the security chain answers.
func (r *Router) Match(req *http.Request) string {
	if !clean(req.URL.Path) {
		return ""
	}
	_, pattern := r.c.mux.Handler(req)
	return pattern
}

// clean reports whether ServeMux would route p as it is; anything else it would redirect, and Spring answers 404.
func clean(p string) bool {
	return p != "" && p[0] == '/' && !strings.HasSuffix(p, "/") && path.Clean(p) == p
}

// allowed lists the methods that have a route for the path of req.
func (r *Router) allowed(req *http.Request) []string {
	if !clean(req.URL.Path) {
		return nil
	}
	var methods []string
	for _, m := range r.c.methods {
		probe := new(http.Request)
		*probe = *req
		probe.Method = m
		if _, pattern := r.c.mux.Handler(probe); pattern != "" {
			methods = append(methods, m)
		}
	}
	return methods
}

var allowOrder = []string{http.MethodGet, http.MethodHead, http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete}

// ServeHTTP serves a known route, answers OPTIONS on a known path with its methods, and everything else as Spring's
// "Request could not be handled": 404 not_found for an unknown path, 405 invalid_request for a known path with
// another method, with the same Allow header as the OPTIONS answer.
func (r *Router) ServeHTTP(w http.ResponseWriter, req *http.Request) {
	if r.Match(req) != "" {
		r.c.mux.ServeHTTP(w, req)
		return
	}
	methods := r.allowed(req)
	switch {
	case len(methods) == 0:
		apierr.Write(w, apierr.Unhandled(http.StatusNotFound))
	case req.Method == http.MethodOptions:
		w.Header().Set("Allow", allowHeader(methods))
		w.WriteHeader(http.StatusOK)
	default:
		w.Header().Set("Allow", allowHeader(methods))
		apierr.Write(w, apierr.Unhandled(http.StatusMethodNotAllowed))
	}
}

// allowHeader is the Allow value for a path with methods: HEAD with GET, the methods in allowOrder, then OPTIONS.
func allowHeader(methods []string) string {
	if slices.Contains(methods, http.MethodGet) {
		methods = append(methods, http.MethodHead)
	}
	var allow []string
	for _, m := range allowOrder {
		if slices.Contains(methods, m) {
			allow = append(allow, m)
		}
	}
	return strings.Join(append(allow, http.MethodOptions), ",")
}

func (c *core) fail(w http.ResponseWriter, req *http.Request, pattern string, err error) {
	e := apierr.From(err)
	if e.Status >= 500 {
		if req.Context().Err() != nil {
			c.log.Info("request ended before its answer", "route", pattern, "cause", apierr.Describe(err))
		} else {
			// Describe carries the error type, SQL state and constraint only: no message, SQL or value.
			c.log.Error("request failed", "route", pattern, "cause", apierr.Describe(err), "error", err)
		}
	}
	c.answer(w, e)
}

func (c *core) answer(w http.ResponseWriter, e *apierr.Error) {
	if s := StateOf(w); s != nil && s.Wrote() {
		return // the answer has started; nothing can be changed
	}
	apierr.Write(w, e)
}
