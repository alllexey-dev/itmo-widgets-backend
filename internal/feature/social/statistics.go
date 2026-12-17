package social

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// Statistics is what admin reads on friendships (ports.SocialAdmin): aggregate queries in the caller's read-only
// transaction, no rows loaded. A daily series has no row for a day without any.
type Statistics struct {
	db *db.DB
}

// Stats is the figures of a period: requests sent and friendships accepted that still stand, per Europe/Moscow day,
// and the users with a friend now.
func (s *Statistics) Stats(ctx context.Context, period stats.Period) (ports.SocialStats, error) {
	q := s.db.Q(ctx)
	requests, err := stats.QueryDays(ctx, q, `
		SELECT CAST(created_at AT TIME ZONE @zone AS date) AS day, COUNT(*) AS count FROM friendships
		WHERE created_at >= @start AND created_at < @end
		GROUP BY 1`, period)
	if err != nil {
		return ports.SocialStats{}, err
	}
	// Only an accepted row has responded_at.
	accepts, err := stats.QueryDays(ctx, q, `
		SELECT CAST(responded_at AT TIME ZONE @zone AS date) AS day, COUNT(*) AS count FROM friendships
		WHERE responded_at >= @start AND responded_at < @end
		GROUP BY 1`, period)
	if err != nil {
		return ports.SocialStats{}, err
	}
	var users int64
	if err := q.QueryRow(ctx, `
		SELECT COUNT(*) FROM (
			SELECT requester_id FROM friendships WHERE status = 'ACCEPTED'
			UNION
			SELECT addressee_id FROM friendships WHERE status = 'ACCEPTED'
		) befriended`).Scan(&users); err != nil {
		return ports.SocialStats{}, err
	}
	requests, err = period.ZeroFilled(requests)
	if err != nil {
		return ports.SocialStats{}, err
	}
	accepts, err = period.ZeroFilled(accepts)
	if err != nil {
		return ports.SocialStats{}, err
	}
	days := make([]ports.FriendshipStatsDay, len(requests))
	for i, d := range requests {
		days[i] = ports.FriendshipStatsDay{Day: d.Day, Requests: d.Count, Accepts: accepts[i].Count}
	}
	return ports.SocialStats{UsersWithFriends: users, Days: days}, nil
}

func (s *Statistics) CountByStatus(ctx context.Context, status ports.FriendshipStatus) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT COUNT(*) FROM friendships WHERE status = $1`, string(status)).Scan(&n)
	return n, err
}

// CountFriendsOf is the accepted friendships of a user on either side.
func (s *Statistics) CountFriendsOf(ctx context.Context, userID uuid.UUID) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `
		SELECT COUNT(*) FROM friendships WHERE status = 'ACCEPTED' AND (requester_id = $1 OR addressee_id = $1)`,
		userID).Scan(&n)
	return n, err
}

// GraphRows is every row with the ISUs of both users, in a stable order.
func (s *Statistics) GraphRows(ctx context.Context) ([]ports.GraphLinkRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT r.isu, a.isu, f.status
		FROM friendships f JOIN users r ON r.id = f.requester_id JOIN users a ON a.id = f.addressee_id
		ORDER BY r.isu, a.isu`)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[ports.GraphLinkRow])
}

// FriendUsage is FRIENDS, the friendship row of the feature-use statistics: friend requests sent in the period,
// counted for their requester, and the requester and the addressee of every request sent or accepted in it.
type FriendUsage struct {
	stats.OwnActions
	db *db.DB
}

func (FriendUsage) Feature() string { return "FRIENDS" }

func (u FriendUsage) Usage(ctx context.Context, period stats.Period) (stats.FeatureUsage, error) {
	return stats.QueryUsage(ctx, u.db.Q(ctx), `
		WITH touched AS (
			SELECT requester_id, addressee_id, created_at >= @start AND created_at < @end AS sent FROM friendships
			WHERE (created_at >= @start AND created_at < @end) OR (responded_at >= @start AND responded_at < @end)
		)
		SELECT user_id, SUM(sent) AS events FROM (
			SELECT requester_id AS user_id, CASE WHEN sent THEN 1 ELSE 0 END AS sent FROM touched
			UNION ALL
			SELECT addressee_id, 0 FROM touched
		) sides
		GROUP BY user_id`, period)
}
