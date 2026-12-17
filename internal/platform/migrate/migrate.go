// Package migrate applies the versioned SQL scripts the way Flyway does, so the Kotlin and the Go image share one
// schema history: the same V<n>__<description>.sql files, the same flyway_schema_history rows and the same
// checksums (docs/go-rewrite/features.md, "Migrations", option A). Either image validates what the other one
// applied, and a rollback between them stays image-only.
//
// What is reproduced from the Flyway configuration of application.properties:
//   - validate on migrate: a changed checksum or description, a failed row, an applied script that is missing here
//     and a pending script below the highest applied version all refuse to migrate;
//   - applied versions above the highest script known here are ignored (an older image on a newer schema);
//   - no baseline (a public schema with objects but no history table refuses to migrate), no clean, no
//     out-of-order, no repeatable scripts, no placeholders;
//   - each script runs in its own transaction together with its history row.
package migrate

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"hash/crc32"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alllexey-dev/itmo-widgets-backend/migrations"
)

// Script is one V<version>__<description>.sql file.
type Script struct {
	Version     string // "44"
	Description string // the part after "__" with "_" as spaces
	File        string // the file name, flyway_schema_history.script
	Checksum    int32
	SQL         string

	order []int64
}

// Runner applies the scripts of one directory.
type Runner struct {
	fsys fs.FS
	dir  string
}

// New is a runner over the *.sql files of dir in fsys.
func New(fsys fs.FS, dir string) *Runner { return &Runner{fsys: fsys, dir: dir} }

// Embedded is the runner over the scripts built into the binary, the ones of the migrations directory.
func Embedded() *Runner { return New(migrations.FS, migrations.Dir) }

var (
	fileName  = regexp.MustCompile(`^V(\d+(?:\.\d+)*)__(.+)\.sql$`)
	forbidden = regexp.MustCompile(`(?i)\$\{|\bCONCURRENTLY\b`)
)

// Scripts lists the scripts in ascending version order. A file that is not V<version>__<description>.sql, a
// version that appears twice and a script Flyway would treat differently (a ${placeholder}, CONCURRENTLY) fail.
func (r *Runner) Scripts() ([]Script, error) {
	entries, err := fs.ReadDir(r.fsys, r.dir)
	if err != nil {
		return nil, fmt.Errorf("migrate: read %s: %w", r.dir, err)
	}
	var scripts []Script
	seen := map[string]string{}
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".sql") {
			continue
		}
		m := fileName.FindStringSubmatch(name)
		if m == nil {
			return nil, fmt.Errorf("migrate: %s is not named V<version>__<description>.sql", name)
		}
		content, err := fs.ReadFile(r.fsys, path.Join(r.dir, name))
		if err != nil {
			return nil, fmt.Errorf("migrate: read %s: %w", name, err)
		}
		order, err := parseVersion(m[1])
		if err != nil {
			return nil, fmt.Errorf("migrate: %s: %w", name, err)
		}
		key := versionKey(order)
		if other, dup := seen[key]; dup {
			return nil, fmt.Errorf("migrate: %s and %s have the same version", other, name)
		}
		seen[key] = name
		if forbidden.Match(content) {
			return nil, fmt.Errorf("migrate: %s uses a placeholder or CONCURRENTLY, which this runner does not support", name)
		}
		scripts = append(scripts, Script{
			Version:     m[1],
			Description: strings.ReplaceAll(m[2], "_", " "),
			File:        name,
			Checksum:    Checksum(content),
			SQL:         string(bytes.TrimPrefix(content, bom)),
			order:       order,
		})
	}
	if len(scripts) == 0 {
		return nil, fmt.Errorf("migrate: no scripts in %s", r.dir)
	}
	sort.Slice(scripts, func(i, j int) bool { return compareVersions(scripts[i].order, scripts[j].order) < 0 })
	return scripts, nil
}

var bom = []byte{0xEF, 0xBB, 0xBF}

// Checksum is Flyway's checksum of a script: CRC32 over the UTF-8 bytes of every line without its terminator
// (\n, \r\n or \r, as BufferedReader.readLine splits), the byte order mark removed, as a signed 32-bit integer.
// Dropping every terminator byte gives the same sum as feeding the lines one by one.
func Checksum(content []byte) int32 {
	content = bytes.TrimPrefix(content, bom)
	crc := crc32.NewIEEE()
	start := 0
	for i, b := range content {
		if b == '\n' || b == '\r' {
			_, _ = crc.Write(content[start:i])
			start = i + 1
		}
	}
	_, _ = crc.Write(content[start:])
	return int32(crc.Sum32())
}

func parseVersion(s string) ([]int64, error) {
	var parts []int64
	for _, p := range strings.Split(s, ".") {
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			return nil, fmt.Errorf("version %q is not numeric", s)
		}
		parts = append(parts, n)
	}
	for len(parts) > 1 && parts[len(parts)-1] == 0 {
		parts = parts[:len(parts)-1]
	}
	return parts, nil
}

func versionKey(order []int64) string {
	parts := make([]string, len(order))
	for i, n := range order {
		parts[i] = strconv.FormatInt(n, 10)
	}
	return strings.Join(parts, ".")
}

