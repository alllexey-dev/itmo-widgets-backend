package ops

import (
	"context"
	"fmt"
	"strings"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/admin/page"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The reviews page (Kotlin AdminReviewsService and AdminAiSummariesService): the Reviews sync and its manual start,
// the ISU check counters of own reviews, and the AI summaries with their run, visibility and regeneration. Admin only.
// Teacher names come from TeacherNames outside transactions; changes are audited in the transaction that makes them.

// summaryDisabled is the refusal of a regeneration while AI summaries are off (Kotlin TeacherSummaryService.DISABLED).
const summaryDisabled = "AI summaries are disabled"

// reviewsSync is the sync state and the stored review counts.
func (s *service) reviewsSync(ctx context.Context, adminID uuid.UUID) (wire.AdminReviewsSync, error) {
	var out wire.AdminReviewsSync
	err := s.readOnly(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		state, err := s.ReviewsSync.State(ctx)
		if err != nil {
			return err
		}
		counts, err := s.ReviewsSync.Counts(ctx)
		if err != nil {
			return err
		}
		out = wire.AdminReviewsSync{
			Enabled: s.ReviewsSyncEnabled, Running: state.RunningSince != nil, RunningSince: jsonx.InstantPtr(state.RunningSince),
			LastCheckedAt: jsonx.InstantPtr(state.LastCheckedAt), LastChangedAt: jsonx.InstantPtr(state.LastChangedAt),
			LastSuccessAt: jsonx.InstantPtr(state.LastSuccessAt), LastOutcome: state.LastOutcome, LastError: state.LastError,
			LastAdded: state.LastAdded, LastUpdated: state.LastUpdated, LastRemoved: state.LastRemoved,
			UpstreamTeachers: state.TeachersTotal, UpstreamReviews: state.ReviewsTotal,
			ReviewsTotal: counts.Total, ReviewsActive: counts.Active, ReviewsRemoved: counts.Removed,
			TeachersActive: counts.ActiveTeachers,
		}
		return nil
	})
	return out, err
}

// startReviewsSync starts a run in the background and answers the state with the lease already taken.
func (s *service) startReviewsSync(ctx context.Context, adminID uuid.UUID) (wire.AdminReviewsSync, error) {
	if err := s.requireAdmin(ctx, adminID); err != nil {
		return wire.AdminReviewsSync{}, err
	}
	if err := s.ReviewsSync.StartManual(ctx, adminID); err != nil {
		return wire.AdminReviewsSync{}, err
	}
	return s.reviewsSync(ctx, adminID)
}

