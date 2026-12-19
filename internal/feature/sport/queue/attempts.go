package queue

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Diagnostics of sport attempts (docs/contracts/sport-automation.md, Attempt reports): one sport_attempts row per
// reserved attempt, written in the reservation's transaction, and what devices report happened to it.
// A new BOOKED report satisfies its own entry; other reports inform the next reservation.

// queueKind is the queue of an attempt as sport_attempts.queue and the metrics name it.
type queueKind string

const (
	kindAuto queueKind = "AUTO"
	kindFree queueKind = "FREE"
)

// executor is who executes a reserved attempt, decided once when it is reserved: the owner's devices through a push,
// or the owner's self-hosted agent live for sport through its event log.
type executor string

const (
	executorPush  executor = "PUSH"
	executorAgent executor = "AGENT"
)

// attemptKey is the identity of one reserved attempt on the wire: sport-<queue>:<entryId>:<attempt>. Devices get it as
// the FCM data key `attempt`, agents as the event id, and both hand it back unchanged.
type attemptKey struct {
	Kind    queueKind
	EntryID int64
	Attempt int
}

const attemptKeyMaxLength = 64

var attemptKeyFormat = regexp.MustCompile(`^sport-(auto|free):([1-9][0-9]{0,17}):([1-9][0-9]{0,8})$`)

func (k attemptKey) wire() string {
	return "sport-" + strings.ToLower(string(k.Kind)) + ":" + strconv.FormatInt(k.EntryID, 10) + ":" + strconv.Itoa(k.Attempt)
}

// parseAttemptKey is the key, or false when value is not one Backend could have issued.
func parseAttemptKey(value string) (attemptKey, bool) {
	if len(value) > attemptKeyMaxLength {
		return attemptKey{}, false
	}
	m := attemptKeyFormat.FindStringSubmatch(value)
	if m == nil {
		return attemptKey{}, false
	}
	entry, err := strconv.ParseInt(m[2], 10, 64)
	if err != nil {
		return attemptKey{}, false
	}
	attempt, err := strconv.Atoi(m[3])
	if err != nil {
		return attemptKey{}, false
	}
	return attemptKey{Kind: queueKind(strings.ToUpper(m[1])), EntryID: entry, Attempt: attempt}, true
}

// reporter is the app that reports an attempt, as its X-Client (or X-App-Version) header names it; every part may be
// unknown.
type reporter struct {
	InstallID  *uuid.UUID
	Platform   *client.AppPlatform
	AppVersion *string
}

// reporterOf takes the app's X-Client when it names an app, else its X-App-Version; only X-Client names the install.
func reporterOf(xClient, xAppVersion string) reporter {
	if h := client.ParseClientHeader(xClient); h != nil && h.Kind.IsApp() {
		platform := client.AppPlatformAndroid
		if h.Kind == client.ClientKindIos {
			platform = client.AppPlatformIOS
		}
		version := h.Version
		return reporter{InstallID: h.Install, Platform: &platform, AppVersion: &version}
	}
	if v := client.ParseClientVersion(xAppVersion); v != nil {
		platform, version := v.Platform, v.Version
		return reporter{Platform: &platform, AppVersion: &version}
	}
	return reporter{}
}

const maxReportsPerAttempt = 5 // two phones and a tablet with room to spare

var (
	reportReason   = regexp.MustCompile(`^[a-z0-9_]{1,32}$`)
	earliestReport = time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)
	latestReport   = time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
)

// recordReservation is part of the reservation: a rollback leaves neither the attempt nor its row nor its count.
func (s *service) recordReservation(ctx context.Context, in *intent, reservedAt time.Time) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	if _, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO sport_attempts
			(queue, entry_id, attempt, user_id, lesson_id, executor, reserved_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		string(in.Kind), in.EntryID, in.Attempt, in.UserID, in.LessonID, string(in.Executor), reservedAt); err != nil {
		return err
	}
	s.reserved.Inc(ctx, string(in.Kind), string(in.Executor))
	return nil
}

