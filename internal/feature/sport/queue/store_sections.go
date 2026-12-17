package queue

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Section subscriptions and occurrences (sport_slot_subscriptions, sport_slot_occurrences).

type subscriptionStatus string

const (
	subscriptionActive  subscriptionStatus = "ACTIVE"
	subscriptionStopped subscriptionStatus = "STOPPED"
)

// subscription is a user's section: the slot of its source lesson, the same lesson every two weeks.
type subscription struct {
	ID             int64
	UserID         uuid.UUID
	SlotKey        string
	SourceLessonID int64
	CreatedAt      time.Time
	// LastOpenedEnd is the end of the latest occurrence whose prototype was published.
	LastOpenedEnd time.Time
	Status        subscriptionStatus
	StopReason    *wire.SportSectionStopReason
	StoppedAt     *time.Time
}

func (s *subscription) active() bool { return s.Status == subscriptionActive }

// opened records that the slot published the prototype of an occurrence ending at end: it is still in the timetable.
func (s *subscription) opened(end time.Time) {
	if end.After(s.LastOpenedEnd) {
		s.LastOpenedEnd = end
	}
}

func (s *subscription) stop(reason wire.SportSectionStopReason, now time.Time) {
	if !s.active() {
		return
	}
	s.Status = subscriptionStopped
	s.StopReason = &reason
	s.StoppedAt = &now
}

// occurrence is one handled occurrence of a section; the unique (subscription, start) row is the idempotency key.
type occurrence struct {
	ID             int64
	SubscriptionID int64
	Start          time.Time
	End            time.Time
	State          wire.SportSectionOccurrenceState
	EntryID        *int64
}

const subscriptionColumns = `id, user_id, slot_key, source_lesson_id, created_at, last_opened_ends_at, status, stop_reason,
	stopped_at`

func scanSubscription(row pgx.Row) (subscription, error) {
	var s subscription
	err := row.Scan(&s.ID, &s.UserID, &s.SlotKey, &s.SourceLessonID, &s.CreatedAt, &s.LastOpenedEnd, &s.Status,
		&s.StopReason, &s.StoppedAt)
	s.CreatedAt, s.LastOpenedEnd = s.CreatedAt.UTC(), s.LastOpenedEnd.UTC()
	if s.StoppedAt != nil {
		t := s.StoppedAt.UTC()
		s.StoppedAt = &t
	}
	return s, err
}

