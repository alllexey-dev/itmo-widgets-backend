package replay

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/jsontree"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/stand"
)

// Databases of the stand: each backend has its own copy of the snapshot.
var Databases = [2]string{"kotlin", "go"}

// IgnoredColumns may differ between the sides by design: hashes of random tokens and secrets. Keyed by column name
// (any table) or "table.column".
var IgnoredColumns = map[string]bool{
	"token_hash":                        true,
	"claim_secret_hash":                 true,
	"poll_secret_hash":                  true,
	"refresh_hash":                      true,
	"previous_refresh_hash":             true,
	"connection_pair_challenges.code":   true,
	"sport_update_logs.duration_millis": true, // how long a refused refresh took is the speed of the side
	// One sync books its lessons with the same INSERT ... SELECT FROM sport_lessons on both sides, without an ORDER
	// BY: the ids follow the physical order of the catalog rows, which each side's write history of the catalog
	// (the places-limit updates) decides (platform.md, row "Booking ids of one sync"). Rows still compare by user,
	// lesson and time.
	"sport_bookings.id":                    true,
	"flyway_schema_history.installed_on":   true,
	"flyway_schema_history.execution_time": true,
}

// OpaqueColumns hold a value made from data each side makes on its own (random ids), so only whether it is null is
// compared: the hashes of an AI summary cover the ids of the synced review copies, which are random UUIDs per side.
var OpaqueColumns = map[string]bool{
	"teacher_summaries.input_hash":   true,
	"teacher_summaries.content_hash": true,
}

// SettledTables reach the database on a timer (the daily counters flush every minute), so they are compared only
// when the run waited for it (-settle over a minute).
var SettledTables = map[string]bool{"stats_daily": true}

// maxRows is the most rows read from one table of one side.
const maxRows = 200_000

type tableRows struct {
	rows []*jsontree.Node
	cut  bool
}

// CompareDatabases reads every table of both databases and reports, per table, the rows that only one side has
// after normalizing: users' ids become "user <isu>", other UUIDs their label from the responses (or the raw value
// when the other database has it too, as rows of the snapshot do), date-times of the stand's life a placeholder of
// their format, ignored columns are dropped.
func CompareDatabases(ctx context.Context, st *stand.Stand, norm *Norm, settled bool, load *driverLoad) ([]Diff, []string, error) {
	var data [2]map[string]*tableRows
	for _, side := range Sides {
		conn, err := pgx.Connect(ctx, st.DSN(Databases[side]))
		if err != nil {
			return nil, nil, err
		}
		data[side], err = readTables(ctx, conn)
		if err == nil {
			err = anchorUsers(ctx, conn, norm, side)
		}
		_ = conn.Close(ctx)
		if err != nil {
			return nil, nil, fmt.Errorf("%s: %w", side, err)
		}
	}
	// Every UUID of each side, so a UUID the responses never showed is kept when the other side has it too.
	var all [2]map[string]bool
	for _, side := range Sides {
		all[side] = map[string]bool{}
		for _, t := range data[side] {
			for _, r := range t.rows {
				r.Walk(func(_ string, n *jsontree.Node) {
					if n.Kind == jsontree.String {
						for _, u := range uuidRe.FindAllString(n.Text, -1) {
							all[side][strings.ToLower(u)] = true
						}
					}
				})
			}
		}
	}
	names := map[string]bool{}
	for _, side := range Sides {
		for t := range data[side] {
			names[t] = true
		}
	}
	tables := make([]string, 0, len(names))
	for t := range names {
		tables = append(tables, t)
	}
	sort.Strings(tables)
	var diffs []Diff
	var notes []string
	compared := 0
	for _, t := range tables {
		k, g := data[Kotlin][t], data[Go][t]
		if k == nil || g == nil {
			diffs = append(diffs, Diff{Class: ClassDB, Where: t, Kotlin: present(k), Go: present(g), Note: "table on one side only"})
			continue
		}
		if SettledTables[t] && !settled {
			notes = append(notes, fmt.Sprintf("%s skipped: it is written once a minute, run with -settle 65s to compare it", t))
			continue
		}
		if k.cut || g.cut {
			notes = append(notes, fmt.Sprintf("%s: only the first %d rows of a side were read", t, maxRows))
		}
		compared++
		kr, gr := k.rows, g.rows
		if t == "stats_daily" {
			kr, gr = foldLatency(kr), foldLatency(gr)
			if load != nil {
				var missed [2][]string
				kr, missed[Kotlin] = subtractDriverLoad(kr, load[Kotlin])
				gr, missed[Go] = subtractDriverLoad(gr, load[Go])
				for _, side := range Sides {
					for _, m := range missed[side] {
						d := Diff{Class: ClassDB, Where: t, Note: "the driver's polls exceed the count of " + side.String()}
						if side == Kotlin {
							d.Kotlin = m
						} else {
							d.Go = m
						}
						diffs = append(diffs, d)
					}
				}
				notes = append(notes, load.summary())
			}
		}
		diffs = append(diffs, compareTable(norm, t, kr, gr, all)...)
	}
	notes = append(notes, fmt.Sprintf("%d tables compared", compared))
	return diffs, notes, nil
}

