package users

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// The figures of the year recap (ports.RecapUsers). Temporary: goes with internal/feature/recap.

var _ ports.RecapUsers = (*Statistics)(nil)

// AccountNumber counts the accounts registered before userID's, itself included; the id settles equal instants.
func (s *Statistics) AccountNumber(ctx context.Context, userID uuid.UUID) (int64, error) {
	return s.count(ctx, `SELECT COUNT(*) FROM users u JOIN users me ON me.id = $1
		WHERE `+account+` AND (u.created_at, u.id) <= (me.created_at, me.id)`, userID)
}

// FacultyAccounts takes the current group as Groups does: the highest course, then the group name.
func (s *Statistics) FacultyAccounts(ctx context.Context, userID uuid.UUID) (*int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `
		WITH current_group AS (
			SELECT DISTINCT ON (ug.user_id) ug.user_id, g.faculty_id
			FROM user_study_groups ug JOIN study_groups g ON g.id = ug.group_id
			ORDER BY ug.user_id, g.course DESC, g.name
		)
		SELECT COUNT(*) FROM current_group mine
		JOIN current_group c ON c.faculty_id = mine.faculty_id JOIN users u ON u.id = c.user_id
		WHERE mine.user_id = $1 AND `+account+`
		GROUP BY mine.faculty_id`, userID).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &n, nil
}
