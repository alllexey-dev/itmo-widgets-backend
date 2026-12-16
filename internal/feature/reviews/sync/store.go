package reviewsync

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// provider is the one provider the sync copies.
const provider = ports.ReviewProviderReviewsWorkGd

// The work lease of the sync. A run renews it every LeaseRenewal; another instance takes it over only once it has
// expired. A row that a Kotlin process claimed carries no holder: it is free when it was claimed more than
// kotlinStale ago, the Kotlin stale rule.
const (
	LeaseTTL     = 10 * time.Minute
	LeaseRenewal = 2 * time.Minute
	kotlinStale  = 6 * time.Hour
	errorLength  = 300
)

// errLeaseLost is a write refused because this holder no longer holds the lease: nothing was written.
var errLeaseLost = errors.New("reviewsync: the sync lease is lost")

// Snapshot is every teacher the provider still knows, in registry order, fetched completely before anything is written.
type Snapshot struct {
	ETag     *string
	Teachers []Teacher
}

// Result is what a snapshot changed and the totals after it.
type Result struct {
	Added, Updated, Removed, Teachers, Reviews int
}

// Store keeps external_review_sync_state and external_teacher_reviews. The lease and record methods commit on their
// own; the readers join the caller's tx.
type Store struct {
	db *db.DB
}

// NewStore is the store over d.
func NewStore(d *db.DB) *Store { return &Store{db: d} }

// Claim takes the lease for holder when it is free or expired. Exactly one caller wins.
func (s *Store) Claim(ctx context.Context, holder string, now time.Time) (bool, error) {
	var ok bool
	err := s.db.InNewTx(ctx, func(ctx context.Context) error {
		var err error
		ok, err = s.claim(ctx, holder, now)
		return err
	})
	return ok, err
}

// claim is Claim in the caller's tx.
func (s *Store) claim(ctx context.Context, holder string, now time.Time) (bool, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE external_review_sync_state
		SET running_since = $3, lease_holder = $2, lease_expires_at = $4
		WHERE provider = $1 AND (
			(lease_holder IS NULL AND (running_since IS NULL OR running_since < $5))
			OR (lease_holder IS NOT NULL AND (lease_expires_at IS NULL OR lease_expires_at < $3)))`,
		string(provider), holder, now, now.Add(LeaseTTL), now.Add(-kotlinStale))
	if err != nil {
		return false, persistence(err)
	}
	return tag.RowsAffected() == 1, nil
}

// Renew extends the lease while holder still holds it; false when it is lost.
func (s *Store) Renew(ctx context.Context, holder string, now time.Time) (bool, error) {
	tag, err := s.db.Q(db.NoTx(ctx)).Exec(db.NoTx(ctx), `
		UPDATE external_review_sync_state SET lease_expires_at = $3
		WHERE provider = $1 AND lease_holder = $2 AND lease_expires_at >= $4`,
		string(provider), holder, now.Add(LeaseTTL), now)
	if err != nil {
		return false, persistence(err)
	}
	return tag.RowsAffected() == 1, nil
}

// Release gives the lease up if holder still holds it.
func (s *Store) Release(ctx context.Context, holder string) error {
	_, err := s.db.Q(db.NoTx(ctx)).Exec(db.NoTx(ctx), `
		UPDATE external_review_sync_state SET running_since = NULL, lease_holder = NULL, lease_expires_at = NULL
		WHERE provider = $1 AND lease_holder = $2`, string(provider), holder)
	return persistence(err)
}

// ETag is the stored ETag of the registry.
func (s *Store) ETag(ctx context.Context) (*string, error) {
	var etag *string
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT etag FROM external_review_sync_state WHERE provider = $1`, string(provider)).Scan(&etag)
	return etag, persistence(err)
}

// State is the provider's state row.
func (s *Store) State(ctx context.Context) (ports.ReviewSyncState, error) {
	var st ports.ReviewSyncState
	var outcome *string
	err := s.db.Q(ctx).QueryRow(ctx, `
		SELECT running_since, last_checked_at, last_changed_at, last_success_at, last_outcome, last_error,
			last_added, last_updated, last_removed, teachers_total, reviews_total
		FROM external_review_sync_state WHERE provider = $1`, string(provider)).Scan(
		&st.RunningSince, &st.LastCheckedAt, &st.LastChangedAt, &st.LastSuccessAt, &outcome, &st.LastError,
		&st.LastAdded, &st.LastUpdated, &st.LastRemoved, &st.TeachersTotal, &st.ReviewsTotal)
	if err != nil {
		return st, persistence(err)
	}
	if outcome != nil {
		o := wire.ReviewSyncOutcome(*outcome)
		st.LastOutcome = &o
	}
	return st, nil
}

