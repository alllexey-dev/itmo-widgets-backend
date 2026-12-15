// Package pgtest gives tests a real PostgreSQL 17: one container per test process, the schema migrated once into a
// template database, and a fresh copy of it for every test (docs/go-rewrite/features.md, "Tests").
//
// The container is started by testcontainers-go and needs Docker. With colima set
// DOCKER_HOST=unix://$HOME/.colima/default/docker.sock and TESTCONTAINERS_RYUK_DISABLED=true, as for the Kotlin
// tests. The tests are never skipped when Docker is missing: they fail.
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

func start() {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	container, err := postgres.Run(ctx, Image,
		postgres.WithDatabase("postgres"),
		postgres.WithUsername(user),
		postgres.WithPassword(password),
		testcontainers.WithWaitStrategy(wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(2*time.Minute)),
	)
	if err != nil {
		startErr = fmt.Errorf("pgtest: start %s: %w", Image, err)
		return
	}
	adminURL, err = container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		startErr = fmt.Errorf("pgtest: connection string: %w", err)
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
