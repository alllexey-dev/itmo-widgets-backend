package metrics

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

var (
	readerMetric = MustDailyMetric("test_reader")
	otherMetric  = MustDailyMetric("test_reader_other")
	readerDay    = jsonx.LocalDate{Year: 2026, Month: time.November, Day: 10}
)

func period(t *testing.T, from, to jsonx.LocalDate) stats.Period {
	t.Helper()
	p, err := stats.NewPeriod(from, to)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func readerKey(day jsonx.LocalDate, dim1, dim2 string) DailyCounterKey {
	return DailyCounterKey{Day: day, Metric: readerMetric, Dim1: dim1, Dim2: dim2}
}

type storedRow struct {
	Day    string
	Metric string
	Dim1   string
	Dim2   string
	Value  int64
}

func storedRows(t *testing.T, database *db.DB) []storedRow {
	t.Helper()
	ctx := context.Background()
	rows, err := database.Q(ctx).Query(ctx, "SELECT day::text, metric, dim1, dim2, value FROM stats_daily ORDER BY day, metric, dim1, dim2")
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []storedRow{}
	for rows.Next() {
		var row storedRow
		if err := rows.Scan(&row.Day, &row.Metric, &row.Dim1, &row.Dim2, &row.Value); err != nil {
			t.Fatal(err)
		}
		out = append(out, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func assertRows(t *testing.T, database *db.DB, want ...storedRow) {
	t.Helper()
	if want == nil {
		want = []storedRow{}
	}
	if got := storedRows(t, database); !reflect.DeepEqual(want, got) {
		t.Fatalf("stats_daily:\n want %v\n  got %v", want, got)
	}
}

func TestFlushesAddToTheStoredRowsInsteadOfReplacingThem(t *testing.T) {
	database := pgtest.New(t)
	store := NewDailyCounterStore(database)
	ctx := context.Background()

	for _, counts := range []map[DailyCounterKey]int64{
		{readerKey(readerDay, "A", "x"): 2, readerKey(readerDay, "A", ""): 1},
		{readerKey(readerDay, "A", "x"): 3},
		{},
		nil,
	} {
		if err := store.Add(ctx, counts); err != nil {
			t.Fatal(err)
		}
	}

	assertRows(t, database,
		storedRow{"2026-11-10", "test_reader", "A", "", 1},
		storedRow{"2026-11-10", "test_reader", "A", "x", 5},
	)
}

func TestAWriteWithABadRowAddsNothingSoTheFlusherMayRetryItWhole(t *testing.T) {
	database := pgtest.New(t)
	store := NewDailyCounterStore(database)

	err := store.Add(context.Background(), map[DailyCounterKey]int64{
		readerKey(readerDay, "A", "x"):                     1,
		readerKey(readerDay, "B", strings.Repeat("x", 65)): 1,
	})

	if err == nil {
		t.Fatal("a label wider than the column was written")
	}
	assertRows(t, database)
}

func TestTheStoreJoinsTheTransactionOfItsCaller(t *testing.T) {
	database := pgtest.New(t)
	store := NewDailyCounterStore(database)
	rollback := errors.New("rollback")

	err := database.InTx(context.Background(), func(ctx context.Context) error {
		if err := store.Add(ctx, map[DailyCounterKey]int64{readerKey(readerDay, "A", ""): 1}); err != nil {
			return err
		}
		return rollback
	})

	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	assertRows(t, database)
}

func TestTheReaderSumsOneMetricOverTheDaysOfAPeriodByDayAndDim2AndByBothLabels(t *testing.T) {
	database := pgtest.New(t)
	reader := NewDailyCounterReader(database)
	ctx := context.Background()
	if err := NewDailyCounterStore(database).Add(ctx, map[DailyCounterKey]int64{
		readerKey(readerDay.AddDays(-1), "A", "x"):                           100,
		readerKey(readerDay, "A", "x"):                                       1,
		readerKey(readerDay, "A", "y"):                                       2,
		readerKey(readerDay, "B", "x"):                                       4,
		readerKey(readerDay.AddDays(1), "A", "x"):                            8,
		readerKey(readerDay.AddDays(2), "B", "y"):                            1000,
		{Day: readerDay, Metric: otherMetric, Dim1: "A", Dim2: "x"}:          10_000,
		{Day: readerDay.AddDays(1), Metric: otherMetric, Dim1: "", Dim2: ""}: 1,
	}); err != nil {
		t.Fatal(err)
	}
	from, to := readerDay, readerDay.AddDays(1)

	byDay, err := reader.ByDayAndDim2(ctx, readerMetric, period(t, from, to))
	if err != nil {
		t.Fatal(err)
	}
	wantByDay := map[jsonx.LocalDate]map[string]int64{readerDay: {"x": 5, "y": 2}, readerDay.AddDays(1): {"x": 8}}
	if !reflect.DeepEqual(wantByDay, byDay) {
		t.Errorf("by day = %v, want %v", byDay, wantByDay)
	}
	if days := SortedDays(byDay); !reflect.DeepEqual([]jsonx.LocalDate{readerDay, readerDay.AddDays(1)}, days) {
		t.Errorf("sorted days = %v", days)
	}

	byLabels, err := reader.ByDim1AndDim2(ctx, readerMetric, period(t, from, to))
	if err != nil {
		t.Fatal(err)
	}
	wantByLabels := map[string]map[string]int64{"A": {"x": 9, "y": 2}, "B": {"x": 4}}
	if !reflect.DeepEqual(wantByLabels, byLabels) {
		t.Errorf("by labels = %v, want %v", byLabels, wantByLabels)
	}

	oneDay, err := reader.ByDayAndDim2(ctx, readerMetric, period(t, readerDay, readerDay))
	if err != nil {
		t.Fatal(err)
	}
	if want := map[jsonx.LocalDate]map[string]int64{readerDay: {"x": 5, "y": 2}}; !reflect.DeepEqual(want, oneDay) {
		t.Errorf("one day = %v, want %v", oneDay, want)
	}

	empty, err := reader.ByDim1AndDim2(ctx, readerMetric, period(t, readerDay.AddDays(10), readerDay.AddDays(20)))
	if err != nil {
		t.Fatal(err)
	}
	if empty == nil || len(empty) != 0 {
		t.Errorf("a period without counters = %v, want an empty map", empty)
	}
}

func TestTheFirstDayIsTheEarliestOfAnyMetric(t *testing.T) {
	database := pgtest.New(t)
	reader := NewDailyCounterReader(database)
	ctx := context.Background()

	first, err := reader.FirstDay(ctx)
	if err != nil || first != nil {
		t.Fatalf("before the first flush: %v, %v", first, err)
	}

	earliest := jsonx.LocalDate{Year: 2000, Month: time.January, Day: 1}
	if err := NewDailyCounterStore(database).Add(ctx, map[DailyCounterKey]int64{
		readerKey(earliest.AddDays(3), "A", ""):                   1,
		{Day: earliest, Metric: otherMetric, Dim1: "A", Dim2: ""}: 1,
	}); err != nil {
		t.Fatal(err)
	}

	first, err = reader.FirstDay(ctx)
	if err != nil || first == nil || *first != earliest {
		t.Fatalf("first day = %v, %v, want %v", first, err, earliest)
	}
}

func TestInsideATransactionACountWaitsForTheCommitAndARollbackDropsIt(t *testing.T) {
	database := pgtest.New(t)
	clock := lateEvening()
	counters := NewDailyCounters(clock)
	counter := counters.Counter(testMetric)
	background := context.Background()

	err := database.InTx(background, func(ctx context.Context) error {
		counter.Inc(ctx, "COMMITTED", "")
		// A nested helper joins the same transaction: its counts wait for the same commit.
		if err := database.InTx(ctx, func(ctx context.Context) error {
			counter.Add(ctx, "COMMITTED", "nested", 2)
			return nil
		}); err != nil {
			return err
		}
		// Work that left the transaction happened whatever the transaction ends with.
		counter.Inc(db.NoTx(ctx), "OUTSIDE", "")
		assertCounts(t, map[DailyCounterKey]int64{key(today, "OUTSIDE", ""): 1}, counters.Drain())
		// The day of a count is the day of the event, not of the commit: midnight passes before the commit.
		clock.Advance(time.Hour)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	assertCounts(t, map[DailyCounterKey]int64{key(today, "COMMITTED", ""): 1, key(today, "COMMITTED", "nested"): 2}, counters.Drain())

	failure := errors.New("synthetic failure")
	err = database.InTx(background, func(ctx context.Context) error {
		counter.Inc(ctx, "ROLLED_BACK", "")
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}
	func() {
		defer func() { _ = recover() }()
		_ = database.InTx(background, func(ctx context.Context) error {
			counter.Inc(ctx, "PANICKED", "")
			panic("synthetic panic")
		})
	}()
	// A transaction of its own counts by its own outcome, not by the outer one.
	err = database.InTx(background, func(ctx context.Context) error {
		if err := database.InNewTx(ctx, func(ctx context.Context) error {
			counter.Inc(ctx, "INNER_COMMITTED", "")
			return nil
		}); err != nil {
			return err
		}
		counter.Inc(ctx, "OUTER_ROLLED_BACK", "")
		return failure
	})
	if !errors.Is(err, failure) {
		t.Fatal(err)
	}

	assertCounts(t, map[DailyCounterKey]int64{key(today.AddDays(1), "INNER_COMMITTED", ""): 1}, counters.Drain())
}

func TestAFailedFlushKeepsTheDeltasAndTheNextOneWritesThem(t *testing.T) {
	captureLogs(t)
	database := pgtest.New(t)
	counters := NewDailyCounters(lateEvening())
	counter := counters.Counter(testMetric)
	flusher := NewDailyCounterFlusher(counters, NewDailyCounterStore(database))
	background := context.Background()

	counter.Add(background, "A", "", 3)
	cancelled, cancel := context.WithCancel(background)
	cancel()
	if err := flusher.Flush(cancelled); err == nil {
		t.Fatal("a flush on a cancelled context passed")
	}
	assertRows(t, database)

	// A row the database refuses fails the whole write: nothing of it is stored, all of it is kept.
	counters.Restore(map[DailyCounterKey]int64{key(today, strings.Repeat("x", 65), ""): 1})
	if err := flusher.Flush(background); err == nil {
		t.Fatal("a label wider than the column was written")
	}
	assertRows(t, database)
	kept := counters.Drain()
	assertCounts(t, map[DailyCounterKey]int64{key(today, "A", ""): 3, key(today, strings.Repeat("x", 65), ""): 1}, kept)

	counters.Restore(map[DailyCounterKey]int64{key(today, "A", ""): 3})
	counter.Inc(background, "A", "")
	if err := flusher.Flush(background); err != nil {
		t.Fatal(err)
	}
	assertRows(t, database, storedRow{"2026-11-14", "test_counter", "A", "", 4})

	// Nothing is pending: the flush at shutdown after a flush writes nothing twice.
	if err := flusher.Flush(background); err != nil {
		t.Fatal(err)
	}
	assertRows(t, database, storedRow{"2026-11-14", "test_counter", "A", "", 4})
}

func TestAFlushIsATransactionOfItsOwn(t *testing.T) {
	database := pgtest.New(t)
	counters := NewDailyCounters(lateEvening())
	counter := counters.Counter(testMetric)
	flusher := NewDailyCounterFlusher(counters, NewDailyCounterStore(database))
	rollback := errors.New("rollback")

	counter.Inc(context.Background(), "A", "")
	err := database.InTx(context.Background(), func(ctx context.Context) error {
		if err := flusher.Flush(ctx); err != nil {
			return err
		}
		return rollback
	})

	if !errors.Is(err, rollback) {
		t.Fatal(err)
	}
	// The counts left memory, so they must have reached the table whatever the caller's transaction did.
	assertRows(t, database, storedRow{"2026-11-14", "test_counter", "A", "", 1})
}

func TestTwoInstancesFlushingIntoOneDatabaseAddUp(t *testing.T) {
	database := pgtest.New(t)
	background := context.Background()
	const instances, rounds, perRound = 2, 25, 40

	// Each instance has its own memory, clock and store; only the database is shared.
	var running sync.WaitGroup
	failures := make(chan error, instances*rounds)
	for instance := range instances {
		counters := NewDailyCounters(testclock.At(time.Date(2026, 11, 14, 20, 59, 0, 0, time.UTC)))
		counter := counters.Counter(testMetric)
		flusher := NewDailyCounterFlusher(counters, NewDailyCounterStore(database))
		running.Go(func() {
			for range rounds {
				for i := range perRound {
					// Both instances count the same keys, in opposite orders.
					n := i
					if instance == 1 {
						n = perRound - 1 - i
					}
					counter.Inc(background, "shared", string(rune('a'+n%8)))
				}
				counter.Add(background, "own", string(rune('a'+instance)), 2)
				if err := flusher.Flush(background); err != nil {
					failures <- err
				}
			}
		})
	}
	running.Wait()
	close(failures)
	for err := range failures {
		t.Fatal(err)
	}

	byLabels, err := NewDailyCounterReader(database).ByDim1AndDim2(background, testMetric, period(t, today, today))
	if err != nil {
		t.Fatal(err)
	}
	shared := map[string]int64{}
	for i := range 8 {
		shared[string(rune('a'+i))] = instances * rounds * perRound / 8
	}
	want := map[string]map[string]int64{"shared": shared, "own": {"a": 2 * rounds, "b": 2 * rounds}}
	if !reflect.DeepEqual(want, byLabels) {
		t.Fatalf("totals = %v, want %v", byLabels, want)
	}
}

func TestAnswersPerDayAndPerRouteGroupWithErrorsByStatusClassAndTimesFromTheBuckets(t *testing.T) {
	database := pgtest.New(t)
	ctx := context.Background()
	day := func(text string) jsonx.LocalDate {
		parsed, err := jsonx.ParseLocalDate(text)
		if err != nil {
			t.Fatal(err)
		}
		return parsed
	}
	http := func(date, group, class string) DailyCounterKey {
		return DailyCounterKey{Day: day(date), Metric: HTTP, Dim1: group, Dim2: class}
	}
	ms := func(date, group string, bucket LatencyBucket) DailyCounterKey {
		return DailyCounterKey{Day: day(date), Metric: HTTPMillis, Dim1: group, Dim2: bucket.Label()}
	}
	if err := NewDailyCounterStore(database).Add(ctx, map[DailyCounterKey]int64{
		http("2032-02-29", "sport", "5xx"):   100,
		http("2032-03-01", "sport", "2xx"):   8,
		http("2032-03-01", "sport", "5xx"):   2,
		http("2032-03-01", "friends", "4xx"): 3,
		http("2032-03-02", "friends", "2xx"): 1,
		http("2032-03-02", "friends", "3xx"): 1,
		// The long-poll counts as an answer, but is not timed.
		http("2032-03-02", "client", "2xx"):                                       20,
		ms("2032-03-01", "sport", Latency10):                                      5,
		ms("2032-03-01", "sport", Latency100):                                     5,
		ms("2032-03-01", "friends", LatencyInf):                                   3,
		ms("2032-03-02", "friends", Latency25):                                    2,
		ms("2032-03-03", "friends", Latency10):                                    7,
		http("2032-03-03", "friends", "2xx"):                                      7,
		{Day: day("2032-03-01"), Metric: otherMetric, Dim1: "sport", Dim2: "5xx"}: 50,
	}); err != nil {
		t.Fatal(err)
	}
	statistics := NewHTTPStatistics(database)

	got, err := statistics.Stats(ctx, period(t, day("2032-03-01"), day("2032-03-02")))
	if err != nil {
		t.Fatal(err)
	}

	millis := func(value int) *int { return &value }
	want := HTTPStats{
		Requests:  []stats.DayCount{{Day: day("2032-03-01"), Count: 13}, {Day: day("2032-03-02"), Count: 22}},
		Errors5xx: []stats.DayCount{{Day: day("2032-03-01"), Count: 2}},
		// 2032-03-01: 13 timed answers; the median's rank 6.5 is the 1.5th of the five in 50-100 ms, p95's rank
		// 12.35 is in inf. 2032-03-02: two answers in 10-25 ms.
		Latency: []DayLatency{{day("2032-03-01"), millis(65), millis(5000)}, {day("2032-03-02"), millis(18), millis(24)}},
		Routes: []RouteStats{
			{"client", 20, 0, 0, nil, nil},
			{"sport", 10, 0, 2, millis(10), millis(95)},
			// Three of its five timed answers took over 5 s.
			{"friends", 5, 3, 0, millis(5000), millis(5000)},
		},
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("stats:\n want %s\n  got %s", describeStats(want), describeStats(got))
	}

	// The statistics join a transaction of the caller.
	err = database.InReadTx(ctx, func(ctx context.Context) error {
		inside, err := statistics.Stats(ctx, period(t, day("2032-03-01"), day("2032-03-02")))
		if err == nil && !reflect.DeepEqual(want, inside) {
			t.Errorf("stats inside a transaction:\n want %s\n  got %s", describeStats(want), describeStats(inside))
		}
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestAPeriodWithoutCountersIsEmpty(t *testing.T) {
	database := pgtest.New(t)

	got, err := NewHTTPStatistics(database).Stats(context.Background(),
		period(t, jsonx.LocalDate{Year: 2032, Month: time.July, Day: 1}, jsonx.LocalDate{Year: 2032, Month: time.July, Day: 2}))

	if err != nil {
		t.Fatal(err)
	}
	want := HTTPStats{Requests: []stats.DayCount{}, Errors5xx: []stats.DayCount{}, Latency: []DayLatency{}, Routes: []RouteStats{}}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("stats = %+v, want empty lists", got)
	}
}

func TestRoutesWithEqualRequestsAreOrderedByGroup(t *testing.T) {
	database := pgtest.New(t)
	ctx := context.Background()
	counts := map[DailyCounterKey]int64{}
	for _, group := range []string{"zeta", "alpha", "mid"} {
		counts[DailyCounterKey{Day: readerDay, Metric: HTTP, Dim1: group, Dim2: "2xx"}] = 4
	}
	// A group that was only timed is still a route.
	counts[DailyCounterKey{Day: readerDay, Metric: HTTPMillis, Dim1: "timed", Dim2: "10"}] = 1
	if err := NewDailyCounterStore(database).Add(ctx, counts); err != nil {
		t.Fatal(err)
	}

	got, err := NewHTTPStatistics(database).Stats(ctx, period(t, readerDay, readerDay))
	if err != nil {
		t.Fatal(err)
	}

	var groups []string
	for _, route := range got.Routes {
		groups = append(groups, route.Group)
	}
	if want := []string{"alpha", "mid", "zeta", "timed"}; !reflect.DeepEqual(want, groups) {
		t.Fatalf("groups = %v, want %v", groups, want)
	}
}

func describeStats(figures HTTPStats) string {
	show := func(value *int) string {
		if value == nil {
			return "nil"
		}
		return strconv.Itoa(*value)
	}
	var out strings.Builder
	fmt.Fprintf(&out, "requests=%v errors5xx=%v", figures.Requests, figures.Errors5xx)
	for _, latency := range figures.Latency {
		fmt.Fprintf(&out, " latency[%s]=%s/%s", latency.Day, show(latency.P50Millis), show(latency.P95Millis))
	}
	for _, route := range figures.Routes {
		fmt.Fprintf(&out, " route[%s]=%d/%d/%d/%s/%s", route.Group, route.Requests, route.Errors4xx, route.Errors5xx, show(route.P50Millis), show(route.P95Millis))
	}
	return out.String()
}
