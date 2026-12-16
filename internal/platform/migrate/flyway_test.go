package migrate_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/migrate"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

// The cross-check of docs/go-rewrite/features.md, "Migrations": the history the Go runner writes is the one Flyway
// 12.4.0 writes for the same scripts, and a history Flyway wrote is accepted by the Go runner. The Flyway side of
// the statements below is copied from flyway-database-postgresql-12.4.0.jar (PostgreSQLDatabase.getRawCreateScript)
// and flyway-core-12.4.0.jar (JdbcTableSchemaHistory insert), with the table name Flyway quotes in.

// flywayCreate is what Flyway runs to create the history table in the public schema (no tablespace configured).
const flywayCreate = `CREATE TABLE "public"."flyway_schema_history" (
    "installed_rank" INT NOT NULL,
    "version" VARCHAR(50),
    "description" VARCHAR(200) NOT NULL,
    "type" VARCHAR(20) NOT NULL,
    "script" VARCHAR(1000) NOT NULL,
    "checksum" INTEGER,
    "installed_by" VARCHAR(100) NOT NULL,
    "installed_on" TIMESTAMP NOT NULL DEFAULT now(),
    "execution_time" INTEGER NOT NULL,
    "success" BOOLEAN NOT NULL
);
ALTER TABLE "public"."flyway_schema_history" ADD CONSTRAINT "flyway_schema_history_pk" PRIMARY KEY ("installed_rank");
CREATE INDEX "flyway_schema_history_s_idx" ON "public"."flyway_schema_history" ("success");`

// flywayInsert is Flyway's history row: nine columns, installed_on left to its default.
const flywayInsert = `INSERT INTO "public"."flyway_schema_history" ("installed_rank", "version", "description", "type", "script", "checksum", "installed_by", "execution_time", "success") VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`

// describe is the shape of the history table: columns, constraints and indexes, as PostgreSQL reports them.
func describe(t *testing.T, database *db.DB) []string {
	t.Helper()
	ctx := context.Background()
	rows, err := database.Pool().Query(ctx, `
		SELECT 'column ' || ordinal_position || ' ' || column_name || ' ' || data_type || ' ' ||
		       coalesce(character_maximum_length::text, '-') || ' nullable=' || is_nullable || ' default=' || coalesce(column_default, '-')
		  FROM information_schema.columns WHERE table_schema = 'public' AND table_name = 'flyway_schema_history'
		UNION ALL
		SELECT 'constraint ' || conname || ' ' || pg_get_constraintdef(oid)
		  FROM pg_constraint WHERE conrelid = 'public.flyway_schema_history'::regclass
		UNION ALL
		SELECT 'index ' || indexname || ' ' || indexdef
		  FROM pg_indexes WHERE schemaname = 'public' AND tablename = 'flyway_schema_history'
		ORDER BY 1`)
	if err != nil {
		t.Fatal(err)
	}
	shape, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		t.Fatal(err)
	}
	return shape
}

func TestTheHistoryTableIsTheOneFlywayCreates(t *testing.T) {
	ctx := context.Background()
	byGo := pgtest.Empty(t)
	if _, err := migrate.Embedded().Migrate(ctx, byGo.Pool()); err != nil {
		t.Fatal(err)
	}
	byFlyway := pgtest.Empty(t)
	if _, err := byFlyway.Pool().Exec(ctx, flywayCreate); err != nil {
		t.Fatal(err)
	}
	goShape, flywayShape := describe(t, byGo), describe(t, byFlyway)
	if !reflect.DeepEqual(goShape, flywayShape) {
		t.Fatalf("the Go runner's history table differs from Flyway's:\ngo:     %s\nflyway: %s",
			strings.Join(goShape, "\n        "), strings.Join(flywayShape, "\n        "))
	}
	if len(goShape) != 13 { // 10 columns, the primary key, its index and the success index
		t.Fatalf("unexpected shape:\n%s", strings.Join(goShape, "\n"))
	}
}

