package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/reviews"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// wireReviews builds the reviews module (internal/feature/reviews) from the app's dependencies. It is the only place
// that binds this module's internal/ports providers to their consumers; only the reviews unit edits this file.
//
// Provides the verification queue to the ISU job, the review rows to the AI summaries, teacher names to moderation
// and admin, and the admin reads. The moderation target is reviews.Module.Target: moderation, which knows every
// target type, collects it; the ISU and summary modules are built earlier and get the queue and the candidates
// through their Bind. Users, moderation and the sport catalog are looked up at the call (lateReviewDeps,
// lateReviewRestrictions), so the order of the wirings does not matter for them.
func wireReviews(a *App) module.Module {
	late := lateReviewDeps{a}
	m := reviews.New(reviews.Deps{
		DB:           a.db,
		Clock:        a.clock,
		Log:          a.log,
		Users:        late,
		Locker:       late,
		Privacy:      late,
		Cases:        late,
		Reports:      late,
		Restrictions: lateReviewRestrictions{a},
		Policies:     late,
		Coaches:      late,
		Copies:       provided[ports.ExternalReviews](a),
		Summaries:    provided[ports.TeacherSummaries](a),
		Lessons:      provided[ports.TeacherLessons](a),
		FlowTeachers: provided[ports.IsuFlowTeachers](a),
		Kick:         provided[ports.IsuVerificationKick](a),
		MyItmo:       provided[ports.MyItmo](a),
	})
	provide[ports.ReviewVerificationQueue](a, m.VerificationQueue())
	provide[ports.SummaryCandidates](a, m.SummaryCandidates())
	provide[ports.TeacherNames](a, m.Names())
	provide[ports.ReviewsAdmin](a, m.Admin())
	provide[ports.ReviewsAccountDeletion](a, m.AccountDeletion())
	// Moderation acts on reviews through its target registry; with moderation off there is nobody to register with.
	if r := provided[ports.ModerationTargetRegistry](a); r != nil {
		r.Register(m.Target())
	}
	addUsage(a, m.UsageSources()...)
	return m
}

// lateReviewDeps are the users, moderation (but Restrictions, whose ActiveFor clashes with that of Reports) and sport
// catalog ports of reviews, looked up at the call.
type lateReviewDeps struct{ a *App }

func (l lateReviewDeps) User(ctx context.Context, id uuid.UUID) (ports.User, error) {
	p, err := lookupLate[ports.UserReader](l.a)
	if err != nil {
		return ports.User{}, err
	}
	return p.User(ctx, id)
}

func (l lateReviewDeps) UserByISU(ctx context.Context, isu int) (ports.User, error) {
	p, err := lookupLate[ports.UserReader](l.a)
	if err != nil {
		return ports.User{}, err
	}
	return p.UserByISU(ctx, isu)
}

func (l lateReviewDeps) FindByID(ctx context.Context, id uuid.UUID) (*ports.User, error) {
	p, err := lookupLate[ports.UserReader](l.a)
	if err != nil {
		return nil, err
	}
	return p.FindByID(ctx, id)
}

func (l lateReviewDeps) FindByISU(ctx context.Context, isu int) (*ports.User, error) {
	p, err := lookupLate[ports.UserReader](l.a)
	if err != nil {
		return nil, err
	}
	return p.FindByISU(ctx, isu)
}

func (l lateReviewDeps) UsersByISUs(ctx context.Context, isus []int) ([]ports.User, error) {
	p, err := lookupLate[ports.UserReader](l.a)
	if err != nil {
		return nil, err
	}
	return p.UsersByISUs(ctx, isus)
}

func (l lateReviewDeps) ISUOf(ctx context.Context, id uuid.UUID) (int, error) {
	p, err := lookupLate[ports.UserReader](l.a)
	if err != nil {
		return 0, err
	}
	return p.ISUOf(ctx, id)
}

func (l lateReviewDeps) FindISUByID(ctx context.Context, id uuid.UUID) (int, bool, error) {
	p, err := lookupLate[ports.UserReader](l.a)
	if err != nil {
		return 0, false, err
	}
	return p.FindISUByID(ctx, id)
}

