package metrics

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/jackc/pgx/v5/pgtype"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
)

// DailyCounterReader sums stats_daily for one metric over the days of a stats.Period. Only what was counted comes
// back: a day or a label without a row is absent, and the caller zero-fills. Counts of the current minute are still in memory and appear after the next flush.
type DailyCounterReader struct {
	db *db.DB
}

// NewDailyCounterReader is the reader over database.
func NewDailyCounterReader(database *db.DB) *DailyCounterReader {
	return &DailyCounterReader{db: database}
}

// ByDayAndDim2 is, per day, the total per dim2. SortedDays gives the days oldest first.
func (r *DailyCounterReader) ByDayAndDim2(ctx context.Context, metric DailyMetric, period stats.Period) (map[jsonx.LocalDate]map[string]int64, error) {
	out := map[jsonx.LocalDate]map[string]int64{}
	err := r.sums(ctx, metric, period, "day, dim2", func(scan func(...any) error) error {
		var day pgtype.Date
		var dim2 string
		var total int64
		if err := scan(&day, &dim2, &total); err != nil {
			return err
		}
		put(out, jsonx.DateOf(day.Time), dim2, total)
		return nil
	})
	return out, err
}

// ByDim1AndDim2 is, per dim1, the total per dim2 over the whole period.
func (r *DailyCounterReader) ByDim1AndDim2(ctx context.Context, metric DailyMetric, period stats.Period) (map[string]map[string]int64, error) {
	out := map[string]map[string]int64{}
	err := r.sums(ctx, metric, period, "dim1, dim2", func(scan func(...any) error) error {
		var dim1, dim2 string
		var total int64
		if err := scan(&dim1, &dim2, &total); err != nil {
			return err
		}
		put(out, dim1, dim2, total)
		return nil
	})
	return out, err
}

// FirstDay is the first day with any counter of any metric; nil before the first flush.
func (r *DailyCounterReader) FirstDay(ctx context.Context) (*jsonx.LocalDate, error) {
	var day pgtype.Date
	if err := r.db.Q(ctx).QueryRow(ctx, "SELECT min(day) FROM stats_daily").Scan(&day); err != nil {
		return nil, fmt.Errorf("metrics: first day: %w", err)
	}
	if !day.Valid {
		return nil, nil
	}
	first := jsonx.DateOf(day.Time)
	return &first, nil
}

// Only the fixed column lists of the two callers enter the SQL; the metric and the days are parameters.
func (r *DailyCounterReader) sums(ctx context.Context, metric DailyMetric, period stats.Period, columns string, row func(scan func(...any) error) error) error {
	rows, err := r.db.Q(ctx).Query(ctx,
		"SELECT "+columns+", sum(value)::bigint AS total FROM stats_daily"+
			" WHERE metric = $1 AND day BETWEEN $2 AND $3"+
			" GROUP BY "+columns+" ORDER BY "+columns,
		metric.name, sqlDate(period.From()), sqlDate(period.To()))
	if err != nil {
		return fmt.Errorf("metrics: read daily counters: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		if err := row(rows.Scan); err != nil {
			return fmt.Errorf("metrics: read daily counters: %w", err)
		}
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("metrics: read daily counters: %w", err)
	}
	return nil
}

func put[K comparable](sums map[K]map[string]int64, key K, dim2 string, total int64) {
	inner := sums[key]
	if inner == nil {
		inner = map[string]int64{}
		sums[key] = inner
	}
	inner[dim2] = total
}

// SortedDays is the days of a per-day result, oldest first.
func SortedDays[V any](byDay map[jsonx.LocalDate]V) []jsonx.LocalDate {
	days := make([]jsonx.LocalDate, 0, len(byDay))
	for day := range byDay {
		days = append(days, day)
	}
	slices.SortFunc(days, jsonx.LocalDate.Compare)
	return days
}

// DayLatency is the median and p95 response time of a day in milliseconds, read from its http_ms buckets; nil
// without one.
type DayLatency struct {
	Day       jsonx.LocalDate `json:"day"`
	P50Millis *int            `json:"p50Millis"`
	P95Millis *int            `json:"p95Millis"`
}

