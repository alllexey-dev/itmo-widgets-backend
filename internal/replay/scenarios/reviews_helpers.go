package scenarios

import (
	"fmt"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Helpers of the reviews and moderation scenarios (reviews*.go, moderation*.go). Made-up ISU numbers of these files:
// 3205xx, split per scenario at the top of each file. Teachers are ISU numbers of the same range; most of them have
// no account, as in production.

// revAdmin is an enrolled user who is ADMIN: the first admin is granted only by SQL in production too
// (docs/ops/moderation.md, Roles).
func revAdmin(s *replay.S, isu int) *replay.Actor {
	a := s.User(isu)
	a.Enroll()
	s.SQL(`INSERT INTO user_roles (user_id, role, granted_at) SELECT id, 'ADMIN', now() FROM users WHERE isu = $1
		ON CONFLICT DO NOTHING`, isu)
	return a
}

// revModerator makes an enrolled user MODERATOR through the admin's route, as the web admin does.
func revModerator(s *replay.S, admin *replay.Actor, isu int) *replay.Actor {
	m := s.User(isu)
	m.Enroll()
	s.Step(fmt.Sprintf("admin makes %d a moderator", isu), replay.Req{Method: "PUT",
		Path: fmt.Sprintf("/api/admin/users/%d/roles/MODERATOR", isu), Auth: admin.Bearer(), Want: 200})
	return m
}

// revText is a review text of at least 30 characters.
func revText(what string) string {
	return "Преподаватель " + what + ": объясняет понятно, на вопросы отвечает подробно."
}

// revPick finds, on each side, the item of the array at list whose field match has the text want, and stores its
// field id as the variable name of that side. A side without such an item fails the scenario.
func revPick(s *replay.S, res *replay.Result, list, match, want, id, name string) {
	var got [2]string
	for _, side := range replay.Sides {
		resp := res.Resp[side]
		if resp == nil || resp.JSON == nil {
			continue
		}
		arr := resp.JSON.At(list)
		if arr == nil {
			continue
		}
		for _, it := range arr.Items {
			if n := it.At(match); n != nil && n.Text == want {
				if v := it.At(id); v != nil {
					got[side] = v.Text
				}
				break
			}
		}
	}
	for _, side := range replay.Sides {
		if got[side] == "" {
			s.Failf("pick %s: no item with %s = %q at %s on %s", name, match, want, list, side)
		}
	}
	s.Set(name, got[replay.Kotlin], got[replay.Go])
}

// revCase finds the open case of the revision with text in the moderator's queue; {{name}} is the case id and
// {{name.rev}} the revision id.
func revCase(s *replay.S, step string, mod replay.Auth, text, name string) {
	res := s.Step(step, replay.Req{Method: "GET", Path: "/api/moderation/cases", Auth: mod, Want: 200})
	revPick(s, res, "data", "target.revision.text", text, "id", name)
	revPick(s, res, "data", "target.revision.text", text, "target.revision.id", name+".rev")
}

// revDecide posts a decision on the case in the variable name.
func revDecide(s *replay.S, step string, mod replay.Auth, name string, body map[string]any, want int) *replay.Result {
	return s.Step(step, replay.Req{Method: "POST", Path: "/api/moderation/cases/{{" + name + "}}/decisions",
		Op: "POST /api/moderation/cases/{id}/decisions", Auth: mod, JSON: body, Want: want})
}

// revSave is the body of PUT /api/teachers/{isu}/reviews/mine.
func revSave(subject any, text string, anonymous any, flows ...int64) map[string]any {
	body := map[string]any{"subjectTitle": subject, "text": text}
	if anonymous != nil {
		body["anonymous"] = anonymous
	}
	if flows != nil {
		body["flowIds"] = flows
	}
	return body
}

// revLesson is one academic pair (flow type 2) of a schedule snapshot with the teacher.
func revLesson(pair int64, date string, subjectID int64, subject string, teacher int64, flow int64, flowType int) map[string]any {
	return map[string]any{
		"pairId": pair, "date": date, "start": "10:00:00", "end": "11:30:00",
		"subjectId": subjectID, "subjectName": subject, "teacherIsu": teacher, "teacherFio": "Преподавателев Тест",
		"type": "Лекции", "typeId": 1, "groupName": "R3999", "flowId": flow, "flowTypeId": flowType,
		"note": nil, "room": "1404", "building": "Кронверкский пр., д.49", "buildingId": 1, "mainBuildingId": 1,
		"format": "Очно", "formatId": 1,
	}
}

// revSeedCopy inserts a Reviews copy on both sides, as a sync run would; id is a fixed UUID, so both sides show it.
func revSeedCopy(s *replay.S, id string, external int64, teacher int, subject any, dateRaw string, writtenOn any,
	beforeYear any, text string, removed bool) {
	removedAt := "NULL"
	if removed {
		removedAt = "now()"
	}
	s.SQL(`INSERT INTO external_teacher_reviews (id, provider, external_id, teacher_isu, teacher_name, subject_title,
		source_title, source_link, date_raw, written_on, written_before_year, text, first_seen_at, last_seen_at,
		removed_at) VALUES ($1, 'REVIEWS_WORK_GD', $2, $3, 'Преподавателев Тест Тестович', $4, 'Отзывы', $5, $6, $7, $8,
		$9, now(), now(), `+removedAt+`)`, id, external, teacher, subject,
		"https://example.invalid/reviews/"+fmt.Sprint(external), dateRaw, writtenOn, beforeYear, text)
}

// revSeedCoach puts the teacher into the sport catalog with one lesson, as the sport catalog job would; ids are
// derived from the teacher's ISU, so scenarios do not meet.
func revSeedCoach(s *replay.S, teacher int) {
	s.SQL(`INSERT INTO sport_teachers (isu, name) VALUES ($1, 'Тренеров Тест') ON CONFLICT DO NOTHING`, teacher)
	s.SQL(`INSERT INTO sport_sections (id, name) VALUES ($1, 'Тестовая секция') ON CONFLICT DO NOTHING`, teacher)
	s.SQL(`INSERT INTO sport_time_slots (id, time_start, time_end) VALUES ($1, '10:00', '11:30') ON CONFLICT DO NOTHING`, teacher)
	s.SQL(`INSERT INTO sport_lessons (id, section_id, section_level, lesson_level, type_id, section_name, time_slot_id,
		building_id, teacher_isu, room_id, room_name, starts_at, ends_at, last_seen_at, places_limit)
		VALUES ($1, $1, 1, 1, 1, 'Тестовая секция', $1, 1, $1, 1, 'Зал', now() + interval '2 days',
		now() + interval '2 days 90 minutes', now(), 20) ON CONFLICT DO NOTHING`, teacher)
}

// revLong is a string of n runes.
func revLong(n int) string { return strings.Repeat("я", n) }
