package adminstats

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// moderation is the reviews and moderation tab: the review, link vote and moderation figures in one answer (Kotlin
// AdminModerationStatsService).
func (s *service) moderation(ctx context.Context, adminID uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminModerationStats, error) {
	var out wire.AdminModerationStats
	err := s.readTx(ctx, func(ctx context.Context) error {
		period, err := s.adminPeriod(ctx, adminID, from, to)
		if err != nil {
			return err
		}
		reviews, err := s.deps.Reviews.Stats(ctx, period)
		if err != nil {
			return err
		}
		linkVotes, err := s.deps.Links.VotesPerDay(ctx, period)
		if err != nil {
			return err
		}
		moderation, err := s.deps.Moderation.Stats(ctx, period)
		if err != nil {
			return err
		}
		// Each series has one row per day of the period, so the same index is the same day.
		n := len(period.Days())
		if len(reviews.Days) < n || len(linkVotes) < n || len(moderation.Days) < n {
			return errSeries
		}
		out = wire.AdminModerationStats{
			From: period.From(), To: period.To(), OwnReviews: reviews.OwnReviews,
			Days:      make([]wire.AdminModerationStatsDay, n),
			Cases:     make([]wire.AdminCaseStats, len(moderation.Cases)),
			Decisions: make([]wire.AdminDecisionStats, len(moderation.Decisions)),
			Reports:   make([]wire.AdminReportStats, len(moderation.Reports)),
		}
		for i := range n {
			review, cases := reviews.Days[i], moderation.Days[i]
			out.Days[i] = wire.AdminModerationStatsDay{
				Date: review.Day, NewReviews: review.NewReviews, ReviewVotes: review.ReviewVotes,
				ExternalReviewVotes: review.ExternalReviewVotes, LinkVotes: linkVotes[i].Count,
				CasesOpened: cases.CasesOpened, CasesResolved: cases.CasesResolved, CasesWithdrawn: cases.CasesWithdrawn,
				Backlog: cases.Backlog, Reports: cases.Reports,
			}
		}
		for i, c := range moderation.Cases {
			out.Cases[i] = wire.AdminCaseStats{
				TargetType: c.TargetType, Reason: c.Reason, Opened: c.Opened, Resolved: c.Resolved, Withdrawn: c.Withdrawn,
				MedianSecondsToDecision: c.MedianSecondsToDecision, MaxSecondsToDecision: c.MaxSecondsToDecision,
			}
		}
		for i, d := range moderation.Decisions {
			out.Decisions[i] = wire.AdminDecisionStats{TargetType: d.TargetType, Action: d.Action, Actor: d.Actor, Count: d.Count}
		}
		for i, r := range moderation.Reports {
			out.Reports[i] = wire.AdminReportStats{TargetType: r.TargetType, Reason: r.Reason, Total: r.Total, Dismissed: r.Dismissed}
		}
		return nil
	})
	return out, err
}