// RecordUnchanged stamps a check that found the registry unchanged and frees the lease.
func (s *Store) RecordUnchanged(ctx context.Context, holder string, now time.Time) error {
	return s.record(ctx, holder, now, `
		UPDATE external_review_sync_state SET last_checked_at = $3, last_success_at = $3, last_outcome = 'UNCHANGED',
			last_error = NULL, running_since = NULL, lease_holder = NULL, lease_expires_at = NULL
		WHERE provider = $1 AND lease_holder = $2 AND lease_expires_at >= $3`)
}

// RecordFailure stamps a failed run and frees the lease. It keeps the ETag and every review, so the next run fetches
// the full snapshot again.
func (s *Store) RecordFailure(ctx context.Context, holder string, now time.Time, summary string) error {
	return s.record(ctx, holder, now, `
		UPDATE external_review_sync_state SET last_checked_at = $3, last_outcome = 'FAILED', last_error = $4,
			running_since = NULL, lease_holder = NULL, lease_expires_at = NULL
		WHERE provider = $1 AND lease_holder = $2 AND lease_expires_at >= $3`, take(summary, errorLength))
}

func (s *Store) record(ctx context.Context, holder string, now time.Time, sql string, extra ...any) error {
	ctx = db.NoTx(ctx)
	tag, err := s.db.Q(ctx).Exec(ctx, sql, append([]any{string(provider), holder, now}, extra...)...)
	if err != nil {
		return persistence(err)
	}
	if tag.RowsAffected() == 0 {
		return errLeaseLost
	}
	return nil
}

// existing is the part of a stored copy the snapshot compares.
type existing struct {
	id                uuid.UUID
	teacherISU        int
	teacherName       string
	subjectTitle      *string
	sourceTitle       *string
	sourceLink        *string
	dateRaw           string
	writtenOn         *time.Time
	writtenBeforeYear *int
	text              string
	removed           bool
}

// ApplySnapshot writes a complete snapshot in one transaction, fenced by the lease: it fails with errLeaseLost and
// writes nothing once holder no longer holds it. The first teacher listing a review keeps it; reviews the snapshot
// no longer lists are marked removed, returning ones restored. It frees the lease.
func (s *Store) ApplySnapshot(ctx context.Context, holder string, snapshot Snapshot, now time.Time) (Result, error) {
	var result Result
	err := s.db.InNewTx(ctx, func(ctx context.Context) error {
		q := s.db.Q(ctx)
		if _, err := q.Exec(ctx, `SELECT 1 FROM pg_advisory_xact_lock(hashtextextended('reviews:' || $1, 0))`, string(provider)); err != nil {
			return persistence(err)
		}
		var current *string
		var expires *time.Time
		if err := q.QueryRow(ctx, `
			SELECT lease_holder, lease_expires_at FROM external_review_sync_state WHERE provider = $1 FOR UPDATE`,
			string(provider)).Scan(&current, &expires); err != nil {
			return persistence(err)
		}
		if current == nil || *current != holder || expires == nil || expires.Before(now) {
			return errLeaseLost
		}
		rows, err := s.loadAll(ctx)
		if err != nil {
			return err
		}
		batch := &pgx.Batch{}
		seen := map[int64]struct{}{}
		var seenIDs []int64
		r := Result{Teachers: len(snapshot.Teachers)}
		for _, teacher := range snapshot.Teachers {
			for _, c := range teacher.Comments {
				if _, dup := seen[c.ID]; dup {
					continue
				}
				seen[c.ID] = struct{}{}
				seenIDs = append(seenIDs, c.ID)
				writtenOn, beforeYear := parseDate(c.DateRaw)
				on := dateArg(writtenOn)
				row, ok := rows[c.ID]
				if !ok {
					batch.Queue(`
						INSERT INTO external_teacher_reviews (id, provider, external_id, teacher_isu, teacher_name, subject_title,
							source_title, source_link, date_raw, written_on, written_before_year, text, first_seen_at, last_seen_at,
							score)
						VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $13, 0)`,
						uuid.New(), string(provider), c.ID, int(teacher.ID), teacher.Name, c.SubjectTitle, c.SourceTitle,
						c.SourceLink, c.DateRaw, on, beforeYear, c.Text, now)
					r.Added++
					continue
				}
				changed := row.text != c.Text || int64(row.teacherISU) != teacher.ID || row.teacherName != teacher.Name ||
					!eqPtr(row.subjectTitle, c.SubjectTitle) || !eqPtr(row.sourceTitle, c.SourceTitle) ||
					!eqPtr(row.sourceLink, c.SourceLink) || row.dateRaw != c.DateRaw ||
					!eqDate(row.writtenOn, on) || !eqPtr(row.writtenBeforeYear, beforeYear)
				if changed || row.removed {
					r.Updated++
				}
				if changed {
					batch.Queue(`
						UPDATE external_teacher_reviews SET text = $2, teacher_isu = $3, teacher_name = $4, subject_title = $5,
							source_title = $6, source_link = $7, date_raw = $8, written_on = $9, written_before_year = $10
						WHERE id = $1`,
						row.id, c.Text, int(teacher.ID), teacher.Name, c.SubjectTitle, c.SourceTitle, c.SourceLink,
						c.DateRaw, on, beforeYear)
				}
			}
		}
		if len(seenIDs) > 0 {
			batch.Queue(`
				UPDATE external_teacher_reviews SET last_seen_at = $2, removed_at = NULL
				WHERE provider = $1 AND external_id = ANY($3)`, string(provider), now, seenIDs)
		}
		if err := sendBatch(ctx, q, batch); err != nil {
			return err
		}
		tag, err := q.Exec(ctx, `
			UPDATE external_teacher_reviews SET removed_at = $2
			WHERE provider = $1 AND removed_at IS NULL AND NOT (external_id = ANY($3))`,
			string(provider), now, append([]int64{}, seenIDs...))
		if err != nil {
			return persistence(err)
		}
		r.Removed = int(tag.RowsAffected())
		r.Reviews = len(seen)
		_, err = q.Exec(ctx, `
			UPDATE external_review_sync_state SET etag = $2, last_checked_at = $3, last_changed_at = $3,
				last_success_at = $3, last_outcome = 'UPDATED', last_error = NULL, last_added = $4, last_updated = $5,
				last_removed = $6, teachers_total = $7, reviews_total = $8,
				running_since = NULL, lease_holder = NULL, lease_expires_at = NULL
			WHERE provider = $1`,
			string(provider), snapshot.ETag, now, r.Added, r.Updated, r.Removed, r.Teachers, r.Reviews)
		if err != nil {
			return persistence(err)
		}
		result = r
		return nil
	})
	return result, err
}

