package queue

import (
	"context"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
)

// The jobs of the queues (docs/go-rewrite/jobs-and-integrations.md): J4 and J5 expire entries, J7 deletes old
// attempts. Unanswered pushes also retire when no new place opens. Every expiry rechecks its entry under
// the owner lock, so a failing entry is logged and the rest go on, as Kotlin's safely did.

// maxRetentionBatches bounds one retention run.
const maxRetentionBatches = 100

func (s *service) jobs() []sched.Job {
	return []sched.Job{
		{Name: "sport.free-expiry", Cron: "0 0 * * * *", Run: s.expireFreeEntries},
		{Name: "sport.auto-expiry", Cron: "0 0 * * * *", Run: s.expireAutoEntries},
		{Name: "sport.attempt-retention", Cron: "0 25 4 * * *", Run: s.cleanupAttempts},
		{Name: "sport.unanswered", Every: time.Minute, InitialDelay: time.Minute, Run: s.stopUnanswered},
	}
}

// expireFreeEntries is J4: free entries past their deadline.
func (s *service) expireFreeEntries(ctx context.Context) error {
	found, err := s.st.expiredFreeCandidates(ctx, freeExpiryHorizon(s.now()))
	if err != nil {
		return err
	}
	for _, c := range found {
		if err := s.mayAct(ctx); err != nil {
			return err
		}
		if err := s.expireFree(ctx, c); err != nil {
			s.warn("Sport free expiry failed", err, "entry", c.EntryID)
		}
	}
	return nil
}

// expireAutoEntries is J5: auto entries past their predicted end.
func (s *service) expireAutoEntries(ctx context.Context) error {
	found, err := s.st.expiredAutoCandidates(ctx, s.now())
	if err != nil {
		return err
	}
	for _, c := range found {
		if err := s.mayAct(ctx); err != nil {
			return err
		}
		if err := s.expireAuto(ctx, c); err != nil {
			s.warn("Sport auto expiry failed", err, "entry", c.EntryID)
		}
	}
	return nil
}

// cleanupAttempts is J7: attempts and their reports older than the retention, in bounded batches that commit one by
// one. Returns the attempts deleted.
func (s *service) cleanupAttempts(ctx context.Context) error {
	_, err := s.deleteOldAttempts(ctx)
	return err
}

func (s *service) deleteOldAttempts(ctx context.Context) (int64, error) {
	cutoff := s.now().Add(-time.Duration(s.attemptDays) * 24 * time.Hour)
	var total int64
	for range maxRetentionBatches {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		deleted, err := s.deleteAttemptsBefore(ctx, cutoff, s.retentionBatch)
		if err != nil {
			return total, err
		}
		total += int64(deleted)
		if deleted < s.retentionBatch {
			break
		}
	}
	return total, nil
}