func compareVersions(a, b []int64) int {
	for i := 0; i < len(a) || i < len(b); i++ {
		var x, y int64
		if i < len(a) {
			x = a[i]
		}
		if i < len(b) {
			y = b[i]
		}
		if x != y {
			if x < y {
				return -1
			}
			return 1
		}
	}
	return 0
}

// Applied is one row of flyway_schema_history.
type Applied struct {
	Rank        int
	Version     *string
	Description string
	Type        string
	Script      string
	Checksum    *int32
	Success     bool
}

// HistoryTable is Flyway's default history table, in the public schema.
const HistoryTable = "flyway_schema_history"

// lockKey serializes Go runners on one database with a session advisory lock. It is the word "Flyway" in ASCII.
// Kotlin and Go never run against one database at the same time, so nothing relies on the two sharing a lock.
const lockKey int64 = 0x466C79776179

const createHistory = `
CREATE TABLE IF NOT EXISTS public.flyway_schema_history (
    installed_rank integer NOT NULL,
    version varchar(50),
    description varchar(200) NOT NULL,
    type varchar(20) NOT NULL,
    script varchar(1000) NOT NULL,
    checksum integer,
    installed_by varchar(100) NOT NULL,
    installed_on timestamp NOT NULL DEFAULT now(),
    execution_time integer NOT NULL,
    success boolean NOT NULL,
    CONSTRAINT flyway_schema_history_pk PRIMARY KEY (installed_rank)
);
CREATE INDEX IF NOT EXISTS flyway_schema_history_s_idx ON public.flyway_schema_history (success);
`

// Migrate validates the history against the scripts and applies the pending ones in version order, each in its own
// transaction. It returns how many it applied. A script that fails rolls back with its history row, so nothing is
// left half applied and the next start retries it.
func (r *Runner) Migrate(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	scripts, err := r.Scripts()
	if err != nil {
		return 0, err
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("migrate: acquire a connection: %w", err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, "SELECT pg_advisory_lock($1)", lockKey); err != nil {
		return 0, fmt.Errorf("migrate: lock: %w", err)
	}
	defer func() {
		_, _ = conn.Exec(context.WithoutCancel(ctx), "SELECT pg_advisory_unlock($1)", lockKey)
	}()
	if err := refuseUnmanaged(ctx, conn.Conn()); err != nil {
		return 0, err
	}
	if _, err := conn.Exec(ctx, createHistory); err != nil {
		return 0, fmt.Errorf("migrate: create the history table: %w", err)
	}
	applied, err := history(ctx, conn.Conn())
	if err != nil {
		return 0, err
	}
	pending, err := validate(scripts, applied)
	if err != nil {
		return 0, err
	}
	rank := 0
	for _, a := range applied {
		rank = max(rank, a.Rank)
	}
	for i, script := range pending {
		rank++
		if err := apply(ctx, conn.Conn(), script, rank); err != nil {
			return i, err
		}
	}
	return len(pending), nil
}

// Pending validates the history like Migrate and returns how many scripts are not applied yet, without changing
// anything. A database without a history table has every script pending.
func (r *Runner) Pending(ctx context.Context, pool *pgxpool.Pool) (int, error) {
	scripts, err := r.Scripts()
	if err != nil {
		return 0, err
	}
	conn, err := pool.Acquire(ctx)
	if err != nil {
		return 0, fmt.Errorf("migrate: acquire a connection: %w", err)
	}
	defer conn.Release()
	var exists bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass('public.flyway_schema_history') IS NOT NULL").Scan(&exists); err != nil {
		return 0, fmt.Errorf("migrate: look for the history table: %w", err)
	}
	if !exists {
		if err := refuseUnmanaged(ctx, conn.Conn()); err != nil {
			return 0, err
		}
		return len(scripts), nil
	}
	applied, err := history(ctx, conn.Conn())
	if err != nil {
		return 0, err
	}
	pending, err := validate(scripts, applied)
	return len(pending), err
}

// schemaHasObjects is Flyway's PostgreSQLSchema.doEmpty (flyway-database-postgresql 12.4.0), negated: a table,
// view, sequence, type or routine of the public schema that no extension owns.
const schemaHasObjects = `SELECT EXISTS (
    SELECT c.oid FROM pg_catalog.pg_class c
    JOIN pg_catalog.pg_namespace n ON n.oid = c.relnamespace
    LEFT JOIN pg_catalog.pg_depend d ON d.objid = c.oid AND d.deptype = 'e'
    WHERE n.nspname = 'public' AND d.objid IS NULL AND c.relkind IN ('r', 'v', 'S', 't')
  UNION ALL
    SELECT t.oid FROM pg_catalog.pg_type t
    JOIN pg_catalog.pg_namespace n ON n.oid = t.typnamespace
    LEFT JOIN pg_catalog.pg_depend d ON d.objid = t.oid AND d.deptype = 'e'
    WHERE n.nspname = 'public' AND d.objid IS NULL AND t.typcategory NOT IN ('A', 'C')
  UNION ALL
    SELECT p.oid FROM pg_catalog.pg_proc p
    JOIN pg_catalog.pg_namespace n ON n.oid = p.pronamespace
    LEFT JOIN pg_catalog.pg_depend d ON d.objid = p.oid AND d.deptype = 'e'
    WHERE n.nspname = 'public' AND d.objid IS NULL
)`