func present(t *tableRows) string {
	if t == nil {
		return "<absent>"
	}
	return fmt.Sprintf("%d rows", len(t.rows))
}

func readTables(ctx context.Context, conn *pgx.Conn) (map[string]*tableRows, error) {
	if _, err := conn.Exec(ctx, "SET TimeZone = 'UTC'"); err != nil {
		return nil, err
	}
	rows, err := conn.Query(ctx, `SELECT table_name FROM information_schema.tables
		WHERE table_schema = 'public' AND table_type = 'BASE TABLE' ORDER BY table_name`)
	if err != nil {
		return nil, err
	}
	names, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return nil, err
	}
	out := map[string]*tableRows{}
	for _, name := range names {
		q := fmt.Sprintf(`SELECT to_jsonb(t)::text FROM public.%s t LIMIT %d`, pgx.Identifier{name}.Sanitize(), maxRows+1)
		rows, err := conn.Query(ctx, q)
		if err != nil {
			return nil, err
		}
		texts, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return nil, err
		}
		tr := &tableRows{}
		if len(texts) > maxRows {
			texts, tr.cut = texts[:maxRows], true
		}
		for _, s := range texts {
			n, err := jsontree.Parse([]byte(s))
			if err != nil {
				return nil, fmt.Errorf("%s: %w", name, err)
			}
			tr.rows = append(tr.rows, n)
		}
		out[name] = tr
	}
	return out, nil
}

// foldLatency sums the http_ms rows of stats_daily over their latency bucket (dim2): which bucket a request falls
// into is the speed of the side, not its behavior, while the count per route group must agree.
func foldLatency(rows []*jsontree.Node) []*jsontree.Node {
	out := make([]*jsontree.Node, 0, len(rows))
	sums := map[[3]string]int64{}
	var order [][3]string
	for _, r := range rows {
		if r.Get("metric") == nil || r.Get("metric").Text != "http_ms" {
			out = append(out, r)
			continue
		}
		key := [3]string{r.Get("day").Text, "http_ms", r.Get("dim1").Text}
		if _, ok := sums[key]; !ok {
			order = append(order, key)
		}
		v, _ := strconv.ParseInt(r.Get("value").Text, 10, 64)
		sums[key] += v
	}
	for _, key := range order {
		str := func(s string) *jsontree.Node { return &jsontree.Node{Kind: jsontree.String, Text: s} }
		out = append(out, &jsontree.Node{Kind: jsontree.Object,
			Keys: []string{"day", "dim1", "dim2", "value", "metric"},
			Vals: []*jsontree.Node{str(key[0]), str(key[2]), str("any latency"),
				{Kind: jsontree.Number, Text: strconv.FormatInt(sums[key], 10)}, str(key[1])}})
	}
	return out
}

// snapshotUsers are the ISU numbers in users of the Kotlin database (both start from the same snapshot).
func snapshotUsers(ctx context.Context, st *stand.Stand) ([]int, error) {
	conn, err := pgx.Connect(ctx, st.DSN(Databases[Kotlin]))
	if err != nil {
		return nil, err
	}
	defer conn.Close(ctx)
	rows, err := conn.Query(ctx, `SELECT isu FROM users ORDER BY isu`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int])
}

func anchorUsers(ctx context.Context, conn *pgx.Conn, norm *Norm, side Side) error {
	rows, err := conn.Query(ctx, `SELECT id::text, isu FROM users`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		var isu int64
		if err := rows.Scan(&id, &isu); err != nil {
			return err
		}
		norm.Anchor(side, id, fmt.Sprintf("user %d", isu))
	}
	return rows.Err()
}

