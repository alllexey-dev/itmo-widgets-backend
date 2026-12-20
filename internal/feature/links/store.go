package links

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// link is a row of subject_links: the owner's current content. Other viewers see the latest approved revision.
type link struct {
	ID            uuid.UUID
	OwnerID       uuid.UUID
	SubjectID     int64
	SubjectName   string
	PeriodKey     string
	Category      wire.LinkCategory
	URL           string
	NormalizedURL string
	Title         *string
	Visibility    wire.LinkVisibility
	FlowID        *int64
	Score         int
	HiddenAt      *time.Time
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// revision is a row of subject_link_revisions. Content is immutable after sending; only the outcome fields change,
// and a moderator's APPROVE may move its audience (Visibility, FlowID).
type revision struct {
	ID               uuid.UUID
	LinkID           uuid.UUID
	Number           int
	Category         wire.LinkCategory
	URL              string
	NormalizedURL    string
	Title            *string
	Visibility       wire.LinkVisibility
	FlowID           *int64
	Status           wire.LinkRevisionStatus
	SubmittedAt      time.Time
	DecidedAt        *time.Time
	Note             *string
	IsuCheckDueAt    *time.Time
	IsuCheckAttempts int
	// FlowOptions is the stored JSON array of LinkAudience; nil when the client sent none.
	FlowOptions []byte
	Match       []byte
}

// store is the SQL of the links tables. Every method runs in the transaction of ctx, or on the pool without one.
type store struct {
	db *db.DB
}

const linkColumns = `l.id, l.owner_id, l.subject_id, l.subject_name, l.period_key, l.category, l.url, l.normalized_url,
	l.title, l.visibility, l.flow_id, l.score, l.hidden_at, l.created_at, l.updated_at`

const revisionColumns = `r.id, r.link_id, r.number, r.category, r.url, r.normalized_url, r.title, r.visibility, r.flow_id,
	r.status, r.submitted_at, r.decided_at, r.note, r.isu_check_due_at, r.isu_check_attempts, r.flow_options::text, r.sheet_match`

func scanLink(row pgx.Row) (link, error) {
	var l link
	err := row.Scan(&l.ID, &l.OwnerID, &l.SubjectID, &l.SubjectName, &l.PeriodKey, &l.Category, &l.URL, &l.NormalizedURL,
		&l.Title, &l.Visibility, &l.FlowID, &l.Score, &l.HiddenAt, &l.CreatedAt, &l.UpdatedAt)
	return l, err
}

func scanRevision(row pgx.Row) (revision, error) {
	var r revision
	var options *string
	err := row.Scan(&r.ID, &r.LinkID, &r.Number, &r.Category, &r.URL, &r.NormalizedURL, &r.Title, &r.Visibility, &r.FlowID,
		&r.Status, &r.SubmittedAt, &r.DecidedAt, &r.Note, &r.IsuCheckDueAt, &r.IsuCheckAttempts, &options, &r.Match)
	if options != nil {
		r.FlowOptions = []byte(*options)
	}
	return r, err
}

func (s *store) links(ctx context.Context, sql string, args ...any) ([]link, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (link, error) { return scanLink(row) })
}

func (s *store) revisions(ctx context.Context, sql string, args ...any) ([]revision, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (revision, error) { return scanRevision(row) })
}

