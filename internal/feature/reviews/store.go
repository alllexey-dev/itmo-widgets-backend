package reviews

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// review is a `teacher_reviews` row with its author's ISU: the author's current content, anonymity, score, hiding and
// the state of the ISU check. Other viewers see the latest approved revision instead of Subject and Text.
type review struct {
	ID                    uuid.UUID
	AuthorID              uuid.UUID
	AuthorISU             int
	TeacherISU            int
	SubjectTitle          *string
	Text                  string
	Anonymous             bool
	Score                 int
	HiddenAt              *time.Time
	Verification          wire.ReviewVerification
	VerifiedBasis         *wire.ReviewVerificationBasis
	VerifiedFlowID        *int64
	VerificationDueAt     *time.Time
	VerificationAttempts  int
	VerificationCheckedAt *time.Time
	CreatedAt             time.Time
	UpdatedAt             time.Time
}

// revision is a `teacher_review_revisions` row: content is immutable once sent, only the outcome changes.
type revision struct {
	ID           uuid.UUID
	ReviewID     uuid.UUID
	Number       int
	SubjectTitle *string
	Text         string
	Status       wire.ReviewRevisionStatus
	SubmittedAt  time.Time
	DecidedAt    *time.Time
	Note         *string
}

// store is the SQL of the own reviews. Every method runs in the transaction of ctx, or on the pool without one.
type store struct{ db *db.DB }

const reviewColumns = `r.id, r.author_id, u.isu, r.teacher_isu, r.subject_title, r.text, r.anonymous, r.score, r.hidden_at,
	r.verification, r.verified_basis, r.verified_flow_id, r.verification_due_at, r.verification_attempts,
	r.verification_checked_at, r.created_at, r.updated_at`

const reviewFrom = ` FROM teacher_reviews r JOIN users u ON u.id = r.author_id `

func scanReview(row pgx.CollectableRow) (review, error) {
	var r review
	err := row.Scan(&r.ID, &r.AuthorID, &r.AuthorISU, &r.TeacherISU, &r.SubjectTitle, &r.Text, &r.Anonymous, &r.Score,
		&r.HiddenAt, &r.Verification, &r.VerifiedBasis, &r.VerifiedFlowID, &r.VerificationDueAt, &r.VerificationAttempts,
		&r.VerificationCheckedAt, &r.CreatedAt, &r.UpdatedAt)
	return r, err
}

const revisionColumns = `x.id, x.review_id, x.number, x.subject_title, x.text, x.status, x.submitted_at, x.decided_at, x.note`

func scanRevision(row pgx.CollectableRow) (revision, error) {
	var x revision
	err := row.Scan(&x.ID, &x.ReviewID, &x.Number, &x.SubjectTitle, &x.Text, &x.Status, &x.SubmittedAt, &x.DecidedAt, &x.Note)
	return x, err
}

func (s store) reviews(ctx context.Context, where string, args ...any) ([]review, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+reviewColumns+reviewFrom+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanReview)
}

func (s store) review(ctx context.Context, where string, args ...any) (*review, error) {
	found, err := s.reviews(ctx, where, args...)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

func (s store) revisions(ctx context.Context, where string, args ...any) ([]revision, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+revisionColumns+` FROM teacher_review_revisions x `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanRevision)
}

func (s store) revision(ctx context.Context, where string, args ...any) (*revision, error) {
	found, err := s.revisions(ctx, where, args...)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

func (s store) reviewByID(ctx context.Context, id uuid.UUID) (*review, error) {
	return s.review(ctx, `WHERE r.id = $1`, id)
}

func (s store) reviewOf(ctx context.Context, authorID uuid.UUID, teacherISU int) (*review, error) {
	return s.review(ctx, `WHERE r.author_id = $1 AND r.teacher_isu = $2`, authorID, teacherISU)
}

// lockOf serializes the author's saves of one review; false when the author has none yet.
func (s store) lockOf(ctx context.Context, authorID uuid.UUID, teacherISU int) (bool, error) {
	return s.exists(ctx, `SELECT id FROM teacher_reviews WHERE author_id = $1 AND teacher_isu = $2 FOR UPDATE`, authorID, teacherISU)
}

func (s store) lockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	return s.exists(ctx, `SELECT id FROM teacher_reviews WHERE id = $1 FOR UPDATE`, id)
}

func (s store) exists(ctx context.Context, sql string, args ...any) (bool, error) {
	var id uuid.UUID
	err := s.db.Q(ctx).QueryRow(ctx, sql, args...).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, nil
	}
	return err == nil, err
}

// visibleOf are the teacher's reviews that are not hidden, whatever their revisions.
func (s store) visibleOf(ctx context.Context, teacherISU int) ([]review, error) {
	return s.reviews(ctx, `WHERE r.teacher_isu = $1 AND r.hidden_at IS NULL`, teacherISU)
}

