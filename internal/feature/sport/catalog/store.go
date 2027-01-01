package catalog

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

// store is the SQL of the catalog. Every method runs in the transaction ctx carries, or on the pool.
type store struct{ db *db.DB }

// lessonSelect reads a lesson with its time slot and teacher joined, as the Kotlin entity loads them eagerly.
const lessonSelect = `SELECT l.id, l.section_id, l.section_name, l.section_level, l.lesson_level, l.type_id,
	l.time_slot_id, ts.time_start, ts.time_end, l.building_id, l.teacher_isu, t.name, l.room_id, l.room_name,
	l.starts_at, l.ends_at, l.last_seen_at
	FROM sport_lessons l
	LEFT JOIN sport_time_slots ts ON ts.id = l.time_slot_id
	LEFT JOIN sport_teachers t ON t.isu = l.teacher_isu`

// lessons runs lessonSelect with the clause where. Times come back in UTC, as Hibernate reads the Kotlin entity's
// OffsetDateTime (jdbc.time_zone=UTC), so lesson start and end are written with Z on the wire, not with the +03:00
// the upstream sent; the replay stand confirmed it. The location is set here, not left to pgx and the TZ of the
// process.
func (s store) lessons(ctx context.Context, where string, args ...any) ([]ports.SportLesson, error) {
	rows, err := s.db.Q(ctx).Query(ctx, lessonSelect+" "+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ports.SportLesson{}
	for rows.Next() {
		var x ports.SportLesson
		var slotStart, slotEnd, teacher *string
		if err := rows.Scan(&x.ID, &x.SectionID, &x.SectionName, &x.SectionLevel, &x.LessonLevel, &x.TypeID,
			&x.TimeSlotID, &slotStart, &slotEnd, &x.BuildingID, &x.TeacherISU, &teacher, &x.RoomID, &x.RoomName,
			&x.Start, &x.End, &x.LastSeenAt); err != nil {
			return nil, err
		}
		x.TimeSlotStart, x.TimeSlotEnd, x.TeacherName = deref(slotStart), deref(slotEnd), deref(teacher)
		x.Start, x.End, x.LastSeenAt = x.Start.UTC(), x.End.UTC(), x.LastSeenAt.UTC()
		out = append(out, x)
	}
	return out, rows.Err()
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func (s store) placesLimit(ctx context.Context, id int64) (*int, error) {
	var n *int
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT places_limit FROM sport_lessons WHERE id = $1`, id).Scan(&n)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return n, err
}

// recordPlacesLimits stores each lesson's total places from the limits pass, the base of the section cap; a row is
// written only on change, negative limits are ignored.
func (s store) recordPlacesLimits(ctx context.Context, limits map[int64]int) error {
	ids := make([]int64, 0, len(limits))
	values := make([]int32, 0, len(limits))
	for id, limit := range limits {
		if limit >= 0 {
			ids = append(ids, id)
			values = append(values, int32(limit))
		}
	}
	if len(ids) == 0 {
		return nil
	}
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE sport_lessons l SET places_limit = v.places_limit
		FROM unnest($1::bigint[], $2::integer[]) AS v(id, places_limit)
		WHERE l.id = v.id AND l.places_limit IS DISTINCT FROM v.places_limit`, ids, values)
	return err
}

// Dictionaries.

// labelTable names a dictionary table and its key column.
type labelTable struct{ table, key string }

var (
	buildingsTable = labelTable{"sport_buildings", "id"}
	sectionsTable  = labelTable{"sport_sections", "id"}
	teachersTable  = labelTable{"sport_teachers", "isu"}
)

type label struct {
	id   int64
	name string
}

type timeSlot struct {
	id         int64
	start, end string
}

// upsertLabels inserts the new rows and renames the known ones whose name changed.
func (s store) upsertLabels(ctx context.Context, t labelTable, rows []label) error {
	if len(rows) == 0 {
		return nil
	}
	ids, names := make([]int64, len(rows)), make([]string, len(rows))
	for i, r := range rows {
		ids[i], names[i] = r.id, r.name
	}
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO `+t.table+` (`+t.key+`, name)
		SELECT * FROM unnest($1::bigint[], $2::varchar[])
		ON CONFLICT (`+t.key+`) DO UPDATE SET name = EXCLUDED.name WHERE `+t.table+`.name IS DISTINCT FROM EXCLUDED.name`,
		ids, names)
	return err
}

// insertLabels adds rows that do not exist yet and never touches an existing one.
func (s store) insertLabels(ctx context.Context, t labelTable, rows []label) error {
	if len(rows) == 0 {
		return nil
	}
	ids, names := make([]int64, len(rows)), make([]string, len(rows))
	for i, r := range rows {
		ids[i], names[i] = r.id, r.name
	}
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO `+t.table+` (`+t.key+`, name)
		SELECT * FROM unnest($1::bigint[], $2::varchar[]) ON CONFLICT DO NOTHING`, ids, names)
	return err
}