// refuseUnmanaged fails on a public schema that has objects but no history table, as Flyway without
// baseline-on-migrate does: the runner never adopts a schema it did not create.
func refuseUnmanaged(ctx context.Context, conn *pgx.Conn) error {
	var managed, nonEmpty bool
	if err := conn.QueryRow(ctx, "SELECT to_regclass('public.flyway_schema_history') IS NOT NULL").Scan(&managed); err != nil {
		return fmt.Errorf("migrate: look for the history table: %w", err)
	}
	if managed {
		return nil
	}
	if err := conn.QueryRow(ctx, schemaHasObjects).Scan(&nonEmpty); err != nil {
		return fmt.Errorf("migrate: look for objects in the public schema: %w", err)
	}
	if nonEmpty {
		return invalid("the public schema is not empty but has no %s table, and baseline is not supported", HistoryTable)
	}
	return nil
}

func history(ctx context.Context, conn *pgx.Conn) ([]Applied, error) {
	rows, err := conn.Query(ctx, `SELECT installed_rank, version, description, type, script, checksum, success
		FROM public.flyway_schema_history ORDER BY installed_rank`)
	if err != nil {
		return nil, fmt.Errorf("migrate: read the history: %w", err)
	}
	applied, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Applied, error) {
		var a Applied
		err := row.Scan(&a.Rank, &a.Version, &a.Description, &a.Type, &a.Script, &a.Checksum, &a.Success)
		return a, err
	})
	if err != nil {
		return nil, fmt.Errorf("migrate: read the history: %w", err)
	}
	return applied, nil
}

// ErrValidation marks a history that does not match the scripts: the database is left untouched and the instance
// must not start working on it.
var ErrValidation = errors.New("migrate: validation failed")

func invalid(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrValidation, fmt.Sprintf(format, a...))
}

// validate checks every applied row against the scripts and returns the scripts still to run.
func validate(scripts []Script, applied []Applied) ([]Script, error) {
	byVersion := make(map[string]Script, len(scripts))
	for _, s := range scripts {
		byVersion[versionKey(s.order)] = s
	}
	latestKnown := scripts[len(scripts)-1].order
	done := map[string]bool{}
	var highestApplied []int64
	for _, a := range applied {
		if !a.Success {
			return nil, invalid("the history has a failed migration (rank %d, script %s)", a.Rank, a.Script)
		}
		if a.Type != "SQL" || a.Version == nil {
			return nil, invalid("the history row of rank %d has type %s, which this runner does not support", a.Rank, a.Type)
		}
		order, err := parseVersion(*a.Version)
		if err != nil {
			return nil, invalid("the history row of rank %d has a version that is not numeric", a.Rank)
		}
		if highestApplied == nil || compareVersions(order, highestApplied) > 0 {
			highestApplied = order
		}
		key := versionKey(order)
		script, known := byVersion[key]
		if !known {
			if compareVersions(order, latestKnown) > 0 {
				continue // applied by a newer image: ignored, as Flyway's *:future pattern does
			}
			return nil, invalid("version %s is applied but its script is missing", *a.Version)
		}
		if a.Checksum == nil || *a.Checksum != script.Checksum {
			return nil, invalid("the checksum of %s differs from the applied one", script.File)
		}
		if a.Description != script.Description {
			return nil, invalid("the description of %s differs from the applied one", script.File)
		}
		done[key] = true
	}
	var pending []Script
	for _, s := range scripts {
		if done[versionKey(s.order)] {
			continue
		}
		if highestApplied != nil && compareVersions(s.order, highestApplied) < 0 {
			return nil, invalid("%s is not applied but a higher version is", s.File)
		}
		pending = append(pending, s)
	}
	return pending, nil
}

func apply(ctx context.Context, conn *pgx.Conn, script Script, rank int) (err error) {
	started := time.Now()
	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("migrate: begin %s: %w", script.File, err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback(context.WithoutCancel(ctx))
		}
	}()
	// The simple protocol runs the whole script, statement after statement, inside the open transaction.
	if _, err = conn.PgConn().Exec(ctx, script.SQL).ReadAll(); err != nil {
		return fmt.Errorf("migrate: %s: %w", script.File, err)
	}
	elapsed := int(time.Since(started).Milliseconds())
	_, err = tx.Exec(ctx, `INSERT INTO public.flyway_schema_history
		(installed_rank, version, description, type, script, checksum, installed_by, execution_time, success)
		VALUES ($1, $2, $3, 'SQL', $4, $5, current_user, $6, true)`,
		rank, script.Version, script.Description, script.File, script.Checksum, elapsed)
	if err != nil {
		return fmt.Errorf("migrate: record %s: %w", script.File, err)
	}
	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("migrate: commit %s: %w", script.File, err)
	}
	return nil
}
