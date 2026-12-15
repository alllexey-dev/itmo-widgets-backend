package stats

import (
	"context"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

// events is a relation of instants a statistics query can select from, around the Moscow midnights of March 2031:
// 2031-02-28 20:59:59Z is still February 28 in Moscow, 21:00:00Z is March 1.
const events = `(VALUES
	(TIMESTAMPTZ '2031-02-28 20:59:59+00'),
	(TIMESTAMPTZ '2031-02-28 21:00:00+00'),
	(TIMESTAMPTZ '2031-03-01 12:00:00+03'),
	(TIMESTAMPTZ '2031-03-02 20:59:59.999999+00'),
	(TIMESTAMPTZ '2031-03-02 21:00:00+00'),
	(TIMESTAMPTZ '2031-03-04 23:59:59+03'),
	(TIMESTAMPTZ '2031-03-05 00:00:00+03')
) AS events (at)`

func TestQueryDays(t *testing.T) {
	d := pgtest.New(t)
	ctx := context.Background()
	p := period(t, "2031-03-01", "2031-03-04")

	// The shape of the Kotlin statistics queries: instants selected by [start, end), grouped into Moscow days.
	got, err := QueryDays(ctx, d.Q(ctx), `
		SELECT CAST(at AT TIME ZONE @zone AS date) AS day, COUNT(*) AS count FROM `+events+`
		WHERE at >= @start AND at < @end
		GROUP BY 1 ORDER BY 1`, p)
	if err != nil {
		t.Fatal(err)
	}
	want := []DayCount{{day("2031-03-01"), 2}, {day("2031-03-02"), 1}, {day("2031-03-03"), 1}, {day("2031-03-04"), 1}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("series = %v, want %v", got, want)
	}
	filled, err := p.ZeroFilled(got)
	if err != nil || len(filled) != 4 {
		t.Fatalf("zero filled = %v, %v", filled, err)
	}

	// The columns are read by name, whatever their order; a NULL count reads as 0; a numeric count is read too.
	got, err = QueryDays(ctx, d.Q(ctx), `
		SELECT NULL::bigint AS count, 'ignored' AS note, @from::date AS day
		UNION ALL
		SELECT SUM(n)::numeric, 'ignored', @to::date FROM generate_series(1, 4) AS n`, p)
	if err != nil {
		t.Fatal(err)
	}
	want = []DayCount{{day("2031-03-01"), 0}, {day("2031-03-04"), 10}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("series = %v, want %v", got, want)
	}

	// The days as date parameters.
	got, err = QueryDays(ctx, d.Q(ctx), `
		SELECT CAST(d AS date) AS day, 1 AS count FROM generate_series(@from::date, @to::date, interval '1 day') AS d`, p)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 4 || got[0].Day != p.From() || got[3].Day != p.To() {
		t.Fatalf("series = %v, want the four days of the period", got)
	}

	// No rows is an empty series, never nil.
	got, err = QueryDays(ctx, d.Q(ctx), `SELECT CURRENT_DATE AS day, 1 AS count WHERE false`, p)
	if err != nil || got == nil || len(got) != 0 {
		t.Fatalf("series = %#v, %v, want an empty one", got, err)
	}

	if _, err := QueryDays(ctx, d.Q(ctx), `SELECT CURRENT_DATE AS date, 1 AS count`, p); err == nil {
		t.Fatal("a query without a day column was accepted")
	}
	if _, err := QueryDays(ctx, d.Q(ctx), `SELECT nonsense`, p); err == nil {
		t.Fatal("a failing query returned no error")
	}
}

func TestQueryDaysInsideATransaction(t *testing.T) {
	d := pgtest.New(t)
	p := period(t, "2031-03-01", "2031-03-04")
	err := d.InReadTx(context.Background(), func(ctx context.Context) error {
		got, err := QueryDays(ctx, d.Q(ctx), `SELECT @from::date AS day, 7 AS count`, p)
		if err != nil {
			return err
		}
		if want := []DayCount{{day("2031-03-01"), 7}}; !reflect.DeepEqual(got, want) {
			t.Fatalf("series = %v, want %v", got, want)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestQueryUsage(t *testing.T) {
	d := pgtest.New(t)
	ctx := context.Background()
	p := period(t, "2031-03-01", "2031-03-04")
	first, second := uuid.MustParse("00000000-0000-0000-0000-000000000001"), uuid.MustParse("00000000-0000-0000-0000-000000000002")

	got, err := QueryUsage(ctx, d.Q(ctx), `
		SELECT user_id, COUNT(*) AS events FROM (VALUES
			('00000000-0000-0000-0000-000000000001'::uuid, TIMESTAMPTZ '2031-03-01 00:00:00+03'),
			('00000000-0000-0000-0000-000000000001'::uuid, TIMESTAMPTZ '2031-03-03 10:00:00+03'),
			('00000000-0000-0000-0000-000000000002'::uuid, TIMESTAMPTZ '2031-03-04 23:59:59+03'),
			('00000000-0000-0000-0000-000000000002'::uuid, TIMESTAMPTZ '2031-03-05 00:00:00+03'),
			('00000000-0000-0000-0000-000000000003'::uuid, TIMESTAMPTZ '2031-02-28 23:59:59+03')
		) AS used (user_id, at)
		WHERE at >= @start AND at < @end
		GROUP BY user_id`, p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Events == nil || *got.Events != 3 {
		t.Fatalf("events = %v, want 3", got.Events)
	}
	if want := map[uuid.UUID]struct{}{first: {}, second: {}}; !reflect.DeepEqual(got.Users, want) {
		t.Fatalf("users = %v, want %v", got.Users, want)
	}

	// No rows: the sum is 0, not nil (Kotlin sumOf), and the set is empty.
	got, err = QueryUsage(ctx, d.Q(ctx), `SELECT gen_random_uuid() AS user_id, 1 AS events WHERE false`, p)
	if err != nil {
		t.Fatal(err)
	}
	if got.Events == nil || *got.Events != 0 || got.Users == nil || len(got.Users) != 0 {
		t.Fatalf("usage over no rows = %v %v", got.Events, got.Users)
	}

	if _, err := QueryUsage(ctx, d.Q(ctx), `SELECT gen_random_uuid() AS user_id`, p); err == nil {
		t.Fatal("a query without an events column was accepted")
	}
}

func TestNamedArgs(t *testing.T) {
	args := period(t, "2031-03-01", "2031-03-02").NamedArgs()
	if len(args) != 5 {
		t.Fatalf("args = %v", args)
	}
	d := pgtest.New(t)
	ctx := context.Background()
	var start, end, from, to, zone string
	err := d.Q(ctx).QueryRow(ctx, `
		SELECT to_char(@start::timestamptz AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS'),
		       to_char(@end::timestamptz AT TIME ZONE 'UTC', 'YYYY-MM-DD"T"HH24:MI:SS'),
		       @from::date::text, @to::date::text, @zone::text`, args).Scan(&start, &end, &from, &to, &zone)
	if err != nil {
		t.Fatal(err)
	}
	got := []string{start, end, from, to, zone}
	want := []string{"2031-02-28T21:00:00", "2031-03-02T21:00:00", "2031-03-01", "2031-03-02", "Europe/Moscow"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("args as SQL values = %v, want %v", got, want)
	}
}
