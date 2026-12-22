package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/links"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// wireLinks builds the links module (internal/feature/links) from the app's dependencies. It is the only place that
// binds this module's internal/ports providers to their consumers; only the links unit edits this file.
//
// Provides FlowLinkIsuQueue (isu_verification, bound with isu.Module.Bind by the integration), SharedLinks (sheets) and
// LinksAdmin (admin). The SUBJECT_RESOURCE moderation target is m.Target() and the LINKS and LINK_VOTES usage rows
// are m.UsageSources(), for the integration to hand to moderation and admin. Users and moderation are looked up when
// first called (lateLinkUsers, lateLinkModeration): their modules may be switched off or not ported yet. Without the
// ISU flow members a FLOW link is shown to nobody but its owner.
func wireLinks(a *App) module.Module {
	readers := provided[ports.IsuFlowMembers](a)
	if readers == nil {
		readers = noFlowMembers{}
	}
	m := links.New(links.Deps{
		DB:           a.db,
		Clock:        a.clock,
		Log:          a.log,
		Users:        lateLinkUsers{a},
		Locker:       lateLinkUsers{a},
		Privacy:      lateLinkUsers{a},
		Flows:        provided[ports.FlowMembership](a),
		Readers:      readers,
		Kick:         provided[ports.IsuVerificationKick](a),
		Cases:        lateLinkModeration{a},
		Reports:      lateLinkReports{a},
		Restrictions: lateLinkRestrictions{a},
		Policies:     lateLinkModeration{a},
		Fence:        a.lease.Fence,
		Trigger:      a.sched.Trigger,
	})
	provide[ports.FlowLinkIsuQueue](a, m.IsuQueue())
	provide[ports.SharedLinks](a, m.Shared())
	provide[ports.LinksAdmin](a, m.Admin())
	provide[ports.LinksAccountDeletion](a, m.AccountDeletion())
	// Moderation acts on subject links through its target registry; with moderation off there is nobody to register
	// with.
	if r := provided[ports.ModerationTargetRegistry](a); r != nil {
		r.Register(m.Target())
	}
	addUsage(a, m.UsageSources()...)
	return m
}

// lateLinkUsers is the part of the users ports links calls, looked up at the call.
type lateLinkUsers struct{ a *App }

func (l lateLinkUsers) FindByID(ctx context.Context, id uuid.UUID) (*ports.User, error) {
	p := provided[ports.UserReader](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.FindByID(ctx, id)
}

func (l lateLinkUsers) LockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	p := provided[ports.UserLocker](l.a)
	if p == nil {
		return false, errPortUnbound
	}
	return p.LockByID(ctx, id)
}

func (l lateLinkUsers) UserDataFor(ctx context.Context, viewer, owner ports.User) (wire.UserData, error) {
	p := provided[ports.Privacy](l.a)
	if p == nil {
		return wire.UserData{}, errPortUnbound
	}
	return p.UserDataFor(ctx, viewer, owner)
}

// lateLinkModeration is ports.ModerationCases and ports.ModerationPolicies, looked up at the call.
type lateLinkModeration struct{ a *App }