// report stores req once per attempt and install; a repeat changes nothing. An attempt that is unknown or not the
// caller's is 404, whichever it is. Returns whether the report was stored now.
func (s *service) report(ctx context.Context, userID uuid.UUID, req wire.SportAttemptReportRequest, rep reporter) (bool, error) {
	key, ok := parseAttemptKey(req.Attempt)
	if !ok {
		return false, apierr.InvalidRequestDataf("attempt is not a sport attempt key")
	}
	if req.Reason != nil && !reportReason.MatchString(*req.Reason) {
		return false, apierr.InvalidRequestDataf("reason must be 1-32 characters of [a-z0-9_]")
	}
	if err := checkReportInstant("receivedAt", req.ReceivedAt.Time); err != nil {
		return false, err
	}
	if req.StartedAt != nil {
		if err := checkReportInstant("startedAt", req.StartedAt.Time); err != nil {
			return false, err
		}
	}
	if err := checkReportInstant("finishedAt", req.FinishedAt.Time); err != nil {
		return false, err
	}
	var stored bool
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		// Same lock order as reservation and account deletion: owner first, then the attempt.
		if err := s.lockOwner(ctx, userID); err != nil {
			return err
		}
		q := s.db.Q(ctx)
		// The lock makes the per-attempt cap exact under concurrent reports of the same attempt.
		var attemptID, lessonID int64
		var reservedFor executor
		err := q.QueryRow(ctx, `SELECT id, lesson_id, executor FROM sport_attempts
			WHERE queue = $1 AND entry_id = $2 AND attempt = $3 AND user_id = $4 FOR UPDATE`,
			string(key.Kind), key.EntryID, key.Attempt, userID).Scan(&attemptID, &lessonID, &reservedFor)
		if errors.Is(err, pgx.ErrNoRows) {
			return apierr.NotFoundf("Attempt not found")
		}
		if err != nil {
			return err
		}
		if lessonID != req.LessonID {
			return apierr.InvalidRequestDataf("lessonId is not the lesson of the attempt")
		}
		var count int
		if err := q.QueryRow(ctx, `SELECT count(*) FROM sport_attempt_reports WHERE attempt_id = $1`,
			attemptID).Scan(&count); err != nil {
			return err
		}
		if count >= maxReportsPerAttempt {
			return nil
		}
		var platform *string
		if rep.Platform != nil {
			p := string(*rep.Platform)
			platform = &p
		}
		var startedAt *time.Time
		if req.StartedAt != nil {
			startedAt = &req.StartedAt.Time
		}
		tag, err := q.Exec(ctx, `INSERT INTO sport_attempt_reports (attempt_id, install_id, platform, app_version,
				outcome, reason, received_at, started_at, finished_at, reported_at, priority, original_priority)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
			ON CONFLICT ON CONSTRAINT uq_sport_attempt_reports DO NOTHING`,
			attemptID, rep.InstallID, platform, rep.AppVersion, string(req.Outcome), req.Reason, req.ReceivedAt.Time,
			startedAt, req.FinishedAt.Time, s.now(), priorityName(req.Priority), priorityName(req.OriginalPriority))
		if err != nil {
			return err
		}
		stored = tag.RowsAffected() == 1
		if stored {
			if reservedFor == executorPush && req.Outcome == wire.SportAttemptOutcomeBooked {
				if err := s.satisfyReportedEntry(ctx, userID, key, lessonID); err != nil {
					return err
				}
			}
			s.reports.Inc(ctx, string(key.Kind), string(req.Outcome))
			if count == 0 {
				s.firstReports.Inc(ctx, string(key.Kind), "")
			}
			if req.OriginalPriority != nil && req.Priority != nil {
				s.priorities.Inc(ctx, string(*req.OriginalPriority), string(*req.Priority))
			}
		}
		return nil
	})
	return stored, err
}

// The owner is already locked. A delayed report is still recorded, but never changes another
// entry for the same lesson, even if the user cancelled and joined the queue again.
func (s *service) satisfyReportedEntry(ctx context.Context, userID uuid.UUID, key attemptKey, lessonID int64) error {
	if key.Kind == kindAuto {
		e, err := s.st.findAuto(ctx, key.EntryID)
		if err != nil || e == nil || e.UserID != userID || e.RealLessonID == nil || *e.RealLessonID != lessonID {
			return err
		}
		if satisfyEntry(&e.entryState, s.now()) {
			return s.st.updateAuto(ctx, e)
		}
		return nil
	}
	e, err := s.st.findFree(ctx, key.EntryID)
	if err != nil || e == nil || e.UserID != userID || e.LessonID != lessonID {
		return err
	}
	if satisfyEntry(&e.entryState, s.now()) {
		return s.st.updateFree(ctx, e)
	}
	return nil
}

func priorityName(p *wire.SportAttemptPriority) *string {
	if p == nil {
		return nil
	}
	v := string(*p)
	return &v
}

// checkReportInstant: a device clock may be off by any amount and is stored as sent; only a value no clock shows is
// refused.
func checkReportInstant(field string, t time.Time) error {
	if t.Before(earliestReport) || !t.Before(latestReport) {
		return apierr.InvalidRequestDataf("%s must be between 2000 and 2100", field)
	}
	return nil
}

// deleteAttemptsBefore deletes at most limit attempts reserved before cutoff with their reports; returns the attempts
// deleted.
func (s *service) deleteAttemptsBefore(ctx context.Context, cutoff time.Time, limit int) (int, error) {
	var n int
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		tag, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM sport_attempts WHERE id IN
			(SELECT id FROM sport_attempts WHERE reserved_at < $1 ORDER BY id LIMIT $2)`, cutoff, limit)
		n = int(tag.RowsAffected())
		return err
	})
	return n, err
}
