package httpx

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
)

// Middleware wraps a handler.
type Middleware func(http.Handler) http.Handler

// Chain wraps h with the middlewares; the first one is the outermost.
func Chain(h http.Handler, middlewares ...Middleware) http.Handler {
	for i := len(middlewares) - 1; i >= 0; i-- {
		h = middlewares[i](h)
	}
	return h
}

// State is what the chain knows about the answer: whether it has started and with which status. Middlewares that
// must act right before the first byte (the security headers) register a hook on it.
type State struct {
	http.ResponseWriter
	status int
	wrote  bool
	before []func(http.Header)
}

// Track wraps w once per request; a second call returns the same State.
func Track(w http.ResponseWriter) *State {
	if s, ok := w.(*State); ok {
		return s
	}
	return &State{ResponseWriter: w}
}

// StateOf is the State of w, or nil when the request does not run inside the chain (a handler test).
func StateOf(w http.ResponseWriter) *State {
	s, _ := w.(*State)
	return s
}

// Wrote reports whether the answer has started.
func (s *State) Wrote() bool { return s.wrote }

// Status is the status of the answer; 200 until one is written, as net/http sends.
func (s *State) Status() int {
	if s.status == 0 {
		return http.StatusOK
	}
	return s.status
}

// BeforeWrite registers fn to run on the headers right before the answer starts.
func (s *State) BeforeWrite(fn func(http.Header)) { s.before = append(s.before, fn) }

func (s *State) start(status int) {
	if s.wrote {
		return
	}
	s.wrote = true
	s.status = status
	for i := len(s.before) - 1; i >= 0; i-- {
		s.before[i](s.Header())
	}
}

func (s *State) WriteHeader(status int) {
	if status >= 200 { // 1xx are informational and do not start the answer
		s.start(status)
	}
	s.ResponseWriter.WriteHeader(status)
}

func (s *State) Write(b []byte) (int, error) {
	s.start(http.StatusOK)
	return s.ResponseWriter.Write(b)
}

// FlushError lets a streaming handler push what it has; http.ResponseController.Flush lands here. The answer starts
// (the hooks run) before the first byte goes out, as with Write. It reaches the writer underneath through
// http.ResponseController, so a wrapper that only offers Unwrap is flushed too.
func (s *State) FlushError() error {
	s.start(http.StatusOK)
	return http.NewResponseController(s.ResponseWriter).Flush()
}

// Flush is FlushError for callers that use http.Flusher.
func (s *State) Flush() { _ = s.FlushError() }

// Unwrap is for http.ResponseController.
func (s *State) Unwrap() http.ResponseWriter { return s.ResponseWriter }

// Observer receives every answer under /api/: the HTTP counters of platform/metrics.
type Observer interface {
	Observe(method, pattern string, status int, elapsed time.Duration)
}

// UntimedObserver is an Observer that can also count an answer without timing it (metrics.HTTPRecorder).
type UntimedObserver interface {
	ObserveUntimed(method, pattern string, status int)
}

type untimedKey struct{}

// Untimed marks the request's answer as one that waits by design (the agent long-poll once its handler took the
// request): Count counts it but does not time it, as Kotlin leaves its asynchronous answers untimed.
func Untimed(r *http.Request) {
	if flag, ok := r.Context().Value(untimedKey{}).(*bool); ok {
		*flag = true
	}
}

// Count reports every /api/ answer to obs with the pattern of the route that would serve it ("" for an unknown
// route or method), including the answers of the inner middlewares: 413, 401, 403. A panic that escapes the chain,
// on any path, is answered 500 internal_server_error (when nothing was written yet) and counted as 500. obs may be
// nil: then nothing is counted, but panics are still answered.
func Count(obs Observer, match func(*http.Request) string, log *slog.Logger) Middleware {
	if log == nil {
		log = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			state := Track(w)
			observe := obs != nil && strings.HasPrefix(r.URL.Path, "/api/")
			started := time.Now()
			untimed := new(bool)
			r = r.WithContext(context.WithValue(r.Context(), untimedKey{}, untimed))
			pattern := ""
			if observe && match != nil {
				pattern = match(r)
			}
			defer func() {
				status := state.Status()
				if p := recover(); p != nil {
					if p == http.ErrAbortHandler {
						panic(p)
					}
					log.Error("request panicked outside its handler", "panic", fmt.Sprint(p))
					status = http.StatusInternalServerError
					if !state.Wrote() {
						apierr.WriteFilter(state, apierr.Internal())
					}
				}
				if observe {
					if u, ok := obs.(UntimedObserver); ok && *untimed {
						u.ObserveUntimed(r.Method, pattern, status)
					} else {
						obs.Observe(r.Method, pattern, status, time.Since(started))
					}
				}
			}()
			next.ServeHTTP(state, r)
		})
	}
}