func TestTheGoRunnerWritesTheRowsFlywayWrites(t *testing.T) {
	ctx := context.Background()
	database := pgtest.Empty(t)
	runner := migrate.Embedded()
	scripts, err := runner.Scripts()
	if err != nil {
		t.Fatal(err)
	}
	var before string
	if err := database.Pool().QueryRow(ctx, "SELECT localtimestamp::text").Scan(&before); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Migrate(ctx, database.Pool()); err != nil {
		t.Fatal(err)
	}
	rows, err := database.Pool().Query(ctx, `SELECT installed_rank, version, description, type, script, checksum,
			installed_by = current_user, execution_time >= 0, installed_on BETWEEN $1::timestamp AND localtimestamp, success
		FROM flyway_schema_history ORDER BY installed_rank`, before)
	if err != nil {
		t.Fatal(err)
	}
	type history struct {
		Rank                        int
		Version, Description        string
		Type, Script                string
		Checksum                    int32
		ByCurrentUser, TimeNotNeg   bool
		InstalledDuringRun, Success bool
	}
	got, err := pgx.CollectRows(rows, pgx.RowToStructByPos[history])
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(scripts) {
		t.Fatalf("%d history rows for %d scripts", len(got), len(scripts))
	}
	for i, s := range scripts {
		want := history{
			Rank: i + 1, Version: s.Version, Description: s.Description, Type: "SQL", Script: s.File, Checksum: s.Checksum,
			ByCurrentUser: true, TimeNotNeg: true, InstalledDuringRun: true, Success: true,
		}
		if flyway, ok := golden[s.Version]; ok {
			want.Checksum = flyway // the value Flyway itself stored for this script
		}
		if got[i] != want {
			t.Errorf("rank %d: got %+v, Flyway writes %+v", i+1, got[i], want)
		}
	}
}