func (s *store) oneLink(ctx context.Context, sql string, args ...any) (*link, error) {
	l, err := scanLink(s.db.Q(ctx).QueryRow(ctx, sql, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &l, nil
}

func (s *store) oneRevision(ctx context.Context, sql string, args ...any) (*revision, error) {
	r, err := scanRevision(s.db.Q(ctx).QueryRow(ctx, sql, args...))
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// Links.

func (s *store) findLink(ctx context.Context, id uuid.UUID) (*link, error) {
	return s.oneLink(ctx, `SELECT `+linkColumns+` FROM subject_links l WHERE l.id = $1`, id)
}

// lockLink takes the row lock of the link; false when there is none.
func (s *store) lockLink(ctx context.Context, id uuid.UUID) (bool, error) {
	var got uuid.UUID
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT id FROM subject_links WHERE id = $1 FOR UPDATE`, id).Scan(&got)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

func (s *store) findOwned(ctx context.Context, ownerID uuid.UUID, subjectID int64, periodKey string) ([]link, error) {
	return s.links(ctx, `SELECT `+linkColumns+` FROM subject_links l
		WHERE l.owner_id = $1 AND l.subject_id = $2 AND l.period_key = $3 ORDER BY l.created_at, l.id`,
		ownerID, subjectID, periodKey)
}

// findVisibleCandidates are the shared, not hidden links with approved content; the caller still checks each
// audience.
func (s *store) findVisibleCandidates(ctx context.Context, subjectID int64, periodKey string) ([]link, error) {
	return s.links(ctx, `SELECT `+linkColumns+` FROM subject_links l
		WHERE l.subject_id = $1 AND l.period_key = $2 AND l.visibility <> 'PRIVATE' AND l.hidden_at IS NULL
		  AND EXISTS (SELECT 1 FROM subject_link_revisions r WHERE r.link_id = l.id AND r.status = 'APPROVED')`,
		subjectID, periodKey)
}

// findPrevious are the approved public links of earlier periods; period keys `YYYY-S` sort chronologically as text.
func (s *store) findPrevious(ctx context.Context, subjectID int64, periodKey string, categories []wire.LinkCategory,
	limit int) ([]link, error) {
	names := make([]string, len(categories))
	for i, c := range categories {
		names[i] = string(c)
	}
	return s.links(ctx, `SELECT `+linkColumns+` FROM subject_links l
		WHERE l.subject_id = $1 AND l.period_key < $2 AND l.category = ANY($3) AND l.visibility = 'ALL'
		  AND l.hidden_at IS NULL
		  AND EXISTS (SELECT 1 FROM subject_link_revisions r WHERE r.link_id = l.id AND r.status = 'APPROVED')
		ORDER BY l.score DESC, l.created_at, l.id LIMIT $4`, subjectID, periodKey, names, limit)
}

func (s *store) findAllByOwner(ctx context.Context, ownerID uuid.UUID) ([]link, error) {
	return s.links(ctx, `SELECT `+linkColumns+` FROM subject_links l WHERE l.owner_id = $1 ORDER BY l.created_at, l.id`,
		ownerID)
}

func (s *store) insertLink(ctx context.Context, l link) error {
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO subject_links (id, owner_id, subject_id, subject_name, period_key, category,
		url, normalized_url, title, visibility, flow_id, score, hidden_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		l.ID, l.OwnerID, l.SubjectID, l.SubjectName, l.PeriodKey, l.Category, l.URL, l.NormalizedURL, l.Title, l.Visibility,
		l.FlowID, l.Score, l.HiddenAt, l.CreatedAt, l.UpdatedAt)
	return err
}

// updateLink writes every mutable column of the link (Hibernate's full-row update of a dirty entity).
func (s *store) updateLink(ctx context.Context, l link) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE subject_links SET subject_name = $2, category = $3, url = $4,
		normalized_url = $5, title = $6, visibility = $7, flow_id = $8, score = $9, hidden_at = $10, updated_at = $11
		WHERE id = $1`,
		l.ID, l.SubjectName, l.Category, l.URL, l.NormalizedURL, l.Title, l.Visibility, l.FlowID, l.Score, l.HiddenAt,
		l.UpdatedAt)
	return err
}

// deleteLink deletes the link with its revisions; votes and pins cascade in the database.
func (s *store) deleteLink(ctx context.Context, id uuid.UUID) error {
	if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM subject_link_revisions WHERE link_id = $1`, id); err != nil {
		return err
	}
	_, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM subject_links WHERE id = $1`, id)
	return err
}

func (s *store) setScore(ctx context.Context, id uuid.UUID, score int) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE subject_links SET score = $2 WHERE id = $1`, id, score)
	return err
}

// Revisions.

func (s *store) findRevision(ctx context.Context, id uuid.UUID) (*revision, error) {
	return s.oneRevision(ctx, `SELECT `+revisionColumns+` FROM subject_link_revisions r WHERE r.id = $1`, id)
}

func (s *store) latest(ctx context.Context, linkID uuid.UUID) (*revision, error) {
	return s.oneRevision(ctx, `SELECT `+revisionColumns+` FROM subject_link_revisions r WHERE r.link_id = $1
		ORDER BY r.number DESC LIMIT 1`, linkID)
}

func (s *store) latestApproved(ctx context.Context, linkID uuid.UUID) (*revision, error) {
	return s.oneRevision(ctx, `SELECT `+revisionColumns+` FROM subject_link_revisions r
		WHERE r.link_id = $1 AND r.status = 'APPROVED' ORDER BY r.number DESC LIMIT 1`, linkID)
}

func (s *store) pending(ctx context.Context, linkID uuid.UUID) (*revision, error) {
	return s.oneRevision(ctx, `SELECT `+revisionColumns+` FROM subject_link_revisions r
		WHERE r.link_id = $1 AND r.status = 'PENDING'`, linkID)
}

// latestIn is the newest revision of each given link.
func (s *store) latestIn(ctx context.Context, linkIDs []uuid.UUID) ([]revision, error) {
	return s.revisions(ctx, `SELECT DISTINCT ON (r.link_id) `+revisionColumns+` FROM subject_link_revisions r
		WHERE r.link_id = ANY($1) ORDER BY r.link_id, r.number DESC`, linkIDs)
}

// latestApprovedIn is the newest approved revision of each given link: the content other viewers see.
func (s *store) latestApprovedIn(ctx context.Context, linkIDs []uuid.UUID) ([]revision, error) {
	return s.revisions(ctx, `SELECT DISTINCT ON (r.link_id) `+revisionColumns+` FROM subject_link_revisions r
		WHERE r.link_id = ANY($1) AND r.status = 'APPROVED' ORDER BY r.link_id, r.number DESC`, linkIDs)
}

func (s *store) revisionsOf(ctx context.Context, linkID uuid.UUID) ([]revision, error) {
	return s.revisions(ctx, `SELECT `+revisionColumns+` FROM subject_link_revisions r WHERE r.link_id = $1
		ORDER BY r.number`, linkID)
}

func (s *store) revisionsByIDs(ctx context.Context, ids []uuid.UUID) ([]revision, error) {
	return s.revisions(ctx, `SELECT `+revisionColumns+` FROM subject_link_revisions r WHERE r.id = ANY($1)`, ids)
}

func (s *store) linksByIDs(ctx context.Context, ids []uuid.UUID) ([]link, error) {
	return s.links(ctx, `SELECT `+linkColumns+` FROM subject_links l WHERE l.id = ANY($1)`, ids)
}

func (s *store) countByOwnerSince(ctx context.Context, ownerID uuid.UUID, since time.Time) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT COUNT(*) FROM subject_link_revisions r JOIN subject_links l ON l.id = r.link_id
		WHERE l.owner_id = $1 AND r.submitted_at >= $2`, ownerID, since).Scan(&n)
	return n, err
}