// RouteStats is one route group over the period: its answers, the 4xx and 5xx among them, and its response time.
type RouteStats struct {
	Group     string `json:"group"`
	Requests  int64  `json:"requests"`
	Errors4xx int64  `json:"errors4xx"`
	Errors5xx int64  `json:"errors5xx"`
	P50Millis *int   `json:"p50Millis"`
	P95Millis *int   `json:"p95Millis"`
}

// HTTPStats is the HTTP answers of a period: Requests and Errors5xx per day, the response time per day (Latency)
// and the whole period per route group (Routes, by requests descending, then by group). The daily lists are
// oldest first and hold only days with a count; the caller zero-fills. No list is nil.
type HTTPStats struct {
	Requests  []stats.DayCount `json:"requests"`
	Errors5xx []stats.DayCount `json:"errors5xx"`
	Latency   []DayLatency     `json:"latency"`
	Routes    []RouteStats     `json:"routes"`
}

// HTTPStatistics reads the HTTP figures of a statistics period from the metrics http and http_ms.
type HTTPStatistics struct {
	db     *db.DB
	reader *DailyCounterReader
}

// NewHTTPStatistics is the statistics over database.
func NewHTTPStatistics(database *db.DB) *HTTPStatistics {
	return &HTTPStatistics{db: database, reader: NewDailyCounterReader(database)}
}

const (
	clientErrorClass = "4xx"
	serverErrorClass = "5xx"
)

// Stats is the figures of period: four sums of stats_daily in one read-only transaction (the transaction of ctx
// when it has one).
func (s *HTTPStatistics) Stats(ctx context.Context, period stats.Period) (HTTPStats, error) {
	var statusByDay, latencyByDay map[jsonx.LocalDate]map[string]int64
	var statusByRoute, latencyByRoute map[string]map[string]int64
	err := s.db.InReadTx(ctx, func(ctx context.Context) (err error) {
		if statusByDay, err = s.reader.ByDayAndDim2(ctx, HTTP, period); err != nil {
			return err
		}
		if latencyByDay, err = s.reader.ByDayAndDim2(ctx, HTTPMillis, period); err != nil {
			return err
		}
		if statusByRoute, err = s.reader.ByDim1AndDim2(ctx, HTTP, period); err != nil {
			return err
		}
		latencyByRoute, err = s.reader.ByDim1AndDim2(ctx, HTTPMillis, period)
		return err
	})
	if err != nil {
		return HTTPStats{}, err
	}

	out := HTTPStats{Requests: []stats.DayCount{}, Errors5xx: []stats.DayCount{}, Latency: []DayLatency{}, Routes: []RouteStats{}}
	for _, day := range SortedDays(statusByDay) {
		classes := statusByDay[day]
		out.Requests = append(out.Requests, stats.DayCount{Day: day, Count: sum(classes)})
		if errors, counted := classes[serverErrorClass]; counted {
			out.Errors5xx = append(out.Errors5xx, stats.DayCount{Day: day, Count: errors})
		}
	}
	for _, day := range SortedDays(latencyByDay) {
		buckets := latencyByDay[day]
		out.Latency = append(out.Latency, DayLatency{Day: day, P50Millis: latencyOrNil(buckets, Median), P95Millis: latencyOrNil(buckets, P95)})
	}
	groups := map[string]struct{}{}
	for group := range statusByRoute {
		groups[group] = struct{}{}
	}
	for group := range latencyByRoute {
		groups[group] = struct{}{}
	}
	for group := range groups {
		classes, buckets := statusByRoute[group], latencyByRoute[group]
		out.Routes = append(out.Routes, RouteStats{
			Group:     group,
			Requests:  sum(classes),
			Errors4xx: classes[clientErrorClass],
			Errors5xx: classes[serverErrorClass],
			P50Millis: latencyOrNil(buckets, Median),
			P95Millis: latencyOrNil(buckets, P95),
		})
	}
	slices.SortFunc(out.Routes, func(a, b RouteStats) int {
		return cmp.Or(cmp.Compare(b.Requests, a.Requests), cmp.Compare(a.Group, b.Group))
	})
	return out, nil
}

func sum(counts map[string]int64) int64 {
	var total int64
	for _, count := range counts {
		total += count
	}
	return total
}
