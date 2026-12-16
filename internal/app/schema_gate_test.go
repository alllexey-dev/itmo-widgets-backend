package app

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

func TestSchemaGateAnswers503UntilReady(t *testing.T) {
	var ready bool
	h := schemaGate(func() bool { return ready })(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	}))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/app/version-info", nil))
	if rec.Code != 503 || rec.Header().Get("Retry-After") != SchemaRetryAfter ||
		rec.Header().Get("Content-Type") != "application/json;charset=UTF-8" ||
		rec.Header().Get("X-Content-Type-Options") != "nosniff" ||
		rec.Body.String() != `{"success":false,"data":null,"error":{"message":"The service is starting, try again shortly","code":"internal_server_error"}}` {
		t.Fatalf("closed: %d %v %s", rec.Code, rec.Header(), rec.Body)
	}
	ready = true
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/api/app/version-info", nil))
	if rec.Code != http.StatusTeapot {
		t.Fatalf("open: %d", rec.Code)
	}
}

// levels records the levels of every log record.
type levels struct {
	mu   sync.Mutex
	recs []string
}

func (l *levels) Enabled(context.Context, slog.Level) bool { return true }
func (l *levels) Handle(_ context.Context, r slog.Record) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.recs = append(l.recs, r.Level.String()+" "+r.Message)
	return nil
}
func (l *levels) WithAttrs([]slog.Attr) slog.Handler { return l }
func (l *levels) WithGroup(string) slog.Handler      { return l }

func (l *levels) errors() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, r := range l.recs {
		if strings.HasPrefix(r, "ERROR") {
			out = append(out, r)
		}
	}
	return out
}

// On an empty database the bootstrap migration runs while the instance already listens: until it is done, requests
// answer 503 with Retry-After and never touch the missing tables; the probes answer as before.
func TestNoRequestRunsBeforeTheBootstrap(t *testing.T) {
	w := newWorld(t)
	empty := pgtest.Empty(t)
	url := empty.Pool().Config().ConnString()

	// The test holds the migration runner's lock, so the bootstrap waits for it.
	conn, err := empty.Pool().Acquire(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(context.Background(), "SELECT pg_advisory_lock($1)", int64(0x466C79776179)); err != nil {
		t.Fatal(err)
	}
	locked := true
	unlock := func() {
		if locked {
			locked = false
			if _, err := conn.Exec(context.Background(), "SELECT pg_advisory_unlock($1)", int64(0x466C79776179)); err != nil {
				t.Fatal(err)
			}
		}
	}
	defer unlock()

	logs := &levels{}
	cfg := testConfig(t, url, "n1")
	r := start(t, cfg, w.options(cfg, Options{Log: slog.New(logs)}))
	eventually(t, 10*time.Second, "ready", isStatus(t, r.url+"/api/ready", 200))
	time.Sleep(300 * time.Millisecond) // the bootstrap is waiting for the lock
	for _, path := range []string{"/api/app/version-info", "/api/users/me", "/api/nope", "/"} {
		got := get(t, r.url+path)
		if got.status != 503 || got.header.Get("Retry-After") != SchemaRetryAfter || got.header.Get("X-Node") != "n1" ||
			!strings.Contains(got.body, `"code":"internal_server_error"`) {
			t.Fatalf("%s before the bootstrap: %+v", path, got)
		}
	}
	if got := get(t, r.url+"/api/health"); got.status != 503 || got.body != `{"status":"standby","node":"n1"}` {
		t.Fatalf("health before the bootstrap: %+v", got)
	}

	unlock()
	eventually(t, 30*time.Second, "version-info served", isStatus(t, r.url+"/api/app/version-info", 200))
	eventually(t, 10*time.Second, "active", isStatus(t, r.url+"/api/health", 200))
	if got := get(t, r.url+"/api/users/me"); got.status != 401 {
		t.Fatalf("after the bootstrap: %+v", got)
	}
	if errs := logs.errors(); len(errs) != 0 {
		t.Fatalf("errors logged: %v", errs)
	}
}

// A schema at V44 or later opens the gate at the first lease step, whether this instance takes the lease or waits
// as a standby: a rolling deploy serves new code on the previous schema.
func TestStandbyServesAtOnce(t *testing.T) {
	w := newWorld(t)
	url := pgtest.URL(t)
	cfg1 := testConfig(t, url, "n1")
	first := start(t, cfg1, w.options(cfg1, Options{}))
	eventually(t, 10*time.Second, "n1 active", isStatus(t, first.url+"/api/health", 200))
	cfg2 := testConfig(t, url, "n2")
	second := start(t, cfg2, w.options(cfg2, Options{}))
	eventually(t, 10*time.Second, "n2 serves", isStatus(t, second.url+"/api/app/version-info", 200))
	if got := get(t, second.url+"/api/health"); got.status != 503 {
		t.Fatalf("n2 health: %+v", got)
	}
}