func (s *store) countByOwnerAndStatus(ctx context.Context, ownerID uuid.UUID, status wire.LinkRevisionStatus) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT COUNT(*) FROM subject_link_revisions r JOIN subject_links l ON l.id = r.link_id
		WHERE l.owner_id = $1 AND r.status = $2`, ownerID, status).Scan(&n)
	return n, err
}

func (s *store) pendingByOwner(ctx context.Context, ownerID uuid.UUID) ([]revision, error) {
	return s.revisions(ctx, `SELECT `+revisionColumns+` FROM subject_link_revisions r JOIN subject_links l ON l.id = r.link_id
		WHERE l.owner_id = $1 AND r.status = 'PENDING' ORDER BY r.submitted_at, r.id`, ownerID)
}

// existsShared: some link currently shows normalizedURL to a flow or everybody: the link is not hidden or private and
// its newest approved revision has that URL and a FLOW or ALL audience.
func (s *store) existsShared(ctx context.Context, normalizedURL string) (bool, error) {
	var ok bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (
		SELECT 1 FROM subject_link_revisions r JOIN subject_links l ON l.id = r.link_id
		WHERE r.normalized_url = $1 AND r.status = 'APPROVED' AND r.visibility IN ('FLOW', 'ALL')
		  AND l.hidden_at IS NULL AND l.visibility <> 'PRIVATE'
		  AND r.number = (SELECT MAX(x.number) FROM subject_link_revisions x WHERE x.link_id = r.link_id AND x.status = 'APPROVED'))`,
		normalizedURL).Scan(&ok)
	return ok, err
}

