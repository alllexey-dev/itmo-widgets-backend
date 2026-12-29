package connections

import (
	"context"
	"log/slog"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
)

const (
	// unclaimedCutoff is longer than any approval's claim window: 10 minutes after the open and the claim grace.
	unclaimedCutoff   = 15 * time.Minute
	revokedRetention  = 90 * 24 * time.Hour
	registryRefreshIn = time.Minute
)

// Lease is the leader lease as the jobs use it: Held before acting, Fence in the transaction that acts.
type Lease interface {
	Held() bool
	Fence(ctx context.Context) error
}

type jobs struct {
	db       *db.DB
	store    *store
	registry *registry
	cfg      config.Connections
	clock    clock.Clock
	log      *slog.Logger
	lease    Lease
	steps    *metrics.DailyCounter
}

func (j *jobs) list() []sched.Job {
	return []sched.Job{
		{Name: "connections.pairing-expiry", Cron: "15 * * * * *", Run: j.expireChallenges},
		{Name: "connections.retention", Cron: "0 25 * * * *", Run: j.retention},
		{Name: "connections.registry-refresh", Every: registryRefreshIn, InitialDelay: registryRefreshIn, Scope: sched.Local,
			Run: j.refreshRegistry},
	}
}

// fenced runs fn in one transaction that first proves this process still holds the lease; nothing happens when the
// lease is gone.
func (j *jobs) fenced(ctx context.Context, fn func(ctx context.Context) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if j.lease != nil && !j.lease.Held() {
		return nil
	}
	return j.db.InTx(ctx, func(ctx context.Context) error {
		if j.lease != nil {
			if err := j.lease.Fence(ctx); err != nil {
				return err
			}
		}
		return fn(ctx)
	})
}

// expireChallenges (J8): pending codes past their lifetime free their code, bundles past the claim grace go, rows
// older than a day are removed, and used assertion ids past their life with them. Expired delivery blobs and
// unused delivery sessions past their lifetime go in the same fenced transaction.
func (j *jobs) expireChallenges(ctx context.Context) error {
	return j.fenced(ctx, func(ctx context.Context) error {
		now := j.clock.Now()
		expired, err := j.store.expireBefore(ctx, now)
		if err != nil {
			return err
		}
		if j.steps != nil {
			for client, n := range expired {
				j.steps.Add(ctx, "EXPIRED", client, n)
			}
		}
		if err := j.store.dropBundlesExpiredBefore(ctx, now.Add(-claimGrace)); err != nil {
			return err
		}
		if err := j.store.deleteChallengesCreatedBefore(ctx, now.Add(-pairingRetention)); err != nil {
			return err
		}
		if err := j.store.expireDeliveries(ctx, now); err != nil {
			return err
		}
		return j.store.deleteAssertionsExpiredBefore(ctx, now)
	})
}

// retention (J9), hourly: expired and surplus events go; approvals nobody claimed and idle web connections are
// revoked; revoked connections forget an ITMO.ID session that expired or that the phone ended, and go 90 days after
// their revocation once they hold none. The iw_sso hashes of revoked connections go at once.
func (j *jobs) retention(ctx context.Context) error {
	return j.fenced(ctx, func(ctx context.Context) error {
		now := j.clock.Now()
		if _, err := j.store.deleteExpiredEvents(ctx, now, eventsKeptPerUser); err != nil {
			return err
		}
		revoked, err := j.store.revokeAbandoned(ctx, now.Add(-unclaimedCutoff), now.Add(-j.cfg.WebIdle), now)
		if err != nil {
			return err
		}
		if revoked > 0 {
			j.log.Info("unclaimed or idle connections revoked", "count", revoked)
		}
		if _, err := j.store.forgetEndedSessions(ctx, now); err != nil {
			return err
		}
		if err := j.store.deleteSessionMarksExpiredBefore(ctx, now); err != nil {
			return err
		}
		if err := j.store.deleteRevokedSSO(ctx); err != nil {
			return err
		}
		_, err = j.store.deleteRevokedBefore(ctx, now.Add(-revokedRetention))
		return err
	})
}

// refreshRegistry (J10) reloads the registry cache of this process.
func (j *jobs) refreshRegistry(ctx context.Context) error {
	return j.registry.reload(ctx)
}
