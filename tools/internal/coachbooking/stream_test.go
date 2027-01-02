package coachbooking

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
)

func testHandler(m module.Module, p Pilot, logs io.Writer) http.Handler {
	log := slog.New(slog.NewTextHandler(logs, nil))
	router := httpx.NewRouter(log)
	m.Routes(router.For(m.Name()))
	return httpx.Chain(router, httpx.Count(nil, router.Match, log), httpx.BodyLimit(), httpx.SecurityHeaders(),
		auth.JWTAuth(p.Tokens, p.Users, p.Sessions, log), auth.Authorize())
}

func TestDevStreamHasNoImplicitReceiptOrRegistration(t *testing.T) {
	p, _, _ := pilot(t)
	for _, m := range []*DevStream{
		{}, NewDevStream(p, ""), NewDevStream(p, "auto"), NewDevStream(Pilot{}, "ping"),
	} {
		router := httpx.NewRouter(nil)
		m.Routes(router)
		if len(router.Routes()) != 0 || len(m.Jobs()) != 0 {
			t.Fatal("enabled without an explicit receipt and host")
		}
	}
}

func TestDevStreamAdmitsAnEnrolledPhoneOnlyOnTheDevTransport(t *testing.T) {
	p, phone, _ := pilot(t)
	m := NewDevStream(p, "key-update")
	m.binary = filepath.Join(t.TempDir(), "no-worker")
	var logs bytes.Buffer
	server := httptest.NewUnstartedServer(testHandler(m, p, &logs))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	token := phone.Header.Get("Authorization")
	header := binary.BigEndian.AppendUint64([]byte(day), 200002)
	body := append(binary.BigEndian.AppendUint32(header, 11), "not-a-proof"...)
	for _, tt := range []struct {
		name   string
		change func(*http.Request)
		status int
	}{
		{"anonymous", func(r *http.Request) { r.Header.Del("Authorization") }, 401},
		{"invalid bearer", func(r *http.Request) { r.Header.Set("Authorization", "Bearer invalid") }, 401},
		{"wrong origin", func(r *http.Request) { r.Host = "other.invalid" }, 400},
		{"query", func(r *http.Request) { r.URL.RawQuery = "caller=1" }, 400},
		{"cookie", func(r *http.Request) { r.Header.Set("Cookie", "other=1") }, 400},
		{"compressed", func(r *http.Request) { r.Header.Set("Content-Encoding", "gzip") }, 400},
		{"json", func(r *http.Request) { r.Header.Set("Content-Type", "application/json") }, 400},
		{"duplicate type", func(r *http.Request) { r.Header.Add("Content-Type", "application/json") }, 400},
		{"truncated header", func(r *http.Request) { r.Body, r.ContentLength = http.NoBody, 0 }, 400},
		{"valid phone but no worker", func(*http.Request) {}, 200},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+probePath, bytes.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			r.Host = "dev.widgets.alllexey.dev"
			r.Header.Set("Authorization", token)
			r.Header.Set("Content-Type", probeType)
			tt.change(r)
			resp, err := server.Client().Do(r)
			if err != nil {
				t.Fatal("failed test request")
			}
			defer resp.Body.Close()
			got, err := io.ReadAll(resp.Body)
			if err != nil || resp.ProtoMajor != 2 || resp.StatusCode != tt.status {
				t.Fatalf("status %d, want %d", resp.StatusCode, tt.status)
			}
			if tt.status == 200 && (!bytes.Equal(got, []byte{refused}) || resp.Header.Get("Cache-Control") != "no-store") {
				t.Fatal("incomplete exchange did not return a private refusal")
			}
			if bytes.Contains(got, []byte("not-a-proof")) || bytes.Contains(got, []byte(token)) {
				t.Fatal("echoed a request")
			}
		})
	}
	server.Close()
	if bytes.Contains(logs.Bytes(), []byte("not-a-proof")) || bytes.Contains(logs.Bytes(), []byte(token)) {
		t.Fatal("logged a request")
	}
}

type stalledBody struct {
	io.ReadCloser
	waiting chan struct{}
}

func (s stalledBody) Read(b []byte) (int, error) {
	close(s.waiting)
	return s.ReadCloser.Read(b)
}

// Keep the socket open while cancelling only the server-side request.
func TestDevStreamCancellationReleasesTheOnlySlot(t *testing.T) {
	p, phone, _ := pilot(t)
	handler := testHandler(NewDevStream(p, "ping"), p, io.Discard)
	waiting, finished := make(chan struct{}), make(chan struct{})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("X-Stall") != "" {
			defer close(finished)
			r = r.WithContext(ctx)
			r.Body = stalledBody{ReadCloser: r.Body, waiting: waiting}
		}
		handler.ServeHTTP(w, r)
	}))
	server.EnableHTTP2 = true
	server.StartTLS()
	defer server.Close()
	post := func(body io.Reader) int {
		req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, server.URL+probePath, body)
		if err != nil {
			return -1
		}
		req.Host = "dev.widgets.alllexey.dev"
		req.Header.Set("Authorization", phone.Header.Get("Authorization"))
		req.Header.Set("Content-Type", probeType)
		if body != nil {
			req.Header.Set("X-Stall", "1")
		}
		resp, err := server.Client().Do(req)
		if err != nil {
			return -1
		}
		_ = resp.Body.Close()
		return resp.StatusCode
	}
	src, sink := io.Pipe()
	defer sink.Close()
	go post(src)
	select {
	case <-waiting:
	case <-time.After(3 * time.Second):
		t.Fatal("request did not start")
	}
	if post(nil) != 429 {
		t.Fatal("allowed concurrent probes")
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("cancelled probe retained its slot")
	}
	if post(nil) != 400 {
		t.Fatal("next request did not reach header validation")
	}
}
