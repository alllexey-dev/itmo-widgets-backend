package fake

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"time"
)

// The sport part of My ITMO and the technical account's token refresh at ITMO.ID, as the sport catalog jobs call
// them with the stored My ITMO credential: time slots and filters (J1), 21 days of lessons (J2) and the free places
// (J3). Every answer is the same for both sides; dates are relative to the day in Moscow, so the catalog always
// lies ahead. A scenario changes an answer for a while with a stub (S.Stub), for example the free places through
// SportLimitsBody.
//
// All names and numbers are made up. Lesson ids are 3204xxxx, dictionary ids 9xxx, teachers 32049x.

// SportMSK is Moscow time without a zone database (Moscow has no DST).
var SportMSK = time.FixedZone("MSK", 3*60*60)

// The technical account's tokens: SportRefreshToken is what a scenario stores through the admin route; ITMO.ID
// answers a refresh with the rotated ones. SportExpiredRefreshToken is refused as an expired session.
const (
	SportRefreshToken        = "replay-sport-refresh-token-0001"
	SportExpiredRefreshToken = "replay-sport-refresh-token-expired"
	SportRotatedRefresh      = "replay-sport-refresh-token-0002"
	SportAccessToken         = "replay-sport-access-token-0001"
	SportIDToken             = "replay-sport-id-token-0001"
)

// Catalog ids.
const (
	SportSlotMorning = 901 // 10:00-11:30
	SportSlotNoon    = 902 // 12:00-13:30
	SportSlotOnline  = 903 // 15:00-16:30
	SportSlotEvening = 904 // 18:00-19:30, not in the time slots: derived from the lesson

	SportBuildingMain  = 9101
	SportBuildingOther = 9102 // not in the filters: a raw venue

	SportSectionSwim   = 9201
	SportSectionVolley = 9202 // not in the filters: derived from the lesson's name
	SportSectionGhost  = 9203 // not in the filters and no name: its lessons are rejected

	SportTeacherFirst  = 320491
	SportTeacherSecond = 320492 // not in the filters
)

// Lessons of the catalog.
const (
	SportLessonSwim       int64 = 32040101 // day 2, type 2: the prototype of SportLessonSwimNext
	SportLessonSwimNext   int64 = 32040102 // day 16: SportLessonSwim two weeks later
	SportLessonNoon       int64 = 32040103 // day 4, type 2, no repeat in the catalog: its forecast stays open
	SportLessonExtra      int64 = 32040104 // day 3, type 5: does not repeat
	SportLessonOnline     int64 = 32040105 // day 5, online (no building, room -1)
	SportLessonOnlineNext int64 = 32040106 // day 19: SportLessonOnline two weeks later
	SportLessonVolley     int64 = 32040107 // day 6, section, teacher, slot and building outside the dictionaries
	SportLessonBadEnd     int64 = 32040108 // day 7, date_end two days before the start: normalized
	SportLessonGhost      int64 = 32040109 // day 8, unknown section without a name: rejected
	SportLessonLongEnd    int64 = 32040110 // day 9, ends ten hours after it starts: rejected
	SportLessonTomorrow   int64 = 32040111 // day 1 at 18:00, type 2: the free queue's lesson
	SportLessonSoon       int64 = 32040112 // day 10, type 2, no repeat
)

type sportLesson struct {
	ID           int64
	Day          int
	Hour, Minute int
	Minutes      int
	EndDay       int // days from the start's day to date_end's day, 0 normally
	Section      int64
	SectionName  string
	Teacher      int64
	TeacherFio   string
	Building     *int64
	Room         int64
	RoomName     string
	Slot         int64
	SlotStart    string
	SlotEnd      string
	Type         int64
	Level        int64
	Places       int
}

func sportBuilding(id int64) *int64 { return &id }

