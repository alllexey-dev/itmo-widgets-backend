package schedule

import (
	"context"
	"crypto/md5"
	"fmt"
	"strconv"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// lesson is one schedule_lessons row: a lesson of an owner's upload.
type lesson struct {
	userISU int
	wire.LessonDto
}

// lessonID is the row id of an owner's pair, Java UUID.nameUUIDFromBytes("<pairId>-<userIsu>"): the MD5 of the text
// as a version 3 UUID. An upsert keeps the id of an existing row.
func lessonID(pairID int64, userISU int) uuid.UUID {
	sum := md5.Sum([]byte(strconv.FormatInt(pairID, 10) + "-" + strconv.Itoa(userISU)))
	sum[6] = sum[6]&0x0f | 0x30
	sum[8] = sum[8]&0x3f | 0x80
	return uuid.UUID(sum)
}

func sqlDate(d jsonx.LocalDate) pgtype.Date {
	return pgtype.Date{Time: d.In(time.UTC), Valid: true}
}

// sqlTime rounds to the microseconds of time(6), as PostgreSQL does with a finer value.
func sqlTime(t jsonx.LocalTime) pgtype.Time {
	micros := int64(t.Hour)*3_600_000_000 + int64(t.Minute)*60_000_000 + int64(t.Second)*1_000_000 + (int64(t.Nano)+500)/1000
	return pgtype.Time{Microseconds: micros, Valid: true}
}

func localTime(t pgtype.Time) jsonx.LocalTime {
	m := t.Microseconds
	return jsonx.LocalTime{
		Hour:   int(m / 3_600_000_000),
		Minute: int(m / 60_000_000 % 60),
		Second: int(m / 1_000_000 % 60),
		Nano:   int(m%1_000_000) * 1000,
	}
}

// lessonColumns are the columns of a LessonDto, in scanLesson's order.
const lessonColumns = `user_isu, date, pair_id, subject_id, subject_name, teacher_isu, teacher_fio, start_time, end_time,
	type, type_id, group_name, flow_id, flow_type_id, note, room, building, building_id, main_building_id, format,
	format_id`

func scanLesson(rows pgx.Rows) (lesson, error) {
	var l lesson
	var date pgtype.Date
	var start, end pgtype.Time
	err := rows.Scan(&l.userISU, &date, &l.PairID, &l.SubjectID, &l.SubjectName, &l.TeacherISU, &l.TeacherFio, &start,
		&end, &l.Type, &l.TypeID, &l.GroupName, &l.FlowID, &l.FlowTypeID, &l.Note, &l.Room, &l.Building, &l.BuildingID,
		&l.MainBuildingID, &l.Format, &l.FormatID)
	if err != nil {
		return lesson{}, err
	}
	l.Date = jsonx.DateOf(date.Time)
	l.Start = localTime(start)
	l.End = localTime(end)
	return l, nil
}

// store is the SQL of schedule_lessons and schedule_flows (Kotlin LessonRepository, LessonService's JDBC,
// UserSubjectFlowRepository, ScheduleStatisticsRepository). Every method runs in the transaction of ctx, or on the
// pool without one.
type store struct {
	db *db.DB
}

func (s store) lessons(ctx context.Context, sql string, args ...any) ([]lesson, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("schedule: read lessons: %w", err)
	}
	defer rows.Close()
	out := []lesson{}
	for rows.Next() {
		l, err := scanLesson(rows)
		if err != nil {
			return nil, fmt.Errorf("schedule: read lessons: %w", err)
		}
		out = append(out, l)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("schedule: read lessons: %w", err)
	}
	return out, nil
}

// lessonsOf are the owner's lessons from start to end, by date and start (findAllByIsuAndDates).
func (s store) lessonsOf(ctx context.Context, isu int, start, end jsonx.LocalDate) ([]lesson, error) {
	return s.lessons(ctx, `SELECT `+lessonColumns+` FROM schedule_lessons
		WHERE user_isu = $1 AND date BETWEEN $2 AND $3
		ORDER BY date, start_time`, isu, sqlDate(start), sqlDate(end))
}

// lessonsOn are the lessons of isus on date by the (user_isu, date) index, each owner's by start
// (findAllByIsuInAndDate).
func (s store) lessonsOn(ctx context.Context, isus []int, date jsonx.LocalDate) ([]lesson, error) {
	return s.lessons(ctx, `SELECT `+lessonColumns+` FROM schedule_lessons
		WHERE user_isu = ANY($1) AND date = $2
		ORDER BY user_isu, start_time, end_time, pair_id`, isus, sqlDate(date))
}

