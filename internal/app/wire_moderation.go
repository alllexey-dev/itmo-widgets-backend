package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/moderation"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// wireModeration builds the moderation module (internal/feature/moderation) from the app's dependencies. It is the only
// place that binds this module's internal/ports providers to their consumers; only the moderation unit edits this file.
//
// Provides ModerationTargetRegistry (links and reviews register their targets in it from their wire files),
// ModerationCases, Reports, Restrictions and ModerationPolicies (links, reviews, users), ModerationAdmin and
// ModerationReads (admin). The REPORTS usage row is m.Usage(), for the admin statistics of wave 2.
//
// The users ports and TeacherNames (reviews, built after moderation) are looked up at the call (lateModerationUsers,
// lateTeacherNames), so the module works whichever order their providers are wired in.
func wireModeration(a *App) module.Module {
	users := lateModerationUsers{a}
	m := moderation.New(moderation.Deps{
		DB:           a.db,
		Clock:        a.clock,
		Log:          a.log,
		Lease:        a.lease,
		RevertWindow: a.cfg.Moderation.RevertWindow,
		Users:        users,
		Locker:       users,
		Roles:        users,
		UserAdmin:    users,
		Push:         provided[ports.PushSender](a),
		TeacherNames: lateTeacherNames{a},
	})
	provide[ports.ModerationTargetRegistry](a, m.Registry())
	provide[ports.ModerationCases](a, m.Cases())
	provide[ports.Reports](a, m.Reports())
	provide[ports.Restrictions](a, m.Restrictions())
	provide[ports.ModerationPolicies](a, m.Policies())
	provide[ports.ModerationAdmin](a, m.Admin())
	provide[ports.ModerationReads](a, m.Reads())
	provide[ports.ModerationAccountDeletion](a, m.AccountDeletion())
	addUsage(a, m.Usage())
	return m
}

// lateModerationUsers is what moderation reads of the users module (ports.UserReader, ports.UserLocker, ports.Roles,
// ports.UserAdmin), looked up at the call.
type lateModerationUsers struct{ a *App }

func (l lateModerationUsers) FindByID(ctx context.Context, id uuid.UUID) (*ports.User, error) {
	p := provided[ports.UserReader](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.FindByID(ctx, id)
}

func (l lateModerationUsers) FindByISU(ctx context.Context, isu int) (*ports.User, error) {
	p := provided[ports.UserReader](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.FindByISU(ctx, isu)
}

func (l lateModerationUsers) LockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	p := provided[ports.UserLocker](l.a)
	if p == nil {
		return false, errPortUnbound
	}
	return p.LockByID(ctx, id)
}

func (l lateModerationUsers) RolesOf(ctx context.Context, userID uuid.UUID) ([]wire.UserRole, error) {
	p := provided[ports.Roles](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.RolesOf(ctx, userID)
}

func (l lateModerationUsers) RequireModerator(ctx context.Context, userID uuid.UUID) error {
	p := provided[ports.Roles](l.a)
	if p == nil {
		return errPortUnbound
	}
	return p.RequireModerator(ctx, userID)
}

func (l lateModerationUsers) RequireAdmin(ctx context.Context, userID uuid.UUID) error {
	p := provided[ports.Roles](l.a)
	if p == nil {
		return errPortUnbound
	}
	return p.RequireAdmin(ctx, userID)
}

func (l lateModerationUsers) SummaryRows(ctx context.Context, ids []uuid.UUID) ([]ports.UserSummaryRow, error) {
	p := provided[ports.UserAdmin](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.SummaryRows(ctx, ids)
}

func (l lateModerationUsers) GroupRows(ctx context.Context, ids []uuid.UUID) ([]ports.UserGroupRow, error) {
	p := provided[ports.UserAdmin](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.GroupRows(ctx, ids)
}

// lateTeacherNames is ports.TeacherNames of reviews, built after moderation, looked up at the call. Without it no
// teacher is named, as when neither source knows the teacher.
type lateTeacherNames struct{ a *App }

func (l lateTeacherNames) Of(ctx context.Context, isus []int) (map[int]string, error) {
	p := provided[ports.TeacherNames](l.a)
	if p == nil {
		return map[int]string{}, nil
	}
	return p.Of(ctx, isus)
}
