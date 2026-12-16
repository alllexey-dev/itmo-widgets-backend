package credentials

import (
	"cmp"
	"context"
	"slices"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var failureKinds = []wire.MyItmoFailureKind{
	wire.MyItmoFailureKindAuth, wire.MyItmoFailureKindHttp, wire.MyItmoFailureKindNetwork, wire.MyItmoFailureKindMapping,
}

// statistics is the My ITMO figures of a period from the gateway's counters (Kotlin MyItmoStatistics): a call counts
// whatever its result, a failure is a result naming a failure kind.
type statistics struct {
	reader *metrics.DailyCounterReader
}

func failuresOf(results map[string]int64) map[wire.MyItmoFailureKind]int64 {
	out := make(map[wire.MyItmoFailureKind]int64, len(failureKinds))
	for _, kind := range failureKinds {
		out[kind] = results[string(kind)]
	}
	return out
}

func total[K comparable](values map[K]int64) int64 {
	var sum int64
	for _, v := range values {
		sum += v
	}
	return sum
}

// stats reads in the caller's read-only transaction.
func (s statistics) stats(ctx context.Context, period stats.Period) (ports.MyItmoStats, error) {
	byDay, err := s.reader.ByDayAndDim2(ctx, myItmoMetric, period)
	if err != nil {
		return ports.MyItmoStats{}, err
	}
	out := ports.MyItmoStats{Calls: []stats.DayCount{}, Failures: []stats.DayCount{}, Operations: []ports.MyItmoOperationStats{}}
	for _, day := range metrics.SortedDays(byDay) {
		results := byDay[day]
		out.Calls = append(out.Calls, stats.DayCount{Day: day, Count: total(results)})
		if failed := total(failuresOf(results)); failed > 0 {
			out.Failures = append(out.Failures, stats.DayCount{Day: day, Count: failed})
		}
	}
	byOperation, err := s.reader.ByDim1AndDim2(ctx, myItmoMetric, period)
	if err != nil {
		return ports.MyItmoStats{}, err
	}
	for operation, results := range byOperation {
		out.Operations = append(out.Operations, ports.MyItmoOperationStats{
			Operation: operation, Calls: total(results), Failures: failuresOf(results),
		})
	}
	slices.SortFunc(out.Operations, func(a, b ports.MyItmoOperationStats) int {
		return cmp.Or(cmp.Compare(b.Calls, a.Calls), cmp.Compare(a.Operation, b.Operation))
	})
	return out, nil
}