func (s store) upsertTimeSlots(ctx context.Context, rows []timeSlot, overwrite bool) error {
	if len(rows) == 0 {
		return nil
	}
	ids, starts, ends := make([]int64, len(rows)), make([]string, len(rows)), make([]string, len(rows))
	for i, r := range rows {
		ids[i], starts[i], ends[i] = r.id, r.start, r.end
	}
	conflict := ` ON CONFLICT DO NOTHING`
	if overwrite {
		conflict = ` ON CONFLICT (id) DO UPDATE SET time_start = EXCLUDED.time_start, time_end = EXCLUDED.time_end
			WHERE (sport_time_slots.time_start, sport_time_slots.time_end) IS DISTINCT FROM (EXCLUDED.time_start, EXCLUDED.time_end)`
	}
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO sport_time_slots (id, time_start, time_end)
		SELECT * FROM unnest($1::bigint[], $2::varchar[], $3::varchar[])`+conflict, ids, starts, ends)
	return err
}

// upsertTerm stores the sport term My ITMO names as current.
func (s store) upsertTerm(ctx context.Context, t ports.SportTerm) error {
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO sport_terms (id, starts_on, ends_on) VALUES ($1, $2::text::date, $3::text::date)
		ON CONFLICT (id) DO UPDATE SET starts_on = EXCLUDED.starts_on, ends_on = EXCLUDED.ends_on
			WHERE (sport_terms.starts_on, sport_terms.ends_on) IS DISTINCT FROM (EXCLUDED.starts_on, EXCLUDED.ends_on)`,
		t.ID, t.StartsOn.String(), t.EndsOn.String())
	return err
}

// term is the latest stored sport term, nil when there is none.
func (s store) term(ctx context.Context) (*ports.SportTerm, error) {
	var t ports.SportTerm
	var start, end time.Time
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT id, starts_on, ends_on FROM sport_terms
		ORDER BY starts_on DESC, id DESC LIMIT 1`).Scan(&t.ID, &start, &end)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	t.StartsOn, t.EndsOn = jsonx.DateOf(start), jsonx.DateOf(end)
	return &t, nil
}

// existingIDs are the ids among ids that t (or sport_time_slots) holds.
func (s store) existingIDs(ctx context.Context, table, key string, ids []int64) (map[int64]bool, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+key+` FROM `+table+` WHERE `+key+` = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	found, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(found))
	for _, id := range found {
		out[id] = true
	}
	return out, nil
}

// Lessons as the refresh writes them.

// lessonRow is the stored part of a lesson the refresh compares and writes.
type lessonRow struct {
	id           int64
	sectionID    int64
	sectionLevel int64
	lessonLevel  int64
	typeID       int64
	sectionName  string
	timeSlotID   int64
	buildingID   *int64
	teacherISU   int64
	roomID       int64
	roomName     string
	start, end   time.Time
	lastSeenAt   time.Time
}

// sameContent reports that other carries the same lesson, apart from when it was last seen.
func (r lessonRow) sameContent(other lessonRow) bool {
	return r.sectionID == other.sectionID && r.sectionLevel == other.sectionLevel &&
		r.lessonLevel == other.lessonLevel && r.typeID == other.typeID && r.sectionName == other.sectionName &&
		r.timeSlotID == other.timeSlotID && equalPtr(r.buildingID, other.buildingID) &&
		r.teacherISU == other.teacherISU && r.roomID == other.roomID && r.roomName == other.roomName &&
		r.start.Equal(other.start) && r.end.Equal(other.end)
}

func equalPtr(a, b *int64) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

