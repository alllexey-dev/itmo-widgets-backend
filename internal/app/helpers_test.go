package app

import (
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/leader"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/fakes"
)

// noDatabase is a URL nobody listens on: the chain tests never reach the database (the pool connects lazily).
const noDatabase = "postgres://nobody:nothing@127.0.0.1:1/none?sslmode=disable"

// shortLease are lease timings that let the lifecycle tests run in a second or two.
var shortLease = leader.Options{
	Term:        3 * time.Second,
	RenewEvery:  300 * time.Millisecond,
	DemoteAfter: 2 * time.Second,
	CheckEvery:  100 * time.Millisecond,
	RetryEvery:  100 * time.Millisecond,
	QueryLimit:  2 * time.Second,
}

// testConfig is the configuration of a node on the database at dbURL (a postgres:// URL with user and password).
func testConfig(t *testing.T, dbURL, node string) *config.Config {
	t.Helper()
	u, err := url.Parse(dbURL)
	if err != nil {
		t.Fatal(err)
	}
	user := u.User.Username()
	password, _ := u.User.Password()
	u.User = nil
	env := map[string]string{"DB_URL": u.String(), "DB_USER": user, "DB_PASSWORD": password, "NODE_NAME": node}
	cfg, err := config.Load(func(k string) (string, bool) { v, ok := env[k]; return v, ok }, nil)
	if err != nil {
		t.Fatal(err)
	}
	return cfg
}

// world is the fake outside of one test: an ITMO.ID realm and the security ports.
type world struct {
	realm       *fakes.Realm
	users       *fakes.Users
	connections *fakes.Connections
}

func newWorld(t *testing.T) *world {
	return &world{realm: fakes.NewRealm(t), users: fakes.NewUsers(), connections: fakes.NewConnections()}
}

// options are the app options of a test in w: the realm's key set and the fake ports.
func (w *world) options(cfg *config.Config, opt Options) Options {
	cfg.ItmoID.JWKSURL = w.realm.JWKSURL
	cfg.ItmoID.Issuer = fakes.RealmIssuer
	opt.JWKSClient = w.realm.Client
	opt.Ports = Ports{Users: w.users, Connections: w.connections, Sessions: w.connections}
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	return opt
}

// build is an App that is never run. Its chain serves as after the bootstrap (the schema gate open): the test
// databases are migrated.
func build(t *testing.T, cfg *config.Config, opt Options) *App {
	t.Helper()
	a, err := New(context.Background(), cfg, opt)
	if err != nil {
		t.Fatal(err)
	}
	a.schemaReady.Store(true)
	t.Cleanup(a.Close)
	return a
}

// running is an App serving on a local port.
type running struct {
	*App
	url    string
	cancel context.CancelFunc
	done   chan error
}

// start runs an App on 127.0.0.1 until the test ends or stop is called.
func start(t *testing.T, cfg *config.Config, opt Options) *running {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	opt.Listener = ln
	if opt.Lease == (leader.Options{}) {
		opt.Lease = shortLease
	}
	if opt.DrainTimeout == 0 {
		opt.DrainTimeout = 2 * time.Second
	}
	if opt.Log == nil {
		opt.Log = slog.New(slog.DiscardHandler)
	}
	a, err := New(context.Background(), cfg, opt)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	r := &running{App: a, url: "http://" + ln.Addr().String(), cancel: cancel, done: make(chan error, 1)}
	go func() { r.done <- a.Run(ctx) }()
	t.Cleanup(func() { _ = r.stop(t) })
	return r
}

// stop shuts the App down and returns what Run returned. A second call returns nil.
func (r *running) stop(t *testing.T) error {
	t.Helper()
	r.cancel()
	select {
	case err, ok := <-r.done:
		if !ok {
			return nil
		}
		close(r.done)
		return err
	case <-time.After(30 * time.Second):
		t.Fatal("Run did not return within 30 s of the shutdown")
		return nil
	}
}

// wait waits for Run to return by itself.
func (r *running) wait(t *testing.T, within time.Duration) error {
	t.Helper()
	select {
	case err := <-r.done:
		close(r.done)
		return err
	case <-time.After(within):
		t.Fatalf("Run did not return within %s", within)
		return nil
	}
}

type answer struct {
	status int
	header http.Header
	body   string
}

func get(t *testing.T, url string) answer {
	t.Helper()
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return answer{resp.StatusCode, resp.Header, string(b)}
}

// eventually polls cond every 20 ms until it holds or within passes.
func eventually(t *testing.T, within time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(within)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("%s: not within %s", what, within)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func isStatus(t *testing.T, url string, status int) func() bool {
	return func() bool { return get(t, url).status == status }
}
