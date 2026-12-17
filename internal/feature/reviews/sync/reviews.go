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
)

// Copies are the review copies of the current provider as other features read them (ports.ExternalReviews). Every
// method joins the caller's tx.
type Copies struct {
	db *db.DB
}

var _ ports.ExternalReviews = (*Copies)(nil)

const copyColumns = `id, provider, external_id, teacher_isu, teacher_name, subject_title, source_title, source_link,
	date_raw, written_on, written_before_year, text, first_seen_at, last_seen_at, removed_at, score`

func (c *Copies) ActiveForTeacher(ctx context.Context, teacherISU int) ([]ports.ExternalReview, error) {
	return c.list(ctx, `SELECT `+copyColumns+` FROM external_teacher_reviews
		WHERE provider = $1 AND teacher_isu = $2 AND removed_at IS NULL`, string(provider), teacherISU)
}

func (c *Copies) AllActive(ctx context.Context) ([]ports.ExternalReview, error) {
	return c.list(ctx, `SELECT `+copyColumns+` FROM external_teacher_reviews
		WHERE provider = $1 AND removed_at IS NULL`, string(provider))
}

func (c *Copies) ActiveCopy(ctx context.Context, id uuid.UUID) (*ports.ExternalReview, error) {
	list, err := c.list(ctx, `SELECT `+copyColumns+` FROM external_teacher_reviews
		WHERE id = $2 AND provider = $1 AND removed_at IS NULL`, string(provider), id)
	if err != nil || len(list) == 0 {
		return nil, err
	}
	return &list[0], nil
}

func (c *Copies) SetScore(ctx context.Context, id uuid.UUID, score int) error {
	_, err := c.db.Q(ctx).Exec(ctx, `UPDATE external_teacher_reviews SET score = $2 WHERE id = $1`, id, score)
	return err
}

func (c *Copies) ActiveTeacherNames(ctx context.Context, isus []int) (map[int]string, error) {
	out := map[int]string{}
	if len(isus) == 0 {
		return out, nil
	}
	rows, err := c.db.Q(ctx).Query(ctx, `
		SELECT DISTINCT ON (teacher_isu) teacher_isu, teacher_name
		FROM external_teacher_reviews
		WHERE provider = $1 AND removed_at IS NULL AND teacher_isu = ANY($2)
		ORDER BY teacher_isu, last_seen_at DESC, first_seen_at DESC, id`, string(provider), isus)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var isu int
		var name string
		if err := rows.Scan(&isu, &name); err != nil {
			return nil, err
		}
		out[isu] = name
	}
	return out, rows.Err()
}

func (c *Copies) list(ctx context.Context, sql string, args ...any) ([]ports.ExternalReview, error) {
	rows, err := c.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.ExternalReview, error) {
		var r ports.ExternalReview
		var p string
		var writtenOn *time.Time
		err := row.Scan(&r.ID, &p, &r.ExternalID, &r.TeacherISU, &r.TeacherName, &r.SubjectTitle, &r.SourceTitle,
			&r.SourceLink, &r.DateRaw, &writtenOn, &r.WrittenBeforeYear, &r.Text, &r.FirstSeenAt, &r.LastSeenAt,
			&r.RemovedAt, &r.Score)
		r.Provider = ports.ReviewProvider(p)
		if writtenOn != nil {
			d := jsonx.DateOf(*writtenOn)
			r.WrittenOn = &d
		}
		return r, err
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return out, err
}
