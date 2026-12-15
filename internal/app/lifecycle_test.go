package app

import (
	"context"
	"errors"
	"io/fs"
	"strings"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	backend "github.com/alllexey-dev/itmo-widgets-backend"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/migrate"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

// openDB is a pool of the test's own on the database at url, to look at what the apps did.
func openDB(t *testing.T, url string) *db.DB {
	t.Helper()
	d, err := db.Open(context.Background(), url, 2)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(d.Close)
	return d
}

func queryBool(t *testing.T, d *db.DB, sql string, args ...any) bool {
	t.Helper()
	var v bool
	if err := d.Pool().QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func queryText(t *testing.T, d *db.DB, sql string, args ...any) string {
	t.Helper()
	var v string
	if err := d.Pool().QueryRow(context.Background(), sql, args...).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

// probe is a module of the tests: optional routes, jobs and hooks.
type probe struct {
	name   string
	routes func(r *httpx.Router)
	jobs   []sched.Job
	hooks  []httpx.Hook
}

func (p *probe) Name() string { return p.name }
func (p *probe) Routes(r *httpx.Router) {
	if p.routes != nil {
		p.routes(r)
	}
}
func (p *probe) Jobs() []sched.Job   { return p.jobs }
func (p *probe) Hooks() []httpx.Hook { return p.hooks }

func (p *probe) withJobs(j ...sched.Job) *probe {
	p.jobs = j
	return p
}

func TestSingleInstanceIsActiveAndNamesItself(t *testing.T) {
	w := newWorld(t)
	cfg := testConfig(t, pgtest.URL(t), "n1")
	r := start(t, cfg, w.options(cfg, Options{}))

	eventually(t, 10*time.Second, "health 200", isStatus(t, r.url+"/api/health", 200))
	if got := get(t, r.url+"/api/health"); got.body != `{"status":"active","node":"n1"}` ||
		got.header.Get("Content-Type") != "application/json" || got.header.Get("Cache-Control") != "no-store" ||
		got.header.Get("X-Node") != "n1" {
		t.Fatalf("health: %+v", got)
	}
	if got := get(t, r.url+"/api/ready"); got.status != 200 || got.body != `{"status":"ready","node":"n1"}` {
		t.Fatalf("ready: %+v", got)
	}
	for path, status := range map[string]int{"/api/users/me": 401, "/api/nope": 401, "/api/app/nope": 404, "/": 401} {
		got := get(t, r.url+path)
		if got.status != status || got.header.Get("X-Node") != "n1" {
			t.Fatalf("%s: %d with X-Node %q", path, got.status, got.header.Get("X-Node"))
		}
	}
	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
}

func TestStandbyStaysStandbyAndTakesOver(t *testing.T) {
	w := newWorld(t)
	url := pgtest.URL(t)
	check := openDB(t, url)
	cfg1 := testConfig(t, url, "n1")
	first := start(t, cfg1, w.options(cfg1, Options{}))
	eventually(t, 10*time.Second, "n1 active", isStatus(t, first.url+"/api/health", 200))

	cfg2 := testConfig(t, url, "n2")
	second := start(t, cfg2, w.options(cfg2, Options{}))
	eventually(t, 10*time.Second, "n2 ready", isStatus(t, second.url+"/api/ready", 200))
	// Several lease checks of the standby pass while the first instance renews.
	for range 10 {
		if got := get(t, second.url+"/api/health"); got.status != 503 || got.body != `{"status":"standby","node":"n2"}` {
			t.Fatalf("standby health: %+v", got)
		}
		time.Sleep(50 * time.Millisecond)
	}
	if got := get(t, first.url+"/api/health"); got.status != 200 {
		t.Fatalf("n1 health while n2 waits: %+v", got)
	}

	if err := first.stop(t); err != nil {
		t.Fatal(err)
	}
	// Released on shutdown: the standby takes it at its next check, long before the 3 s term would expire.
	eventually(t, 2*time.Second, "n2 active", isStatus(t, second.url+"/api/health", 200))
	if holder := queryText(t, check, "SELECT holder FROM job_leader"); holder != second.Lease().Holder() {
		t.Fatalf("holder %s, want %s", holder, second.Lease().Holder())
	}
}

// A Leader job that is running when shutdown begins sees the lease still held by its instance when it is told to
// stop: the jobs stop before the lease is released.
func TestShutdownStopsJobsBeforeReleasingTheLease(t *testing.T) {
	w := newWorld(t)
	url := pgtest.URL(t)
	check := openDB(t, url)
	var started atomic.Bool
	seen := make(chan string, 1)
	job := sched.Job{Name: "probe.block", Every: 20 * time.Millisecond, Run: func(ctx context.Context) error {
		started.Store(true)
		<-ctx.Done()
		// The row at the moment the job is cancelled: holder and whether it is still in force.
		var holder string
		var live bool
		err := check.Pool().QueryRow(context.Background(), "SELECT holder, expires_at > now() FROM job_leader").Scan(&holder, &live)
		if err != nil {
			seen <- "error: " + err.Error()
		} else if live {
			seen <- holder
		} else {
			seen <- "released"
		}
		return ctx.Err()
	}}
	cfg := testConfig(t, url, "n1")
	r := start(t, cfg, w.options(cfg, Options{Modules: []module.Module{(&probe{name: "shutdown_probe"}).withJobs(job)}}))
	eventually(t, 10*time.Second, "the Leader job runs", started.Load)

	if err := r.stop(t); err != nil {
		t.Fatal(err)
	}
	if got := <-seen; got != r.Lease().Holder() {
		t.Fatalf("when the job stopped the lease was %q, want held by %s", got, r.Lease().Holder())
	}
	if queryBool(t, check, "SELECT expires_at > now() FROM job_leader") {
		t.Fatal("the lease was not released")
	}
}

// An empty database has no job_leader: the primary migrates first and then takes the lease.
func TestBootstrapOnAnEmptyDatabase(t *testing.T) {
	w := newWorld(t)
	empty := pgtest.Empty(t)
	url := empty.Pool().Config().ConnString()
	cfg := testConfig(t, url, "n1")
	r := start(t, cfg, w.options(cfg, Options{}))
	eventually(t, 30*time.Second, "active on the migrated database", isStatus(t, r.url+"/api/health", 200))

	scripts, err := migrate.Embedded().Scripts()
	if err != nil {
		t.Fatal(err)
	}
	var applied int
	if err := empty.Pool().QueryRow(context.Background(), "SELECT count(*) FROM flyway_schema_history WHERE success").Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != len(scripts) {
		t.Fatalf("%d scripts applied, want %d", applied, len(scripts))
	}
	if holder := queryText(t, empty, "SELECT holder FROM job_leader"); holder != r.Lease().Holder() {
		t.Fatalf("holder %q", holder)
	}
}

// withExtraScript is the embedded scripts plus one more, a version above every real one.
func withExtraScript(t *testing.T, file, sql string) *migrate.Runner {
	t.Helper()
	files := fstest.MapFS{}
	entries, err := fs.ReadDir(backend.Migrations, backend.MigrationsDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		b, err := fs.ReadFile(backend.Migrations, backend.MigrationsDir+"/"+e.Name())
		if err != nil {
			t.Fatal(err)
		}
		files["m/"+e.Name()] = &fstest.MapFile{Data: b}
	}
	files["m/"+file] = &fstest.MapFile{Data: []byte(sql)}
	return migrate.New(files, "m")
}

// A newer binary on a standby leaves a pending script alone; it applies it when it takes the lease, before it
// reports active.
func TestOnlyTheLeaseHolderMigrates(t *testing.T) {
	w := newWorld(t)
	url := pgtest.URL(t)
	check := openDB(t, url)
	const marker = "SELECT to_regclass('public.go_app_test_marker') IS NOT NULL"

	cfg1 := testConfig(t, url, "old")
	old := start(t, cfg1, w.options(cfg1, Options{}))
	eventually(t, 10*time.Second, "old active", isStatus(t, old.url+"/api/health", 200))

	cfg2 := testConfig(t, url, "new")
	newer := start(t, cfg2, w.options(cfg2, Options{
		Migrations: withExtraScript(t, "V9000__go_app_test_marker.sql", "CREATE TABLE go_app_test_marker (id integer);"),
	}))
	eventually(t, 10*time.Second, "new ready", isStatus(t, newer.url+"/api/ready", 200))
	time.Sleep(500 * time.Millisecond) // several lease checks of the standby
	if queryBool(t, check, marker) {
		t.Fatal("the standby migrated")
	}
	if got := get(t, newer.url+"/api/health"); got.status != 503 {
		t.Fatalf("new health while standby: %+v", got)
	}

	if err := old.stop(t); err != nil {
		t.Fatal(err)
	}
	eventually(t, 5*time.Second, "new active", isStatus(t, newer.url+"/api/health", 200))
	if !queryBool(t, check, marker) {
		t.Fatal("the new lease holder is active without its migration")
	}
	if !queryBool(t, check, "SELECT EXISTS (SELECT 1 FROM flyway_schema_history WHERE version = '9000' AND success)") {
		t.Fatal("no history row for the new script")
	}
}

// A history that does not match the scripts stops the instance: it releases the lease and Run fails.
func TestSchemaMismatchIsFatal(t *testing.T) {
	w := newWorld(t)
	url := pgtest.URL(t)
	check := openDB(t, url)
	if _, err := check.Pool().Exec(context.Background(), "UPDATE flyway_schema_history SET checksum = checksum + 1 WHERE version = '1'"); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(t, url, "n1")
	r := start(t, cfg, w.options(cfg, Options{}))
	err := r.wait(t, 15*time.Second)
	if !errors.Is(err, migrate.ErrValidation) {
		t.Fatalf("Run returned %v, want a validation error", err)
	}
	if queryBool(t, check, "SELECT expires_at > now() FROM job_leader") {
		t.Fatal("the lease is still held")
	}
	if holder := queryText(t, check, "SELECT holder FROM job_leader"); !strings.HasPrefix(holder, "n1/") {
		t.Fatalf("holder %q: the instance never took the lease", holder)
	}
}