func (s store) ints(ctx context.Context, sql string, args ...any) ([]int64, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, fmt.Errorf("schedule: query: %w", err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	if err != nil {
		return nil, fmt.Errorf("schedule: query: %w", err)
	}
	if out == nil {
		out = []int64{}
	}
	return out, nil
}

// attendees are the owners with the pair on date (findAllUsersByPairIdAndDate).
func (s store) attendees(ctx context.Context, pairID int64, date jsonx.LocalDate) ([]int64, error) {
	return s.ints(ctx, `SELECT DISTINCT user_isu::bigint FROM schedule_lessons WHERE pair_id = $1 AND date = $2`,
		pairID, sqlDate(date))
}

// sync replaces the owner's lessons from start to end with snapshot: rows of the range missing from it go, the rest
// are upserted by (user_isu, pair_id). The caller holds the owner's row lock.
func (s store) sync(ctx context.Context, isu int, start, end jsonx.LocalDate, pairIDs []int64, snapshot []lesson) error {
	q := s.db.Q(ctx)
	if _, err := q.Exec(ctx, `DELETE FROM schedule_lessons WHERE user_isu = $1 AND date BETWEEN $2 AND $3
		AND pair_id <> ALL($4)`, isu, sqlDate(start), sqlDate(end), pairIDs); err != nil {
		return fmt.Errorf("schedule: delete lessons: %w", err)
	}
	if len(snapshot) == 0 {
		return nil
	}
	batch := &pgx.Batch{}
	for _, l := range snapshot {
		batch.Queue(`INSERT INTO schedule_lessons (
				id, user_isu, date, pair_id, subject_id, subject_name, teacher_isu, teacher_fio, start_time, end_time,
				type, type_id, group_name, flow_id, flow_type_id, note, room, building, building_id, main_building_id,
				format, format_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, $17, $18, $19, $20, $21, $22)
			ON CONFLICT (user_isu, pair_id) DO UPDATE SET
				date = EXCLUDED.date,
				subject_id = EXCLUDED.subject_id,
				subject_name = EXCLUDED.subject_name,
				teacher_isu = EXCLUDED.teacher_isu,
				teacher_fio = EXCLUDED.teacher_fio,
				start_time = EXCLUDED.start_time,
				end_time = EXCLUDED.end_time,
				type = EXCLUDED.type,
				type_id = EXCLUDED.type_id,
				group_name = EXCLUDED.group_name,
				flow_id = EXCLUDED.flow_id,
				flow_type_id = EXCLUDED.flow_type_id,
				note = EXCLUDED.note,
				room = EXCLUDED.room,
				building = EXCLUDED.building,
				building_id = EXCLUDED.building_id,
				main_building_id = EXCLUDED.main_building_id,
				format = EXCLUDED.format,
				format_id = EXCLUDED.format_id`,
			lessonID(l.PairID, l.userISU), l.userISU, sqlDate(l.Date), l.PairID, l.SubjectID, l.SubjectName, l.TeacherISU,
			l.TeacherFio, sqlTime(l.Start), sqlTime(l.End), l.Type, l.TypeID, l.GroupName, l.FlowID, l.FlowTypeID, l.Note,
			l.Room, l.Building, l.BuildingID, l.MainBuildingID, l.Format, l.FormatID)
	}
	if err := q.SendBatch(ctx, batch).Close(); err != nil {
		return fmt.Errorf("schedule: upsert lessons: %w", err)
	}
	return nil
}

// upsertFlow records a flow of the user; a narrower later sync never moves last_seen back.
func (s store) upsertFlow(ctx context.Context, userID uuid.UUID, subjectID int64, periodKey string, flowID int64, groupName string, typeID int, lastSeen jsonx.LocalDate) error {
	_, err := s.db.Q(ctx).Exec(ctx, `INSERT INTO schedule_flows (user_id, subject_id, period_key, flow_id, group_name, type_id, last_seen)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (user_id, subject_id, period_key, flow_id) DO UPDATE SET
			group_name = EXCLUDED.group_name,
			type_id = EXCLUDED.type_id,
			last_seen = GREATEST(schedule_flows.last_seen, EXCLUDED.last_seen)`,
		userID, subjectID, periodKey, flowID, groupName, typeID, sqlDate(lastSeen))
	if err != nil {
		return fmt.Errorf("schedule: record flow: %w", err)
	}
	return nil
}

// flowsOf are the user's flows of a subject in a period by flow id (findByUserAndScope).
func (s store) flowsOf(ctx context.Context, userID uuid.UUID, subjectID int64, periodKey string) ([]flowRow, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT flow_id, group_name, type_id FROM schedule_flows
		WHERE user_id = $1 AND subject_id = $2 AND period_key = $3 ORDER BY flow_id`, userID, subjectID, periodKey)
	if err != nil {
		return nil, fmt.Errorf("schedule: read flows: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (flowRow, error) {
		var f flowRow
		err := row.Scan(&f.flowID, &f.groupName, &f.typeID)
		return f, err
	})
	if err != nil {
		return nil, fmt.Errorf("schedule: read flows: %w", err)
	}
	return out, nil
}

type flowRow struct {
	flowID    int64
	groupName string
	typeID    int
}

// studentsOf are the users with a flow of the subject in the period; idx_user_subject_flows_flow serves it.
func (s store) studentsOf(ctx context.Context, subjectID int64, periodKey string) ([]ports.FlowMember, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT u.isu, COALESCE(u.name, '') FROM users u
		WHERE u.isu > 0 AND u.id IN (SELECT user_id FROM schedule_flows WHERE subject_id = $1 AND period_key = $2)
		ORDER BY u.isu`, subjectID, periodKey)
	if err != nil {
		return nil, fmt.Errorf("schedule: read students: %w", err)
	}
	out, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.FlowMember, error) {
		var m ports.FlowMember
		err := row.Scan(&m.ISU, &m.Name)
		return m, err
	})
	if err != nil {
		return nil, fmt.Errorf("schedule: read students: %w", err)
	}
	return out, nil
}

func (s store) isMember(ctx context.Context, userID uuid.UUID, subjectID int64, periodKey string, flowID int64) (bool, error) {
	var ok bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM schedule_flows
		WHERE user_id = $1 AND subject_id = $2 AND period_key = $3 AND flow_id = $4)`,
		userID, subjectID, periodKey, flowID).Scan(&ok)
	if err != nil {
		return false, fmt.Errorf("schedule: read flow: %w", err)
	}
	return ok, nil
}
