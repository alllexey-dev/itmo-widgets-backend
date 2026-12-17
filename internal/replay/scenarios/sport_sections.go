package scenarios

import (
	"fmt"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
)

// Sections: subscribing to a slot from a booked lesson, the cap share of the places, the order of section and manual
// entries in one lesson's auto queue, skipping one date, stopping. The slot is the one of SportLessonSoon, whose
// repeat two weeks later is not in the catalog yet, so the queued entries stay waiting.
const (
	isuSportSecGil = 320430
	isuSportSecHal = 320431
	isuSportSecIvy = 320432
	isuSportSecJon = 320433
	isuSportSecKim = 320434
)

func init() {
	replay.Register(replay.Scenario{Name: "sport/sections", Run: sportSections})
}

func sportSections(s *replay.S) {
	sportEnsureCatalog(s)
	gil, hal, ivy, jon, kim := s.User(isuSportSecGil), s.User(isuSportSecHal), s.User(isuSportSecIvy), s.User(isuSportSecJon), s.User(isuSportSecKim)
	for _, u := range []*replay.Actor{gil, hal, ivy, jon, kim} {
		u.Enroll()
	}
	g, h, i, j, k := gil.Bearer(), hal.Bearer(), ivy.Bearer(), jon.Bearer(), kim.Bearer()
	lesson := fake.SportLessonSoon
	next := fake.SportLessonStart(time.Now(), lesson).AddDate(0, 0, 14)
	after := next.AddDate(0, 0, 14)
	create := "/api/sport/sections/create"
	slots := fmt.Sprintf("/api/sport/sections/slots?lessonIds=%d,%d,%d,%d,%d,%d,%d", lesson, fake.SportLessonSwim, fake.SportLessonExtra,
		fake.SportLessonOnline, fake.SportLessonVolley, fake.SportLessonGhost, 32049998)

	sportQuiet(25 * time.Second)
	for _, u := range []*replay.Actor{gil, hal, ivy} {
		s.Step(fmt.Sprintf("sync: %d books the lesson", u.ISU), replay.Req{Method: "POST", Path: "/api/sport/sign/sync", Auth: u.Bearer(),
			JSON: []int64{lesson, fake.SportLessonExtra}, Want: 200})
	}
	s.Step("slots before anyone subscribes", replay.Req{Method: "GET", Path: slots, Auth: g, Want: 200})
	s.Step("gil: no sections", replay.Req{Method: "GET", Path: "/api/sport/sections/my", Auth: g, Want: 200})
	s.Step("kim queues the lesson by hand first", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/create", Auth: k, Want: 200,
		JSON: map[string]any{"prototypeLessonId": lesson}})
	s.Step("gil subscribes", replay.Req{Method: "POST", Path: create, Auth: g, JSON: map[string]any{"lessonId": lesson}, Want: 200}).
		Capture("gilSection", "data.id")
	s.Step("gil subscribes again", replay.Req{Method: "POST", Path: create, Auth: g, JSON: map[string]any{"lessonId": lesson}, Want: 200})
	s.Step("jon queues the lesson by hand", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/create", Auth: j, Want: 200,
		JSON: map[string]any{"prototypeLessonId": lesson}})
	s.Step("hal subscribes", replay.Req{Method: "POST", Path: create, Auth: h, JSON: map[string]any{"lessonId": lesson}, Want: 200}).
		Capture("halSection", "data.id")
	s.Step("ivy finds the slot full", replay.Req{Method: "POST", Path: create, Auth: i, JSON: map[string]any{"lessonId": lesson}, Want: 409})
	s.Step("slots for ivy", replay.Req{Method: "GET", Path: slots, Auth: i, Want: 200})
	s.Step("slots for gil", replay.Req{Method: "GET", Path: slots, Auth: g, Want: 200})
	s.Step("jon subscribes without a booking", replay.Req{Method: "POST", Path: create, Auth: j, JSON: map[string]any{"lessonId": fake.SportLessonSwim}})
	s.Step("gil subscribes from an extra lesson", replay.Req{Method: "POST", Path: create, Auth: g, JSON: map[string]any{"lessonId": fake.SportLessonExtra}})
	s.Step("gil subscribes from a lesson not in the catalog", replay.Req{Method: "POST", Path: create, Auth: g, JSON: map[string]any{"lessonId": 32049998}})
	s.Step("gil subscribes without a lesson", replay.Req{Method: "POST", Path: create, Auth: g, JSON: map[string]any{}})

	sportQuiet(25 * time.Second)
	s.Step("gil's sections", replay.Req{Method: "GET", Path: "/api/sport/sections/my", Auth: g, Want: 200})
	s.Step("hal's sections", replay.Req{Method: "GET", Path: "/api/sport/sections/my", Auth: h, Want: 200})
	s.Step("gil's auto entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: g, Want: 200})
	s.Step("hal's auto entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: h, Want: 200})
	s.Step("jon's auto entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: j, Want: 200})
	s.Step("kim's auto entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: k, Want: 200})
	s.Step("gil's limits", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/limits", Auth: g, Want: 200})

	occ := func(start time.Time, skipped bool) map[string]any {
		return map[string]any{"start": start.Format(time.RFC3339), "skipped": skipped}
	}
	sportQuiet(30 * time.Second)
	s.Step("gil skips the next date", replay.Req{Method: "POST", Path: "/api/sport/sections/{{gilSection}}/occurrence", Auth: g, Want: 200,
		JSON: occ(next, true)})
	s.Step("gil's entries after skipping", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: g, Want: 200})
	s.Step("hal moved up", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: h, Want: 200})
	s.Step("gil skips a date not opened yet", replay.Req{Method: "POST", Path: "/api/sport/sections/{{gilSection}}/occurrence", Auth: g, Want: 200,
		JSON: occ(after, true)})
	s.Step("gil takes the next date back", replay.Req{Method: "POST", Path: "/api/sport/sections/{{gilSection}}/occurrence", Auth: g, Want: 200,
		JSON: occ(next, false)})
	s.Step("gil forgets the skip of the later date", replay.Req{Method: "POST", Path: "/api/sport/sections/{{gilSection}}/occurrence", Auth: g, Want: 200,
		JSON: occ(after, false)})
	s.Step("gil's entries after taking it back", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: g, Want: 200})
	s.Step("an occurrence off the slot", replay.Req{Method: "POST", Path: "/api/sport/sections/{{gilSection}}/occurrence", Auth: g,
		JSON: occ(next.Add(time.Hour), true)})
	s.Step("an occurrence in the past", replay.Req{Method: "POST", Path: "/api/sport/sections/{{gilSection}}/occurrence", Auth: g,
		JSON: occ(next.AddDate(0, 0, -28), true)})
	s.Step("an occurrence with a time in UTC without seconds", replay.Req{Method: "POST", Path: "/api/sport/sections/{{gilSection}}/occurrence", Auth: g,
		JSON: map[string]any{"start": next.UTC().Format("2006-01-02T15:04Z"), "skipped": true}})
	s.Step("an occurrence without a start", replay.Req{Method: "POST", Path: "/api/sport/sections/{{gilSection}}/occurrence", Auth: g,
		JSON: map[string]any{"skipped": true}})
	s.Step("an occurrence of a start that is no date", replay.Req{Method: "POST", Path: "/api/sport/sections/{{gilSection}}/occurrence", Auth: g,
		JSON: map[string]any{"start": "tomorrow", "skipped": true}})
	s.Step("hal skips gil's date", replay.Req{Method: "POST", Path: "/api/sport/sections/{{gilSection}}/occurrence", Auth: h,
		JSON: occ(next, true)})
	s.Step("hal stops gil's section", replay.Req{Method: "POST", Path: "/api/sport/sections/{{gilSection}}/stop", Auth: h})
	s.Step("stop a section nobody has", replay.Req{Method: "POST", Path: "/api/sport/sections/999999999/stop", Auth: h, Want: 404})
	s.Step("gil's sections after", replay.Req{Method: "GET", Path: "/api/sport/sections/my", Auth: g, Want: 200})

	sportQuiet(25 * time.Second)
	s.Step("slots: 51 lessons", replay.Req{Method: "GET", Path: "/api/sport/sections/slots?lessonIds=" + strings.TrimSuffix(strings.Repeat("32040103,", 51), ","), Auth: g})
	s.Step("slots: none", replay.Req{Method: "GET", Path: "/api/sport/sections/slots?lessonIds=", Auth: g})
	s.Step("slots: no parameter", replay.Req{Method: "GET", Path: "/api/sport/sections/slots", Auth: g})
	s.Step("slots: an empty part", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/sport/sections/slots?lessonIds=%d,,%d", lesson, fake.SportLessonSwim), Auth: g})
	s.Step("slots: not a number", replay.Req{Method: "GET", Path: "/api/sport/sections/slots?lessonIds=abc", Auth: g})

	s.Step("hal stops his section", replay.Req{Method: "POST", Path: "/api/sport/sections/{{halSection}}/stop", Auth: h, Want: 200})
	s.Step("hal stops it again", replay.Req{Method: "POST", Path: "/api/sport/sections/{{halSection}}/stop", Auth: h})
	s.Step("hal skips a date of the stopped section", replay.Req{Method: "POST", Path: "/api/sport/sections/{{halSection}}/occurrence", Auth: h,
		JSON: occ(next, true)})
	s.Step("hal's sections after stopping", replay.Req{Method: "GET", Path: "/api/sport/sections/my", Auth: h, Want: 200})
	s.Step("hal's entry stays", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: h, Want: 200})
	s.Step("ivy subscribes now", replay.Req{Method: "POST", Path: create, Auth: i, JSON: map[string]any{"lessonId": lesson}, Want: 200})
	s.Step("hal subscribes again: at the end", replay.Req{Method: "POST", Path: create, Auth: h, JSON: map[string]any{"lessonId": lesson}})
	s.Step("ivy's sections", replay.Req{Method: "GET", Path: "/api/sport/sections/my", Auth: i, Want: 200})
	s.Step("the auto queues", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/queue/current", Auth: i, Want: 200})
	s.Step("gil stops", replay.Req{Method: "POST", Path: "/api/sport/sections/{{gilSection}}/stop", Auth: g, Want: 200})
	s.Step("slots at the end", replay.Req{Method: "GET", Path: slots, Auth: i, Want: 200})
}
