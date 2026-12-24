package recap

import (
	"context"
	"fmt"
	"slices"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	// modeKey is the app_settings key of who sees the recap; OFF while it is absent.
	modeKey = "recap.2026.mode"
	// auditTarget is the target of the audit of a changed mode.
	auditTarget = "recap-2026"
)

// The year of the recap, Europe/Moscow days, both inclusive: the app counts ITMO's figures over the same days.
var (
	firstDay = jsonx.LocalDate{Year: 2026, Month: 1, Day: 1}
	lastDay  = jsonx.LocalDate{Year: 2026, Month: 12, Day: 23}
)

type service struct {
	Deps
	audit *audit.Writer
}

// mode is the stored mode and its row, nil before an admin stored one. A stored value that is no mode (only SQL can
// write one) shows the recap to nobody.
func (s *service) mode(ctx context.Context) (wire.RecapMode, *ports.AppSetting, error) {
	stored, err := s.Settings.Find(ctx, modeKey)
	if err != nil || stored == nil {
		return wire.RecapModeOff, nil, err
	}
	if !slices.Contains(wire.RecapMode("").EnumValues(), stored.Value) {
		return wire.RecapModeOff, stored, nil
	}
	return wire.RecapMode(stored.Value), stored, nil
}

func (s *service) visibleTo(ctx context.Context, userID uuid.UUID) (bool, error) {
	mode, _, err := s.mode(ctx)
	if err != nil || mode != wire.RecapModeAdmins {
		return mode == wire.RecapModeAll, err
	}
	roles, err := s.Roles.RolesOf(ctx, userID)
	return slices.Contains(roles, wire.UserRoleAdmin), err
}

// recap is the caller's year, in one read-only transaction; nothing is counted while the recap is hidden.
func (s *service) recap(ctx context.Context, userID uuid.UUID) (wire.Recap, error) {
	var out wire.Recap
	err := s.DB.InReadTx(ctx, func(ctx context.Context) error {
		viewer, err := s.Reader.User(ctx, userID)
		if err != nil {
			return err
		}
		visible, err := s.visibleTo(ctx, userID)
		if err != nil || !visible {
			return err
		}
		period, err := stats.NewPeriod(firstDay, lastDay)
		if err != nil {
			return err
		}
		me, err := s.me(ctx, viewer, period)
		if err != nil {
			return err
		}
		var totals wire.RecapTotals
		if totals.Students, err = s.Users.Accounts(ctx); err != nil {
			return err
		}
		if totals.SportSignUps, err = s.Sport.SignUps(ctx, period); err != nil {
			return err
		}
		out = wire.Recap{Visible: true, Me: &me, Totals: &totals}
		return nil
	})
	return out, err
}

func (s *service) me(ctx context.Context, viewer ports.User, period stats.Period) (wire.RecapMe, error) {
	out := wire.RecapMe{Sport: []wire.RecapSection{}, Friends: []wire.RecapFriend{}}
	var err error
	if out.Number, err = s.Users.AccountNumber(ctx, viewer.ID); err != nil {
		return out, err
	}
	if out.FacultyStudents, err = s.Users.FacultyAccounts(ctx, viewer.ID); err != nil {
		return out, err
	}
	sections, err := s.Sport.SignUpsOf(ctx, viewer.ID, period)
	if err != nil {
		return out, err
	}
	for _, q := range sections {
		out.Sport = append(out.Sport, wire.RecapSection(q))
	}
	friends, err := s.Schedule.CommonLessons(ctx, viewer, firstDay, lastDay)
	if err != nil {
		return out, err
	}
	for _, f := range friends {
		name := ""
		if f.Friend.Name != nil {
			name = *f.Friend.Name
		}
		out.Friends = append(out.Friends, wire.RecapFriend{Name: name, FamilyName: f.Friend.FamilyName,
			GivenName: f.Friend.GivenName, CommonLessons: f.Lessons})
	}
	return out, nil
}

// settings is who sees the recap, for an admin.
func (s *service) settings(ctx context.Context, adminID uuid.UUID) (wire.AdminRecapSettings, error) {
	if err := s.Roles.RequireAdmin(ctx, adminID); err != nil {
		return wire.AdminRecapSettings{}, err
	}
	mode, stored, err := s.mode(ctx)
	out := wire.AdminRecapSettings{Mode: mode}
	if stored != nil {
		out.UpdatedAt = jsonx.InstantPtr(&stored.UpdatedAt)
	}
	return out, err
}

// updateSettings applies at once; an unchanged mode writes nothing, a changed one is audited with both values.
func (s *service) updateSettings(ctx context.Context, adminID uuid.UUID, mode wire.RecapMode) (wire.AdminRecapSettings, error) {
	var out wire.AdminRecapSettings
	err := s.DB.InTx(ctx, func(ctx context.Context) error {
		if err := s.Roles.RequireAdmin(ctx, adminID); err != nil {
			return err
		}
		before, _, err := s.mode(ctx)
		if err != nil {
			return err
		}
		if before != mode {
			if err := s.Settings.Store(ctx, modeKey, string(mode), adminID, s.Clock.Now()); err != nil {
				return err
			}
			details := fmt.Sprintf("mode %s -> %s", before, mode)
			if err := s.audit.Record(ctx, adminID, audit.RecapModeChanged, auditTarget, &details); err != nil {
				return err
			}
		}
		out, err = s.settings(ctx, adminID)
		return err
	})
	return out, err
}
