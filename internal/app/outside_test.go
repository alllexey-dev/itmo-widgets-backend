package app

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"firebase.google.com/go/v4/messaging"
	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/fakes"
)

// outside is every system Backend talks to, faked on loopback: the ITMO.ID realm (key set and the technical
// account's token refresh), My ITMO, ISU, the Reviews project, Gemini behind its egress proxy, FCM and the
// sheet-analyzer socket. Nothing leaves the machine and no key file is needed.
type outside struct {
	realm *fakes.Realm

	refreshTokens []string // the refresh tokens ITMO.ID was asked to refresh
	myItmoCalls   atomic.Int32
	isuCalls      atomic.Int32
	reviewsCalls  atomic.Int32
	geminiCalls   atomic.Int32
	analyzerCalls atomic.Int32
	pushes        []*messaging.Message
	mu            sync.Mutex

	myItmo   *httptest.Server
	isu      *httptest.Server
	reviews  *httptest.Server
	proxy    *httptest.Server
	analyzer string
	logs     *capture
}

const (
	bootstrapRefresh = "synthetic-startup-bootstrap"
	syncedTeacher    = 100001
	syncedTeacherFio = "Синтетический Преподаватель"
	startupLesson    = 920201
)

func newOutside(t *testing.T) *outside {
	o := &outside{realm: fakes.NewRealm(t), logs: &capture{}}
	o.myItmo = httptest.NewServer(http.HandlerFunc(o.serveMyItmo))
	o.isu = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		o.isuCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	o.reviews = httptest.NewServer(http.HandlerFunc(o.serveReviews))
	o.proxy = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		o.geminiCalls.Add(1)
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	t.Cleanup(o.myItmo.Close)
	t.Cleanup(o.isu.Close)
	t.Cleanup(o.reviews.Close)
	t.Cleanup(o.proxy.Close)
	// A unix socket path must stay short (104 bytes on macOS), so not under t.TempDir.
	dir, err := os.MkdirTemp("", "iwsa")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	o.analyzer = filepath.Join(dir, "a.sock")
	ln, err := net.Listen("unix", o.analyzer)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			o.analyzerCalls.Add(1)
			_ = c.Close()
		}
	}()
	return o
}

// configure points cfg at the fakes and switches every feature on, the ones with their own switch included.
func (o *outside) configure(cfg *config.Config) {
	cfg.ItmoID.JWKSURL = o.realm.JWKSURL
	cfg.ItmoID.Issuer = fakes.RealmIssuer
	cfg.MyItmo.RefreshToken = bootstrapRefresh
	cfg.ISU.BaseURL = o.isu.URL
	cfg.ISU.IdentityURL = o.isu.URL + "/auth/realms/itmo/"
	cfg.ISU.RequestDelay = 0
	cfg.ReviewsSync.Enabled = true
	cfg.ReviewsSync.BaseURL = o.reviews.URL
	cfg.ReviewsSync.RequestDelay = 0
	host, port, _ := net.SplitHostPort(strings.TrimPrefix(o.proxy.URL, "http://"))
	cfg.AISummary.Enabled = true
	cfg.AISummary.Model = "gemini-synthetic"
	cfg.AISummary.APIKey = "synthetic-gemini-key"
	cfg.AISummary.BaseURL = "http://gemini.invalid"
	cfg.AISummary.ProxyHost = host
	fmt.Sscan(port, &cfg.AISummary.ProxyPort)
	cfg.AISummary.DailyRequestBudget = 5
	cfg.AISummary.RequestDelay = 0
	cfg.SheetRules.Enabled = true
	cfg.SheetRules.SocketPath = o.analyzer
	cfg.SheetRules.DailyBudget = 5
}

// options are the app options of a process in this outside world: the real security ports of users and connections.
func (o *outside) options(opt Options) Options {
	opt.JWKSClient = o.realm.Client
	opt.Upstreams = Upstreams{MyItmoBaseURL: o.myItmo.URL, ItmoIDIssuer: o.myItmo.URL + "/auth/realms/itmo", Push: o}
	opt.Log = slog.New(o.logs)
	return opt
}

// Send is FCM: it records the message.
func (o *outside) Send(_ context.Context, m *messaging.Message) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pushes = append(o.pushes, m)
	return nil
}

func (o *outside) pushed() []*messaging.Message {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.pushes)
}

func (o *outside) refreshed() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return slices.Clone(o.refreshTokens)
}