func (l lateLinkModeration) cases() (ports.ModerationCases, error) {
	p := provided[ports.ModerationCases](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p, nil
}

func (l lateLinkModeration) Lock(ctx context.Context, targetType wire.ModerationTargetType) error {
	p, err := l.cases()
	if err != nil {
		return err
	}
	return p.Lock(ctx, targetType)
}

func (l lateLinkModeration) OpenCase(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID,
	reason wire.ModerationCaseReason) (uuid.UUID, error) {
	p, err := l.cases()
	if err != nil {
		return uuid.Nil, err
	}
	return p.OpenCase(ctx, targetType, targetID, reason)
}

func (l lateLinkModeration) ApproveByPolicy(ctx context.Context, targetType wire.ModerationTargetType,
	targetID uuid.UUID) (ports.ModerationDecision, error) {
	p, err := l.cases()
	if err != nil {
		return ports.ModerationDecision{}, err
	}
	return p.ApproveByPolicy(ctx, targetType, targetID)
}

func (l lateLinkModeration) ApproveOpenByPolicy(ctx context.Context, targetType wire.ModerationTargetType,
	targetID uuid.UUID, note string) (bool, error) {
	p, err := l.cases()
	if err != nil {
		return false, err
	}
	return p.ApproveOpenByPolicy(ctx, targetType, targetID, note)
}

func (l lateLinkModeration) Withdraw(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID,
	by *ports.ModerationDecision) error {
	p, err := l.cases()
	if err != nil {
		return err
	}
	return p.Withdraw(ctx, targetType, targetID, by)
}

func (l lateLinkModeration) DecidableCases(ctx context.Context, targetType wire.ModerationTargetType,
	targetIDs []uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	p, err := l.cases()
	if err != nil {
		return nil, err
	}
	return p.DecidableCases(ctx, targetType, targetIDs)
}

func (l lateLinkModeration) Policy(ctx context.Context, targetType wire.ModerationTargetType) (wire.ModerationPolicy, error) {
	p := provided[ports.ModerationPolicies](l.a)
	if p == nil {
		return wire.ModerationPolicy{}, errPortUnbound
	}
	return p.Policy(ctx, targetType)
}

// lateLinkReports is ports.Reports, looked up at the call.
type lateLinkReports struct{ a *App }

func (l lateLinkReports) port() (ports.Reports, error) {
	p := provided[ports.Reports](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p, nil
}

func (l lateLinkReports) Report(ctx context.Context, reporterID uuid.UUID, targetType wire.ModerationTargetType,
	targetID uuid.UUID, request wire.ModerationReportRequest) ([]wire.ModerationReport, error) {
	p, err := l.port()
	if err != nil {
		return nil, err
	}
	return p.Report(ctx, reporterID, targetType, targetID, request)
}

func (l lateLinkReports) DismissAll(ctx context.Context, decision ports.ModerationDecision) error {
	p, err := l.port()
	if err != nil {
		return err
	}
	return p.DismissAll(ctx, decision)
}

func (l lateLinkReports) RestoreDismissedBy(ctx context.Context, decision ports.ModerationDecision) error {
	p, err := l.port()
	if err != nil {
		return err
	}
	return p.RestoreDismissedBy(ctx, decision)
}

func (l lateLinkReports) DeleteAllFor(ctx context.Context, targetType wire.ModerationTargetType, targetID uuid.UUID) error {
	p, err := l.port()
	if err != nil {
		return err
	}
	return p.DeleteAllFor(ctx, targetType, targetID)
}

func (l lateLinkReports) ActiveFor(ctx context.Context, targetType wire.ModerationTargetType,
	targetID uuid.UUID) ([]wire.ModerationReport, error) {
	p, err := l.port()
	if err != nil {
		return nil, err
	}
	return p.ActiveFor(ctx, targetType, targetID)
}

func (l lateLinkReports) DismissedCountOf(ctx context.Context, reporterID uuid.UUID) (int64, error) {
	p, err := l.port()
	if err != nil {
		return 0, err
	}
	return p.DismissedCountOf(ctx, reporterID)
}

func (l lateLinkReports) HasReported(ctx context.Context, targetType wire.ModerationTargetType, targetID,
	reporterID uuid.UUID) (bool, error) {
	p, err := l.port()
	if err != nil {
		return false, err
	}
	return p.HasReported(ctx, targetType, targetID, reporterID)
}

func (l lateLinkReports) ReportedTargetIDs(ctx context.Context, targetType wire.ModerationTargetType,
	targetIDs []uuid.UUID, reporterID uuid.UUID) ([]uuid.UUID, error) {
	p, err := l.port()
	if err != nil {
		return nil, err
	}
	return p.ReportedTargetIDs(ctx, targetType, targetIDs, reporterID)
}

// lateLinkRestrictions is ports.Restrictions, looked up at the call.
type lateLinkRestrictions struct{ a *App }

func (l lateLinkRestrictions) ActiveFor(ctx context.Context, userID uuid.UUID) ([]wire.UserRestriction, error) {
	p := provided[ports.Restrictions](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.ActiveFor(ctx, userID)
}

func (l lateLinkRestrictions) Require(ctx context.Context, userID uuid.UUID, capability wire.RestrictionCapability) error {
	p := provided[ports.Restrictions](l.a)
	if p == nil {
		return errPortUnbound
	}
	return p.Require(ctx, userID, capability)
}