type normRow struct {
	key string
	raw *jsontree.Node
}

func compareTable(norm *Norm, table string, k, g []*jsontree.Node, all [2]map[string]bool) []Diff {
	normalize := func(side Side, rows []*jsontree.Node) map[string][]normRow {
		out := map[string][]normRow{}
		for _, r := range rows {
			key := normRowKey(norm, side, table, r, all[1-side])
			out[key] = append(out[key], normRow{key: key, raw: r})
		}
		return out
	}
	km, gm := normalize(Kotlin, k), normalize(Go, g)
	var diffs []Diff
	keys := map[string]bool{}
	for key := range km {
		keys[key] = true
	}
	for key := range gm {
		keys[key] = true
	}
	sorted := make([]string, 0, len(keys))
	for key := range keys {
		sorted = append(sorted, key)
	}
	sort.Strings(sorted)
	for _, key := range sorted {
		kr, gr := km[key], gm[key]
		switch {
		case len(kr) > len(gr):
			diffs = append(diffs, Diff{Class: ClassDB, Where: table, Kotlin: clip(key), Go: fmt.Sprintf("%d such rows", len(gr)),
				Note: fmt.Sprintf("%d rows only on kotlin", len(kr)-len(gr))})
		case len(gr) > len(kr):
			diffs = append(diffs, Diff{Class: ClassDB, Where: table, Kotlin: fmt.Sprintf("%d such rows", len(kr)), Go: clip(key),
				Note: fmt.Sprintf("%d rows only on go", len(gr)-len(kr))})
		case len(kr) == 1:
			// One row each: the date-times the key turned into placeholders must also be close.
			if note := timesApart(norm, table, kr[0].raw, gr[0].raw); note != "" {
				diffs = append(diffs, Diff{Class: ClassDB, Where: table, Kotlin: clip(kr[0].raw.String()), Go: clip(gr[0].raw.String()), Note: note})
			}
		}
	}
	return diffs
}

// normRowKey is the row as canonical JSON (to_jsonb sorts the keys) after normalizing.
func normRowKey(norm *Norm, side Side, table string, row *jsontree.Node, other map[string]bool) string {
	out := &jsontree.Node{Kind: jsontree.Object}
	for i, col := range row.Keys {
		if IgnoredColumns[col] || IgnoredColumns[table+"."+col] {
			continue
		}
		out.Keys = append(out.Keys, col)
		if (OpaqueColumns[col] || OpaqueColumns[table+"."+col]) && row.Vals[i].Kind != jsontree.Null {
			out.Vals = append(out.Vals, &jsontree.Node{Kind: jsontree.String, Text: "<opaque>"})
			continue
		}
		out.Vals = append(out.Vals, normValue(norm, side, row.Vals[i], other))
	}
	return out.String()
}

func normValue(norm *Norm, side Side, n *jsontree.Node, other map[string]bool) *jsontree.Node {
	switch n.Kind {
	case jsontree.String:
		// PostgreSQL renders the fraction without trailing zeros, so the format of a stored date-time says nothing
		// about either backend: only the moment counts.
		if t, _, ok := timeShape(n.Text); ok {
			if !t.Before(norm.Fresh) {
				return &jsontree.Node{Kind: jsontree.String, Text: "<time>"}
			}
			return n
		}
		text := uuidRe.ReplaceAllStringFunc(n.Text, func(u string) string {
			l := norm.Label(side, u)
			if l == "<uuid?>" && other[strings.ToLower(u)] {
				return strings.ToLower(u)
			}
			return l
		})
		return &jsontree.Node{Kind: jsontree.String, Text: text}
	case jsontree.Array:
		c := &jsontree.Node{Kind: jsontree.Array, Items: []*jsontree.Node{}}
		for _, it := range n.Items {
			c.Items = append(c.Items, normValue(norm, side, it, other))
		}
		return c
	case jsontree.Object:
		c := &jsontree.Node{Kind: jsontree.Object}
		for i, key := range n.Keys {
			c.Keys = append(c.Keys, key)
			c.Vals = append(c.Vals, normValue(norm, side, n.Vals[i], other))
		}
		return c
	}
	return n
}