func (o *outside) serveMyItmo(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	if strings.HasSuffix(r.URL.Path, "/protocol/openid-connect/token") {
		_ = r.ParseForm()
		o.mu.Lock()
		o.refreshTokens = append(o.refreshTokens, r.PostForm.Get("refresh_token"))
		o.mu.Unlock()
		_, _ = io.WriteString(w, `{"access_token":"synthetic-rotated-access","expires_in":3600,
			"refresh_token":"synthetic-rotated-refresh","refresh_expires_in":86400,"id_token":"synthetic-rotated-id"}`)
		return
	}
	o.myItmoCalls.Add(1)
	envelope := func(result string) { _, _ = io.WriteString(w, `{"error_code":0,"result":`+result+`}`) }
	today := clock.Today(clock.System{})
	switch r.URL.Path {
	case "/api/sport/time_slots":
		envelope(`[{"id":1,"time_start":"12:00","time_end":"13:00"}]`)
	case "/api/sport/sign/schedule/filters":
		envelope(`{"building_id":[{"id":1,"value":"Synthetic building"}],"section_id":[{"id":1,"value":"Synthetic section"}],
			"teacher_isu":[{"id":1,"value":"Synthetic teacher"}],"sport_type_id":[]}`)
	case "/api/sport/semesters/current":
		envelope(fmt.Sprintf(`{"id":1,"date_start":"%sT00:00:00+03:00","date_end":"%sT00:00:00+03:00"}`,
			today.AddDays(-30), today.AddDays(60)))
	case "/api/sport/sign/schedule":
		start := time.Date(today.Year, today.Month, today.Day, 12, 0, 0, 0, clock.Moscow).AddDate(0, 0, 1)
		envelope(fmt.Sprintf(`[{"date":"%s","lessons":[{"id":%d,"section_id":1,"section_name":"Synthetic section",
			"section_level":1,"lesson_level":1,"type_id":1,"time_slot_id":1,"building_id":1,"teacher_isu":1,"room_id":1,
			"room_name":"Synthetic room","date":"%s","date_end":"%s","available":0}]}]`,
			start.Format(time.DateOnly), startupLesson, start.Format(time.RFC3339), start.Add(time.Hour).Format(time.RFC3339)))
	case fmt.Sprintf("/api/personalities/persons/%d", syncedTeacher):
		envelope(fmt.Sprintf(`{"isu":%d,"fio":"%s"}`, syncedTeacher, syncedTeacherFio))
	case "/api/sport/sign/schedule/limits":
		envelope(fmt.Sprintf(`{"1":{"%d":{"limit":10,"available":0}}}`, startupLesson))
	default:
		w.WriteHeader(http.StatusNotFound)
		_, _ = io.WriteString(w, `{"error_code":404}`)
	}
}

func (o *outside) serveReviews(w http.ResponseWriter, r *http.Request) {
	o.reviewsCalls.Add(1)
	w.Header().Set("Content-Type", "application/json")
	switch r.URL.Path {
	case "/registry":
		fmt.Fprintf(w, `{"original":{"%s":%d},"normalized":{}}`, syncedTeacherFio, syncedTeacher)
	case fmt.Sprintf("/teacher/%d", syncedTeacher):
		fmt.Fprintf(w, `{"id":%d,"name":"%s","comments":[]}`, syncedTeacher, syncedTeacherFio)
	default:
		w.WriteHeader(http.StatusNotFound)
	}
}

// capture keeps the records of the process log.
type capture struct {
	mu      sync.Mutex
	records []string
}

func (c *capture) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelInfo }

func (c *capture) Handle(_ context.Context, r slog.Record) error {
	var b strings.Builder
	b.WriteString(r.Level.String() + " " + r.Message)
	r.Attrs(func(a slog.Attr) bool {
		b.WriteString(" " + a.Key + "=" + a.Value.String())
		return true
	})
	c.mu.Lock()
	c.records = append(c.records, b.String())
	c.mu.Unlock()
	return nil
}

func (c *capture) WithAttrs([]slog.Attr) slog.Handler { return c }
func (c *capture) WithGroup(string) slog.Handler      { return c }

func (c *capture) lines(prefix string) []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []string
	for _, l := range c.records {
		if strings.HasPrefix(l, prefix) {
			out = append(out, l)
		}
	}
	return out
}

// caller is an HTTP client of a running process.
type caller struct {
	t   *testing.T
	url string
}

type reply struct {
	status int
	header http.Header
	body   string
}

// do sends method path with body (JSON when not empty) and the given headers ("Name: value").
func (c caller) do(method, path, body string, headers ...string) reply {
	c.t.Helper()
	var rd io.Reader
	if body != "" {
		rd = strings.NewReader(body)
	}
	req, err := http.NewRequest(method, c.url+path, rd)
	if err != nil {
		c.t.Fatal(err)
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	for _, h := range headers {
		name, value, _ := strings.Cut(h, ": ")
		req.Header.Add(name, value)
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		c.t.Fatal(err)
	}
	return reply{resp.StatusCode, resp.Header, string(b)}
}

// expect fails unless the reply has status and, when code is set, that error code.
func (r reply) expect(t *testing.T, what string, status int, code string) reply {
	t.Helper()
	if r.status != status || (code != "" && !strings.Contains(r.body, `"code":"`+code+`"`)) {
		t.Fatalf("%s: %d %s, want %d %s", what, r.status, r.body, status, code)
	}
	return r
}

// enroll registers isu as a user who turned the services on, directly in the database.
func enroll(t *testing.T, d *db.DB, isu int) uuid.UUID {
	t.Helper()
	id := uuid.New()
	ctx := context.Background()
	if _, err := d.Pool().Exec(ctx, `INSERT INTO users (id, isu, created_at, enrolled_at) VALUES ($1, $2, now(), now())`, id, isu); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Pool().Exec(ctx, `INSERT INTO user_settings (user_id) VALUES ($1)`, id); err != nil {
		t.Fatal(err)
	}
	return id
}

// exec runs sql on d or fails the test.
func exec(t *testing.T, d *db.DB, sql string, args ...any) {
	t.Helper()
	if _, err := d.Pool().Exec(context.Background(), sql, args...); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
}

// connectionToken is a connection token and the hash stored for it.
func connectionToken(fill string) (string, string) {
	token := "iwc_" + strings.Repeat(fill, 43)
	sum := sha256.Sum256([]byte(token))
	return token, hex.EncodeToString(sum[:])
}