// SportLessons is the catalog My ITMO answers, in its order; a duplicated id comes again at the end with another
// room name (the first valid occurrence wins).
var sportLessons = []sportLesson{
	{ID: SportLessonSwim, Day: 2, Hour: 10, Minutes: 90, Section: SportSectionSwim, SectionName: "Тестовое плавание",
		Teacher: SportTeacherFirst, TeacherFio: "Тренеров Первый Тестович", Building: sportBuilding(SportBuildingMain),
		Room: 9301, RoomName: "Тестовый бассейн", Slot: SportSlotMorning, SlotStart: "10:00", SlotEnd: "11:30", Type: 2, Level: 1, Places: 4},
	{ID: SportLessonSwimNext, Day: 16, Hour: 10, Minutes: 90, Section: SportSectionSwim, SectionName: "Тестовое плавание",
		Teacher: SportTeacherFirst, TeacherFio: "Тренеров Первый Тестович", Building: sportBuilding(SportBuildingMain),
		Room: 9301, RoomName: "Тестовый бассейн", Slot: SportSlotMorning, SlotStart: "10:00", SlotEnd: "11:30", Type: 2, Level: 1, Places: 4},
	{ID: SportLessonNoon, Day: 4, Hour: 12, Minutes: 90, Section: SportSectionSwim, SectionName: "Тестовое плавание",
		Teacher: SportTeacherFirst, TeacherFio: "Тренеров Первый Тестович", Building: sportBuilding(SportBuildingMain),
		Room: 9301, RoomName: "Тестовый бассейн", Slot: SportSlotNoon, SlotStart: "12:00", SlotEnd: "13:30", Type: 2, Level: 1, Places: 3},
	{ID: SportLessonExtra, Day: 3, Hour: 10, Minutes: 90, Section: SportSectionSwim, SectionName: "Тестовое плавание",
		Teacher: SportTeacherFirst, TeacherFio: "Тренеров Первый Тестович", Building: sportBuilding(SportBuildingMain),
		Room: 9301, RoomName: "Тестовый бассейн", Slot: SportSlotMorning, SlotStart: "10:00", SlotEnd: "11:30", Type: 5, Level: 1, Places: 3},
	{ID: SportLessonOnline, Day: 5, Hour: 15, Minutes: 90, Section: SportSectionSwim, SectionName: "Тестовое плавание",
		Teacher: SportTeacherFirst, TeacherFio: "Тренеров Первый Тестович", Room: -1, RoomName: "Онлайн",
		Slot: SportSlotOnline, SlotStart: "15:00", SlotEnd: "16:30", Type: 2, Level: 2, Places: 20},
	{ID: SportLessonOnlineNext, Day: 19, Hour: 15, Minutes: 90, Section: SportSectionSwim, SectionName: "Тестовое плавание",
		Teacher: SportTeacherFirst, TeacherFio: "Тренеров Первый Тестович", Room: -1, RoomName: "Онлайн",
		Slot: SportSlotOnline, SlotStart: "15:00", SlotEnd: "16:30", Type: 2, Level: 2, Places: 20},
	{ID: SportLessonVolley, Day: 6, Hour: 18, Minutes: 90, Section: SportSectionVolley, SectionName: "Тестовый волейбол",
		Teacher: SportTeacherSecond, TeacherFio: "Тренерова Вторая Тестовна", Building: sportBuilding(SportBuildingOther),
		Room: 9302, RoomName: "Внешний зал", Slot: SportSlotEvening, SlotStart: "18:00", SlotEnd: "19:30", Type: 2, Level: 1, Places: 2},
	{ID: SportLessonBadEnd, Day: 7, Hour: 10, Minutes: 90, EndDay: -2, Section: SportSectionSwim, SectionName: "Тестовое плавание",
		Teacher: SportTeacherFirst, TeacherFio: "Тренеров Первый Тестович", Building: sportBuilding(SportBuildingMain),
		Room: 9301, RoomName: "Тестовый бассейн", Slot: SportSlotMorning, SlotStart: "10:00", SlotEnd: "11:30", Type: 2, Level: 1, Places: 3},
	{ID: SportLessonGhost, Day: 8, Hour: 10, Minutes: 90, Section: SportSectionGhost, SectionName: "",
		Teacher: SportTeacherFirst, TeacherFio: "Тренеров Первый Тестович", Building: sportBuilding(SportBuildingMain),
		Room: 9301, RoomName: "Тестовый бассейн", Slot: SportSlotMorning, SlotStart: "10:00", SlotEnd: "11:30", Type: 2, Level: 1, Places: 3},
	{ID: SportLessonLongEnd, Day: 9, Hour: 10, Minutes: 600, Section: SportSectionSwim, SectionName: "Тестовое плавание",
		Teacher: SportTeacherFirst, TeacherFio: "Тренеров Первый Тестович", Building: sportBuilding(SportBuildingMain),
		Room: 9301, RoomName: "Тестовый бассейн", Slot: SportSlotMorning, SlotStart: "10:00", SlotEnd: "11:30", Type: 2, Level: 1, Places: 3},
	{ID: SportLessonTomorrow, Day: 1, Hour: 18, Minutes: 90, Section: SportSectionSwim, SectionName: "Тестовое плавание",
		Teacher: SportTeacherFirst, TeacherFio: "Тренеров Первый Тестович", Building: sportBuilding(SportBuildingMain),
		Room: 9301, RoomName: "Тестовый бассейн", Slot: SportSlotEvening, SlotStart: "18:00", SlotEnd: "19:30", Type: 2, Level: 1, Places: 2},
	{ID: SportLessonSoon, Day: 10, Hour: 12, Minutes: 90, Section: SportSectionSwim, SectionName: "Тестовое плавание",
		Teacher: SportTeacherFirst, TeacherFio: "Тренеров Первый Тестович", Building: sportBuilding(SportBuildingMain),
		Room: 9301, RoomName: "Тестовый бассейн", Slot: SportSlotNoon, SlotStart: "12:00", SlotEnd: "13:30", Type: 2, Level: 1, Places: 3},
	// The duplicate of the first lesson: ignored.
	{ID: SportLessonSwim, Day: 2, Hour: 10, Minutes: 90, Section: SportSectionSwim, SectionName: "Тестовое плавание",
		Teacher: SportTeacherFirst, TeacherFio: "Тренеров Первый Тестович", Building: sportBuilding(SportBuildingMain),
		Room: 9301, RoomName: "Бассейн-дубликат", Slot: SportSlotMorning, SlotStart: "10:00", SlotEnd: "11:30", Type: 2, Level: 1, Places: 4},
}

