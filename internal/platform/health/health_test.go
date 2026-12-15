package health

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func serve(t *testing.T, h http.Handler, method, path string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec
}

func TestProbes(t *testing.T) {
	var active atomic.Bool
	var pingErr atomic.Pointer[error]
	var inner atomic.Int32
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inner.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
	})
	h := Middleware(Options{
		Node:   "n1",
		Active: active.Load,
		Ping: func(context.Context) error {
			if p := pingErr.Load(); p != nil {
				return *p
			}
			return nil
		},
	})(next)

	cases := []struct {
		name         string
		active       bool
		pingFails    bool
		method, path string
		status       int
		body         string
	}{
		{"standby health", false, false, http.MethodGet, HealthPath, 503, `{"status":"standby","node":"n1"}`},
		{"active health", true, false, http.MethodGet, HealthPath, 200, `{"status":"active","node":"n1"}`},
		{"head is get", true, false, http.MethodHead, HealthPath, 200, `{"status":"active","node":"n1"}`},
		{"ready on a standby", false, false, http.MethodGet, ReadyPath, 200, `{"status":"ready","node":"n1"}`},
		{"database down", true, true, http.MethodGet, ReadyPath, 503, `{"status":"unavailable","node":"n1"}`},
		{"query string ignored", true, false, http.MethodGet, HealthPath + "?x=1", 200, `{"status":"active","node":"n1"}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			active.Store(c.active)
			if c.pingFails {
				err := errors.New("down")
				pingErr.Store(&err)
			} else {
				pingErr.Store(nil)
			}
			before := inner.Load()
			rec := serve(t, h, c.method, c.path)
			if rec.Code != c.status || rec.Body.String() != c.body {
				t.Fatalf("got %d %s, want %d %s", rec.Code, rec.Body.String(), c.status, c.body)
			}
			if inner.Load() != before {
				t.Fatal("a probe reached the inner chain")
			}
			for header, want := range map[string]string{NodeHeader: "n1", "Content-Type": "application/json", "Cache-Control": "no-store"} {
				if got := rec.Header().Get(header); got != want {
					t.Fatalf("%s = %q, want %q", header, got, want)
				}
			}
		})
	}
}

func TestOtherRequestsFallThroughWithTheNode(t *testing.T) {
	var inner atomic.Int32
	h := Middleware(Options{Node: "n2", Active: func() bool { return true }})(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inner.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	for _, req := range []struct{ method, path string }{
		{http.MethodPost, HealthPath},
		{http.MethodDelete, ReadyPath},
		{http.MethodGet, "/api/users/me"},
		{http.MethodGet, HealthPath + "/x"},
		{http.MethodGet, "/"},
	} {
		rec := serve(t, h, req.method, req.path)
		if rec.Code != http.StatusNotFound || rec.Header().Get(NodeHeader) != "n2" {
			t.Fatalf("%s %s: got %d with X-Node %q", req.method, req.path, rec.Code, rec.Header().Get(NodeHeader))
		}
	}
	if inner.Load() != 5 {
		t.Fatalf("inner chain saw %d requests, want 5", inner.Load())
	}
}

func TestReadyBoundsThePing(t *testing.T) {
	h := Middleware(Options{
		Node:        "n1",
		PingTimeout: 20 * time.Millisecond,
		Ping: func(ctx context.Context) error {
			<-ctx.Done()
			return ctx.Err()
		},
	})(http.NotFoundHandler())
	started := time.Now()
	rec := serve(t, h, http.MethodGet, ReadyPath)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("got %d, want 503", rec.Code)
	}
	if took := time.Since(started); took > time.Second {
		t.Fatalf("ready took %s", took)
	}
}