func (s *Store) loadAll(ctx context.Context) (map[int64]existing, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT id, external_id, teacher_isu, teacher_name, subject_title, source_title, source_link, date_raw,
			written_on, written_before_year, text, removed_at IS NOT NULL
		FROM external_teacher_reviews WHERE provider = $1`, string(provider))
	if err != nil {
		return nil, persistence(err)
	}
	defer rows.Close()
	out := map[int64]existing{}
	for rows.Next() {
		var e existing
		var externalID int64
		if err := rows.Scan(&e.id, &externalID, &e.teacherISU, &e.teacherName, &e.subjectTitle, &e.sourceTitle,
			&e.sourceLink, &e.dateRaw, &e.writtenOn, &e.writtenBeforeYear, &e.text, &e.removed); err != nil {
			return nil, persistence(err)
		}
		out[externalID] = e
	}
	return out, persistence(rows.Err())
}

func sendBatch(ctx context.Context, q db.Querier, batch *pgx.Batch) error {
	if batch.Len() == 0 {
		return nil
	}
	results := q.SendBatch(ctx, batch)
	for range batch.Len() {
		if _, err := results.Exec(); err != nil {
			_ = results.Close()
			return persistence(err)
		}
	}
	return persistence(results.Close())
}

// Counts are the copies of the provider.
func (s *Store) Counts(ctx context.Context) (ports.ReviewCopyCounts, error) {
	var c ports.ReviewCopyCounts
	err := s.db.Q(ctx).QueryRow(ctx, `
		SELECT count(*), count(*) FILTER (WHERE removed_at IS NULL), count(*) FILTER (WHERE removed_at IS NOT NULL),
			count(DISTINCT teacher_isu) FILTER (WHERE removed_at IS NULL)
		FROM external_teacher_reviews WHERE provider = $1`, string(provider)).Scan(&c.Total, &c.Active, &c.Removed, &c.ActiveTeachers)
	return c, persistence(err)
}

// persistenceError marks a database failure: the run records it as PERSISTENCE.
type persistenceError struct{ err error }

func (e *persistenceError) Error() string { return "reviewsync: " + e.err.Error() }
func (e *persistenceError) Unwrap() error { return e.err }

func persistence(err error) error {
	if err == nil {
		return nil
	}
	var p *persistenceError
	if errors.As(err, &p) || errors.Is(err, errLeaseLost) {
		return err
	}
	return &persistenceError{err: err}
}

func dateArg(d *jsonx.LocalDate) *time.Time {
	if d == nil {
		return nil
	}
	t := d.In(time.UTC)
	return &t
}

func eqPtr[T comparable](a, b *T) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func eqDate(a, b *time.Time) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return jsonx.DateOf(*a) == jsonx.DateOf(*b)
}

// take is the prefix of s of at most n code points.
func take(s string, n int) string {
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
}
