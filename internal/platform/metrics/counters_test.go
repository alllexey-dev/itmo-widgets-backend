package metrics

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"maps"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
)

var (
	testMetric = MustDailyMetric("test_counter")
	today      = jsonx.LocalDate{Year: 2026, Month: time.November, Day: 14}
)

// 23:59 in Moscow on 2026-11-14.
func lateEvening() *testclock.Fake {
	return testclock.At(time.Date(2026, 11, 14, 20, 59, 0, 0, time.UTC))
}

func key(day jsonx.LocalDate, dim1, dim2 string) DailyCounterKey {
	return DailyCounterKey{Day: day, Metric: testMetric, Dim1: dim1, Dim2: dim2}
}

func assertCounts(t *testing.T, want, got map[DailyCounterKey]int64) {
	t.Helper()
	if !maps.Equal(want, got) {
		t.Fatalf("counts:\n want %v\n  got %v", want, got)
	}
}

func TestCountsAddUpPerMoscowDayAndLabelsUntilDrained(t *testing.T) {
	clock := lateEvening()
	counters := NewDailyCounters(clock)
	counter := counters.Counter(testMetric)
	ctx := context.Background()

	counter.Inc(ctx, "A", "x")
	counter.Add(ctx, "A", "x", 4)
	counter.Inc(ctx, "A", "")
	// 21:00 UTC is midnight in Moscow: the next day.
	clock.Advance(time.Minute)
	counter.Inc(ctx, "A", "x")

	assertCounts(t, map[DailyCounterKey]int64{
		key(today, "A", "x"):            5,
		key(today, "A", ""):             1,
		key(today.AddDays(1), "A", "x"): 1,
	}, counters.Drain())
	if left := counters.Drain(); len(left) != 0 {
		t.Fatalf("a drain left %v behind", left)
	}
	if counter.Metric() != testMetric {
		t.Fatalf("metric = %v", counter.Metric())
	}
}

func TestRestoredCountsJoinTheNextDrain(t *testing.T) {
	counters := NewDailyCounters(lateEvening())
	counter := counters.Counter(testMetric)
	ctx := context.Background()

	counter.Inc(ctx, "A", "")
	taken := counters.Drain()
	counter.Add(ctx, "A", "", 2)

	counters.Restore(taken)

	assertCounts(t, map[DailyCounterKey]int64{key(today, "A", ""): 3}, counters.Drain())
}

func TestAMetricIsDeclaredOnceAndANameIsChecked(t *testing.T) {
	counters := NewDailyCounters(lateEvening())
	counters.Counter(testMetric)

	mustPanic(t, "a second declaration", func() { counters.Counter(MustDailyMetric("test_counter")) })
	mustPanic(t, "the zero metric", func() { counters.Counter(DailyMetric{}) })

	for _, bad := range []string{"", "Http", "1st", "_a", "with space", "a-b", "a\n", strings.Repeat("a", 33)} {
		if _, err := NewDailyMetric(bad); err == nil {
			t.Errorf("NewDailyMetric(%q) passed", bad)
		}
		mustPanic(t, bad, func() { MustDailyMetric(bad) })
	}
	for _, good := range []string{"a", "http_ms", "a1_", strings.Repeat("a", 32)} {
		metric, err := NewDailyMetric(good)
		if err != nil || metric.Name() != good || metric.String() != good {
			t.Errorf("NewDailyMetric(%q) = %v, %v", good, metric, err)
		}
	}
}

func TestALabelOutsideThePatternOrACountBelowOneIsDroppedWithoutFailing(t *testing.T) {
	logged := captureLogs(t)
	counters := NewDailyCounters(lateEvening())
	counter := counters.Counter(testMetric)
	ctx := context.Background()

	counter.Inc(ctx, "", "")
	counter.Inc(ctx, "a/b", "")
	counter.Inc(ctx, strings.Repeat("x", 65), "")
	counter.Inc(ctx, "A", "with space")
	counter.Inc(ctx, "A", "line\n")
	counter.Inc(ctx, "secret-label", "\u044b")
	counter.Add(ctx, "A", "", 0)
	counter.Add(ctx, "A", "", -3)
	counter.Inc(ctx, "A.b_c-1", strings.Repeat("x", 64))

	assertCounts(t, map[DailyCounterKey]int64{key(today, "A.b_c-1", strings.Repeat("x", 64)): 1}, counters.Drain())

	text := logged.String()
	if got := strings.Count(text, "Daily counter not incremented"); got != 8 {
		t.Errorf("%d warnings, want 8:\n%s", got, text)
	}
	if !strings.Contains(text, "metric=test_counter") {
		t.Errorf("a warning does not name the metric:\n%s", text)
	}
	// A wrong label is a bug, and its value may be anything: it never reaches the log.
	for _, value := range []string{"a/b", "with space", "secret-label", "xxxxx"} {
		if strings.Contains(text, value) {
			t.Errorf("the log carries the label %q:\n%s", value, text)
		}
	}
}