func (s *store) insertRevision(ctx context.Context, r revision) error {
	var options *string
	if r.FlowOptions != nil {
		o := string(r.FlowOptions)
		options = &o
	}
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO subject_link_revisions (id, link_id, number, category, url, normalized_url,
		title, visibility, flow_id, status, submitted_at, decided_at, note, isu_check_due_at, isu_check_attempts, flow_options, sheet_match)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, CAST($16 AS jsonb), CAST($17 AS jsonb))`,
		r.ID, r.LinkID, r.Number, r.Category, r.URL, r.NormalizedURL, r.Title, r.Visibility, r.FlowID, r.Status, r.SubmittedAt,
		r.DecidedAt, r.Note, r.IsuCheckDueAt, r.IsuCheckAttempts, options, r.Match)
	return err
}

// updateRevision writes the outcome and audience. A decision or withdrawal cancels work still
// queued (even on a later revert), but never removes an already recorded verdict.
func (s *store) updateRevision(ctx context.Context, r revision) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE subject_link_revisions SET visibility = $2, flow_id = $3, status = $4,
		decided_at = $5, note = $6, isu_check_due_at = $7, sheet_match = NULLIF(sheet_match, '[]'::jsonb) WHERE id = $1`,
		r.ID, r.Visibility, r.FlowID, r.Status, r.DecidedAt, r.Note, r.IsuCheckDueAt)
	return err
}

// Only new shared sheets get the empty array. NULL is never work (ordinary links, historical
// revisions, cancelled work or account deletion). A verdict always includes at least ALL.
const queuedMatch = "[]"

// APPROVED is for a submission made with premoderation off. An older approved version may still
// be visible, but should no longer trigger a download after an edit.
const matchCandidate = `r.sheet_match = '[]'::jsonb AND r.status IN ('PENDING', 'APPROVED')
	AND l.visibility <> 'PRIVATE' AND l.hidden_at IS NULL
	AND r.number = (SELECT MAX(x.number) FROM subject_link_revisions x WHERE x.link_id = r.link_id)`

func (s *store) nextMatch(ctx context.Context) (*matchTask, error) {
	var t matchTask
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT r.id, r.status, r.normalized_url, r.flow_id, l.owner_id, l.subject_id, l.period_key
		FROM subject_link_revisions r JOIN subject_links l ON l.id = r.link_id
		WHERE `+matchCandidate+` ORDER BY r.submitted_at, r.id LIMIT 1`).
		Scan(&t.RevisionID, &t.Status, &t.NormalizedURL, &t.FlowID, &t.OwnerID, &t.SubjectID, &t.PeriodKey)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return &t, err
}

const sameMatch = `r.id = $1 AND r.status = $2 AND l.owner_id = $3 AND ` + matchCandidate

func (s *store) matchCurrent(ctx context.Context, t matchTask) (bool, error) {
	var ok bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM subject_link_revisions r
		JOIN subject_links l ON l.id = r.link_id WHERE `+sameMatch+`)`, t.RevisionID, t.Status, t.OwnerID).Scan(&ok)
	return ok, err
}

