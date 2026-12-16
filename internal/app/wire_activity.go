package app

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/activity"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// wireActivity builds the activity module (internal/feature/activity) from the app's dependencies. It is the only place
// that binds this module's internal/ports providers to their consumers; only the activity unit edits this file.
//
// Provides to admin (ports/activity.go); its active-week recording is a hook. Users and connections are built after
// activity, so their ports are looked up when first called (lateUserAccounts, lateConnectionLastUsed).
func wireActivity(a *App) module.Module {
	m := activity.New(activity.Deps{
		DB:          a.db,
		Clock:       a.clock,
		Log:         a.log,
		Clients:     provided[ports.ClientLastSeen](a),
		Devices:     provided[ports.DeviceLastLogin](a),
		Connections: lateConnectionLastUsed{a},
		Users:       lateUserAccounts{a},
	})
	provide[ports.UserLastSeen](a, m.LastSeen())
	provide[ports.PeopleStatistics](a, m.Statistics())
	return m
}

// errPortUnbound is the answer of a port looked up late when no module provides it.
var errPortUnbound = errors.New("app: the port is not provided by any module")

// lateConnectionLastUsed is ports.ConnectionLastUsed of the connections module, looked up at the call.
type lateConnectionLastUsed struct{ a *App }

func (l lateConnectionLastUsed) LastUsed(ctx context.Context, userID uuid.UUID) (time.Time, bool, error) {
	p := provided[ports.ConnectionLastUsed](l.a)
	if p == nil {
		return time.Time{}, false, errPortUnbound
	}
	return p.LastUsed(ctx, userID)
}

func (l lateConnectionLastUsed) LastUsedByUser(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	p := provided[ports.ConnectionLastUsed](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.LastUsedByUser(ctx)
}

// lateUserAccounts is ports.UserAccounts of the users module, looked up at the call.
type lateUserAccounts struct{ a *App }

func (l lateUserAccounts) AccountIDs(ctx context.Context, isus []int) (map[uuid.UUID]struct{}, error) {
	p := provided[ports.UserAccounts](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.AccountIDs(ctx, isus)
}

func (l lateUserAccounts) Registrations(ctx context.Context, from, until time.Time) (map[uuid.UUID]time.Time, error) {
	p := provided[ports.UserAccounts](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.Registrations(ctx, from, until)
}