func TestConcurrentAddsAndDrainsLoseAndDuplicateNothing(t *testing.T) {
	const writers, perWriter = 8, 20_000
	counters := NewDailyCounters(lateEvening())
	counter := counters.Counter(testMetric)
	ctx := context.Background()

	var writing sync.WaitGroup
	done := make(chan struct{})
	for writer := range writers {
		writing.Go(func() {
			dim1 := "T0"
			if writer%2 == 1 {
				dim1 = "T1"
			}
			for range perWriter {
				counter.Inc(ctx, dim1, "x")
			}
		})
	}
	go func() {
		writing.Wait()
		close(done)
	}()

	totals := map[string]int64{}
	collect := func(drained map[DailyCounterKey]int64) {
		for key, count := range drained {
			totals[key.Dim1] += count
		}
	}
	for draining := true; draining; {
		select {
		case <-done:
			draining = false
		default:
			collect(counters.Drain())
		}
	}
	collect(counters.Drain())

	want := map[string]int64{"T0": writers / 2 * perWriter, "T1": writers / 2 * perWriter}
	if !maps.Equal(want, totals) {
		t.Fatalf("totals = %v, want %v", totals, want)
	}
}

// fakeWriter is a DailyCounterStore that remembers what it was given, or fails.
type fakeWriter struct {
	written []map[DailyCounterKey]int64
	err     error
}

func (w *fakeWriter) Add(_ context.Context, counts map[DailyCounterKey]int64) error {
	if w.err != nil {
		return w.err
	}
	w.written = append(w.written, counts)
	return nil
}

func TestAFlushWritesWhatIsPendingAndLeavesNothingBehind(t *testing.T) {
	counters := NewDailyCounters(lateEvening())
	counter := counters.Counter(testMetric)
	store := &fakeWriter{}
	flusher := &DailyCounterFlusher{counters: counters, store: store}

	counter.Add(context.Background(), "A", "", 3)
	if err := flusher.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(store.written) != 1 {
		t.Fatalf("%d writes, want 1", len(store.written))
	}
	assertCounts(t, map[DailyCounterKey]int64{key(today, "A", ""): 3}, store.written[0])
	if left := counters.Drain(); len(left) != 0 {
		t.Fatalf("a flush left %v behind", left)
	}
}

func TestNothingPendingWritesNothing(t *testing.T) {
	store := &fakeWriter{}
	flusher := &DailyCounterFlusher{counters: NewDailyCounters(lateEvening()), store: store}

	if err := flusher.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(store.written) != 0 {
		t.Fatalf("an empty flush wrote %v", store.written)
	}
}

func TestAFailedWriteKeepsTheCountsForTheNextFlush(t *testing.T) {
	logged := captureLogs(t)
	counters := NewDailyCounters(lateEvening())
	counter := counters.Counter(testMetric)
	outage := errors.New("synthetic outage")
	store := &fakeWriter{err: outage}
	flusher := &DailyCounterFlusher{counters: counters, store: store}
	ctx := context.Background()

	counter.Add(ctx, "A", "", 3)
	if err := flusher.Flush(ctx); !errors.Is(err, outage) {
		t.Fatalf("Flush = %v, want the outage", err)
	}
	counter.Inc(ctx, "A", "")
	if !strings.Contains(logged.String(), "Daily counters not written, kept for the next flush") {
		t.Errorf("the failed flush is not logged:\n%s", logged.String())
	}

	store.err = nil
	if err := flusher.Flush(ctx); err != nil {
		t.Fatal(err)
	}
	if len(store.written) != 1 {
		t.Fatalf("%d writes, want 1", len(store.written))
	}
	assertCounts(t, map[DailyCounterKey]int64{key(today, "A", ""): 4}, store.written[0])
}

func mustPanic(t *testing.T, name string, fn func()) {
	t.Helper()
	defer func() {
		if recover() == nil {
			t.Errorf("%s: no panic", name)
		}
	}()
	fn()
}

// captureLogs sends the default logger into a buffer for the test.
func captureLogs(t *testing.T) *syncBuffer {
	t.Helper()
	buffer := &syncBuffer{}
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(buffer, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return buffer
}

type syncBuffer struct {
	mu     sync.Mutex
	buffer bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buffer.String()
}
