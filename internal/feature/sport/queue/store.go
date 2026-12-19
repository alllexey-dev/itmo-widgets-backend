package queue

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// store is the SQL of the queue tables: sport_auto_sign_entries, sport_free_sign_entries, sport_slot_subscriptions,
// sport_slot_occurrences, sport_attempts and sport_attempt_reports. Every method runs on the transaction of ctx or the
// pool (db.Q). Entries are loaded whole and written back whole, as Hibernate's dirty checking wrote every updatable
// column of a changed entity; the frozen prediction columns are never updated.
type store struct {
	db *db.DB
}

// candidate is what scheduler discovery returns: ids only, every write reloads the entry under its owner's lock.
type candidate struct {
	EntryID int64
	UserID  uuid.UUID
}

// entryState is the mutable part of an entry of either kind.
type entryState struct {
	Status          wire.QueueEntryStatus
	Cancelled       bool
	CreatedAt       time.Time
	FirstNotifiedAt *time.Time
	LastNotifiedAt  *time.Time
	CancelledAt     *time.Time
	SatisfiedAt     *time.Time
	ExpiredAt       *time.Time
	MaxAttempts     int
	Attempts        int
}

func (e *entryState) normalize() {
	e.CreatedAt = e.CreatedAt.UTC()
	for _, p := range []**time.Time{&e.FirstNotifiedAt, &e.LastNotifiedAt, &e.CancelledAt, &e.SatisfiedAt, &e.ExpiredAt} {
		if *p != nil {
			t := (**p).UTC()
			*p = &t
		}
	}
}

// autoEntry is a row of sport_auto_sign_entries.
type autoEntry struct {
	ID                int64
	UserID            uuid.UUID
	PrototypeLessonID int64
	RealLessonID      *int64
	Pred              prediction
	entryState
}

// freeEntry is a row of sport_free_sign_entries.
type freeEntry struct {
	ID        int64
	UserID    uuid.UUID
	LessonID  int64
	ForceSign bool
	entryState
}

var notifiableStatuses = []wire.QueueEntryStatus{wire.QueueEntryStatusWaiting, wire.QueueEntryStatusNotified}

func notifiable(s wire.QueueEntryStatus) bool {
	return s == wire.QueueEntryStatusWaiting || s == wire.QueueEntryStatusNotified
}

// Auto entries.

const autoColumns = `id, user_id, prototype_lesson_id, real_lesson_id,
	target_section_id, target_section_name, target_section_level, target_lesson_level, target_type_id,
	target_time_slot_id, target_building_id, target_teacher_isu, target_teacher_name, target_room_id, target_room_name,
	target_starts_at, target_ends_at, predicted_starts_at, predicted_ends_at, match_key,
	status, is_cancelled, created_at, first_notified_at, last_notified_at, cancelled_at, satisfied_at, expired_at,
	max_notification_attempts, notification_attempts`

func scanAuto(row pgx.Row) (autoEntry, error) {
	var e autoEntry
	p := &e.Pred
	err := row.Scan(&e.ID, &e.UserID, &e.PrototypeLessonID, &e.RealLessonID,
		&p.SectionID, &p.SectionName, &p.SectionLevel, &p.LessonLevel, &p.TypeID,
		&p.TimeSlotID, &p.BuildingID, &p.TeacherISU, &p.TeacherName, &p.RoomID, &p.RoomName,
		&p.Start, &p.End, &p.PredictedStart, &p.PredictedEnd, &p.MatchKey,
		&e.Status, &e.Cancelled, &e.CreatedAt, &e.FirstNotifiedAt, &e.LastNotifiedAt, &e.CancelledAt, &e.SatisfiedAt,
		&e.ExpiredAt, &e.MaxAttempts, &e.Attempts)
	if err != nil {
		return e, err
	}
	p.Start, p.End, p.PredictedStart, p.PredictedEnd = p.Start.UTC(), p.End.UTC(), p.PredictedStart.UTC(), p.PredictedEnd.UTC()
	e.normalize()
	return e, nil
}