func (s *store) finishMatch(ctx context.Context, t matchTask, verdict []byte, due *time.Time) (bool, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE subject_link_revisions r SET sheet_match = $4, isu_check_due_at = $5
		FROM subject_links l WHERE l.id = r.link_id AND `+sameMatch, t.RevisionID, t.Status, t.OwnerID, verdict, due)
	return tag.RowsAffected() == 1, err
}

// The ISU check queue.

// isuDue are the pending revisions whose ISU check is due, the longest waiting first.
func (s *store) isuDue(ctx context.Context, now time.Time, limit int) ([]revision, map[uuid.UUID]uuid.UUID, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+revisionColumns+`, l.owner_id FROM subject_link_revisions r
		JOIN subject_links l ON l.id = r.link_id
		WHERE r.status = 'PENDING' AND r.isu_check_due_at <= $1 ORDER BY r.isu_check_due_at, r.id LIMIT $2`, now, limit)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var out []revision
	owners := map[uuid.UUID]uuid.UUID{}
	for rows.Next() {
		var r revision
		var options *string
		var owner uuid.UUID
		if err := rows.Scan(&r.ID, &r.LinkID, &r.Number, &r.Category, &r.URL, &r.NormalizedURL, &r.Title, &r.Visibility,
			&r.FlowID, &r.Status, &r.SubmittedAt, &r.DecidedAt, &r.Note, &r.IsuCheckDueAt, &r.IsuCheckAttempts, &options, &r.Match,
			&owner); err != nil {
			return nil, nil, err
		}
		out = append(out, r)
		owners[r.ID] = owner
	}
	return out, owners, rows.Err()
}

// postponeIsuCheck applies only to the check that was started: dueAt is the due time the run read.
func (s *store) postponeIsuCheck(ctx context.Context, id uuid.UUID, dueAt time.Time, until *time.Time, attempts int) (bool, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE subject_link_revisions
		SET isu_check_due_at = $3, isu_check_attempts = isu_check_attempts + $4
		WHERE id = $1 AND isu_check_due_at = $2`, id, dueAt, until, attempts)
	return tag.RowsAffected() == 1, err
}

func (s *store) postponeAllIsuDue(ctx context.Context, now, until time.Time) (int, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE subject_link_revisions SET isu_check_due_at = $2
		WHERE status = 'PENDING' AND isu_check_due_at <= $1`, now, until)
	return int(tag.RowsAffected()), err
}

func (s *store) rescheduleAllIsuPending(ctx context.Context, now time.Time) (int, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE subject_link_revisions SET isu_check_due_at = $1, isu_check_attempts = 0
		WHERE status = 'PENDING' AND isu_check_due_at IS NOT NULL`, now)
	return int(tag.RowsAffected()), err
}

// clearIsuCheck ends the check that was started (dueAt) before an approval; false when it is no longer that check.
func (s *store) clearIsuCheck(ctx context.Context, id uuid.UUID, dueAt time.Time) (bool, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `UPDATE subject_link_revisions SET isu_check_due_at = NULL
		WHERE id = $1 AND status = 'PENDING' AND isu_check_due_at = $2`, id, dueAt)
	return tag.RowsAffected() == 1, err
}

// Votes.

func (s *store) findVote(ctx context.Context, linkID, userID uuid.UUID) (*int, error) {
	var v int16
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT value FROM subject_link_votes WHERE link_id = $1 AND user_id = $2`,
		linkID, userID).Scan(&v)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	n := int(v)
	return &n, nil
}

func (s *store) insertVote(ctx context.Context, linkID, userID uuid.UUID, value int, now time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO subject_link_votes (link_id, user_id, value, created_at) VALUES ($1, $2, $3, $4)`,
		linkID, userID, int16(value), now)
	return err
}

func (s *store) updateVote(ctx context.Context, linkID, userID uuid.UUID, value int) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE subject_link_votes SET value = $3 WHERE link_id = $1 AND user_id = $2`,
		linkID, userID, int16(value))
	return err
}

func (s *store) deleteVote(ctx context.Context, linkID, userID uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM subject_link_votes WHERE link_id = $1 AND user_id = $2`, linkID, userID)
	return err
}

func (s *store) sumVotes(ctx context.Context, linkID uuid.UUID) (int, error) {
	var n int
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT COALESCE(SUM(value), 0)::int FROM subject_link_votes WHERE link_id = $1`,
		linkID).Scan(&n)
	return n, err
}

// votesOf are userID's votes on the given links.
func (s *store) votesOf(ctx context.Context, userID uuid.UUID, linkIDs []uuid.UUID) (map[uuid.UUID]int, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT link_id, value FROM subject_link_votes WHERE user_id = $1 AND link_id = ANY($2)`,
		userID, linkIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]int{}
	for rows.Next() {
		var id uuid.UUID
		var v int16
		if err := rows.Scan(&id, &v); err != nil {
			return nil, err
		}
		out[id] = int(v)
	}
	return out, rows.Err()
}

// Pins.

