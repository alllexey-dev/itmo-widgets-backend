package schedule

import (
	"cmp"
	"context"
	"fmt"
	"slices"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// The lessons in common of the year recap (ports.RecapSchedule). Temporary: goes with internal/feature/recap.

// Recap is what the year recap reads on the uploaded schedules.
func (m *Module) Recap() ports.RecapSchedule { return recap{m.svc} }

type recap struct{ s *service }

func (r recap) CommonLessons(ctx context.Context, viewer ports.User, from, to jsonx.LocalDate) ([]ports.FriendLessons, error) {
	friends, err := r.s.deps.Friends().Friends(ctx, viewer.ISU)
	if err != nil {
		return nil, err
	}
	visible, err := r.s.scheduleAudience(ctx, viewer, friends)
	if err != nil || len(visible) == 0 {
		return nil, err
	}
	isus := make([]int, len(visible))
	for i, f := range visible {
		isus[i] = f.ISU
	}
	counts, err := r.s.store.commonLessons(ctx, viewer.ISU, isus, from, to)
	if err != nil {
		return nil, err
	}
	var out []ports.FriendLessons
	for _, f := range visible {
		if n := counts[f.ISU]; n > 0 {
			out = append(out, ports.FriendLessons{Friend: f, Lessons: n})
		}
	}
	slices.SortStableFunc(out, func(a, b ports.FriendLessons) int { return cmp.Compare(b.Lessons, a.Lessons) })
	return out, nil
}

// commonLessons is how many lessons of from..to each of isus has in common with isu: a pair is one row per owner.
func (s store) commonLessons(ctx context.Context, isu int, isus []int, from, to jsonx.LocalDate) (map[int]int64, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT o.user_isu, COUNT(*) FROM schedule_lessons m
		JOIN schedule_lessons o ON o.pair_id = m.pair_id AND o.date = m.date
		WHERE m.user_isu = $1 AND m.date BETWEEN $2 AND $3 AND o.user_isu = ANY($4)
		GROUP BY o.user_isu`, isu, sqlDate(from), sqlDate(to), isus)
	if err != nil {
		return nil, fmt.Errorf("schedule: count common lessons: %w", err)
	}
	defer rows.Close()
	out := map[int]int64{}
	for rows.Next() {
		var other int
		var n int64
		if err := rows.Scan(&other, &n); err != nil {
			return nil, fmt.Errorf("schedule: count common lessons: %w", err)
		}
		out[other] = n
	}
	return out, rows.Err()
}