func (s store) byAuthor(ctx context.Context, authorID uuid.UUID) ([]review, error) {
	return s.reviews(ctx, `WHERE r.author_id = $1`, authorID)
}

// publishedFor tells whether others can see a review of the teacher: not hidden and with approved content.
func (s store) publishedFor(ctx context.Context, teacherISU int) (bool, error) {
	var ok bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM teacher_reviews r
		WHERE r.teacher_isu = $1 AND r.hidden_at IS NULL
		  AND EXISTS (SELECT 1 FROM teacher_review_revisions x WHERE x.review_id = r.id AND x.status = 'APPROVED'))`,
		teacherISU).Scan(&ok)
	return ok, err
}

func (s store) countByVerification(ctx context.Context, v wire.ReviewVerification) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT COUNT(*) FROM teacher_reviews WHERE verification = $1`, v).Scan(&n)
	return n, err
}

func (s store) insertReview(ctx context.Context, r *review) error {
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO teacher_reviews (id, author_id, teacher_isu, subject_title, text, anonymous,
		score, hidden_at, verification, verified_basis, verified_flow_id, verification_due_at, verification_attempts,
		verification_checked_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)`,
		r.ID, r.AuthorID, r.TeacherISU, r.SubjectTitle, r.Text, r.Anonymous, r.Score, r.HiddenAt, r.Verification,
		r.VerifiedBasis, r.VerifiedFlowID, r.VerificationDueAt, r.VerificationAttempts, r.VerificationCheckedAt,
		r.CreatedAt, r.UpdatedAt)
	return err
}

// updateReview writes the columns a save changes; the caller holds the row lock, so nobody changed the rest.
func (s store) updateReview(ctx context.Context, r *review) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE teacher_reviews SET subject_title = $2, text = $3, anonymous = $4,
		verification = $5, verified_basis = $6, verified_flow_id = $7, verification_due_at = $8,
		verification_attempts = $9, verification_checked_at = $10, updated_at = $11
		WHERE id = $1`,
		r.ID, r.SubjectTitle, r.Text, r.Anonymous, r.Verification, r.VerifiedBasis, r.VerifiedFlowID,
		r.VerificationDueAt, r.VerificationAttempts, r.VerificationCheckedAt, r.UpdatedAt)
	return err
}

func (s store) setHidden(ctx context.Context, reviewID uuid.UUID, hiddenAt *time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE teacher_reviews SET hidden_at = $2 WHERE id = $1`, reviewID, hiddenAt)
	return err
}

// deleteReview deletes the review; votes and flows cascade with it.
func (s store) deleteReview(ctx context.Context, id uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM teacher_reviews WHERE id = $1`, id)
	return err
}

// replaceFlows keeps flowIDs as the flows of the latest save.
func (s store) replaceFlows(ctx context.Context, reviewID uuid.UUID, flowIDs []int64) error {
	q := s.db.Q(ctx)
	if _, err := q.Exec(ctx, `DELETE FROM teacher_review_flows WHERE review_id = $1`, reviewID); err != nil {
		return err
	}
	if len(flowIDs) == 0 {
		return nil
	}
	_, err := q.Exec(ctx, `INSERT INTO teacher_review_flows (review_id, flow_id) SELECT $1, f FROM unnest($2::bigint[]) f`,
		reviewID, flowIDs)
	return err
}

func (s store) flowIDs(ctx context.Context, reviewID uuid.UUID) ([]int64, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT flow_id FROM teacher_review_flows WHERE review_id = $1 ORDER BY flow_id`, reviewID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int64])
}

// Revisions.

func (s store) revisionByID(ctx context.Context, id uuid.UUID) (*revision, error) {
	return s.revision(ctx, `WHERE x.id = $1`, id)
}

// latest is the newest revision of the review: the author's status.
func (s store) latest(ctx context.Context, reviewID uuid.UUID) (*revision, error) {
	return s.revision(ctx, `WHERE x.review_id = $1 ORDER BY x.number DESC LIMIT 1`, reviewID)
}

// latestApproved is the newest approved revision of the review: the content other viewers see.
func (s store) latestApproved(ctx context.Context, reviewID uuid.UUID) (*revision, error) {
	return s.revision(ctx, `WHERE x.review_id = $1 AND x.status = 'APPROVED' ORDER BY x.number DESC LIMIT 1`, reviewID)
}

func (s store) pending(ctx context.Context, reviewID uuid.UUID) (*revision, error) {
	return s.revision(ctx, `WHERE x.review_id = $1 AND x.status = 'PENDING'`, reviewID)
}

// latestApprovedIn is the newest approved revision of each given review that has one, by review.
func (s store) latestApprovedIn(ctx context.Context, reviewIDs []uuid.UUID) (map[uuid.UUID]revision, error) {
	found, err := s.revisions(ctx, `WHERE x.review_id = ANY($1) AND x.status = 'APPROVED'
		AND x.number = (SELECT MAX(y.number) FROM teacher_review_revisions y WHERE y.review_id = x.review_id AND y.status = 'APPROVED')`,
		reviewIDs)
	if err != nil {
		return nil, err
	}
	out := make(map[uuid.UUID]revision, len(found))
	for _, x := range found {
		out[x.ReviewID] = x
	}
	return out, nil
}

func (s store) revisionsOf(ctx context.Context, reviewID uuid.UUID) ([]revision, error) {
	return s.revisions(ctx, `WHERE x.review_id = $1 ORDER BY x.number`, reviewID)
}

func (s store) revisionsByIDs(ctx context.Context, ids []uuid.UUID) ([]revision, error) {
	return s.revisions(ctx, `WHERE x.id = ANY($1)`, ids)
}

func (s store) pendingByAuthor(ctx context.Context, authorID uuid.UUID) ([]revision, error) {
	return s.revisions(ctx, `JOIN teacher_reviews r ON r.id = x.review_id WHERE r.author_id = $1 AND x.status = 'PENDING'
		ORDER BY x.submitted_at, x.id`, authorID)
}

// countByAuthorSince is the author's revisions sent at or after since: the daily submission limit.
func (s store) countByAuthorSince(ctx context.Context, authorID uuid.UUID, since time.Time) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT COUNT(*) FROM teacher_review_revisions x JOIN teacher_reviews r ON r.id = x.review_id
		WHERE r.author_id = $1 AND x.submitted_at >= $2`, authorID, since).Scan(&n)
	return n, err
}

