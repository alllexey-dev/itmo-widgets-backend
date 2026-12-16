package adminstats

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
)

// service is the api over the ports: the Kotlin AdminAuditPageService, AdminDashboardService and the five
// Admin*StatsService classes.
type service struct {
	deps   Deps
	audits auditStore
}

// readTx runs fn in one read-only transaction, the @Transactional(readOnly = true) of the Kotlin services.
func (s *service) readTx(ctx context.Context, fn func(ctx context.Context) error) error {
	if s.deps.DB == nil {
		return fn(ctx)
	}
	return s.deps.DB.InReadTx(ctx, fn)
}

// adminPeriod checks the role and then resolves the period, in the transaction of ctx: a moderator is refused
// before an invalid period is reported (AdminAccess.requireAdmin, then StatsPeriod.requested).
func (s *service) adminPeriod(ctx context.Context, adminID uuid.UUID, from, to *jsonx.LocalDate) (stats.Period, error) {
	if err := s.deps.Roles.RequireAdmin(ctx, adminID); err != nil {
		return stats.Period{}, err
	}
	return stats.Requested(from, to, s.deps.Clock)
}

// errSeries is a daily series of a provider that does not have one row per day of the period: a provider bug,
// answered 500 as the Kotlin index error was.
var errSeries = errors.New("adminstats: a daily series does not have one row per day of the period")