func (s store) lessonRows(ctx context.Context, ids []int64) (map[int64]lessonRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT id, section_id, section_level, lesson_level, type_id, section_name,
		time_slot_id, building_id, teacher_isu, room_id, room_name, starts_at, ends_at, last_seen_at
		FROM sport_lessons WHERE id = ANY($1)`, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]lessonRow{}
	for rows.Next() {
		var r lessonRow
		if err := rows.Scan(&r.id, &r.sectionID, &r.sectionLevel, &r.lessonLevel, &r.typeID, &r.sectionName,
			&r.timeSlotID, &r.buildingID, &r.teacherISU, &r.roomID, &r.roomName, &r.start, &r.end, &r.lastSeenAt); err != nil {
			return nil, err
		}
		out[r.id] = r
	}
	return out, rows.Err()
}

// writeLessons inserts added and rewrites changed in one round trip.
func (s store) writeLessons(ctx context.Context, added, changed []lessonRow) error {
	if len(added) == 0 && len(changed) == 0 {
		return nil
	}
	b := &pgx.Batch{}
	for _, r := range added {
		b.Queue(`INSERT INTO sport_lessons (id, section_id, section_level, lesson_level, type_id, section_name,
			time_slot_id, building_id, teacher_isu, room_id, room_name, starts_at, ends_at, last_seen_at)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)`,
			r.id, r.sectionID, r.sectionLevel, r.lessonLevel, r.typeID, r.sectionName, r.timeSlotID, r.buildingID,
			r.teacherISU, r.roomID, r.roomName, r.start, r.end, r.lastSeenAt)
	}
	for _, r := range changed {
		b.Queue(`UPDATE sport_lessons SET section_id = $2, section_level = $3, lesson_level = $4, type_id = $5,
			section_name = $6, time_slot_id = $7, building_id = $8, teacher_isu = $9, room_id = $10, room_name = $11,
			starts_at = $12, ends_at = $13, last_seen_at = $14 WHERE id = $1`,
			r.id, r.sectionID, r.sectionLevel, r.lessonLevel, r.typeID, r.sectionName, r.timeSlotID, r.buildingID,
			r.teacherISU, r.roomID, r.roomName, r.start, r.end, r.lastSeenAt)
	}
	return s.db.Q(ctx).SendBatch(ctx, b).Close()
}

func (s store) touchLessons(ctx context.Context, ids []int64, seenAt time.Time) error {
	if len(ids) == 0 {
		return nil
	}
	_, err := s.db.Q(ctx).Exec(ctx, `UPDATE sport_lessons SET last_seen_at = $2 WHERE id = ANY($1)`, ids, seenAt)
	return err
}

// Update logs.

// updateLog is a row of sport_update_logs to insert.
type updateLog struct {
	at            time.Time
	outcome       wire.SportUpdateOutcome
	durationMs    int64
	received      int
	added         int
	updated       int
	skipped       int
	errorCategory *wire.SportUpdateErrorCategory
}

// insertLog writes the log and links the lessons it added.
func (s store) insertLog(ctx context.Context, l updateLog, newLessons []int64) (int64, error) {
	var id int64
	var category *string
	if l.errorCategory != nil {
		c := string(*l.errorCategory)
		category = &c
	}
	err := s.db.Q(ctx).QueryRow(ctx, `INSERT INTO sport_update_logs (update_timestamp, outcome, duration_millis,
		received_lessons, new_lessons_added, updated_lessons, skipped_lessons, error_category)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		l.at, string(l.outcome), l.durationMs, l.received, l.added, l.updated, l.skipped, category).Scan(&id)
	if err != nil {
		return 0, err
	}
	if len(newLessons) > 0 {
		_, err = s.db.Q(ctx).Exec(ctx, `INSERT INTO sport_update_logs_new_lessons (sport_update_log_id, new_lessons_id)
			SELECT $1, unnest($2::bigint[])`, id, newLessons)
	}
	return id, err
}

// deleteLogsBefore deletes at most batch logs older than cutoff, oldest first; their links go by the foreign key.
func (s store) deleteLogsBefore(ctx context.Context, cutoff time.Time, batch int) (int, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `WITH expired_logs AS (
			SELECT id FROM sport_update_logs
			WHERE update_timestamp < $1
			ORDER BY update_timestamp, id
			LIMIT $2
		)
		DELETE FROM sport_update_logs logs
		USING expired_logs
		WHERE logs.id = expired_logs.id`, cutoff, batch)
	if err != nil {
		return 0, err
	}
	return int(tag.RowsAffected()), nil
}

// Bookings.

// replaceFutureBookings makes the user's bookings of lessons not yet started exactly lessonIDs (unknown lessons are
// skipped); bookings of started lessons stay.
func (s store) replaceFutureBookings(ctx context.Context, userID uuid.UUID, lessonIDs []int64, now time.Time) error {
	if _, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM sport_bookings b
		USING sport_lessons l
		WHERE l.id = b.lesson_id
		  AND b.user_id = $1
		  AND l.starts_at > $3
		  AND NOT (b.lesson_id = ANY($2))`, userID, lessonIDs, now); err != nil {
		return err
	}
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO sport_bookings (user_id, lesson_id, created_at)
		SELECT $1, l.id, $3
		FROM sport_lessons l
		WHERE l.id = ANY($2)
		ON CONFLICT (user_id, lesson_id) DO NOTHING`, userID, lessonIDs, now)
	return err
}

// booking is a confirmed sign-up of a user, by ISU.
type booking struct {
	isu      int
	lessonID int64
}

// bookingsOf are the bookings of the users of isus whose lesson ends at or after cutoff.
func (s store) bookingsOf(ctx context.Context, isus []int, cutoff time.Time) ([]booking, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT u.isu, b.lesson_id
		FROM sport_bookings b
		JOIN sport_lessons l ON l.id = b.lesson_id
		JOIN users u ON u.id = b.user_id
		WHERE l.ends_at >= $2 AND u.isu = ANY($1)
		ORDER BY b.id`, isus, cutoff)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []booking
	for rows.Next() {
		var b booking
		if err := rows.Scan(&b.isu, &b.lessonID); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (s store) isBooked(ctx context.Context, userID uuid.UUID, lessonID int64) (bool, error) {
	var ok bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM sport_bookings WHERE user_id = $1 AND lesson_id = $2)`,
		userID, lessonID).Scan(&ok)
	return ok, err
}
