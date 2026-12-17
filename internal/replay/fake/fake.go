// Package fake is the outside world of the replay stand: every host the backends call (stand.Hosts) resolves to
// one process of this package. It answers the ITMO.ID realm's key set, the canned answers registered in code
// (Handle, in a hosts_<name>.go file per host) and the stubs a scenario sets at run time; every other call is
// refused with 503 and logged. Every call is recorded with the backend that made it, so the driver can compare
// what each backend asked of the world.
package fake

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"io"
	"log/slog"
	"net"
	"net/http"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/stand"
)

// Call is one request a backend sent to the outside world.
type Call struct {
	Seq    int64               `json:"seq"`
	Time   time.Time           `json:"time"`
	Side   string              `json:"side"` // the Compose service that called: kotlin, go, rehearsal, or the address
	Host   string              `json:"host"`
	Method string              `json:"method"`
	Path   string              `json:"path"`
	Query  string              `json:"query,omitempty"`
	Header map[string][]string `json:"header,omitempty"`
	Body   string              `json:"body,omitempty"`
	Status int                 `json:"status"`
	Answer string              `json:"answer"` // realm, handler, stub or refused
}

// Stub is a canned answer set at run time through the control API. Empty Side, Method or Host match any; Path is
// exact, or a prefix when it ends with '*'. The newest matching stub answers. Times > 0 limits how often it answers.
type Stub struct {
	Side   string            `json:"side,omitempty"`
	Host   string            `json:"host,omitempty"`
	Method string            `json:"method,omitempty"`
	Path   string            `json:"path"`
	Status int               `json:"status"`
	Header map[string]string `json:"header,omitempty"`
	Body   string            `json:"body,omitempty"`
	Times  int               `json:"times,omitempty"`
}

func (s *Stub) matches(side, host, method, p string) bool {
	if s.Side != "" && s.Side != side || s.Host != "" && s.Host != host || s.Method != "" && s.Method != method {
		return false
	}
	if prefix, ok := strings.CutSuffix(s.Path, "*"); ok {
		return strings.HasPrefix(p, prefix)
	}
	return s.Path == p
}

type route struct {
	host, method, pattern string
	h                     http.HandlerFunc
}

var (
	routesMu sync.Mutex
	routes   []route
)

// Handle registers a canned answer in code for host (one of stand.Hosts), method ("" for any) and a path pattern of
// path.Match. Call it from init() of a hosts_<name>.go file; the request's side is in the X-Replay-Side header.
// Several files may register one pattern (ISU serves every page at /pls/apex/f): a handler that writes nothing, not
// even a header, passes the request to the next one in registration order, so each answers only its own data.
func Handle(host, method, pattern string, h http.HandlerFunc) {
	routesMu.Lock()
	defer routesMu.Unlock()
	routes = append(routes, route{host, method, pattern, h})
}

func findRoutes(host, method, p string) []http.HandlerFunc {
	routesMu.Lock()
	defer routesMu.Unlock()
	var out []http.HandlerFunc
	for _, r := range routes {
		if r.host != host || r.method != "" && r.method != method {
			continue
		}
		if ok, _ := path.Match(r.pattern, p); ok {
			out = append(out, r.h)
		}
	}
	return out
}

// passWriter tells whether a handler answered.
type passWriter struct {
	http.ResponseWriter
	wrote bool
}

func (p *passWriter) WriteHeader(code int) {
	p.wrote = true
	p.ResponseWriter.WriteHeader(code)
}

func (p *passWriter) Write(b []byte) (int, error) {
	p.wrote = true
	return p.ResponseWriter.Write(b)
}

// SideHeader carries the calling side to a Handle function.
const SideHeader = "X-Replay-Side"

// Server is the fake.
type Server struct {
	Realm *stand.Realm
	Log   *slog.Logger

	mu    sync.Mutex
	calls []Call
	seq   int64
	stubs []*Stub
	sides sides
}

const bodyLimit = 64 << 10

// ServeHTTP answers a backend's call to the outside world.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	host := r.Host
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	side := s.sides.of(r.RemoteAddr)
	body, _ := io.ReadAll(io.LimitReader(r.Body, bodyLimit))
	r.Body = io.NopCloser(bytes.NewReader(body))
	rec := &recorder{ResponseWriter: w, status: http.StatusOK}
	answer := s.answer(rec, r, side, host)
	call := Call{
		Time: time.Now().UTC(), Side: side, Host: host, Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery,
		Header: r.Header.Clone(), Body: string(body), Status: rec.status, Answer: answer,
	}
	s.mu.Lock()
	s.seq++
	call.Seq = s.seq
	s.calls = append(s.calls, call)
	s.mu.Unlock()
	level := slog.LevelInfo
	if answer == "refused" {
		level = slog.LevelWarn
	}
	s.Log.Log(r.Context(), level, "outside call", "seq", call.Seq, "side", side, "method", r.Method,
		"url", "https://"+host+r.URL.Path, "status", rec.status, "answer", answer)
}

