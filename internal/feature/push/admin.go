package push

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// pushOutcomes are every ports.PushOutcome, each a key of PushTypeStats.Outcomes.
var pushOutcomes = []ports.PushOutcome{ports.PushOutcomeSent, ports.PushOutcomeFailed, ports.PushOutcomeTokenGone,
	ports.PushOutcomeNoDevice}

// Stats implements ports.PushAdmin: the push figures of a period from the counters send keeps
// (docs/contracts/server-statistics.md). A label that is no PushOutcome is left out.
func (s *Service) Stats(ctx context.Context, period stats.Period) (ports.PushStats, error) {
	var out ports.PushStats
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		byDay, err := s.reader.ByDayAndDim2(ctx, Metric, period)
		if err != nil {
			return err
		}
		byType, err := s.reader.ByDim1AndDim2(ctx, Metric, period)
		if err != nil {
			return err
		}
		out = ports.PushStats{
			Sent:      series(byDay, ports.PushOutcomeSent),
			Failed:    series(byDay, ports.PushOutcomeFailed),
			TokenGone: series(byDay, ports.PushOutcomeTokenGone),
			Types:     []ports.PushTypeStats{},
		}
		for typ, counts := range byType {
			outcomes := make(map[ports.PushOutcome]int64, len(pushOutcomes))
			for _, o := range pushOutcomes {
				outcomes[o] = counts[string(o)]
			}
			out.Types = append(out.Types, ports.PushTypeStats{Type: typ, Outcomes: outcomes})
		}
		slices.SortFunc(out.Types, func(a, b ports.PushTypeStats) int {
			return cmp.Or(cmp.Compare(total(b), total(a)), cmp.Compare(a.Type, b.Type))
		})
		return nil
	})
	return out, err
}

func series(byDay map[jsonx.LocalDate]map[string]int64, outcome ports.PushOutcome) []stats.DayCount {
	out := []stats.DayCount{}
	for _, day := range metrics.SortedDays(byDay) {
		if n, ok := byDay[day][string(outcome)]; ok {
			out = append(out, stats.DayCount{Day: day, Count: n})
		}
	}
	return out
}

func total(t ports.PushTypeStats) int64 {
	var sum int64
	for _, n := range t.Outcomes {
		sum += n
	}
	return sum
}

// CountActiveByClientBuild implements ports.PushAdmin.
func (s *Service) CountActiveByClientBuild(ctx context.Context, since time.Time) ([]ports.ClientBuildCount, error) {
	return read(ctx, s, func(ctx context.Context) ([]ports.ClientBuildCount, error) {
		return s.store.countActiveByClientBuild(ctx, since)
	})
}

// CountByLastLoginSince implements ports.PushAdmin.
func (s *Service) CountByLastLoginSince(ctx context.Context, since time.Time) (int64, error) {
	return read(ctx, s, func(ctx context.Context) (int64, error) { return s.store.countLastLoginSince(ctx, since) })
}

// CountByPlatform implements ports.PushAdmin.
func (s *Service) CountByPlatform(ctx context.Context) ([]ports.LabelCount, error) {
	return read(ctx, s, s.store.countByPlatform)
}

// CountLastLoginPerDay implements ports.PushAdmin.
func (s *Service) CountLastLoginPerDay(ctx context.Context, from time.Time, zone string) ([]ports.LabelCount, error) {
	return read(ctx, s, func(ctx context.Context) ([]ports.LabelCount, error) {
		return s.store.countLastLoginPerDay(ctx, from, zone)
	})
}

// AdminDevices implements ports.PushAdmin: the user's devices, the latest registration first.
func (s *Service) AdminDevices(ctx context.Context, userID uuid.UUID) ([]wire.AdminDevice, error) {
	return read(ctx, s, func(ctx context.Context) ([]wire.AdminDevice, error) { return s.store.adminDevices(ctx, userID) })
}

func read[T any](ctx context.Context, s *Service, fn func(ctx context.Context) (T, error)) (T, error) {
	var out T
	err := s.db.InReadTx(ctx, func(ctx context.Context) (err error) {
		out, err = fn(ctx)
		return err
	})
	return out, err
}