func (s *store) findPin(ctx context.Context, userID uuid.UUID, subjectID int64, periodKey string) (*uuid.UUID, error) {
	var id uuid.UUID
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT link_id FROM subject_link_pins WHERE user_id = $1 AND subject_id = $2 AND period_key = $3`,
		userID, subjectID, periodKey).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func (s *store) savePin(ctx context.Context, userID uuid.UUID, subjectID int64, periodKey string, linkID uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO subject_link_pins (user_id, subject_id, period_key, link_id) VALUES ($1, $2, $3, $4)
		ON CONFLICT (user_id, subject_id, period_key) DO UPDATE SET link_id = EXCLUDED.link_id`,
		userID, subjectID, periodKey, linkID)
	return err
}

func (s *store) deletePin(ctx context.Context, userID uuid.UUID, subjectID int64, periodKey string) error {
	_, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM subject_link_pins WHERE user_id = $1 AND subject_id = $2 AND period_key = $3`,
		userID, subjectID, periodKey)
	return err
}

// Statistics (one aggregate query each, no rows loaded).

func (s *store) votesPerDay(ctx context.Context, period stats.Period) ([]stats.DayCount, error) {
	return stats.QueryDays(ctx, s.db.Q(ctx), `
		SELECT CAST(created_at AT TIME ZONE @zone AS date) AS day, COUNT(*) AS count FROM subject_link_votes
		WHERE created_at >= @start AND created_at < @end
		GROUP BY 1`, period)
}

func (s *store) linkUsage(ctx context.Context, period stats.Period) (stats.FeatureUsage, error) {
	return stats.QueryUsage(ctx, s.db.Q(ctx), `
		SELECT owner_id AS user_id, COUNT(*) AS events FROM subject_links
		WHERE created_at >= @start AND created_at < @end GROUP BY owner_id`, period)
}

func (s *store) voteUsage(ctx context.Context, period stats.Period) (stats.FeatureUsage, error) {
	return stats.QueryUsage(ctx, s.db.Q(ctx), `
		SELECT user_id, COUNT(*) AS events FROM subject_link_votes
		WHERE created_at >= @start AND created_at < @end GROUP BY user_id`, period)
}

func (s *store) countByOwner(ctx context.Context, ownerID uuid.UUID) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT COUNT(*) FROM subject_links WHERE owner_id = $1`, ownerID).Scan(&n)
	return n, err
}

func (s *store) labelCounts(ctx context.Context, sql string, args ...any) ([]ports.LabelCount, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.LabelCount, error) {
		var c ports.LabelCount
		err := row.Scan(&c.Label, &c.Total)
		return c, err
	})
}

// countCreatedPerDay is the links by creation day in zone since from.
func (s *store) countCreatedPerDay(ctx context.Context, from time.Time, zone string) ([]ports.LabelCount, error) {
	return s.labelCounts(ctx, `
		SELECT to_char(CAST(created_at AT TIME ZONE $2 AS date), 'YYYY-MM-DD') AS label, COUNT(*) AS total
		FROM subject_links WHERE created_at >= $1 GROUP BY 1`, from, zone)
}

// countByOwnerStatus is the links by the owner-side status of ownerStatus, computed from the newest revision.
func (s *store) countByOwnerStatus(ctx context.Context) ([]ports.LabelCount, error) {
	return s.labelCounts(ctx, `
		SELECT CASE
		           WHEN l.hidden_at IS NOT NULL THEN 'HIDDEN'
		           WHEN l.visibility = 'PRIVATE' OR r.status IS NULL THEN 'PRIVATE'
		           WHEN r.status = 'PENDING' THEN 'PENDING'
		           WHEN r.status = 'REJECTED' THEN 'REJECTED'
		           ELSE 'PUBLISHED'
		       END AS label,
		       COUNT(*) AS total
		FROM subject_links l
		LEFT JOIN LATERAL (
		    SELECT x.status FROM subject_link_revisions x WHERE x.link_id = l.id ORDER BY x.number DESC LIMIT 1
		) r ON TRUE
		GROUP BY 1`)
}

// decodeOptions reads stored flow options; nil when none were stored.
func decodeOptions(stored []byte) (*[]wire.LinkAudience, error) {
	if stored == nil {
		return nil, nil
	}
	var options []wire.LinkAudience
	if err := jsonx.Unmarshal(stored, &options); err != nil {
		return nil, err
	}
	if options == nil {
		options = []wire.LinkAudience{}
	}
	return &options, nil
}