// SportToday is the day in Moscow the catalog counts from.
func SportToday(now time.Time) time.Time {
	t := now.In(SportMSK)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, SportMSK)
}

// SportLessonStart is when a lesson of the catalog starts, for the day of now.
func SportLessonStart(now time.Time, id int64) time.Time {
	for _, l := range sportLessons {
		if l.ID == id {
			return SportToday(now).AddDate(0, 0, l.Day).Add(time.Duration(l.Hour)*time.Hour + time.Duration(l.Minute)*time.Minute)
		}
	}
	panic(fmt.Sprintf("no sport lesson %d in the fake catalog", id))
}

// SportLessonIDs are the ids of the catalog, without the duplicate.
func SportLessonIDs() []int64 {
	seen := map[int64]bool{}
	var out []int64
	for _, l := range sportLessons {
		if !seen[l.ID] {
			seen[l.ID] = true
			out = append(out, l.ID)
		}
	}
	return out
}

func sportScheduleResult(now time.Time) []map[string]any {
	byDay := map[string][]map[string]any{}
	var days []string
	for _, l := range sportLessons {
		start := SportLessonStart(now, l.ID)
		end := start.Add(time.Duration(l.Minutes)*time.Minute).AddDate(0, 0, l.EndDay)
		row := map[string]any{
			"id": l.ID, "date": start.Format(time.RFC3339), "date_end": end.Format(time.RFC3339),
			"section_id": l.Section, "section_name": l.SectionName, "section_level": l.Level, "lesson_level": l.Level,
			"type_id": l.Type, "room_id": l.Room, "room_name": l.RoomName, "available": 0,
			"time_slot_id": l.Slot, "time_slot_start": l.SlotStart, "time_slot_end": l.SlotEnd,
			"teacher_isu": l.Teacher, "teacher_fio": l.TeacherFio, "building_id": nil,
		}
		if l.Building != nil {
			row["building_id"] = *l.Building
		}
		day := start.Format(time.DateOnly)
		if _, ok := byDay[day]; !ok {
			days = append(days, day)
		}
		byDay[day] = append(byDay[day], row)
	}
	sort.Strings(days)
	out := make([]map[string]any, 0, len(days))
	for _, d := range days {
		out = append(out, map[string]any{"date": d, "lessons": byDay[d]})
	}
	return out
}