func (s store) countByAuthorAndStatus(ctx context.Context, authorID uuid.UUID, status wire.ReviewRevisionStatus) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT COUNT(*) FROM teacher_review_revisions x JOIN teacher_reviews r ON r.id = x.review_id
		WHERE r.author_id = $1 AND x.status = $2`, authorID, status).Scan(&n)
	return n, err
}

func (s store) insertRevision(ctx context.Context, x *revision) error {
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO teacher_review_revisions (id, review_id, number, subject_title, text, status,
		submitted_at, decided_at, note) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)`,
		x.ID, x.ReviewID, x.Number, x.SubjectTitle, x.Text, x.Status, x.SubmittedAt, x.DecidedAt, x.Note)
	return err
}

// setOutcome writes the outcome fields, the only ones that change after sending.
func (s store) setOutcome(ctx context.Context, x *revision) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE teacher_review_revisions SET status = $2, decided_at = $3, note = $4 WHERE id = $1`,
		x.ID, x.Status, x.DecidedAt, x.Note)
	return err
}

func (s store) deleteRevisions(ctx context.Context, reviewID uuid.UUID) error {
	_, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM teacher_review_revisions WHERE review_id = $1`, reviewID)
	return err
}

// Votes. table is teacher_review_votes for own reviews and external_teacher_review_votes for Reviews copies; both
// have the same shape.

type voteTable string

const (
	ownVotes  voteTable = "teacher_review_votes"
	copyVotes voteTable = "external_teacher_review_votes"
)

// castVote applies -1 or 1 (replacing the previous value, which keeps its first casting time) or 0 (removing it).
func (s store) castVote(ctx context.Context, table voteTable, reviewID, userID uuid.UUID, value int, now time.Time) error {
	q := s.db.Q(ctx)
	if value == 0 {
		_, err := q.Exec(ctx, `DELETE FROM `+string(table)+` WHERE review_id = $1 AND user_id = $2`, reviewID, userID)
		return err
	}
	_, err := q.Exec(ctx, `INSERT INTO `+string(table)+` (review_id, user_id, value, created_at) VALUES ($1, $2, $3, $4)
		ON CONFLICT (review_id, user_id) DO UPDATE SET value = excluded.value`, reviewID, userID, value, now)
	return err
}

func (s store) voteSum(ctx context.Context, table voteTable, reviewID uuid.UUID) (int, error) {
	var sum int
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT COALESCE(SUM(value), 0)::int FROM `+string(table)+` WHERE review_id = $1`, reviewID).Scan(&sum)
	return sum, err
}

func (s store) setScore(ctx context.Context, reviewID uuid.UUID, score int) error {
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE teacher_reviews SET score = $2 WHERE id = $1`, reviewID, score)
	return err
}

// votesOf are userID's votes among reviewIDs, by review.
func (s store) votesOf(ctx context.Context, table voteTable, userID uuid.UUID, reviewIDs []uuid.UUID) (map[uuid.UUID]int, error) {
	out := map[uuid.UUID]int{}
	if len(reviewIDs) == 0 {
		return out, nil
	}
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT review_id, value FROM `+string(table)+` WHERE user_id = $1 AND review_id = ANY($2)`,
		userID, reviewIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id uuid.UUID
		var value int16
		if err := rows.Scan(&id, &value); err != nil {
			return nil, err
		}
		out[id] = int(value)
	}
	return out, rows.Err()
}