func (l lateReviewDeps) LockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	p, err := lookupLate[ports.UserLocker](l.a)
	if err != nil {
		return false, err
	}
	return p.LockByID(ctx, id)
}

func (l lateReviewDeps) LockByISU(ctx context.Context, isu int) (uuid.UUID, bool, error) {
	p, err := lookupLate[ports.UserLocker](l.a)
	if err != nil {
		return uuid.Nil, false, err
	}
	return p.LockByISU(ctx, isu)
}

func (l lateReviewDeps) CanViewSchedule(ctx context.Context, viewer, owner ports.User) (bool, error) {
	p, err := lookupLate[ports.Privacy](l.a)
	if err != nil {
		return false, err
	}
	return p.CanViewSchedule(ctx, viewer, owner)
}

func (l lateReviewDeps) CanViewScheduleOfFriend(ctx context.Context, viewer, friend ports.User) (bool, error) {
	p, err := lookupLate[ports.Privacy](l.a)
	if err != nil {
		return false, err
	}
	return p.CanViewScheduleOfFriend(ctx, viewer, friend)
}

func (l lateReviewDeps) CanViewSport(ctx context.Context, viewer, owner ports.User) (bool, error) {
	p, err := lookupLate[ports.Privacy](l.a)
	if err != nil {
		return false, err
	}
	return p.CanViewSport(ctx, viewer, owner)
}

func (l lateReviewDeps) UserDataFor(ctx context.Context, viewer, owner ports.User) (wire.UserData, error) {
	p, err := lookupLate[ports.Privacy](l.a)
	if err != nil {
		return wire.UserData{}, err
	}
	return p.UserDataFor(ctx, viewer, owner)
}

func (l lateReviewDeps) UserDataForFriend(ctx context.Context, viewer, friend ports.User) (wire.UserData, error) {
	p, err := lookupLate[ports.Privacy](l.a)
	if err != nil {
		return wire.UserData{}, err
	}
	return p.UserDataForFriend(ctx, viewer, friend)
}

func (l lateReviewDeps) Lock(ctx context.Context, targetType wire.ModerationTargetType) error {
	p, err := lookupLate[ports.ModerationCases](l.a)
	if err != nil {
		return err
	}
	return p.Lock(ctx, targetType)
}

func (l lateReviewDeps) OpenCase(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID,
	reason wire.ModerationCaseReason) (uuid.UUID, error) {
	p, err := lookupLate[ports.ModerationCases](l.a)
	if err != nil {
		return uuid.Nil, err
	}
	return p.OpenCase(ctx, targetType, targetID, reason)
}

func (l lateReviewDeps) ApproveByPolicy(ctx context.Context, targetType wire.ModerationTargetType,
	targetID uuid.UUID) (ports.ModerationDecision, error) {
	p, err := lookupLate[ports.ModerationCases](l.a)
	if err != nil {
		return ports.ModerationDecision{}, err
	}
	return p.ApproveByPolicy(ctx, targetType, targetID)
}

func (l lateReviewDeps) ApproveOpenByPolicy(ctx context.Context, targetType wire.ModerationTargetType,
	targetID uuid.UUID, note string) (bool, error) {
	p, err := lookupLate[ports.ModerationCases](l.a)
	if err != nil {
		return false, err
	}
	return p.ApproveOpenByPolicy(ctx, targetType, targetID, note)
}

func (l lateReviewDeps) Withdraw(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID,
	by *ports.ModerationDecision) error {
	p, err := lookupLate[ports.ModerationCases](l.a)
	if err != nil {
		return err
	}
	return p.Withdraw(ctx, targetType, targetID, by)
}

func (l lateReviewDeps) DecidableCases(ctx context.Context, targetType wire.ModerationTargetType,
	targetIDs []uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	p, err := lookupLate[ports.ModerationCases](l.a)
	if err != nil {
		return nil, err
	}
	return p.DecidableCases(ctx, targetType, targetIDs)
}

