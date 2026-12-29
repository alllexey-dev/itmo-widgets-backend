package migrate_test

import (
	"context"
	"errors"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/migrate"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

// The checksums Flyway 12.4.0 computes for V1..V43 (docs/go-rewrite/features.md), then the same CRC32 for newer scripts.
var golden = map[string]int32{
	"47": 1868066453, // Session delivery.
	"48": -345514178, // Web services.

	"1": 2141784825, "2": 1413684701, "3": -1417092174, "4": 1569685034, "5": -931902261,
	"6": 2103221731, "7": 1610620824, "8": -757901707, "9": 1329266436, "10": 1915682821,
	"11": -1149487857, "12": 345323051, "13": 1843899553, "14": -762526339, "15": -1338178537,
	"16": -529977722, "17": -297503586, "18": 981251643, "19": -2079754256, "20": 237316105,
	"21": -2016512937, "22": -1388758274, "24": -661145745, "25": 691295798, "26": 1301905575,
	"27": 1927704445, "28": -1632223415, "29": 704347694, "30": 1566763683, "31": 1545984651,
	"32": -1504047617, "33": -2036756537, "34": -91238154, "35": 1379401005, "36": -1201622293,
	"37": 2114205931, "38": 843408855, "39": -115470765, "40": 1864904193, "41": -2116792248,
	"42": 636955585, "43": -739277631, "44": 747923740, "45": 1852341471, "46": 7479507,
}

func TestEmbeddedScriptsReproduceTheGoldenChecksums(t *testing.T) {
	scripts, err := migrate.Embedded().Scripts()
	if err != nil {
		t.Fatal(err)
	}
	seen := 0
	for i, s := range scripts {
		if i > 0 && s.Version == scripts[i-1].Version {
			t.Fatalf("version %s twice", s.Version)
		}
		want, ok := golden[s.Version]
		if !ok {
			continue // a script newer than the golden list
		}
		seen++
		if s.Checksum != want {
			t.Errorf("%s: checksum %d, Flyway computes %d", s.File, s.Checksum, want)
		}
	}
	if seen != len(golden) {
		t.Fatalf("%d of %d golden scripts found", seen, len(golden))
	}
	if first := scripts[0]; first.Version != "1" {
		t.Fatalf("scripts are not in version order: first is %s", first.File)
	}
	if last := scripts[len(scripts)-1]; last.Version != "49" || last.Description != "client sessions" || last.File != "V49__client_sessions.sql" {
		t.Fatalf("last script is %s", last.File)
	}
}

func TestChecksumIgnoresLineTerminatorsAndTheByteOrderMark(t *testing.T) {
	base := migrate.Checksum([]byte("CREATE TABLE a (id int);\n-- note\n"))
	for name, content := range map[string]string{
		"crlf":         "CREATE TABLE a (id int);\r\n-- note\r\n",
		"cr":           "CREATE TABLE a (id int);\r-- note\r",
		"no last line": "CREATE TABLE a (id int);\n-- note",
		"bom":          "\uFEFFCREATE TABLE a (id int);\n-- note\n",
	} {
		if got := migrate.Checksum([]byte(content)); got != base {
			t.Errorf("%s: %d != %d", name, got, base)
		}
	}
	if migrate.Checksum([]byte("CREATE TABLE a (id int);\n-- note \n")) == base {
		t.Error("a changed comment keeps the checksum")
	}
}

func files(pairs ...string) fstest.MapFS {
	m := fstest.MapFS{}
	for i := 0; i < len(pairs); i += 2 {
		m["db/"+pairs[i]] = &fstest.MapFile{Data: []byte(pairs[i+1])}
	}
	return m
}

func TestScriptNamesAndContentAreChecked(t *testing.T) {
	for name, fsys := range map[string]fstest.MapFS{
		"bad name":     files("V1_first.sql", "SELECT 1;"),
		"repeatable":   files("R__view.sql", "SELECT 1;"),
		"same version": files("V1__a.sql", "SELECT 1;", "V01__b.sql", "SELECT 1;"),
		"placeholder":  files("V1__a.sql", "SELECT '${schema}';"),
		"concurrently": files("V1__a.sql", "CREATE INDEX concurrently i ON t (c);"),
		"none":         files("readme.txt", "nothing"),
	} {
		if _, err := migrate.New(fsys, "db").Scripts(); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	scripts, err := migrate.New(files("V10__ten.sql", "SELECT 10;", "V2__second_step.sql", "SELECT 2;", "V1.5__between.sql", "SELECT 1;"), "db").Scripts()
	if err != nil {
		t.Fatal(err)
	}
	var order []string
	for _, s := range scripts {
		order = append(order, s.Version+":"+s.Description)
	}
	if got := strings.Join(order, ","); got != "1.5:between,2:second step,10:ten" {
		t.Fatalf("got %s", got)
	}
}

type row struct {
	Rank        int
	Version     string
	Description string
	Type        string
	Script      string
	Checksum    int32
	By          string
	Success     bool
}

func TestMigratesAnEmptyDatabaseLikeFlyway(t *testing.T) {
	ctx := context.Background()
	database := pgtest.Empty(t)
	runner := migrate.Embedded()
	scripts, _ := runner.Scripts()

	if pending, err := runner.Pending(ctx, database.Pool()); err != nil || pending != len(scripts) {
		t.Fatalf("pending %d %v", pending, err)
	}
	applied, err := runner.Migrate(ctx, database.Pool())
	if err != nil || applied != len(scripts) {
		t.Fatalf("applied %d of %d: %v", applied, len(scripts), err)
	}

	rows, err := database.Pool().Query(ctx, `SELECT installed_rank, version, description, type, script, checksum, installed_by, success
		FROM flyway_schema_history ORDER BY installed_rank`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	i := 0
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.Rank, &r.Version, &r.Description, &r.Type, &r.Script, &r.Checksum, &r.By, &r.Success); err != nil {
			t.Fatal(err)
		}
		s := scripts[i]
		if r.Rank != i+1 || r.Version != s.Version || r.Description != s.Description || r.Type != "SQL" || r.Script != s.File ||
			r.Checksum != s.Checksum || r.By == "" || !r.Success {
			t.Fatalf("row %d is %+v, script %s", i, r, s.File)
		}
		i++
	}
	if i != len(scripts) {
		t.Fatalf("%d history rows", i)
	}

	// The guard row of V44 exists and is expired, so the first instance takes it at once.
	var expired bool
	if err := database.Pool().QueryRow(ctx, "SELECT expires_at < now() AND fencing_token = 0 AND holder = '' FROM job_leader WHERE id = 1").Scan(&expired); err != nil || !expired {
		t.Fatalf("job_leader seed: %v %v", expired, err)
	}

	// A second run finds nothing to do.
	if again, err := runner.Migrate(ctx, database.Pool()); err != nil || again != 0 {
		t.Fatalf("second run applied %d: %v", again, err)
	}
	if pending, err := runner.Pending(ctx, database.Pool()); err != nil || pending != 0 {
		t.Fatalf("pending %d %v", pending, err)
	}
}

func TestValidationRefusesAHistoryThatDoesNotMatch(t *testing.T) {
	ctx := context.Background()
	v1 := "CREATE TABLE a (id int);"
	v2 := "CREATE TABLE b (id int);"
	both := migrate.New(files("V1__a.sql", v1, "V2__b.sql", v2), "db")

	fresh := func(t *testing.T) func(*migrate.Runner) error {
		database := pgtest.Empty(t)
		if n, err := both.Migrate(ctx, database.Pool()); err != nil || n != 2 {
			t.Fatalf("setup: %d %v", n, err)
		}
		return func(r *migrate.Runner) error {
			_, err := r.Migrate(ctx, database.Pool())
			return err
		}
	}

	t.Run("a changed script", func(t *testing.T) {
		run := fresh(t)
		err := run(migrate.New(files("V1__a.sql", v1+" -- edited", "V2__b.sql", v2), "db"))
		if !errors.Is(err, migrate.ErrValidation) || !strings.Contains(err.Error(), "checksum of V1__a.sql") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a renamed script", func(t *testing.T) {
		run := fresh(t)
		if err := run(migrate.New(files("V1__renamed.sql", v1, "V2__b.sql", v2), "db")); !errors.Is(err, migrate.ErrValidation) {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a missing script", func(t *testing.T) {
		run := fresh(t)
		err := run(migrate.New(files("V2__b.sql", v2), "db"))
		if !errors.Is(err, migrate.ErrValidation) || !strings.Contains(err.Error(), "version 1 is applied but its script is missing") {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a version applied by a newer image is ignored", func(t *testing.T) {
		run := fresh(t)
		if err := run(migrate.New(files("V1__a.sql", v1), "db")); err != nil {
			t.Fatalf("got %v", err)
		}
	})
	t.Run("a script below the highest applied version", func(t *testing.T) {
		run := fresh(t)
		err := run(migrate.New(files("V1__a.sql", v1, "V1.5__late.sql", "SELECT 1;", "V2__b.sql", v2), "db"))
		if !errors.Is(err, migrate.ErrValidation) || !strings.Contains(err.Error(), "V1.5__late.sql is not applied but a higher version is") {
			t.Fatalf("got %v", err)
		}
	})
}

func TestAFailingScriptLeavesNothingBehind(t *testing.T) {
	ctx := context.Background()
	database := pgtest.Empty(t)
	broken := migrate.New(files("V1__a.sql", "CREATE TABLE a (id int);", "V2__b.sql", "CREATE TABLE b (id int); SELECT no_such_function();"), "db")
	applied, err := broken.Migrate(ctx, database.Pool())
	if err == nil || applied != 1 || errors.Is(err, migrate.ErrValidation) {
		t.Fatalf("applied %d, err %v", applied, err)
	}
	var tables, rows int
	if err := database.Pool().QueryRow(ctx, "SELECT (SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename IN ('a', 'b')), (SELECT count(*) FROM flyway_schema_history)").Scan(&tables, &rows); err != nil {
		t.Fatal(err)
	}
	if tables != 1 || rows != 1 {
		t.Fatalf("%d tables, %d history rows", tables, rows)
	}
	fixed := migrate.New(files("V1__a.sql", "CREATE TABLE a (id int);", "V2__b.sql", "CREATE TABLE b (id int);"), "db")
	if n, err := fixed.Migrate(ctx, database.Pool()); err != nil || n != 1 {
		t.Fatalf("retry applied %d: %v", n, err)
	}
}

func TestAFailedRowOfFlywayRefusesToMigrate(t *testing.T) {
	ctx := context.Background()
	database := pgtest.Empty(t)
	runner := migrate.New(files("V1__a.sql", "CREATE TABLE a (id int);"), "db")
	if _, err := runner.Migrate(ctx, database.Pool()); err != nil {
		t.Fatal(err)
	}
	if _, err := database.Pool().Exec(ctx, "UPDATE flyway_schema_history SET success = false"); err != nil {
		t.Fatal(err)
	}
	if _, err := runner.Migrate(ctx, database.Pool()); !errors.Is(err, migrate.ErrValidation) {
		t.Fatalf("got %v", err)
	}
	if _, err := runner.Pending(ctx, database.Pool()); !errors.Is(err, migrate.ErrValidation) {
		t.Fatalf("got %v", err)
	}
}
