package metrics

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// FlushPeriod is how often the scheduler calls DailyCounterFlusher.Flush (fixed delay, the first run one period
// after startup): a crash loses at most the counts of one period.
const FlushPeriod = 60 * time.Second

const upsert = `
INSERT INTO stats_daily (day, metric, dim1, dim2, value) VALUES ($1, $2, $3, $4, $5)
ON CONFLICT (day, metric, dim1, dim2) DO UPDATE SET value = stats_daily.value + excluded.value`

// DailyCounterStore writes counts into stats_daily.
type DailyCounterStore struct {
	db *db.DB
}

// NewDailyCounterStore is the store over database.
func NewDailyCounterStore(database *db.DB) *DailyCounterStore {
	return &DailyCounterStore{db: database}
}

// Add adds every count to its row, creating it: one additive upsert per key in one transaction, so a failed write
// adds nothing and may be retried whole. The keys are written in a fixed order, so two instances flushing the same
// keys at the same moment wait for each other instead of deadlocking.
func (s *DailyCounterStore) Add(ctx context.Context, counts map[DailyCounterKey]int64) error {
	if len(counts) == 0 {
		return nil
	}
	keys := make([]DailyCounterKey, 0, len(counts))
	for key := range counts {
		keys = append(keys, key)
	}
	slices.SortFunc(keys, compareKeys)
	return s.db.InTx(ctx, func(ctx context.Context) error {
		batch := &pgx.Batch{}
		for _, key := range keys {
			batch.Queue(upsert, sqlDate(key.Day), key.Metric.name, key.Dim1, key.Dim2, counts[key])
		}
		results := s.db.Q(ctx).SendBatch(ctx, batch)
		for range keys {
			if _, err := results.Exec(); err != nil {
				_ = results.Close()
				return fmt.Errorf("metrics: add daily counters: %w", err)
			}
		}
		if err := results.Close(); err != nil {
			return fmt.Errorf("metrics: add daily counters: %w", err)
		}
		return nil
	})
}

func compareKeys(a, b DailyCounterKey) int {
	return cmp.Or(a.Day.Compare(b.Day), cmp.Compare(a.Metric.name, b.Metric.name), cmp.Compare(a.Dim1, b.Dim1), cmp.Compare(a.Dim2, b.Dim2))
}

func sqlDate(day jsonx.LocalDate) pgtype.Date {
	return pgtype.Date{Time: day.In(time.UTC), Valid: true}
}

// counterWriter is the part of DailyCounterStore the flusher needs.
type counterWriter interface {
	Add(ctx context.Context, counts map[DailyCounterKey]int64) error
}

// DailyCounterFlusher moves the pending counts of DailyCounters into stats_daily. It starts nothing itself: the
// scheduler calls Flush every FlushPeriod and the shutdown sequence once more, after the HTTP server stopped taking
// requests and the jobs stopped, so the last counts are written.
type DailyCounterFlusher struct {
	counters *DailyCounters
	store    counterWriter
}

// NewDailyCounterFlusher flushes counters into store.
func NewDailyCounterFlusher(counters *DailyCounters, store *DailyCounterStore) *DailyCounterFlusher {
	return &DailyCounterFlusher{counters: counters, store: store}
}

// Flush writes what is pending and leaves nothing behind. A failed write puts the counts back for the next flush,
// logs a warning and returns the error. The write is a transaction of its own whatever ctx carries. Safe to call
// concurrently with Add and with another Flush.
func (f *DailyCounterFlusher) Flush(ctx context.Context) error {
	counts := f.counters.Drain()
	if len(counts) == 0 {
		return nil
	}
	if err := f.store.Add(db.NoTx(ctx), counts); err != nil {
		f.counters.Restore(counts)
		slog.WarnContext(ctx, "Daily counters not written, kept for the next flush", "error", apierr.Describe(err), "cause", err)
		return err
	}
	return nil
}
