package metrics

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// DailyMetric is the name of a daily counter, stats_daily.metric. The code that owns an event declares its metric
// once, as a package variable next to its label values, and uses that variable both to get its DailyCounter and to
// read with DailyCounterReader. The zero value is not a metric.
type DailyMetric struct {
	name string
}

// NewDailyMetric checks name: 1-32 characters of [a-z0-9_] starting with a letter.
func NewDailyMetric(name string) (DailyMetric, error) {
	if !validMetricName(name) {
		return DailyMetric{}, errors.New("metrics: a daily metric name is 1-32 characters of [a-z0-9_] starting with a letter")
	}
	return DailyMetric{name: name}, nil
}

// MustDailyMetric is NewDailyMetric for package variables: it panics on a bad name.
func MustDailyMetric(name string) DailyMetric {
	metric, err := NewDailyMetric(name)
	if err != nil {
		panic(err)
	}
	return metric
}

// Name is the stored name.
func (m DailyMetric) Name() string { return m.name }

func (m DailyMetric) String() string { return m.name }

func validMetricName(name string) bool {
	if len(name) < 1 || len(name) > 32 {
		return false
	}
	for i := 0; i < len(name); i++ {
		c := name[i]
		letter := c >= 'a' && c <= 'z'
		if !letter && (i == 0 || !(c >= '0' && c <= '9' || c == '_')) {
			return false
		}
	}
	return true
}

// MaxLabelLength bounds dim1 and dim2: the width of the stats_daily columns.
const MaxLabelLength = 64

// ValidLabel reports whether label may be stored as a dimension: up to 64 characters of letters, digits, '.', '_'
// and '-'. dim1 is also never empty.
func ValidLabel(label string) bool {
	if len(label) > MaxLabelLength {
		return false
	}
	for i := 0; i < len(label); i++ {
		c := label[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '.', c == '_', c == '-':
		default:
			return false
		}
	}
	return true
}

// DailyCounterKey is one row of stats_daily: a Europe/Moscow day, a metric and its two labels.
type DailyCounterKey struct {
	Day    jsonx.LocalDate
	Metric DailyMetric
	Dim1   string
	Dim2   string
}

// DailyCounters is the write side of the daily counters. Counts add up in memory per DailyCounterKey;
// DailyCounterFlusher moves them into stats_daily, so counting never waits for the database. Platform knows no
// feature: each owner declares its DailyMetric here once and passes its labels in.
type DailyCounters struct {
	clock clock.Clock

	mu       sync.Mutex
	declared map[DailyMetric]struct{}
	pending  map[DailyCounterKey]int64
}

// NewDailyCounters is an empty set of counters whose days come from c.
func NewDailyCounters(c clock.Clock) *DailyCounters {
	return &DailyCounters{clock: c, declared: map[DailyMetric]struct{}{}, pending: map[DailyCounterKey]int64{}}
}

// Counter is the counter of metric for its one owner. A second declaration of the same name, or the zero
// DailyMetric, panics: a wiring bug, found at startup.
func (c *DailyCounters) Counter(metric DailyMetric) *DailyCounter {
	if metric.name == "" {
		panic("metrics: the zero DailyMetric has no counter")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, twice := c.declared[metric]; twice {
		panic(fmt.Sprintf("metrics: daily metric %s is declared twice", metric.name))
	}
	c.declared[metric] = struct{}{}
	return &DailyCounter{counters: c, metric: metric}
}

// Drain takes every pending count out. A concurrent Add lands either in the result or in the next Drain, never in
// neither and never in both.
func (c *DailyCounters) Drain() map[DailyCounterKey]int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	taken := c.pending
	c.pending = map[DailyCounterKey]int64{}
	return taken
}

// Restore puts counts that a failed write took out back, to be written with the next flush.
func (c *DailyCounters) Restore(counts map[DailyCounterKey]int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for key, amount := range counts {
		c.pending[key] += amount
	}
}

func (c *DailyCounters) add(key DailyCounterKey, amount int64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.pending[key] += amount
}

func (c *DailyCounters) record(ctx context.Context, metric DailyMetric, dim1, dim2 string, amount int64) {
	// The values stay out of the log: a wrong label is a bug, and its value may be anything.
	if amount <= 0 {
		slog.WarnContext(ctx, "Daily counter not incremented", "metric", metric.name, "reason", "a count is positive")
		return
	}
	if dim1 == "" || !ValidLabel(dim1) || !ValidLabel(dim2) {
		slog.WarnContext(ctx, "Daily counter not incremented", "metric", metric.name, "reason", "a label is outside [A-Za-z0-9._-]{0,64}")
		return
	}
	// The day is the day of the event, not of the commit that confirms it.
	key := DailyCounterKey{Day: clock.Today(c.clock), Metric: metric, Dim1: dim1, Dim2: dim2}
	// A transactional event happened only once its transaction commits; a rollback counts nothing.
	db.AfterCommit(ctx, func() { c.add(key, amount) })
}

// DailyCounter is the handle an owner holds for its metric; see DailyCounters.
type DailyCounter struct {
	counters *DailyCounters
	metric   DailyMetric
}

// Metric is the metric this counter counts.
func (c *DailyCounter) Metric() DailyMetric { return c.metric }

// Add adds amount under dim1 and dim2 (which may be empty) for today in Europe/Moscow, taken from the clock now.
// Inside a transaction of ctx it counts after the commit and not at all on a rollback; outside one, at once. Safe
// for concurrent use; never fails, never panics and never touches the database.
func (c *DailyCounter) Add(ctx context.Context, dim1, dim2 string, amount int64) {
	c.counters.record(ctx, c.metric, dim1, dim2, amount)
}

// Inc is Add of one.
func (c *DailyCounter) Inc(ctx context.Context, dim1, dim2 string) {
	c.counters.record(ctx, c.metric, dim1, dim2, 1)
}