func (l lateReviewDeps) Report(ctx context.Context, reporterID uuid.UUID, targetType wire.ModerationTargetType,
	targetID uuid.UUID, request wire.ModerationReportRequest) ([]wire.ModerationReport, error) {
	p, err := lookupLate[ports.Reports](l.a)
	if err != nil {
		return nil, err
	}
	return p.Report(ctx, reporterID, targetType, targetID, request)
}

func (l lateReviewDeps) DismissAll(ctx context.Context, decision ports.ModerationDecision) error {
	p, err := lookupLate[ports.Reports](l.a)
	if err != nil {
		return err
	}
	return p.DismissAll(ctx, decision)
}

func (l lateReviewDeps) RestoreDismissedBy(ctx context.Context, decision ports.ModerationDecision) error {
	p, err := lookupLate[ports.Reports](l.a)
	if err != nil {
		return err
	}
	return p.RestoreDismissedBy(ctx, decision)
}

func (l lateReviewDeps) DeleteAllFor(ctx context.Context, targetType wire.ModerationTargetType,
	targetID uuid.UUID) error {
	p, err := lookupLate[ports.Reports](l.a)
	if err != nil {
		return err
	}
	return p.DeleteAllFor(ctx, targetType, targetID)
}

func (l lateReviewDeps) ActiveFor(ctx context.Context, targetType wire.ModerationTargetType,
	targetID uuid.UUID) ([]wire.ModerationReport, error) {
	p, err := lookupLate[ports.Reports](l.a)
	if err != nil {
		return nil, err
	}
	return p.ActiveFor(ctx, targetType, targetID)
}

func (l lateReviewDeps) DismissedCountOf(ctx context.Context, reporterID uuid.UUID) (int64, error) {
	p, err := lookupLate[ports.Reports](l.a)
	if err != nil {
		return 0, err
	}
	return p.DismissedCountOf(ctx, reporterID)
}

func (l lateReviewDeps) HasReported(ctx context.Context, targetType wire.ModerationTargetType,
	targetID, reporterID uuid.UUID) (bool, error) {
	p, err := lookupLate[ports.Reports](l.a)
	if err != nil {
		return false, err
	}
	return p.HasReported(ctx, targetType, targetID, reporterID)
}

func (l lateReviewDeps) ReportedTargetIDs(ctx context.Context, targetType wire.ModerationTargetType,
	targetIDs []uuid.UUID, reporterID uuid.UUID) ([]uuid.UUID, error) {
	p, err := lookupLate[ports.Reports](l.a)
	if err != nil {
		return nil, err
	}
	return p.ReportedTargetIDs(ctx, targetType, targetIDs, reporterID)
}

// lateReviewRestrictions is ports.Restrictions of moderation, looked up at the call.
type lateReviewRestrictions struct{ a *App }

func (l lateReviewRestrictions) ActiveFor(ctx context.Context, userID uuid.UUID) ([]wire.UserRestriction, error) {
	p, err := lookupLate[ports.Restrictions](l.a)
	if err != nil {
		return nil, err
	}
	return p.ActiveFor(ctx, userID)
}

func (l lateReviewRestrictions) Require(ctx context.Context, userID uuid.UUID, capability wire.RestrictionCapability) error {
	p, err := lookupLate[ports.Restrictions](l.a)
	if err != nil {
		return err
	}
	return p.Require(ctx, userID, capability)
}

func (l lateReviewDeps) Policy(ctx context.Context, targetType wire.ModerationTargetType) (wire.ModerationPolicy, error) {
	p, err := lookupLate[ports.ModerationPolicies](l.a)
	if err != nil {
		return wire.ModerationPolicy{}, err
	}
	return p.Policy(ctx, targetType)
}

func (l lateReviewDeps) IsCoach(ctx context.Context, teacherISU int64) (bool, error) {
	p, err := lookupLate[ports.SportCoaches](l.a)
	if err != nil {
		return false, err
	}
	return p.IsCoach(ctx, teacherISU)
}

func (l lateReviewDeps) CoachISUs(ctx context.Context) ([]int64, error) {
	p, err := lookupLate[ports.SportCoaches](l.a)
	if err != nil {
		return nil, err
	}
	return p.CoachISUs(ctx)
}