// MaxBody is the largest request body, 2 MiB; the largest real one, a schedule sync, stays under 1 MB.
const MaxBody = 2 << 20

// BodyLimit caps every request body before authentication. A larger declared length is answered 413 unread; a body
// without a length (chunked) fails reading past the cap, which ReadJSON answers as 400.
func BodyLimit() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.ContentLength > MaxBody {
				apierr.WriteFilter(w, apierr.New(http.StatusRequestEntityTooLarge, apierr.InvalidRequest, "Request body too large"))
				return
			}
			if r.ContentLength < 0 && r.Body != nil {
				r.Body = http.MaxBytesReader(w, r.Body, MaxBody)
			}
			next.ServeHTTP(w, r)
		})
	}
}

// SecurityHeaders writes the security headers of every answer (the set the Kotlin backend sent: nosniff, DENY, a
// disabled XSS filter and no caching). The three cache headers are left out when the handler set its own Cache-Control (GET /api/pair/jwks).
func SecurityHeaders() Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			state := Track(w)
			state.BeforeWrite(func(h http.Header) {
				h.Set("X-Content-Type-Options", "nosniff")
				h.Set("X-Frame-Options", "DENY")
				h.Set("X-XSS-Protection", "0")
				if h.Get("Cache-Control") == "" {
					h.Set("Cache-Control", "no-cache, no-store, max-age=0, must-revalidate")
					h.Set("Pragma", "no-cache")
					h.Set("Expires", "0")
				}
			})
			next.ServeHTTP(state, r)
		})
	}
}

// Hook sees a request the security chain let through, before its handler: the recording of client versions,
// client activity and active weeks. A hook never fails or changes the request; a panic in one is logged and
// swallowed.
type Hook func(r *http.Request)

// Hooks runs the hooks of every request under /api/ that reached the router.
func Hooks(hooks func() []Hook, log *slog.Logger) Middleware {
	if log == nil {
		log = slog.Default()
	}
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/api/") {
				for _, hook := range hooks() {
					runHook(hook, r, log)
				}
			}
			next.ServeHTTP(w, r)
		})
	}
}

func runHook(hook Hook, r *http.Request, log *slog.Logger) {
	defer func() {
		if p := recover(); p != nil {
			log.Error("request hook panicked", "panic", fmt.Sprint(p))
		}
	}()
	hook(r)
}

var addressLiteral = regexp.MustCompile(`^[0-9A-Fa-f:.]{2,64}$`)

// ClientAddress is the caller's address for rate limiting anonymous routes (pairing). X-Real-IP is believed only
// when it looks like an address and the direct peer is one of the trusted proxies (TRUSTED_PROXIES; by default
// loopback and the site-local ranges, as the Kotlin ClientAddress trusts). X-Forwarded-For is never used: its
// leftmost entries come from the client. Otherwise it is the peer address, at most 64 characters.
func ClientAddress(r *http.Request, trusted []netip.Prefix) string {
	peer := r.RemoteAddr
	if addrPort, err := netip.ParseAddrPort(peer); err == nil {
		peer = addrPort.Addr().WithZone("").String()
	}
	if values, ok := r.Header["X-Real-Ip"]; ok && len(values) > 0 {
		forwarded := strings.TrimSpace(values[0])
		if addressLiteral.MatchString(forwarded) && isTrusted(peer, trusted) {
			return forwarded
		}
	}
	if len(peer) > 64 {
		peer = peer[:64]
	}
	return peer
}

func isTrusted(peer string, trusted []netip.Prefix) bool {
	if !addressLiteral.MatchString(peer) {
		return false
	}
	addr, err := netip.ParseAddr(peer)
	if err != nil {
		return false
	}
	addr = addr.Unmap() // an IPv4-mapped IPv6 peer counts as its IPv4 address
	for _, prefix := range trusted {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}
