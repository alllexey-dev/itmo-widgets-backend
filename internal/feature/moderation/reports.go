package moderation

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// report records reporterID's report on the target and opens a REPORTS case once enough distinct users reported it;
// the target's active reports, oldest first (Kotlin ModerationReportService.report). The order of the checks is the
// contract's.
func (s *service) report(ctx context.Context, reporterID uuid.UUID, targetType wire.ModerationTargetType,
	targetID uuid.UUID, request wire.ModerationReportRequest) ([]wire.ModerationReport, error) {
	var out []wire.ModerationReport
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if targetType == wire.ModerationTargetTypeTeacherReview && !isReviewReason(request.Reason) {
			return apierr.InvalidRequestDataf("Unsupported report reason")
		}
		if err := s.require(ctx, reporterID, wire.RestrictionCapabilityReport); err != nil {
			return err
		}
		if err := s.store.lockType(ctx, targetType); err != nil {
			return err
		}
		if request.Comment != nil && textLength(*request.Comment) > maxText {
			return apierr.InvalidRequestDataf("Report comment is too long")
		}
		// Serializes a reporter's quota across different targets, not only duplicate reports.
		ok, err := s.locker.LockByID(ctx, reporterID)
		if err != nil {
			return err
		}
		if !ok {
			return apierr.NotFoundf("User not found")
		}
		now := s.clock.Now()
		policy, err := s.policy(ctx, targetType)
		if err != nil {
			return err
		}
		recent, err := s.store.countReportsSince(ctx, reporterID, now.Add(-day))
		if err != nil {
			return err
		}
		if recent >= int64(policy.DailyReportLimit) {
			return apierr.BusinessRulef("Daily report limit reached")
		}
		target, err := s.targets.forType(targetType)
		if err != nil {
			return err
		}
		reportable, err := target.IsReportable(ctx, targetID, reporterID)
		if err != nil {
			return err
		}
		if !reportable {
			return apierr.BusinessRulef("Target cannot be reported")
		}
		reported, err := s.store.hasReported(ctx, targetType, targetID, reporterID)
		if err != nil {
			return err
		}
		if reported {
			return apierr.BusinessRulef("Already reported")
		}
		if err := s.store.insertReport(ctx, reportRow{
			ID: uuid.New(), TargetType: targetType, TargetID: targetID, ReporterID: reporterID, Reason: request.Reason,
			Comment: trimmedOrNil(request.Comment), CreatedAt: now,
		}); err != nil {
			return err
		}
		reporters, err := s.store.countActiveDistinctReporters(ctx, targetType, targetID)
		if err != nil {
			return err
		}
		if reporters >= int64(policy.ReportThreshold) {
			if _, err := s.openCase(ctx, targetType, targetID, wire.ModerationCaseReasonReports); err != nil {
				return err
			}
		}
		out, err = s.store.activeReports(ctx, targetType, targetID)
		return err
	})
	return out, err
}

// reportsPort is ports.Reports.
type reportsPort struct{ s *service }

func (p reportsPort) Report(ctx context.Context, reporterID uuid.UUID, targetType wire.ModerationTargetType,
	targetID uuid.UUID, request wire.ModerationReportRequest) ([]wire.ModerationReport, error) {
	return p.s.report(ctx, reporterID, targetType, targetID, request)
}

func (p reportsPort) DismissAll(ctx context.Context, decision ports.ModerationDecision) error {
	return p.s.store.dismissReports(ctx, decision, p.s.clock.Now())
}

func (p reportsPort) RestoreDismissedBy(ctx context.Context, decision ports.ModerationDecision) error {
	return p.s.store.restoreDismissedBy(ctx, decision.ID)
}

func (p reportsPort) DeleteAllFor(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID) error {
	return p.s.store.deleteReports(ctx, targetType, targetID)
}

func (p reportsPort) ActiveFor(ctx context.Context, targetType wire.ModerationTargetType,
	targetID uuid.UUID) ([]wire.ModerationReport, error) {
	return p.s.store.activeReports(ctx, targetType, targetID)
}

func (p reportsPort) DismissedCountOf(ctx context.Context, reporterID uuid.UUID) (int64, error) {
	return p.s.store.countDismissedReports(ctx, reporterID)
}

func (p reportsPort) HasReported(ctx context.Context, targetType wire.ModerationTargetType,
	targetID, reporterID uuid.UUID) (bool, error) {
	return p.s.store.hasReported(ctx, targetType, targetID, reporterID)
}

func (p reportsPort) ReportedTargetIDs(ctx context.Context, targetType wire.ModerationTargetType,
	targetIDs []uuid.UUID, reporterID uuid.UUID) ([]uuid.UUID, error) {
	if len(targetIDs) == 0 {
		return []uuid.UUID{}, nil
	}
	return p.s.store.reportedTargetIDs(ctx, targetType, targetIDs, reporterID)
}
