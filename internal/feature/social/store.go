package social

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// store is the SQL of the friendships table: one row per unordered pair of users; the direction matters only while
// the request is pending.
type store struct {
	db *db.DB
}

// friendship is a friendships row with the ISUs of both users.
type friendship struct {
	ID           uuid.UUID
	RequesterID  uuid.UUID
	AddresseeID  uuid.UUID
	RequesterISU int
	AddresseeISU int
	Status       ports.FriendshipStatus
	CreatedAt    time.Time
	RespondedAt  *time.Time
}

// between is the row of the pair in either direction, nil when there is none.
func (s *store) between(ctx context.Context, first, second int) (*friendship, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT f.id, f.requester_id, f.addressee_id, r.isu, a.isu, f.status, f.created_at, f.responded_at
		FROM friendships f JOIN users r ON r.id = f.requester_id JOIN users a ON a.id = f.addressee_id
		WHERE (r.isu = $1 AND a.isu = $2) OR (r.isu = $2 AND a.isu = $1)`, first, second)
	if err != nil {
		return nil, err
	}
	f, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[friendship])
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &f, nil
}

func (s *store) insert(ctx context.Context, requesterID, addresseeID uuid.UUID, createdAt time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `
		INSERT INTO friendships (id, requester_id, addressee_id, status, created_at) VALUES ($1, $2, $3, 'PENDING', $4)`,
		uuid.New(), requesterID, addresseeID, createdAt)
	return err
}

func (s *store) accept(ctx context.Context, id uuid.UUID, respondedAt time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE friendships SET status = 'ACCEPTED', responded_at = $2 WHERE id = $1`, id, respondedAt)
	return err
}

func (s *store) delete(ctx context.Context, id uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM friendships WHERE id = $1`, id)
	return err
}

func (s *store) isus(ctx context.Context, sql string, isu int) ([]int, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, isu)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int])
}

// friends are the ISUs of isu's accepted friends, most recently accepted first.
func (s *store) friends(ctx context.Context, isu int) ([]int, error) {
	return s.isus(ctx, `
		SELECT CASE WHEN r.isu = $1 THEN a.isu ELSE r.isu END
		FROM friendships f JOIN users r ON r.id = f.requester_id JOIN users a ON a.id = f.addressee_id
		WHERE f.status = 'ACCEPTED' AND (r.isu = $1 OR a.isu = $1)
		ORDER BY f.responded_at DESC, f.id`, isu)
}

// incoming are the ISUs that asked isu, newest first.
func (s *store) incoming(ctx context.Context, isu int) ([]int, error) {
	return s.isus(ctx, `
		SELECT r.isu
		FROM friendships f JOIN users r ON r.id = f.requester_id JOIN users a ON a.id = f.addressee_id
		WHERE f.status = 'PENDING' AND a.isu = $1
		ORDER BY f.created_at DESC, f.id`, isu)
}

// outgoing are the ISUs isu asked, newest first.
func (s *store) outgoing(ctx context.Context, isu int) ([]int, error) {
	return s.isus(ctx, `
		SELECT a.isu
		FROM friendships f JOIN users r ON r.id = f.requester_id JOIN users a ON a.id = f.addressee_id
		WHERE f.status = 'PENDING' AND r.isu = $1
		ORDER BY f.created_at DESC, f.id`, isu)
}
