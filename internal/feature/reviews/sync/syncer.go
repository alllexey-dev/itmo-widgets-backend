package reviewsync

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// AuditTarget is the target of the REVIEWS_SYNC_STARTED audit row.
const AuditTarget = "reviews-sync"

// Syncer runs the sync: the registry (with the stored ETag), then every teacher it lists, paced, and one snapshot
// write. Reviews I/O runs outside any transaction; the lease is renewed while the run goes and the writes are fenced
// by it, so a run that lost the lease writes nothing.
type Syncer struct {
	db      *db.DB
	store   *Store
	client  Client
	clock   clock.Clock
	log     *slog.Logger
	audit   *audit.Writer
	enabled bool
	delay   time.Duration
	holder  string
	// trigger starts the job in the background unless it runs; nil runs it inline.
	trigger func() (bool, error)
}

var _ ports.ReviewsSyncAdmin = (*Syncer)(nil)

// Run is the scheduled run (J16) and the run a manual start triggers. It does nothing while the sync is disabled.
// A lease this instance already holds is the one StartManual claimed; otherwise the run claims its own.
func (s *Syncer) Run(ctx context.Context) error {
	if !s.enabled {
		return nil
	}
	now := s.clock.Now()
	held, err := s.store.Renew(ctx, s.holder, now)
	if err != nil {
		s.log.Error("Reviews sync schedule failed", "error", apierr.Describe(err))
		return nil
	}
	if !held {
		claimed, err := s.store.Claim(db.NoTx(ctx), s.holder, now)
		if err != nil {
			s.log.Error("Reviews sync schedule failed", "error", apierr.Describe(err))
			return nil
		}
		if !claimed {
			s.log.Info("Reviews sync skipped: already running")
			return nil
		}
	}
	s.runClaimed(ctx)
	return nil
}

// StartManual claims the lease for the admin (audited in the same transaction) and starts a run in the background.
func (s *Syncer) StartManual(ctx context.Context, adminID uuid.UUID) error {
	if !s.enabled {
		return apierr.BusinessRulef("Reviews sync is disabled")
	}
	var claimed bool
	err := s.db.InNewTx(ctx, func(ctx context.Context) error {
		var err error
		if claimed, err = s.store.claim(ctx, s.holder, s.clock.Now()); err != nil || !claimed {
			return err
		}
		// The audit row is written only by the admin who actually started the run.
		return s.audit.Record(ctx, adminID, audit.ReviewsSyncStarted, AuditTarget, nil)
	})
	if err != nil {
		return err
	}
	if !claimed {
		return apierr.BusinessRulef("Reviews sync is already running")
	}
	if s.trigger == nil {
		return s.Run(db.NoTx(ctx))
	}
	started, err := s.trigger()
	if err != nil || !started {
		if releaseErr := s.store.Release(context.WithoutCancel(ctx), s.holder); releaseErr != nil {
			s.log.Error("Reviews sync lease release failed", "error", apierr.Describe(releaseErr))
		}
		return apierr.BusinessRulef("Reviews sync is already running")
	}
	return nil
}

// State is the provider's state row.
func (s *Syncer) State(ctx context.Context) (ports.ReviewSyncState, error) { return s.store.State(ctx) }

// Counts are the copies of the provider.
func (s *Syncer) Counts(ctx context.Context) (ports.ReviewCopyCounts, error) {
	return s.store.Counts(ctx)
}

// runClaimed runs with the lease held and gives it up at the end.
func (s *Syncer) runClaimed(parent context.Context) {
	ctx, cancel := context.WithCancel(db.NoTx(parent))
	defer cancel()
	renewed := make(chan struct{})
	go s.renew(ctx, cancel, renewed)
	defer func() {
		cancel()
		<-renewed
		// The run's context may be done (shutdown, lost lease); the release still has to go out.
		release, done := context.WithTimeout(context.WithoutCancel(parent), 5*time.Second)
		defer done()
		if err := s.store.Release(release, s.holder); err != nil {
			s.log.Error("Reviews sync lease release failed", "error", apierr.Describe(err))
		}
	}()

	started := time.Now()
	err := s.sync(ctx)
	switch {
	case err == nil:
	case errors.Is(err, errLeaseLost):
		s.log.Warn("Reviews sync stopped: the lease is lost", "durationMs", time.Since(started).Milliseconds())
	case ctx.Err() != nil:
		s.log.Info("Reviews sync stopped", "durationMs", time.Since(started).Milliseconds())
	default:
		var failure *Failure
		if !errors.As(err, &failure) {
			failure = &Failure{Category: Internal}
			var p *persistenceError
			if errors.As(err, &p) {
				failure.Category = Persistence
			}
		}
		s.log.Error("Reviews sync FAILED "+failure.Summary(), "durationMs", time.Since(started).Milliseconds(),
			"error", apierr.Describe(err))
		if recordErr := s.store.RecordFailure(ctx, s.holder, s.clock.Now(), failure.Summary()); recordErr != nil {
			s.log.Error("Reviews sync failure record unavailable", "error", apierr.Describe(recordErr))
		}
	}
}

func (s *Syncer) sync(ctx context.Context) error {
	started := time.Now()
	etag, err := s.store.ETag(ctx)
	if err != nil {
		return err
	}
	registry, err := s.client.Registry(ctx, etag)
	if err != nil {
		return err
	}
	if registry.NotModified {
		if err := s.store.RecordUnchanged(ctx, s.holder, s.clock.Now()); err != nil {
			return err
		}
		st, err := s.store.State(ctx)
		if err != nil {
			return err
		}
		s.logOutcome("UNCHANGED", Result{Teachers: st.TeachersTotal, Reviews: st.ReviewsTotal}, started)
		return nil
	}
	teachers := make([]Teacher, 0, len(registry.TeacherIDs))
	for i, id := range registry.TeacherIDs {
		if i > 0 {
			if err := sleep(ctx, s.delay); err != nil {
				return err
			}
		}
		teacher, err := s.client.Teacher(ctx, id)
		if err != nil {
			return err
		}
		if teacher != nil {
			teachers = append(teachers, *teacher)
		}
	}
	result, err := s.store.ApplySnapshot(ctx, s.holder, Snapshot{ETag: registry.ETag, Teachers: teachers}, s.clock.Now())
	if err != nil {
		return err
	}
	s.logOutcome("UPDATED", result, started)
	return nil
}

// renew extends the lease every LeaseRenewal and cancels the run once it is lost.
func (s *Syncer) renew(ctx context.Context, cancel context.CancelFunc, done chan<- struct{}) {
	defer close(done)
	ticker := time.NewTicker(LeaseRenewal)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			held, err := s.store.Renew(ctx, s.holder, s.clock.Now())
			if err != nil {
				if ctx.Err() == nil {
					s.log.Warn("Reviews sync lease renewal failed", "error", apierr.Describe(err))
				}
				continue
			}
			if !held {
				s.log.Warn("Reviews sync lease lost")
				cancel()
				return
			}
		}
	}
}

func (s *Syncer) logOutcome(outcome string, r Result, started time.Time) {
	s.log.Info("Reviews sync "+outcome, "teachers", r.Teachers, "reviews", r.Reviews, "added", r.Added,
		"updated", r.Updated, "removed", r.Removed, "durationMs", time.Since(started).Milliseconds())
}

func sleep(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
