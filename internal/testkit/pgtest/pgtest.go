// Package pgtest gives tests a real PostgreSQL 17: one container per test process, the schema migrated once into a
// template database, and a fresh copy of it for every test (docs/go-rewrite/features.md, "Tests").
//
// The container is started by testcontainers-go and needs Docker. With colima set
// DOCKER_HOST=unix://$HOME/.colima/default/docker.sock and TESTCONTAINERS_RYUK_DISABLED=true, as for the Kotlin
// tests. The tests are never skipped when Docker is missing: they fail.
//
// Nothing is left behind, with or without Ryuk: the container stops and removes itself a few seconds after the test
// process is gone, however it ended (see watchdog).
package pgtest

import (
	"context"
	"fmt"
	"net/url"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/moby/moby/api/types/container"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/modules/postgres"
	"github.com/testcontainers/testcontainers-go/wait"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/migrate"
)

// Image is the PostgreSQL the Kotlin tests and production run.
const Image = "postgres:17-alpine"

const (
	user     = "test"
	password = "test"
	template = "iw_template"
)

var (
	once     sync.Once
	startErr error
	adminURL string // the postgres database of the container
	counter  atomic.Int64
)

// owner is the application_name of the connection the test process keeps open for as long as it lives.
const owner = "pgtest-owner"

// watchdog is the entrypoint of the container: PostgreSQL as the image starts it, and a loop beside it that stops
// the server once the owner connection has been gone for ten seconds. A Go test process has no hook that runs when
// it exits (a failed test, a timeout and a kill end it without one), and Ryuk is switched off on colima, so the
// container looks after itself: the process holds one connection, and when the process is gone, in whatever way, the
// connection is gone too. The container is started with AutoRemove, so stopping also removes it and its volume.
// The owner also leaves a mark that outlives its connection (a comment on the postgres database), so a process that
// connected and was gone again between two looks still counts as gone. A container whose owner never connected (the
// process died while the container started) stops after five minutes. A failed look (the server is starting, or out
// of connections) decides nothing.
const watchdog = `
docker-entrypoint.sh "$@" &
pg=$!
trap 'kill -INT "$pg" 2>/dev/null' TERM INT
gone=0
age=0
while kill -0 "$pg" 2>/dev/null; do
  sleep 1
  age=$((age + 1))
  state=$(psql -U "$POSTGRES_USER" -d postgres -Atqc "SELECT CASE
      WHEN EXISTS (SELECT FROM pg_stat_activity WHERE application_name = '` + owner + `') THEN 'here'
      WHEN shobj_description(oid, 'pg_database') = '` + owner + `' THEN 'gone'
      ELSE 'never' END FROM pg_database WHERE datname = 'postgres'" 2>/dev/null) || state=
  case "$state" in
    here) gone=0 ;;
    gone) gone=$((gone + 1)) ;;
    never) if [ "$age" -ge 300 ]; then break; fi ;;
  esac
  if [ "$gone" -ge 10 ]; then
    break
  fi
done
kill -INT "$pg" 2>/dev/null
wait "$pg"
`

func start() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	pg, err := postgres.Run(ctx, Image,
		postgres.WithDatabase("postgres"),
		postgres.WithUsername(user),
		postgres.WithPassword(password),
		// The command of the module (postgres -c fsync=off) becomes the arguments of the script.
		testcontainers.WithEntrypoint("sh", "-c", watchdog, "pgtest"),
		testcontainers.WithHostConfigModifier(func(host *container.HostConfig) { host.AutoRemove = true }),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(2*time.Minute)),
	)
	if err != nil {
		startErr = fmt.Errorf("pgtest: start %s: %w", Image, err)
		return
	}
	adminURL, err = pg.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		startErr = fmt.Errorf("pgtest: connection string: %w", err)
		return
	}
	if err := own(ctx); err != nil {
		startErr = err
		return
	}
	if err := exec(ctx, adminURL, "CREATE DATABASE "+template); err != nil {
		startErr = err
		return
	}
	pool, err := db.Open(ctx, urlOf(template), 4)
	if err != nil {
		startErr = err
		return
	}
	defer pool.Close()
	if _, err := migrate.Embedded().Migrate(ctx, pool.Pool()); err != nil {
		startErr = fmt.Errorf("pgtest: migrate the template: %w", err)
	}
}

// own opens the owner connection and keeps it for the life of the process: the watchdog of the container stops the
// server when it is gone. A connection that breaks while the process lives is opened again well within the ten
// seconds the watchdog waits.
func own(ctx context.Context) error {
	u, err := url.Parse(adminURL)
	if err != nil {
		return fmt.Errorf("pgtest: owner connection: %w", err)
	}
	q := u.Query()
	q.Set("application_name", owner)
	u.RawQuery = q.Encode()
	conn, err := pgx.Connect(ctx, u.String())
	if err != nil {
		return fmt.Errorf("pgtest: owner connection: %w", err)
	}
	// The mark the watchdog reads once this connection is gone.
	if _, err := conn.Exec(ctx, "COMMENT ON DATABASE postgres IS '"+owner+"'"); err != nil {
		return fmt.Errorf("pgtest: owner mark: %w", err)
	}
	go func() {
		for {
			time.Sleep(2 * time.Second)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			if conn != nil && conn.Ping(ctx) == nil {
				cancel()
				continue
			}
			if conn != nil {
				_ = conn.Close(ctx)
			}
			conn, _ = pgx.Connect(ctx, u.String())
			cancel()
		}
	}()
	return nil
}

func exec(ctx context.Context, url, sql string) error {
	conn, err := pgx.Connect(ctx, url)
	if err != nil {
		return fmt.Errorf("pgtest: connect: %w", err)
	}
	defer conn.Close(ctx)
	if _, err := conn.Exec(ctx, sql); err != nil {
		return fmt.Errorf("pgtest: %s: %w", sql, err)
	}
	return nil
}

func urlOf(database string) string {
	u, err := url.Parse(adminURL)
	if err != nil {
		panic(err)
	}
	u.Path = "/" + database
	return u.String()
}

func ensure(t testing.TB) {
	t.Helper()
	once.Do(start)
	if startErr != nil {
		t.Fatalf("%v", startErr)
	}
}

// New is a database with the whole schema (every migration applied) and no rows but the ones migrations insert.
// It is dropped when the test ends.
func New(t testing.TB) *db.DB {
	t.Helper()
	ensure(t)
	return open(t, create(t, template))
}

// Empty is a database without a schema, for the migration runner's own tests.
func Empty(t testing.TB) *db.DB {
	t.Helper()
	ensure(t)
	return open(t, create(t, "template0"))
}

// URL is the connection URL of a fresh database with the whole schema, for code that opens its own pool.
func URL(t testing.TB) string {
	t.Helper()
	ensure(t)
	return urlOf(create(t, template))
}

func create(t testing.TB, from string) string {
	t.Helper()
	name := fmt.Sprintf("t_%d", counter.Add(1))
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := exec(ctx, adminURL, fmt.Sprintf("CREATE DATABASE %s TEMPLATE %s", name, from)); err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
		defer cancel()
		_ = exec(ctx, adminURL, fmt.Sprintf("DROP DATABASE IF EXISTS %s WITH (FORCE)", name))
	})
	return name
}

func open(t testing.TB, database string) *db.DB {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	pool, err := db.Open(ctx, urlOf(database), 8)
	if err != nil {
		t.Fatalf("%v", err)
	}
	t.Cleanup(pool.Close)
	return pool
}