func (s *Server) answer(w http.ResponseWriter, r *http.Request, side, host string) string {
	if host == "id.itmo.ru" && r.Method == http.MethodGet && r.URL.Path == stand.RealmJWKS {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(s.Realm.JWKS())
		return "realm"
	}
	if st := s.stub(side, host, r.Method, r.URL.Path); st != nil {
		for k, v := range st.Header {
			w.Header().Set(k, v)
		}
		status := st.Status
		if status == 0 {
			status = http.StatusOK
		}
		w.WriteHeader(status)
		_, _ = io.WriteString(w, st.Body)
		return "stub"
	}
	r.Header.Set(SideHeader, side)
	for _, h := range findRoutes(host, r.Method, r.URL.Path) {
		pw := &passWriter{ResponseWriter: w}
		h(pw, r)
		if pw.wrote {
			return "handler"
		}
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusServiceUnavailable)
	_, _ = io.WriteString(w, `{"replay":"refused: the stand has no answer for this call"}`)
	return "refused"
}

func (s *Server) stub(side, host, method, p string) *Stub {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i := len(s.stubs) - 1; i >= 0; i-- {
		st := s.stubs[i]
		if !st.matches(side, host, method, p) {
			continue
		}
		if st.Times > 0 {
			st.Times--
			if st.Times == 0 {
				s.stubs = slices.Delete(s.stubs, i, i+1)
			}
		}
		return st
	}
	return nil
}

// Control is the control API the driver uses through the forwarder:
//
//	GET    /_stand/calls?after=N  the calls after sequence number N
//	POST   /_stand/stubs          add a Stub (JSON)
//	DELETE /_stand/stubs          remove every stub
//	GET    /_stand/health         200
func (s *Server) Control() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_stand/health", func(w http.ResponseWriter, _ *http.Request) { _, _ = io.WriteString(w, "ok") })
	mux.HandleFunc("GET /_stand/calls", func(w http.ResponseWriter, r *http.Request) {
		after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
		s.mu.Lock()
		out := []Call{}
		for _, c := range s.calls {
			if c.Seq > after {
				out = append(out, c)
			}
		}
		s.mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(out)
	})
	mux.HandleFunc("POST /_stand/stubs", func(w http.ResponseWriter, r *http.Request) {
		var st Stub
		if err := json.NewDecoder(r.Body).Decode(&st); err != nil || st.Path == "" {
			http.Error(w, "a stub needs at least a path", http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		s.stubs = append(s.stubs, &st)
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /_stand/stubs", func(w http.ResponseWriter, _ *http.Request) {
		s.mu.Lock()
		s.stubs = nil
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

// Run serves the outside world on :443 (TLS with cert) and :80, and the control API on control, until ctx ends.
func (s *Server) Run(ctx context.Context, cert tls.Certificate, control string) error {
	errs := make(chan error, 3)
	tlsSrv := &http.Server{Addr: ":443", Handler: s, TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}},
		ReadHeaderTimeout: 10 * time.Second}
	plain := &http.Server{Addr: ":80", Handler: s.proxyOr(s, tlsSrv.TLSConfig), ReadHeaderTimeout: 10 * time.Second}
	ctl := &http.Server{Addr: control, Handler: s.Control(), ReadHeaderTimeout: 10 * time.Second}
	go func() { errs <- tlsSrv.ListenAndServeTLS("", "") }()
	go func() { errs <- plain.ListenAndServe() }()
	go func() { errs <- ctl.ListenAndServe() }()
	select {
	case <-ctx.Done():
	case err := <-errs:
		return err
	}
	for _, srv := range []*http.Server{tlsSrv, plain, ctl} {
		_ = srv.Close()
	}
	return nil
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (r *recorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// sides maps a caller's address to its Compose service by resolving the service names inside the stand's network.
type sides struct {
	mu      sync.Mutex
	byIP    map[string]string
	fetched time.Time
}

// Names are the services whose calls the fake tells apart.
var Names = []string{"kotlin", "go", "rehearsal"}

func (s *sides) of(remote string) string {
	ip, _, err := net.SplitHostPort(remote)
	if err != nil {
		ip = remote
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	// A restart of both backends (RestartBackends, the stop before the database comparison) may swap their
	// addresses, so a mapping is trusted only briefly: a stop and a start take seconds, the lookup a millisecond.
	if name, ok := s.byIP[ip]; ok && time.Since(s.fetched) < time.Second {
		return name
	}
	s.byIP = map[string]string{}
	for _, n := range Names {
		addrs, _ := net.LookupHost(n)
		for _, a := range addrs {
			s.byIP[a] = n
		}
	}
	s.fetched = time.Now()
	if name, ok := s.byIP[ip]; ok {
		return name
	}
	return ip
}
