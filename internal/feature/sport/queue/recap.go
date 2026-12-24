package queue

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// The places of the year recap (ports.RecapSport), over the entries the admin statistics count. Temporary: goes with
// internal/feature/recap.

// Recap is what the year recap reads on the queues.
func (m *Module) Recap() ports.RecapSport { return recap{m.s} }

type recap struct{ s *service }

func (r recap) SignUpsOf(ctx context.Context, userID uuid.UUID, period stats.Period) ([]ports.SectionSignUps, error) {
	args := period.NamedArgs()
	args["user"] = userID
	rows, err := r.s.db.Q(ctx).Query(ctx, entriesCTE+`
		SELECT section_name, COUNT(*) FILTER (WHERE kind = 'AUTO'), COUNT(*) FILTER (WHERE kind = 'FREE')
		FROM entries WHERE user_id = @user AND outcome = 'SATISFIED'
		GROUP BY section_name ORDER BY COUNT(*) DESC, section_name`, args)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ports.SectionSignUps])
}

func (r recap) SignUps(ctx context.Context, period stats.Period) (int64, error) {
	var n int64
	err := r.s.db.Q(ctx).QueryRow(ctx, entriesCTE+` SELECT COUNT(*) FROM entries WHERE outcome = 'SATISFIED'`,
		period.NamedArgs()).Scan(&n)
	return n, err
}