func (s *store) autoOne(ctx context.Context, sql string, args ...any) (*autoEntry, error) {
	e, err := scanAuto(s.db.Q(ctx).QueryRow(ctx, sql, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *store) autoList(ctx context.Context, sql string, args ...any) ([]autoEntry, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []autoEntry
	for rows.Next() {
		e, err := scanAuto(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *store) findAuto(ctx context.Context, id int64) (*autoEntry, error) {
	return s.autoOne(ctx, `SELECT `+autoColumns+` FROM sport_auto_sign_entries WHERE id = $1`, id)
}

func (s *store) notCancelledAuto(ctx context.Context, userID uuid.UUID, prototypeLessonID int64) (*autoEntry, error) {
	return s.autoOne(ctx, `SELECT `+autoColumns+` FROM sport_auto_sign_entries
		WHERE user_id = $1 AND prototype_lesson_id = $2 AND NOT is_cancelled`, userID, prototypeLessonID)
}

func (s *store) notCancelledAutoByRealLesson(ctx context.Context, userID uuid.UUID, realLessonID int64) ([]autoEntry, error) {
	return s.autoList(ctx, `SELECT `+autoColumns+` FROM sport_auto_sign_entries
		WHERE user_id = $1 AND real_lesson_id = $2 AND NOT is_cancelled`, userID, realLessonID)
}

// recentAuto are the entries to show a user: those whose predicted lesson has not started yet, newest first.
func (s *store) recentAuto(ctx context.Context, userID uuid.UUID, cutoff time.Time) ([]autoEntry, error) {
	return s.autoList(ctx, `SELECT `+autoColumns+` FROM sport_auto_sign_entries
		WHERE user_id = $1 AND predicted_starts_at >= $2 AND NOT is_cancelled
		ORDER BY created_at DESC, id DESC`, userID, cutoff)
}

func (s *store) autoByPrototypes(ctx context.Context, prototypeIDs []int64, statuses []wire.QueueEntryStatus) ([]autoEntry, error) {
	if len(prototypeIDs) == 0 {
		return nil, nil
	}
	return s.autoList(ctx, `SELECT `+autoColumns+` FROM sport_auto_sign_entries
		WHERE prototype_lesson_id = ANY($1) AND status = ANY($2) AND NOT is_cancelled
		ORDER BY created_at ASC, id ASC`, prototypeIDs, statusNames(statuses))
}

// activeWindow is the usage of the monthly limit: an entry is active while it waits for a notification, or once its
// first notification falls within the window.
const activeWindow = `((status = 'WAITING' AND NOT is_cancelled) OR (first_notified_at IS NOT NULL AND first_notified_at >= $2))`

func (s *store) countActiveAutoInWindow(ctx context.Context, userID uuid.UUID, cutoff time.Time) (int, error) {
	var n int
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM sport_auto_sign_entries WHERE user_id = $1 AND `+activeWindow,
		userID, cutoff).Scan(&n)
	return n, err
}

func (s *store) oldestActiveAuto(ctx context.Context, userID uuid.UUID, cutoff time.Time) (*autoEntry, error) {
	return s.autoOne(ctx, `SELECT `+autoColumns+` FROM sport_auto_sign_entries WHERE user_id = $1 AND `+activeWindow+`
		ORDER BY COALESCE(first_notified_at, created_at) ASC LIMIT 1`, userID, cutoff)
}

// currentAutoQueues are the counts of non-cancelled waiting or notified entries per prototype and real lesson. The
// Kotlin GROUP BY had no ORDER BY; the order here is fixed so the answer is stable.
func (s *store) currentAutoQueues(ctx context.Context) ([]wire.SportAutoSignQueue, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT prototype_lesson_id, CAST(count(*) AS int), real_lesson_id
		FROM sport_auto_sign_entries
		WHERE (status = 'WAITING' OR status = 'NOTIFIED') AND NOT is_cancelled
		GROUP BY prototype_lesson_id, real_lesson_id
		ORDER BY prototype_lesson_id, real_lesson_id NULLS FIRST`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []wire.SportAutoSignQueue{}
	for rows.Next() {
		q := wire.SportAutoSignQueue{Type: wire.SportQueueTypeAuto}
		if err := rows.Scan(&q.LessonID, &q.Total, &q.RealLessonID); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *store) candidates(ctx context.Context, sql string, args ...any) ([]candidate, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []candidate
	for rows.Next() {
		var c candidate
		if err := rows.Scan(&c.EntryID, &c.UserID); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// unresolvedCandidates are the waiting forecasts of matchKey not bound to a lesson yet, FIFO. The rule lives only in
// the Go key functions; a NULL stored key never equals anything.
func (s *store) unresolvedCandidates(ctx context.Context, key string) ([]candidate, error) {
	return s.candidates(ctx, `SELECT id, user_id FROM sport_auto_sign_entries
		WHERE status = 'WAITING' AND NOT is_cancelled AND real_lesson_id IS NULL AND match_key = $1
		ORDER BY created_at ASC, id ASC`, key)
}

// Read each queue once per poll, not once per lesson with places. A reservation still rechecks
// the candidate under the owner lock. Each lesson's slice keeps the SQL FIFO order.
func (s *store) byLesson(ctx context.Context, sql string, ids []int64) (map[int64][]candidate, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.db.Q(ctx).Query(ctx, sql, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := make(map[int64][]candidate)
	for rows.Next() {
		var id int64
		var c candidate
		if err := rows.Scan(&id, &c.EntryID, &c.UserID); err != nil {
			return nil, err
		}
		out[id] = append(out[id], c)
	}
	return out, rows.Err()
}

func (s *store) boundCandidates(ctx context.Context, ids []int64) (map[int64][]candidate, error) {
	return s.byLesson(ctx, `SELECT real_lesson_id, id, user_id FROM sport_auto_sign_entries
		WHERE real_lesson_id = ANY($1) AND status IN ('WAITING', 'NOTIFIED') AND NOT is_cancelled
		ORDER BY created_at ASC, id ASC`, ids)
}

func (s *store) expiredAutoCandidates(ctx context.Context, cutoff time.Time) ([]candidate, error) {
	return s.candidates(ctx, `SELECT id, user_id FROM sport_auto_sign_entries
		WHERE status IN ('WAITING', 'NOTIFIED') AND NOT is_cancelled AND predicted_ends_at <= $1
		ORDER BY created_at ASC, id ASC`, cutoff)
}

func (s *store) countActiveAuto(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM sport_auto_sign_entries
		WHERE status IN ('WAITING', 'NOTIFIED') AND NOT is_cancelled`).Scan(&n)
	return n, err
}

func (s *store) insertAuto(ctx context.Context, e *autoEntry) error {
	p := e.Pred
	return s.db.Q(ctx).QueryRow(ctx, `INSERT INTO sport_auto_sign_entries (user_id, prototype_lesson_id, real_lesson_id,
			target_section_id, target_section_name, target_section_level, target_lesson_level, target_type_id,
			target_time_slot_id, target_building_id, target_teacher_isu, target_teacher_name, target_room_id,
			target_room_name, target_starts_at, target_ends_at, predicted_starts_at, predicted_ends_at, match_key,
			status, is_cancelled, created_at, first_notified_at, last_notified_at, cancelled_at, satisfied_at, expired_at,
			max_notification_attempts, notification_attempts)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22, $23,
			$24, $25, $26, $27, $28, $29)
		RETURNING id`,
		e.UserID, e.PrototypeLessonID, e.RealLessonID,
		p.SectionID, p.SectionName, p.SectionLevel, p.LessonLevel, p.TypeID,
		p.TimeSlotID, p.BuildingID, p.TeacherISU, p.TeacherName, p.RoomID,
		p.RoomName, p.Start, p.End, p.PredictedStart, p.PredictedEnd, p.MatchKey,
		string(e.Status), e.Cancelled, e.CreatedAt, e.FirstNotifiedAt, e.LastNotifiedAt, e.CancelledAt, e.SatisfiedAt,
		e.ExpiredAt, e.MaxAttempts, e.Attempts).Scan(&e.ID)
}

func (s *store) updateAuto(ctx context.Context, e *autoEntry) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE sport_auto_sign_entries SET real_lesson_id = $2, status = $3, is_cancelled = $4,
			first_notified_at = $5, last_notified_at = $6, cancelled_at = $7, satisfied_at = $8, expired_at = $9,
			max_notification_attempts = $10, notification_attempts = $11
		WHERE id = $1`,
		e.ID, e.RealLessonID, string(e.Status), e.Cancelled, e.FirstNotifiedAt, e.LastNotifiedAt, e.CancelledAt,
		e.SatisfiedAt, e.ExpiredAt, e.MaxAttempts, e.Attempts)
	return err
}

// Free entries.

const freeColumns = `e.id, e.user_id, e.lesson_id, e.force_sign,
	e.status, e.is_cancelled, e.created_at, e.first_notified_at, e.last_notified_at, e.cancelled_at, e.satisfied_at,
	e.expired_at, e.max_notification_attempts, e.notification_attempts`

func scanFree(row pgx.Row) (freeEntry, error) {
	var e freeEntry
	err := row.Scan(&e.ID, &e.UserID, &e.LessonID, &e.ForceSign,
		&e.Status, &e.Cancelled, &e.CreatedAt, &e.FirstNotifiedAt, &e.LastNotifiedAt, &e.CancelledAt, &e.SatisfiedAt,
		&e.ExpiredAt, &e.MaxAttempts, &e.Attempts)
	if err != nil {
		return e, err
	}
	e.normalize()
	return e, nil
}

func (s *store) freeOne(ctx context.Context, sql string, args ...any) (*freeEntry, error) {
	e, err := scanFree(s.db.Q(ctx).QueryRow(ctx, sql, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &e, nil
}

func (s *store) freeList(ctx context.Context, sql string, args ...any) ([]freeEntry, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []freeEntry
	for rows.Next() {
		e, err := scanFree(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *store) findFree(ctx context.Context, id int64) (*freeEntry, error) {
	return s.freeOne(ctx, `SELECT `+freeColumns+` FROM sport_free_sign_entries e WHERE e.id = $1`, id)
}

func (s *store) notCancelledFree(ctx context.Context, userID uuid.UUID, lessonID int64) (*freeEntry, error) {
	return s.freeOne(ctx, `SELECT `+freeColumns+` FROM sport_free_sign_entries e
		WHERE e.user_id = $1 AND e.lesson_id = $2 AND NOT e.is_cancelled`, userID, lessonID)
}

// recentFree are the entries to show a user: those whose lesson has not ended yet, newest first.
func (s *store) recentFree(ctx context.Context, userID uuid.UUID, cutoff time.Time) ([]freeEntry, error) {
	return s.freeList(ctx, `SELECT `+freeColumns+` FROM sport_free_sign_entries e
		JOIN sport_lessons l ON l.id = e.lesson_id
		WHERE e.user_id = $1 AND l.ends_at >= $2 AND NOT e.is_cancelled
		ORDER BY e.created_at DESC, e.id DESC`, userID, cutoff)
}

func (s *store) freeByLessons(ctx context.Context, lessonIDs []int64, statuses []wire.QueueEntryStatus) ([]freeEntry, error) {
	if len(lessonIDs) == 0 {
		return nil, nil
	}
	return s.freeList(ctx, `SELECT `+freeColumns+` FROM sport_free_sign_entries e
		WHERE e.lesson_id = ANY($1) AND e.status = ANY($2) AND NOT e.is_cancelled
		ORDER BY e.created_at ASC, e.id ASC`, lessonIDs, statusNames(statuses))
}

// currentFreeQueues: like currentAutoQueues, ordered for a stable answer where Kotlin's GROUP BY had no order.
func (s *store) currentFreeQueues(ctx context.Context) ([]wire.SportFreeSignQueue, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT lesson_id, CAST(count(*) AS int) FROM sport_free_sign_entries
		WHERE (status = 'WAITING' OR status = 'NOTIFIED') AND NOT is_cancelled
		GROUP BY lesson_id ORDER BY lesson_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []wire.SportFreeSignQueue{}
	for rows.Next() {
		q := wire.SportFreeSignQueue{Type: wire.SportQueueTypeFree}
		if err := rows.Scan(&q.LessonID, &q.Total); err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}

func (s *store) freeCandidates(ctx context.Context, ids []int64) (map[int64][]candidate, error) {
	return s.byLesson(ctx, `SELECT lesson_id, id, user_id FROM sport_free_sign_entries
		WHERE lesson_id = ANY($1) AND status IN ('WAITING', 'NOTIFIED') AND NOT is_cancelled
		ORDER BY created_at ASC, id ASC`, ids)
}

// expiredFreeCandidates is deliberately a superset, not the rule: a free deadline tracks a lesson that a catalog
// refresh can still move, so it cannot be frozen as a forecast is. freeExpiryHorizon bounds every expired entry of
// either kind, and the expiry applies the rule itself under the owner lock.
func (s *store) expiredFreeCandidates(ctx context.Context, horizon time.Time) ([]candidate, error) {
	return s.candidates(ctx, `SELECT e.id, e.user_id FROM sport_free_sign_entries e
		JOIN sport_lessons l ON l.id = e.lesson_id
		WHERE e.status IN ('WAITING', 'NOTIFIED') AND NOT e.is_cancelled AND l.starts_at <= $1
		ORDER BY e.created_at ASC, e.id ASC`, horizon)
}

func (s *store) countActiveFree(ctx context.Context) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM sport_free_sign_entries
		WHERE status IN ('WAITING', 'NOTIFIED') AND NOT is_cancelled`).Scan(&n)
	return n, err
}

func (s *store) insertFree(ctx context.Context, e *freeEntry) error {
	return s.db.Q(ctx).QueryRow(ctx, `INSERT INTO sport_free_sign_entries (user_id, lesson_id, status, is_cancelled,
			created_at, first_notified_at, last_notified_at, cancelled_at, satisfied_at, expired_at, force_sign,
			notification_attempts, max_notification_attempts)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING id`,
		e.UserID, e.LessonID, string(e.Status), e.Cancelled, e.CreatedAt, e.FirstNotifiedAt, e.LastNotifiedAt,
		e.CancelledAt, e.SatisfiedAt, e.ExpiredAt, e.ForceSign, e.Attempts, e.MaxAttempts).Scan(&e.ID)
}

func (s *store) updateFree(ctx context.Context, e *freeEntry) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE sport_free_sign_entries SET status = $2, is_cancelled = $3,
			first_notified_at = $4, last_notified_at = $5, cancelled_at = $6, satisfied_at = $7, expired_at = $8,
			notification_attempts = $9, max_notification_attempts = $10
		WHERE id = $1`,
		e.ID, string(e.Status), e.Cancelled, e.FirstNotifiedAt, e.LastNotifiedAt, e.CancelledAt, e.SatisfiedAt,
		e.ExpiredAt, e.Attempts, e.MaxAttempts)
	return err
}

func statusNames(statuses []wire.QueueEntryStatus) []string {
	names := make([]string, len(statuses))
	for i, s := range statuses {
		names[i] = string(s)
	}
	return names
}
