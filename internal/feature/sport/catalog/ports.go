package catalog

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// lessons is ports.SportLessons.
type lessons struct{ st store }

func (l lessons) Lesson(ctx context.Context, id int64) (ports.SportLesson, error) {
	found, err := l.FindLesson(ctx, id)
	if err != nil {
		return ports.SportLesson{}, err
	}
	if found == nil {
		return ports.SportLesson{}, apierr.NotFoundf("SportLesson not found with ID: %d", id)
	}
	return *found, nil
}

func (l lessons) FindLesson(ctx context.Context, id int64) (*ports.SportLesson, error) {
	found, err := l.st.lessons(ctx, "WHERE l.id = $1", id)
	if err != nil || len(found) == 0 {
		return nil, err
	}
	return &found[0], nil
}

func (l lessons) LessonsByIDs(ctx context.Context, ids []int64) ([]ports.SportLesson, error) {
	return l.st.lessons(ctx, "WHERE l.id = ANY($1)", ids)
}

func (l lessons) LessonsStartingAt(ctx context.Context, start time.Time) ([]ports.SportLesson, error) {
	return l.st.lessons(ctx, "WHERE l.starts_at = $1", start)
}

func (l lessons) LessonsFrom(ctx context.Context, start time.Time) ([]ports.SportLesson, error) {
	return l.st.lessons(ctx, "WHERE l.starts_at >= $1 ORDER BY l.starts_at, l.id", start)
}

func (l lessons) PlacesLimit(ctx context.Context, id int64) (*int, error) {
	return l.st.placesLimit(ctx, id)
}

func (l lessons) Term(ctx context.Context) (*ports.SportTerm, error) { return l.st.term(ctx) }

func (l lessons) IsBooked(ctx context.Context, userID uuid.UUID, lessonID int64) (bool, error) {
	return l.st.isBooked(ctx, userID, lessonID)
}

// coaches is ports.SportCoaches: a teacher with a lesson in the catalog is a coach, trusted for reviews (ADR 0037).
type coaches struct{ st store }

func (c coaches) IsCoach(ctx context.Context, teacherISU int64) (bool, error) {
	var ok bool
	err := c.st.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sport_lessons WHERE teacher_isu = $1)`,
		teacherISU).Scan(&ok)
	return ok, err
}

func (c coaches) CoachISUs(ctx context.Context) ([]int64, error) {
	rows, err := c.st.db.Q(ctx).Query(ctx, `SELECT DISTINCT teacher_isu FROM sport_lessons`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var isu int64
		if err := rows.Scan(&isu); err != nil {
			return nil, err
		}
		out = append(out, isu)
	}
	return out, rows.Err()
}

// catalogAdmin is ports.SportCatalogAdmin over sport_update_logs.
type catalogAdmin struct{ st store }

func (a catalogAdmin) CountOutcomesSince(ctx context.Context, since time.Time) ([]ports.SportOutcomeRow, error) {
	rows, err := a.st.db.Q(ctx).Query(ctx, `SELECT outcome, count(*), COALESCE(sum(duration_millis), 0)
		FROM sport_update_logs WHERE update_timestamp >= $1 GROUP BY outcome`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ports.SportOutcomeRow{}
	for rows.Next() {
		var r ports.SportOutcomeRow
		var outcome string
		if err := rows.Scan(&outcome, &r.Count, &r.TotalDurationMillis); err != nil {
			return nil, err
		}
		r.Outcome = wire.SportUpdateOutcome(outcome)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (a catalogAdmin) CountErrorsSince(ctx context.Context, since time.Time) ([]ports.SportErrorRow, error) {
	rows, err := a.st.db.Q(ctx).Query(ctx, `SELECT error_category, count(*) FROM sport_update_logs
		WHERE update_timestamp >= $1 AND error_category IS NOT NULL GROUP BY error_category`, since)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ports.SportErrorRow{}
	for rows.Next() {
		var r ports.SportErrorRow
		var category string
		if err := rows.Scan(&category, &r.Count); err != nil {
			return nil, err
		}
		r.Category = wire.SportUpdateErrorCategory(category)
		out = append(out, r)
	}
	return out, rows.Err()
}

func (a catalogAdmin) LastAt(ctx context.Context, outcome wire.SportUpdateOutcome) (*time.Time, error) {
	var at *time.Time
	err := a.st.db.Q(ctx).QueryRow(ctx, `SELECT max(update_timestamp) FROM sport_update_logs WHERE outcome = $1`,
		string(outcome)).Scan(&at)
	return at, err
}

func (a catalogAdmin) Latest(ctx context.Context) ([]ports.SportUpdateLog, error) {
	rows, err := a.st.db.Q(ctx).Query(ctx, `SELECT id, update_timestamp, outcome, duration_millis, received_lessons,
		new_lessons_added, updated_lessons, skipped_lessons, error_category
		FROM sport_update_logs ORDER BY update_timestamp DESC, id DESC LIMIT 50`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ports.SportUpdateLog{}
	for rows.Next() {
		var l ports.SportUpdateLog
		var outcome string
		var category *string
		if err := rows.Scan(&l.ID, &l.UpdateTimestamp, &outcome, &l.DurationMillis, &l.ReceivedLessons,
			&l.NewLessonsAdded, &l.UpdatedLessons, &l.SkippedLessons, &category); err != nil {
			return nil, err
		}
		l.Outcome = wire.SportUpdateOutcome(outcome)
		if category != nil {
			c := wire.SportUpdateErrorCategory(*category)
			l.ErrorCategory = &c
		}
		out = append(out, l)
	}
	return out, rows.Err()
}
