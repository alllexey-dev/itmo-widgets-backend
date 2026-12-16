package scenarios

import (
	"fmt"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// State the admin scenarios read and act on, built through the public routes the way the app and the web do. What
// no route can make (the ADMIN role, the sport catalog the My ITMO refresh would fill) goes into both databases by
// the same SQL.
//
// Made-up ISU numbers of the admin files: 3206xx. Sport catalog ids are 9206xx.

var admMoscow = time.FixedZone("MSK", 3*60*60)

// admGrantAdmin gives an enrolled user the ADMIN role the way production does: a row of user_roles, by SQL.
func admGrantAdmin(s *replay.S, isu int) {
	s.SQL(`INSERT INTO user_roles (user_id, role, granted_at) SELECT id, 'ADMIN', now() FROM users WHERE isu = $1
		ON CONFLICT DO NOTHING`, isu)
}

// admGroup is a group of another faculty and course, so the audience statistics have more than one row.
func admGroup(name string, course int, faculty int64, short string) replay.Group {
	return replay.Group{Name: name, Course: course, FacultyID: faculty, FacultyName: "Факультет " + short,
		FacultyShort: short, Qualification: 9000001, QualName: "Бакалавр"}
}

// admSportCatalog puts one section with a coach and two future lessons into both databases; base keeps the ids of
// scenarios apart (sections base, lessons base+1 and base+2, the coach is coachISU).
func admSportCatalog(s *replay.S, base int64, coachISU int, section string) {
	day := time.Now().In(admMoscow).AddDate(0, 0, 3)
	start := time.Date(day.Year(), day.Month(), day.Day(), 10, 0, 0, 0, admMoscow)
	s.SQL(`INSERT INTO sport_sections (id, name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, base, section)
	s.SQL(`INSERT INTO sport_time_slots (id, time_start, time_end) VALUES ($1, '10:00', '11:30') ON CONFLICT DO NOTHING`, base)
	s.SQL(`INSERT INTO sport_teachers (isu, name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, coachISU, "Тренеров Тренер Тренерович")
	s.SQL(`INSERT INTO sport_buildings (id, name) VALUES ($1, 'Кронверкский пр., 49') ON CONFLICT DO NOTHING`, base)
	for i := int64(1); i <= 2; i++ {
		at := start.AddDate(0, 0, int(7*(i-1)))
		s.SQL(`INSERT INTO sport_lessons (id, section_id, section_level, lesson_level, type_id, section_name, time_slot_id,
			building_id, teacher_isu, room_id, room_name, starts_at, ends_at, last_seen_at, places_limit)
			VALUES ($1, $2, 1, 1, 2, $3, $2, $2, $4, 1, 'Зал 1', $5, $6, now(), 20) ON CONFLICT DO NOTHING`,
			base+i, base, section, coachISU, at, at.Add(90*time.Minute))
	}
}

// admLesson is one academic pair of a schedule sync.
func admLesson(pairID, subjectID, flowID int64, subject string, teacherISU int, date string) map[string]any {
	return map[string]any{
		"pairId": pairID, "subjectId": subjectID, "subjectName": subject, "flowId": flowID, "flowTypeId": 2,
		"date": date, "start": "08:20:00", "end": "09:50:00", "type": "Лекция", "typeId": 1, "format": "Очно",
		"formatId": 1, "groupName": "R3999", "building": "Кронверкский пр., 49", "buildingId": 1,
		"mainBuildingId": 1, "room": "1404", "note": nil, "teacherFio": "Преподов Препод", "teacherIsu": teacherISU,
	}
}

// admXClient is the client header of an Android install.
func admXClient(version, install string) map[string]string {
	return map[string]string{"X-Client": fmt.Sprintf("kind=android; version=%s; install=%s", version, install)}
}

func admToday() string { return time.Now().In(admMoscow).Format("2006-01-02") }

func admDaysAgo(n int) string { return time.Now().In(admMoscow).AddDate(0, 0, -n).Format("2006-01-02") }