func (s *store) subscriptionOne(ctx context.Context, sql string, args ...any) (*subscription, error) {
	sub, err := scanSubscription(s.db.Q(ctx).QueryRow(ctx, sql, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &sub, nil
}

func (s *store) findSubscription(ctx context.Context, id int64) (*subscription, error) {
	return s.subscriptionOne(ctx, `SELECT `+subscriptionColumns+` FROM sport_slot_subscriptions WHERE id = $1`, id)
}

func (s *store) activeSubscription(ctx context.Context, userID uuid.UUID, slotKey string) (*subscription, error) {
	return s.subscriptionOne(ctx, `SELECT `+subscriptionColumns+` FROM sport_slot_subscriptions
		WHERE user_id = $1 AND slot_key = $2 AND status = 'ACTIVE'`, userID, slotKey)
}

func (s *store) activeSubscriptionsOf(ctx context.Context, userID uuid.UUID) ([]subscription, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+subscriptionColumns+` FROM sport_slot_subscriptions
		WHERE user_id = $1 AND status = 'ACTIVE' ORDER BY created_at, id`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []subscription
	for rows.Next() {
		sub, err := scanSubscription(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, sub)
	}
	return out, rows.Err()
}

func (s *store) countActiveSubscriptions(ctx context.Context, slotKey string) (int, error) {
	var n int
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM sport_slot_subscriptions
		WHERE slot_key = $1 AND status = 'ACTIVE'`, slotKey).Scan(&n)
	return n, err
}

// countActiveAhead is the subscribers ahead in the slot's queue: subscription order, ties by id.
func (s *store) countActiveAhead(ctx context.Context, slotKey string, createdAt time.Time, id int64) (int, error) {
	var n int
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT count(*) FROM sport_slot_subscriptions
		WHERE slot_key = $1 AND status = 'ACTIVE' AND (created_at < $2 OR (created_at = $2 AND id < $3))`,
		slotKey, createdAt, id).Scan(&n)
	return n, err
}

// sectionCandidate is scheduler discovery in the slots' queue order: ids only, each subscription is reloaded under
// its owner's lock.
type sectionCandidate struct {
	SubscriptionID int64
	UserID         uuid.UUID
	SlotKey        string
}

func (s *store) activeSectionCandidates(ctx context.Context) ([]sectionCandidate, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT id, user_id, slot_key FROM sport_slot_subscriptions
		WHERE status = 'ACTIVE' ORDER BY created_at, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []sectionCandidate
	for rows.Next() {
		var c sectionCandidate
		if err := rows.Scan(&c.SubscriptionID, &c.UserID, &c.SlotKey); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *store) insertSubscription(ctx context.Context, sub *subscription) error {
	return s.db.Q(ctx).QueryRow(ctx, `INSERT INTO sport_slot_subscriptions (user_id, slot_key, source_lesson_id,
			last_opened_ends_at, status, stop_reason, stopped_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		sub.UserID, sub.SlotKey, sub.SourceLessonID, sub.LastOpenedEnd, string(sub.Status), sub.StopReason, sub.StoppedAt,
		sub.CreatedAt).Scan(&sub.ID)
}

func (s *store) updateSubscription(ctx context.Context, sub *subscription) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE sport_slot_subscriptions SET last_opened_ends_at = $2, status = $3,
		stop_reason = $4, stopped_at = $5 WHERE id = $1`,
		sub.ID, sub.LastOpenedEnd, string(sub.Status), sub.StopReason, sub.StoppedAt)
	return err
}

const occurrenceColumns = `id, subscription_id, starts_at, ends_at, state, entry_id`

func scanOccurrence(row pgx.Row) (occurrence, error) {
	var o occurrence
	err := row.Scan(&o.ID, &o.SubscriptionID, &o.Start, &o.End, &o.State, &o.EntryID)
	o.Start, o.End = o.Start.UTC(), o.End.UTC()
	return o, err
}

func (s *store) findOccurrence(ctx context.Context, subscriptionID int64, start time.Time) (*occurrence, error) {
	o, err := scanOccurrence(s.db.Q(ctx).QueryRow(ctx, `SELECT `+occurrenceColumns+` FROM sport_slot_occurrences
		WHERE subscription_id = $1 AND starts_at = $2`, subscriptionID, start))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &o, nil
}

func (s *store) occurrencesEndingAfter(ctx context.Context, subscriptionID int64, after time.Time) ([]occurrence, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+occurrenceColumns+` FROM sport_slot_occurrences
		WHERE subscription_id = $1 AND ends_at > $2`, subscriptionID, after)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []occurrence
	for rows.Next() {
		o, err := scanOccurrence(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// queuedEntryIDs is which of entryIDs a section queued: the section side of a lesson's auto queue.
func (s *store) queuedEntryIDs(ctx context.Context, entryIDs []int64) (map[int64]struct{}, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT entry_id FROM sport_slot_occurrences
		WHERE state = 'QUEUED' AND entry_id = ANY($1)`, entryIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	ids := map[int64]struct{}{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids[id] = struct{}{}
	}
	return ids, rows.Err()
}

func (s *store) insertOccurrence(ctx context.Context, o *occurrence) error {
	return s.db.Q(ctx).QueryRow(ctx, `INSERT INTO sport_slot_occurrences (subscription_id, starts_at, ends_at, state,
		entry_id) VALUES ($1, $2, $3, $4, $5) RETURNING id`,
		o.SubscriptionID, o.Start, o.End, string(o.State), o.EntryID).Scan(&o.ID)
}

func (s *store) updateOccurrence(ctx context.Context, o *occurrence) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE sport_slot_occurrences SET state = $2, entry_id = $3 WHERE id = $1`,
		o.ID, string(o.State), o.EntryID)
	return err
}

func (s *store) deleteOccurrence(ctx context.Context, id int64) error {
	_, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM sport_slot_occurrences WHERE id = $1`, id)
	return err
}
