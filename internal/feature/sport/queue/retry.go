package queue

import (
	"context"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	reportWindow  = 2 * time.Minute
	iosAlertFloor = 5 * time.Minute
	maxUnanswered = 5
)

// nextAttempt runs under the owner lock. An empty executor defers an attempt; exhausted ends
// the entry instead. All intervals are measured from the reservation, never a device clock.
func (s *service) nextAttempt(ctx context.Context, kind queueKind, c candidate, lessonID int64, e entryState, now time.Time) (ex executor, exhausted bool, err error) {
	if e.Attempts >= e.MaxAttempts {
		return "", true, nil
	}
	last := e.LastNotifiedAt
	if last != nil {
		recent, err := s.st.lastReports(ctx, kind, c, lessonID, e.Attempts)
		if err != nil {
			return "", false, err
		}
		if recent.silent == maxUnanswered && !now.Before(last.Add(reportWindow)) {
			return "", true, nil
		}
		if now.Before(last.Add(recent.wait(*last))) {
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

type recentReports struct {
	outcome wire.SportAttemptOutcome
	reason  string
	at      *time.Time
	silent  int
}

func (r recentReports) wait(reserved time.Time) time.Duration {
	if r.at == nil || r.at.After(reserved.Add(reportWindow)) {
		return debounce
	}
	switch r.outcome {
	case wire.SportAttemptOutcomeRejected, wire.SportAttemptOutcomeFull:
		return 0
	case wire.SportAttemptOutcomeFailed:
		switch r.reason {
		case "network", "timeout", "myitmo_error":
			return time.Minute
		}
	}
	return debounce
}

// Inspect at most five consecutive reservations. A gap (e.g. retention), an agent execution
// or a response from any device breaks the silent streak. Only the newest reservation may
// shorten the delay, using its latest report when several installs replied.
func (s *store) lastReports(ctx context.Context, kind queueKind, c candidate, lessonID int64, latest int) (recentReports, error) {
	var r recentReports
	err := s.db.Q(ctx).QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE r.reported_at IS NULL),
		       COALESCE(max(r.outcome) FILTER (WHERE a.attempt = $5), ''),
		       COALESCE(max(r.reason) FILTER (WHERE a.attempt = $5), ''),
		       max(r.reported_at) FILTER (WHERE a.attempt = $5)
		FROM sport_attempts a
		LEFT JOIN LATERAL (
			SELECT outcome, reason, reported_at FROM sport_attempt_reports
			WHERE attempt_id = a.id ORDER BY reported_at DESC, id DESC LIMIT 1
		) r ON true
		WHERE a.queue = $1 AND a.entry_id = $2 AND a.user_id = $3 AND a.lesson_id = $4
			AND a.executor = 'PUSH' AND a.attempt BETWEEN $6 AND $5`,
		string(kind), c.EntryID, c.UserID, lessonID, latest, latest-maxUnanswered+1).
		Scan(&r.silent, &r.outcome, &r.reason, &r.at)
	return r, err
}

// stopUnanswered also retires entries when the lesson stays full. The reservation check
// above remains mandatory: an available place can appear between two of these passes.
func (s *service) stopUnanswered(ctx context.Context) error {
	cutoff := s.now().Add(-reportWindow)
	found, err := s.st.unanswered(ctx, cutoff)
	if err != nil {
		return err
	}
	for _, a := range found {
		if err := s.mayAct(ctx); err != nil {
			return err
		}
		err := s.db.InTx(ctx, func(ctx context.Context) error {
			c := candidate{EntryID: a.EntryID, UserID: a.UserID}
			if ok, err := s.lockCandidate(ctx, c); err != nil || !ok {
				return err
			}
			recent, err := s.st.lastReports(ctx, a.Kind, c, a.LessonID, a.Attempt)
			if err != nil || recent.silent != maxUnanswered {
				return err
			}
			if err := s.fence(ctx); err != nil {
				return fenceFailed(err)
			}
			return s.st.stopIfCurrent(ctx, a, cutoff)
		})
		if err != nil {
			if stopsPass(err) {
				return err
			}
			s.warn("Sport unanswered check failed", err, "entry", a.EntryID)
		}
	}
	return nil
}

type unansweredAttempt struct {
	Kind     queueKind
	EntryID  int64
	UserID   uuid.UUID
	LessonID int64
	Attempt  int
}

// Only consider an entry whose latest push has had time to answer and still has no report.
func (s *store) unanswered(ctx context.Context, cutoff time.Time) ([]unansweredAttempt, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		WITH entries (queue, id, attempts) AS (
			SELECT 'AUTO', id, notification_attempts FROM sport_auto_sign_entries
			WHERE status = 'NOTIFIED' AND NOT is_cancelled AND last_notified_at <= $1 AND notification_attempts >= $2
			UNION ALL
			SELECT 'FREE', id, notification_attempts FROM sport_free_sign_entries
			WHERE status = 'NOTIFIED' AND NOT is_cancelled AND last_notified_at <= $1 AND notification_attempts >= $2
		)
		SELECT a.queue, a.entry_id, a.user_id, a.lesson_id, a.attempt
		FROM entries e JOIN sport_attempts a ON a.queue = e.queue AND a.entry_id = e.id AND a.attempt = e.attempts
		WHERE a.executor = 'PUSH' AND NOT EXISTS (SELECT 1 FROM sport_attempt_reports r WHERE r.attempt_id = a.id)`,
		cutoff, maxUnanswered)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[unansweredAttempt])
}

// Compare the entire reservation identity under the owner lock. Do not overwrite a newer
// attempt, a cancellation, a booking or an expiry that won the race with discovery.
func (s *store) stopIfCurrent(ctx context.Context, a unansweredAttempt, cutoff time.Time) error {
	const update = ` SET status = 'GAVE_UP_NOTIFYING'
		WHERE id = $1 AND user_id = $2 AND notification_attempts = $3 AND last_notified_at <= $4
		AND NOT is_cancelled AND status = 'NOTIFIED' AND `
	statement := "UPDATE sport_free_sign_entries" + update + "lesson_id = $5"
	if a.Kind == kindAuto {
		statement = "UPDATE sport_auto_sign_entries" + update + "real_lesson_id = $5"
	}
	_, err := s.db.Q(ctx).Exec(ctx, statement, a.EntryID, a.UserID, a.Attempt, cutoff, a.LessonID)
	return err
}
