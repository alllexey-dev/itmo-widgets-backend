package reviews

import (
	"context"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Aggregates over own teacher reviews and the votes on own reviews and on Reviews copies. Every query returns counts;
// a daily series has no row for a day without any. The caller holds the read-only transaction.

func perDay(table string) string {
	return `SELECT CAST(created_at AT TIME ZONE @zone AS date) AS day, COUNT(*) AS count FROM ` + table + `
		WHERE created_at >= @start AND created_at < @end
		GROUP BY 1`
}

const reviewUsageSQL = `SELECT author_id AS user_id, COUNT(*) AS events FROM teacher_reviews
	WHERE created_at >= @start AND created_at < @end GROUP BY author_id`

const voteUsageSQL = `SELECT user_id, COUNT(*) AS events FROM (
		SELECT user_id FROM teacher_review_votes WHERE created_at >= @start AND created_at < @end
		UNION ALL
		SELECT user_id FROM external_teacher_review_votes WHERE created_at >= @start AND created_at < @end
	) votes
	GROUP BY user_id`

// admin is what admin reads on own reviews.
type admin struct{ s *service }

var _ ports.ReviewsAdmin = admin{}

// Stats are the review figures of the period: own reviews created, and votes on own reviews and on Reviews copies first
// cast, per Moscow day; OwnReviews is every own review now, hidden ones included.
func (a admin) Stats(ctx context.Context, period stats.Period) (ports.ReviewStats, error) {
	q := a.s.db.Q(ctx)
	series := make([][]stats.DayCount, 3)
	for i, table := range []string{"teacher_reviews", "teacher_review_votes", "external_teacher_review_votes"} {
		counts, err := stats.QueryDays(ctx, q, perDay(table), period)
		if err != nil {
			return ports.ReviewStats{}, err
		}
		if series[i], err = period.ZeroFilled(counts); err != nil {
			return ports.ReviewStats{}, err
		}
	}
	var own int64
	if err := q.QueryRow(ctx, `SELECT COUNT(*) FROM teacher_reviews`).Scan(&own); err != nil {
		return ports.ReviewStats{}, err
	}
	days := make([]ports.ReviewStatsDay, len(series[0]))
	for i, d := range series[0] {
		days[i] = ports.ReviewStatsDay{Day: d.Day, NewReviews: d.Count, ReviewVotes: series[1][i].Count,
			ExternalReviewVotes: series[2][i].Count}
	}
	return ports.ReviewStats{OwnReviews: own, Days: days}, nil
}

func (a admin) CountByVerification(ctx context.Context, verification wire.ReviewVerification) (int64, error) {
	return a.s.store.countByVerification(ctx, verification)
}

// reviewUsage is REVIEWS: own teacher reviews created in the period and their authors.
type reviewUsage struct {
	stats.OwnActions
	s *service
}

func (reviewUsage) Feature() string { return "REVIEWS" }

func (u reviewUsage) Usage(ctx context.Context, period stats.Period) (stats.FeatureUsage, error) {
	return stats.QueryUsage(ctx, u.s.db.Q(ctx), reviewUsageSQL, period)
}

// voteUsage is REVIEW_VOTES: votes cast on own reviews and on Reviews copies that still stand.
type voteUsage struct {
	stats.OwnActions
	s *service
}

func (voteUsage) Feature() string { return "REVIEW_VOTES" }

func (u voteUsage) Usage(ctx context.Context, period stats.Period) (stats.FeatureUsage, error) {
	return stats.QueryUsage(ctx, u.s.db.Q(ctx), voteUsageSQL, period)
}
