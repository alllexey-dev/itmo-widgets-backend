package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/sport/catalog"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// wireSport builds the sport module (internal/feature/sport/catalog) from the app's dependencies. It is the only place
// that binds this module's internal/ports providers to their consumers; only the sport unit edits this file.
//
// Provides the catalog to sport_automation (SportLessons), reviews (SportCoaches) and admin (SportCatalogAdmin).
// Credentials, users and social are built earlier and bound directly; sport_automation is built after this module,
// so its passes and entries are looked up when first called (lateSportQueue).
func wireSport(a *App) module.Module {
	m := catalog.New(catalog.Deps{
		DB:                 a.db,
		Clock:              a.clock,
		Log:                a.log,
		Lease:              a.lease,
		Term:               a.lease.Token,
		UpdateLogDays:      a.cfg.Retention.SportUpdateLogDays,
		RetentionBatchSize: a.cfg.Retention.BatchSize,
		MyItmo:             provided[ports.MyItmo](a),
		AuthFailures:       provided[ports.MyItmoAuthFailures](a),
		Users:              provided[ports.UserReader](a),
		Locker:             provided[ports.UserLocker](a),
		Privacy:            provided[ports.Privacy](a),
		Friends:            provided[ports.FriendReader](a),
		Runs:               lateSportQueue{a},
		Entries:            lateSportQueue{a},
	})
	provide[ports.SportLessons](a, m.Lessons())
	provide[ports.SportCoaches](a, m.Coaches())
	provide[ports.SportCatalogAdmin](a, m.Admin())
	provide[ports.SportCatalogAccountDeletion](a, m.AccountDeletion())
	return m
}

// lateSportQueue is ports.SportQueueRuns and ports.SportQueueEntries of the sport_automation module, looked up at the
// call.
type lateSportQueue struct{ a *App }

func (l lateSportQueue) ProcessSections(ctx context.Context) error {
	p := provided[ports.SportQueueRuns](l.a)
	if p == nil {
		return errPortUnbound
	}
	return p.ProcessSections(ctx)
}

func (l lateSportQueue) ReconcileForecasts(ctx context.Context, capacities map[int64]int64) error {
	p := provided[ports.SportQueueRuns](l.a)
	if p == nil {
		return errPortUnbound
	}
	return p.ReconcileForecasts(ctx, capacities)
}

func (l lateSportQueue) NotifyAutoQueue(ctx context.Context, limits map[int64]ports.MyItmoSportSignLimit) error {
	p := provided[ports.SportQueueRuns](l.a)
	if p == nil {
		return errPortUnbound
	}
	return p.NotifyAutoQueue(ctx, limits)
}

func (l lateSportQueue) NotifyFreeQueue(ctx context.Context, limits map[int64]ports.MyItmoSportSignLimit) error {
	p := provided[ports.SportQueueRuns](l.a)
	if p == nil {
		return errPortUnbound
	}
	return p.NotifyFreeQueue(ctx, limits)
}

func (l lateSportQueue) SyncBookings(ctx context.Context, userID uuid.UUID, lessonIDs []int64) error {
	p := provided[ports.SportQueueEntries](l.a)
	if p == nil {
		return errPortUnbound
	}
	return p.SyncBookings(ctx, userID, lessonIDs)
}

func (l lateSportQueue) FreeEntries(ctx context.Context, userID uuid.UUID) ([]wire.SportFreeSignEntry, error) {
	p := provided[ports.SportQueueEntries](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.FreeEntries(ctx, userID)
}

func (l lateSportQueue) AutoEntries(ctx context.Context, userID uuid.UUID) ([]wire.SportAutoSignEntry, error) {
	p := provided[ports.SportQueueEntries](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.AutoEntries(ctx, userID)
}
