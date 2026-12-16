package main

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/health"
)

// A missing required variable stops the start with exit code 1, before any connection is made.
func TestInvalidConfigurationExitsOne(t *testing.T) {
	t.Setenv("DB_URL", "")
	t.Setenv("DB_USER", "")
	t.Setenv("DB_PASSWORD", "")
	if code := run(); code != 1 {
		t.Fatalf("exit code %d, want 1", code)
	}
}

// The healthcheck probe exits 0 only on a 200 of the probed path, and probes /api/health with -health.
func TestHealthcheck(t *testing.T) {
	ready := http.StatusOK
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case health.ReadyPath:
			w.WriteHeader(ready)
		case health.HealthPath:
			w.WriteHeader(http.StatusServiceUnavailable)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	u, err := url.Parse(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	port := u.Port()
	var out bytes.Buffer
	if code := healthcheck(nil, port, &out); code != 0 {
		t.Fatalf("ready: %d %s", code, out.String())
	}
	if code := healthcheck([]string{"-health"}, port, &out); code != 1 {
		t.Fatalf("standby health: %d", code)
	}
	ready = http.StatusServiceUnavailable
	if code := healthcheck(nil, port, &out); code != 1 {
		t.Fatalf("not ready: %d", code)
	}
	srv.Close()
	if code := healthcheck(nil, port, &out); code != 1 {
		t.Fatalf("nobody listening: %d", code)
	}
	if code := healthcheck(nil, "x", &out); code != 1 {
		t.Fatalf("bad port: %d", code)
	}
	if code := healthcheck([]string{"-nope"}, port, &out); code != 1 {
		t.Fatalf("bad flag: %d", code)
	}
}
