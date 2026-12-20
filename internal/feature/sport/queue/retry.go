package queue

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	reportWindow  = 2 * time.Minute
	iosAlertFloor = 5 * time.Minute
)

// nextAttempt runs under the owner lock. An empty executor defers an attempt; exhausted ends
// the entry instead. All intervals are measured from the reservation, never a device clock.
func (s *service) nextAttempt(ctx context.Context, kind queueKind, c candidate, lessonID int64, e entryState, now time.Time) (ex executor, exhausted bool, err error) {
	if e.Attempts >= e.MaxAttempts {
		return "", true, nil
	}
	last := e.LastNotifiedAt
	if last != nil && now.Before(last.Add(debounce)) {
		delay, err := s.st.retryDelay(ctx, kind, c, lessonID, e.Attempts, *last)
		if err != nil {
			return "", false, err
		}
		if now.Before(last.Add(delay)) {
			return "", false, nil
		}
	}
	ex, err = s.executor(ctx, c.UserID)
	if err != nil {
		return "", false, err
	}
	// A push goes to every reachable device, not just the one that answered last.
	if ex == executorPush && last != nil && now.Before(last.Add(iosAlertFloor)) {
		alerts, err := s.devices.HasAlertingIOSDevice(ctx, c.UserID)
		if err != nil || alerts {
			return "", false, err
		}
	}
	return ex, false, nil
}

// Only the latest device report for this exact push can shorten the normal interval.
// A silent phone may just be offline. Neither it nor a legacy client needs to send a
// report to keep its place in the queue.
func (s *store) retryDelay(ctx context.Context, kind queueKind, c candidate, lessonID int64, latest int, reserved time.Time) (time.Duration, error) {
	var outcome wire.SportAttemptOutcome
	var reason string
	var at time.Time
	err := s.db.Q(ctx).QueryRow(ctx, `
		SELECT r.outcome, COALESCE(r.reason, ''), r.reported_at
		FROM sport_attempts a JOIN sport_attempt_reports r ON r.attempt_id = a.id
		WHERE a.queue = $1 AND a.entry_id = $2 AND a.user_id = $3 AND a.lesson_id = $4
			AND a.executor = 'PUSH' AND a.attempt = $5
		ORDER BY r.reported_at DESC, r.id DESC LIMIT 1`,
		string(kind), c.EntryID, c.UserID, lessonID, latest).Scan(&outcome, &reason, &at)
	if errors.Is(err, pgx.ErrNoRows) {
		return debounce, nil
	}
	if err != nil {
		return 0, err
	}
	if at.After(reserved.Add(reportWindow)) {
		return debounce, nil
	}
	switch outcome {
	case wire.SportAttemptOutcomeRejected, wire.SportAttemptOutcomeFull:
		return 0, nil
	case wire.SportAttemptOutcomeFailed:
		switch reason {
		case "network", "timeout", "myitmo_error":
			return time.Minute, nil
		}
	}
	return debounce, nil
}