// SportLimitsBody is the answer of the free places: every lesson of the catalog with its places, and available
// places where avail names them (0 otherwise). Groups are sections, as My ITMO groups them.
func SportLimitsBody(avail map[int64]int) string {
	groups := map[string]map[string]any{}
	seen := map[int64]bool{}
	for _, l := range sportLessons {
		if seen[l.ID] {
			continue
		}
		seen[l.ID] = true
		g := fmt.Sprint(l.Section)
		if groups[g] == nil {
			groups[g] = map[string]any{}
		}
		groups[g][fmt.Sprint(l.ID)] = map[string]any{"limit": l.Places, "available": avail[l.ID]}
	}
	return sportEnvelope(groups)
}

func sportEnvelope(result any) string {
	b, err := json.Marshal(map[string]any{"error_code": 0, "error_message": nil, "result": result})
	if err != nil {
		panic(err)
	}
	return string(b)
}

func sportWrite(w http.ResponseWriter, status int, body string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = io.WriteString(w, body)
}

// sportAuthorized: My ITMO accepts only the access token the refresh issued.
func sportAuthorized(w http.ResponseWriter, r *http.Request) bool {
	if r.Header.Get("Authorization") == "Bearer "+SportAccessToken {
		return true
	}
	sportWrite(w, http.StatusUnauthorized, `{"error_code":401,"error_message":"Unauthorized"}`)
	return false
}

func init() {
	Handle("id.itmo.ru", http.MethodPost, "/auth/realms/itmo/protocol/openid-connect/token", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		form, _ := url.ParseQuery(string(body))
		switch form.Get("refresh_token") {
		case SportRefreshToken, SportRotatedRefresh:
			b, _ := json.Marshal(map[string]any{
				"access_token": SportAccessToken, "expires_in": 3600, "refresh_token": SportRotatedRefresh,
				"refresh_expires_in": 30 * 24 * 3600, "id_token": SportIDToken, "token_type": "Bearer",
			})
			sportWrite(w, http.StatusOK, string(b))
		default:
			sportWrite(w, http.StatusBadRequest, `{"error":"invalid_grant","error_description":"Session not active"}`)
		}
	})
	Handle("my.itmo.ru", http.MethodGet, "/api/sport/time_slots", func(w http.ResponseWriter, r *http.Request) {
		if sportAuthorized(w, r) {
			sportWrite(w, http.StatusOK, sportEnvelope([]map[string]any{
				{"id": SportSlotMorning, "time_start": "10:00", "time_end": "11:30"},
				{"id": SportSlotNoon, "time_start": "12:00", "time_end": "13:30"},
				{"id": SportSlotOnline, "time_start": "15:00", "time_end": "16:30"},
			}))
		}
	})
	Handle("my.itmo.ru", http.MethodGet, "/api/sport/sign/schedule/filters", func(w http.ResponseWriter, r *http.Request) {
		if sportAuthorized(w, r) {
			sportWrite(w, http.StatusOK, sportEnvelope(map[string]any{
				"building_id":   []map[string]any{{"id": SportBuildingMain, "value": "Тестовый корпус"}},
				"section_id":    []map[string]any{{"id": SportSectionSwim, "value": "Плавание (тест)"}},
				"teacher_isu":   []map[string]any{{"id": SportTeacherFirst, "value": "Тренеров П. Т."}},
				"sport_type_id": []map[string]any{},
			}))
		}
	})
	Handle("my.itmo.ru", http.MethodGet, "/api/sport/semesters/current", func(w http.ResponseWriter, r *http.Request) {
		if sportAuthorized(w, r) {
			now := time.Now()
			sportWrite(w, http.StatusOK, sportEnvelope(map[string]any{"id": 1,
				"date_start": now.AddDate(0, 0, -30).Format(time.RFC3339), "date_end": now.AddDate(0, 0, 60).Format(time.RFC3339)}))
		}
	})
	Handle("my.itmo.ru", http.MethodGet, "/api/sport/sign/schedule", func(w http.ResponseWriter, r *http.Request) {
		if sportAuthorized(w, r) {
			sportWrite(w, http.StatusOK, sportEnvelope(sportScheduleResult(time.Now())))
		}
	})
	Handle("my.itmo.ru", http.MethodGet, "/api/sport/sign/schedule/limits", func(w http.ResponseWriter, r *http.Request) {
		if sportAuthorized(w, r) {
			sportWrite(w, http.StatusOK, SportLimitsBody(nil))
		}
	})
}