// timesApart compares the fresh date-times of two rows that normalized alike.
func timesApart(norm *Norm, table string, k, g *jsontree.Node) string {
	var notes []string
	for i, col := range k.Keys {
		kv, gv := k.Vals[i], g.Get(col)
		if IgnoredColumns[col] || IgnoredColumns[table+"."+col] || kv.Kind != jsontree.String || gv == nil || gv.Kind != jsontree.String {
			continue
		}
		tk, _, ok1 := timeShape(kv.Text)
		tg, _, ok2 := timeShape(gv.Text)
		if !ok1 || !ok2 || tk.Before(norm.Fresh) || tg.Before(norm.Fresh) {
			continue
		}
		if d := tk.Sub(tg).Abs(); d > norm.Tolerance {
			notes = append(notes, fmt.Sprintf("%s: %s apart", col, d.Round(time.Millisecond)))
		}
	}
	return strings.Join(notes, "; ")
}

// CompareSchemas compares the schema of the two databases (pg_dump --schema-only in the database container) and
// their Flyway history. Used for the empty snapshot, where each backend migrated its own copy.
func CompareSchemas(ctx context.Context, st *stand.Stand) ([]Diff, error) {
	var dumps [2][]string
	for _, side := range Sides {
		out, err := dockerCompose(ctx, st, "exec", "-T", "db", "pg_dump", "-U", "postgres", "--schema-only",
			"--no-owner", "--no-privileges", Databases[side])
		if err != nil {
			return nil, err
		}
		dumps[side] = schemaLines(out)
	}
	var diffs []Diff
	only := func(a, b []string) []string {
		seen := map[string]int{}
		for _, l := range b {
			seen[l]++
		}
		var out []string
		for _, l := range a {
			if seen[l] > 0 {
				seen[l]--
				continue
			}
			out = append(out, l)
		}
		return out
	}
	for _, l := range only(dumps[Kotlin], dumps[Go]) {
		diffs = append(diffs, Diff{Class: ClassSchema, Where: "pg_dump", Kotlin: l, Go: "<absent>"})
	}
	for _, l := range only(dumps[Go], dumps[Kotlin]) {
		diffs = append(diffs, Diff{Class: ClassSchema, Where: "pg_dump", Kotlin: "<absent>", Go: l})
	}
	var hist [2][]string
	for _, side := range Sides {
		conn, err := pgx.Connect(ctx, st.DSN(Databases[side]))
		if err != nil {
			return nil, err
		}
		rows, err := conn.Query(ctx, `SELECT concat_ws(' | ', installed_rank, coalesce(version, '-'), description, type,
			script, coalesce(checksum::text, '-'), installed_by, success) FROM flyway_schema_history ORDER BY installed_rank`)
		if err == nil {
			hist[side], err = pgx.CollectRows(rows, pgx.RowTo[string])
		}
		_ = conn.Close(ctx)
		if err != nil {
			return nil, fmt.Errorf("%s flyway_schema_history: %w", side, err)
		}
	}
	for i := 0; i < max(len(hist[Kotlin]), len(hist[Go])); i++ {
		k, g := "<absent>", "<absent>"
		if i < len(hist[Kotlin]) {
			k = hist[Kotlin][i]
		}
		if i < len(hist[Go]) {
			g = hist[Go][i]
		}
		if k != g {
			diffs = append(diffs, Diff{Class: ClassSchema, Where: "flyway_schema_history", Kotlin: k, Go: g})
		}
	}
	return diffs, nil
}

// schemaLines are the statements of a schema dump without comments, blank lines and the per-dump \restrict key.
func schemaLines(dump []byte) []string {
	var out []string
	for _, l := range strings.Split(string(dump), "\n") {
		t := strings.TrimSpace(l)
		if t == "" || strings.HasPrefix(t, "--") || strings.HasPrefix(t, `\restrict`) || strings.HasPrefix(t, `\unrestrict`) {
			continue
		}
		out = append(out, l)
	}
	return out
}

// dockerCompose runs docker compose for the stand's project and returns stdout.
func dockerCompose(ctx context.Context, st *stand.Stand, args ...string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	full := append([]string{"compose", "-p", st.Project(), "-f", st.Get("REPLAY_COMPOSE_FILE", ""), "--env-file",
		st.Path(stand.EnvFile)}, args...)
	cmd := exec.CommandContext(ctx, "docker", full...)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("docker %s: %w: %s", strings.Join(args, " "), err, stderr.String())
	}
	return out, nil
}