// reviewVerification is own reviews by the state of their ISU check.
func (s *service) reviewVerification(ctx context.Context, adminID uuid.UUID) (wire.AdminReviewVerification, error) {
	var out wire.AdminReviewVerification
	err := s.readOnly(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		var err error
		for _, c := range []struct {
			state wire.ReviewVerification
			into  *int64
		}{
			{wire.ReviewVerificationPending, &out.Pending},
			{wire.ReviewVerificationVerified, &out.Verified},
			{wire.ReviewVerificationUnverified, &out.Unverified},
		} {
			if *c.into, err = s.Reviews.CountByVerification(ctx, c.state); err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

// aiSummaries is the run state, the summaries by status and the requests of today's budget day.
func (s *service) aiSummaries(ctx context.Context, adminID uuid.UUID) (wire.AdminAiSummaries, error) {
	var out wire.AdminAiSummaries
	err := s.readOnly(ctx, func(ctx context.Context) error {
		if err := s.requireAdmin(ctx, adminID); err != nil {
			return err
		}
		state, err := s.Summaries.State(ctx)
		if err != nil {
			return err
		}
		counts, err := s.Summaries.CountByStatus(ctx)
		if err != nil {
			return err
		}
		provider := s.Summaries.Provider()
		// A provider without a key of its own has nothing to replace or to expire.
		keyStatus := wire.ServiceCredentialStatusOk
		if provider.Key != "" {
			key, err := s.Credentials.State(ctx, provider.Key)
			if err != nil {
				return err
			}
			keyStatus = key.Status
		}
		byStatus := map[string]int64{}
		for _, c := range counts {
			byStatus[c.Label] = c.Total
		}
		today := jsonx.DateOf(s.Clock.Now().In(s.budgetZone))
		used := 0
		if state.BudgetDay != nil && *state.BudgetDay == today {
			used = state.BudgetUsed
		}
		var model *string
		if strings.TrimSpace(provider.Model) != "" {
			model = ptr(provider.Model)
		}
		out = wire.AdminAiSummaries{
			Enabled: s.AISummary.Enabled, Running: state.RunningSince != nil, RunningSince: jsonx.InstantPtr(state.RunningSince),
			Model: model, KeyStatus: keyStatus, LastStartedAt: jsonx.InstantPtr(state.LastStartedAt),
			LastFinishedAt: jsonx.InstantPtr(state.LastFinishedAt), LastTrigger: state.LastTrigger,
			LastOutcome: state.LastOutcome, LastError: state.LastError, LastGenerated: state.LastGenerated,
			LastFailed: state.LastFailed, LastRequests: state.LastRequests,
			Ready: byStatus[string(wire.AdminSummaryStatusReady)], Pending: byStatus[string(wire.AdminSummaryStatusPending)],
			Failed: byStatus[string(wire.AdminSummaryStatusFailed)], Hidden: byStatus[string(wire.AdminSummaryStatusHidden)],
			BudgetDay: today, BudgetUsed: used, DailyBudget: s.AISummary.DailyBudget,
		}
		return nil
	})
	return out, err
}

// startAiSummaries is "Пересчитать всё": it starts a run in the background and answers the state with the lease
// already taken.
func (s *service) startAiSummaries(ctx context.Context, adminID uuid.UUID) (wire.AdminAiSummaries, error) {
	if err := s.requireAdmin(ctx, adminID); err != nil {
		return wire.AdminAiSummaries{}, err
	}
	if err := s.Summaries.StartManual(ctx, adminID); err != nil {
		return wire.AdminAiSummaries{}, err
	}
	return s.aiSummaries(ctx, adminID)
}

// summaryTeachers is a page of summaries, most reviewed first; not in a transaction, so names missing from the copies
// are asked outside one.
func (s *service) summaryTeachers(ctx context.Context, adminID uuid.UUID, status *wire.AdminSummaryStatus, pageNo,
	size int) (wire.AdminPage[wire.AdminTeacherSummary], error) {
	if err := s.requireAdmin(ctx, adminID); err != nil {
		return wire.AdminPage[wire.AdminTeacherSummary]{}, err
	}
	req, err := page.Of(pageNo, size)
	if err != nil {
		return wire.AdminPage[wire.AdminTeacherSummary]{}, err
	}
	var name *string
	if status != nil {
		name = ptr(string(*status))
	}
	rows, total, err := s.Summaries.Page(ctx, name, req.Page, req.Size)
	if err != nil {
		return wire.AdminPage[wire.AdminTeacherSummary]{}, err
	}
	items, err := s.summaryViews(ctx, rows)
	if err != nil {
		return wire.AdminPage[wire.AdminTeacherSummary]{}, err
	}
	return page.Result(req, items, total), nil
}

// setSummaryHidden hides or shows a summary; an unchanged request writes nothing.
func (s *service) setSummaryHidden(ctx context.Context, adminID uuid.UUID, isu int, hidden bool) (wire.AdminTeacherSummary, error) {
	if err := s.requireAdmin(ctx, adminID); err != nil {
		return wire.AdminTeacherSummary{}, err
	}
	err := s.DB.InTx(ctx, func(ctx context.Context) error {
		row, err := s.findSummary(ctx, isu)
		if err != nil {
			return err
		}
		if (row.HiddenAt != nil) == hidden {
			return nil
		}
		now := s.Clock.Now()
		var at = &now
		var by = &adminID
		action := audit.AISummaryHidden
		if !hidden {
			at, by, action = nil, nil, audit.AISummaryShown
		}
		if _, err := s.Summaries.SetHidden(ctx, isu, at, by, now); err != nil {
			return err
		}
		return s.record(ctx, adminID, action, teacherTarget(isu), nil)
	})
	if err != nil {
		return wire.AdminTeacherSummary{}, err
	}
	return s.summaryView(ctx, isu)
}

// regenerateSummary puts the teacher first in the queue with fresh attempts, then starts a run unless one is going.
func (s *service) regenerateSummary(ctx context.Context, adminID uuid.UUID, isu int) (wire.AdminTeacherSummary, error) {
	if err := s.requireAdmin(ctx, adminID); err != nil {
		return wire.AdminTeacherSummary{}, err
	}
	err := s.DB.InTx(ctx, func(ctx context.Context) error {
		row, err := s.findSummary(ctx, isu)
		if err != nil {
			return err
		}
		switch {
		case row.InputHash == nil:
			return apierr.BusinessRulef("Not enough reviews")
		case row.HiddenAt != nil:
			return apierr.BusinessRulef("Summary is hidden")
		case !s.AISummary.Enabled:
			return apierr.BusinessRulef(summaryDisabled)
		}
		if _, err := s.Summaries.Request(ctx, isu, s.Clock.Now()); err != nil {
			return err
		}
		return s.record(ctx, adminID, audit.AISummaryRegenerationRequested, teacherTarget(isu), nil)
	})
	if err != nil {
		return wire.AdminTeacherSummary{}, err
	}
	if err := s.Summaries.RequestTeacher(ctx, isu); err != nil {
		return wire.AdminTeacherSummary{}, err
	}
	return s.summaryView(ctx, isu)
}

func (s *service) findSummary(ctx context.Context, isu int) (ports.TeacherSummaryRow, error) {
	row, err := s.Summaries.Find(ctx, isu)
	if err != nil {
		return ports.TeacherSummaryRow{}, err
	}
	if row == nil {
		return ports.TeacherSummaryRow{}, apierr.NotFoundf("Summary not found")
	}
	return *row, nil
}

func (s *service) summaryView(ctx context.Context, isu int) (wire.AdminTeacherSummary, error) {
	row, err := s.findSummary(ctx, isu)
	if err != nil {
		return wire.AdminTeacherSummary{}, err
	}
	views, err := s.summaryViews(ctx, []ports.TeacherSummaryRow{row})
	if err != nil {
		return wire.AdminTeacherSummary{}, err
	}
	return views[0], nil
}

func (s *service) summaryViews(ctx context.Context, rows []ports.TeacherSummaryRow) ([]wire.AdminTeacherSummary, error) {
	out := make([]wire.AdminTeacherSummary, len(rows))
	if len(rows) == 0 {
		return out, nil
	}
	isus := make([]int, len(rows))
	var hiders []uuid.UUID
	for i, r := range rows {
		isus[i] = r.TeacherISU
		if r.HiddenBy != nil {
			hiders = append(hiders, *r.HiddenBy)
		}
	}
	names, err := s.teacherNames(ctx, isus)
	if err != nil {
		return nil, err
	}
	users, err := s.summariesOf(ctx, hiders)
	if err != nil {
		return nil, err
	}
	for i, r := range rows {
		var teacher, hiddenBy *string
		if n, ok := names[r.TeacherISU]; ok {
			teacher = ptr(n)
		}
		if r.HiddenBy != nil {
			if u, ok := users[*r.HiddenBy]; ok {
				hiddenBy = ptr(u.Name)
			}
		}
		out[i] = wire.AdminTeacherSummary{
			TeacherISU: r.TeacherISU, TeacherName: teacher, Status: summaryStatus(r), InputCount: r.InputCount,
			ReviewCount: r.ContentCount, Summary: r.Content, Hidden: r.HiddenAt != nil, HiddenAt: jsonx.InstantPtr(r.HiddenAt),
			HiddenByName: hiddenBy, Attempts: r.Attempts, LastAttemptAt: jsonx.InstantPtr(r.LastAttemptAt), LastError: r.LastError,
		}
	}
	return out, nil
}

// summaryStatus: hidden first; READY while the stored content matches the input; FAILED after a rejected answer;
// PENDING otherwise.
func summaryStatus(r ports.TeacherSummaryRow) wire.AdminSummaryStatus {
	switch {
	case r.HiddenAt != nil:
		return wire.AdminSummaryStatusHidden
	case r.ContentHash != nil && r.InputHash != nil && *r.ContentHash == *r.InputHash:
		return wire.AdminSummaryStatusReady
	case r.Attempts > 0:
		return wire.AdminSummaryStatusFailed
	}
	return wire.AdminSummaryStatusPending
}

func teacherTarget(isu int) string { return fmt.Sprintf("teacher:%d", isu) }
