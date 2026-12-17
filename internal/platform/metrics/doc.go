// Package metrics is the daily counters of Backend and the HTTP metrics built on them
// (docs/contracts/server-statistics.md, docs/go-rewrite/platform.md section 7).
//
// Writing. An owner declares its DailyMetric once and gets a DailyCounter from DailyCounters.Counter; a second
// declaration of the same name panics, so at startup. DailyCounter.Add counts in memory under the key
// (Europe/Moscow day at the moment of the call, metric, dim1, dim2) and never touches the database, never fails and
// never panics: a label outside the allowed pattern or a count below one is dropped with a warning that names the
// metric and not the value. Inside a transaction of ctx (internal/platform/db) the count is applied only once the
// transaction commits and is dropped on a rollback; without one it is applied at once.
//
// Flushing. DailyCounterFlusher.Flush moves the pending counts into stats_daily: one transaction of additive
// upserts, one per key (value = value + excluded.value), so several instances flushing into one database add up. A
// failed write puts the counts back for the next flush. The package starts no goroutine: the scheduler calls Flush
// every FlushPeriod, and the shutdown sequence calls it once more after the HTTP server and the jobs have stopped,
// with a context that the shutdown signal has not cancelled. A crash loses at most the counts of the last period.
//
// HTTP. HTTPRecorder counts every /api/ answer in the metric http (dim1 the route group, dim2 the status class)
// and times it into http_ms (dim2 a LatencyBucket label). Its Observe method is the httpx.Observer the outermost
// middleware calls. The route group is the first literal segment after /api/ of the matched route pattern, never of
// the raw path, so no ISU or id of a path is stored; "" (no route, or a method the path does not have) is "other".
// The parked long-poll GET /api/client/events waits by design: it is counted with ObserveUntimed and not timed.
//
// Reading. DailyCounterReader sums stats_daily for one metric over the days of a stats.Period; only what was
// counted comes back and the caller zero-fills. HTTPStatistics and LatencyMillis turn the http and http_ms sums into the figures
// of the admin statistics. Counts of the current period are still in memory and appear after the next flush.
package metrics