// flywayHistory is a database migrated the way Flyway does it: its own table, every script in its own transaction
// with its row, Flyway's checksum where the golden list has it (the Go runner's for a newer script).
func flywayHistory(t *testing.T) (*db.DB, []migrate.Script) {
	t.Helper()
	ctx := context.Background()
	database := pgtest.Empty(t)
	scripts, err := migrate.Embedded().Scripts()
	if err != nil {
		t.Fatal(err)
	}
	conn, err := database.Pool().Acquire(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Release()
	if _, err := conn.Exec(ctx, flywayCreate); err != nil {
		t.Fatal(err)
	}
	for i, s := range scripts {
		checksum := s.Checksum
		if flyway, ok := golden[s.Version]; ok {
			checksum = flyway
		}
		tx, err := conn.Begin(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := conn.Conn().PgConn().Exec(ctx, s.SQL).ReadAll(); err != nil {
			t.Fatalf("%s: %v", s.File, err)
		}
		if _, err := tx.Exec(ctx, flywayInsert, i+1, s.Version, s.Description, "SQL", s.File, checksum, "flyway_test_user", 7, true); err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(ctx); err != nil {
			t.Fatal(err)
		}
	}
	return database, scripts
}

func TestTheGoRunnerAcceptsAHistoryFlywayWrote(t *testing.T) {
	ctx := context.Background()
	runner := migrate.Embedded()

	t.Run("every script applied", func(t *testing.T) {
		database, _ := flywayHistory(t)
		if pending, err := runner.Pending(ctx, database.Pool()); err != nil || pending != 0 {
			t.Fatalf("pending %d: %v", pending, err)
		}
		if n, err := runner.Migrate(ctx, database.Pool()); err != nil || n != 0 {
			t.Fatalf("applied %d: %v", n, err)
		}
	})
	t.Run("a newer image applied one more script", func(t *testing.T) {
		database, scripts := flywayHistory(t)
		if _, err := database.Pool().Exec(ctx, "CREATE TABLE later_feature (id int)"); err != nil {
			t.Fatal(err)
		}
		if _, err := database.Pool().Exec(ctx, flywayInsert, len(scripts)+1, "100000", "later feature", "SQL", "V100000__later_feature.sql", 12345, "flyway_test_user", 1, true); err != nil {
			t.Fatal(err)
		}
		if n, err := runner.Migrate(ctx, database.Pool()); err != nil || n != 0 {
			t.Fatalf("applied %d: %v", n, err)
		}
	})
	t.Run("a tampered checksum", func(t *testing.T) {
		database, _ := flywayHistory(t)
		if _, err := database.Pool().Exec(ctx, "UPDATE flyway_schema_history SET checksum = checksum + 1 WHERE version = '1'"); err != nil {
			t.Fatal(err)
		}
		_, err := runner.Migrate(ctx, database.Pool())
		if !errors.Is(err, migrate.ErrValidation) || !strings.Contains(err.Error(), "checksum of V1__") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a failed row", func(t *testing.T) {
		database, scripts := flywayHistory(t)
		if _, err := database.Pool().Exec(ctx, flywayInsert, len(scripts)+1, "100000", "later feature", "SQL", "V100000__later_feature.sql", 12345, "flyway_test_user", 1, false); err != nil {
			t.Fatal(err)
		}
		if _, err := runner.Migrate(ctx, database.Pool()); !errors.Is(err, migrate.ErrValidation) {
			t.Fatalf("got %v", err)
		}
	})
}

func TestABaselineRowIsRefused(t *testing.T) {
	ctx := context.Background()
	database := pgtest.Empty(t)
	if _, err := database.Pool().Exec(ctx, flywayCreate); err != nil {
		t.Fatal(err)
	}
	// The row Flyway's baseline() writes; baseline-on-migrate is off, so no history of this app has one.
	if _, err := database.Pool().Exec(ctx, flywayInsert, 1, "1", "<< Flyway Baseline >>", "BASELINE", "<< Flyway Baseline >>", nil, "flyway_test_user", 0, true); err != nil {
		t.Fatal(err)
	}
	if _, err := migrate.Embedded().Migrate(ctx, database.Pool()); !errors.Is(err, migrate.ErrValidation) {
		t.Fatalf("got %v", err)
	}
}

func TestANonEmptySchemaWithoutHistoryIsRefusedAndKept(t *testing.T) {
	ctx := context.Background()
	runner := migrate.New(files("V1__a.sql", "CREATE TABLE a (id int);"), "db")

	database := pgtest.Empty(t)
	if _, err := database.Pool().Exec(ctx, "CREATE TABLE existing_data (value integer); INSERT INTO existing_data VALUES (42)"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Migrate(ctx, database.Pool()); !errors.Is(err, migrate.ErrValidation) || !strings.Contains(err.Error(), "not empty") {
		t.Fatalf("migrate: got %v", err)
	}
	if _, err := runner.Pending(ctx, database.Pool()); !errors.Is(err, migrate.ErrValidation) {
		t.Fatalf("pending: got %v", err)
	}
	var value int
	var history, a bool
	if err := database.Pool().QueryRow(ctx, `SELECT (SELECT value FROM existing_data),
			to_regclass('public.flyway_schema_history') IS NOT NULL, to_regclass('public.a') IS NOT NULL`).Scan(&value, &history, &a); err != nil {
		t.Fatal(err)
	}
	if value != 42 || history || a {
		t.Fatalf("value %d, history table %v, table a %v", value, history, a)
	}

	// Objects an extension owns do not count, as in Flyway.
	withExtension := pgtest.Empty(t)
	if _, err := withExtension.Pool().Exec(ctx, "CREATE EXTENSION pgcrypto"); err != nil {
		t.Fatal(err)
	}
	if n, err := runner.Migrate(ctx, withExtension.Pool()); err != nil || n != 1 {
		t.Fatalf("with an extension: applied %d: %v", n, err)
	}
}
