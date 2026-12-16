package scenarios

import (
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
)

// The free-sign and the auto-sign queues through the routes: several users, positions, repeats, foreign entries,
// limits and the admin's quota. Their users register no device, so the jobs never reserve an attempt for them;
// sport/automation does that.
const (
	isuSportFreeAnn = 320410
	isuSportFreeBen = 320411
	isuSportFreeCid = 320412

	isuSportAutoDan = 320420
	isuSportAutoEve = 320421
	isuSportAutoFay = 320422
)

func init() {
	replay.Register(
		replay.Scenario{Name: "sport/free-queue", Run: sportFreeQueue},
		replay.Scenario{Name: "sport/auto-queue", Run: sportAutoQueue},
	)
}

// sportQuiet waits until the limits pass of this minute (J3 at :30 on both sides) is over and need is left before
// the next pass or refresh, so the steps of a group see the same queue state on both sides.
func sportQuiet(need time.Duration) {
	if need > 20*time.Second {
		need = 20 * time.Second
	}
	for {
		sec := time.Now().In(fake.SportMSK).Second()
		left := func(until int) bool { return time.Duration(until-sec)*time.Second >= need }
		// J3 starts at :30 and is done within a few seconds; J1, J2 and the hourly expiry start at :00.
		if sec >= 36 && left(60) || sec >= 5 && sec < 30 && left(30) {
			return
		}
		time.Sleep(time.Second)
	}
}

func sportFreeQueue(s *replay.S) {
	sportEnsureCatalog(s)
	ann, ben, cid := s.User(isuSportFreeAnn), s.User(isuSportFreeBen), s.User(isuSportFreeCid)
	ann.Enroll()
	ben.Enroll()
	cid.Enroll()
	a, b, c := ann.Bearer(), ben.Bearer(), cid.Bearer()
	lesson := fake.SportLessonSoon
	create := "/api/sport/free-sign/entry/create"

	sportQuiet(20 * time.Second)
	s.Step("ann: no entries", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: a, Want: 200})
	s.Step("ann joins", replay.Req{Method: "POST", Path: create, Auth: a, Want: 200,
		JSON: map[string]any{"lessonId": lesson, "forceSign": false}}).Capture("annEntry", "data.id")
	s.Step("ann joins again", replay.Req{Method: "POST", Path: create, Auth: a, Want: 200,
		JSON: map[string]any{"lessonId": lesson, "forceSign": true}})
	s.Step("ben joins with force", replay.Req{Method: "POST", Path: create, Auth: b, Want: 200,
		JSON: map[string]any{"lessonId": lesson, "forceSign": true}}).Capture("benEntry", "data.id")
	s.Step("cid joins", replay.Req{Method: "POST", Path: create, Auth: c, Want: 200,
		JSON: map[string]any{"lessonId": lesson}}).Capture("cidEntry", "data.id")
	s.Step("cid joins another lesson", replay.Req{Method: "POST", Path: create, Auth: c, Want: 200,
		JSON: map[string]any{"lessonId": fake.SportLessonVolley, "forceSign": false}})
	s.Step("the current free queues", replay.Req{Method: "GET", Path: "/api/sport/free-sign/queue/current", Auth: c, Want: 200})
	s.Step("ann's entries", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: a, Want: 200})
	s.Step("ben's entries", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: b, Want: 200})
	s.Step("cid's entries", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: c, Want: 200})

	sportQuiet(20 * time.Second)
	s.Step("join: a lesson not in the catalog", replay.Req{Method: "POST", Path: create, Auth: a, JSON: map[string]any{"lessonId": 32049998}})
	s.Step("join: a rejected lesson", replay.Req{Method: "POST", Path: create, Auth: a, JSON: map[string]any{"lessonId": fake.SportLessonGhost}})
	s.Step("join: no lesson", replay.Req{Method: "POST", Path: create, Auth: a, JSON: map[string]any{"forceSign": true}})
	s.Step("join: lesson as a string", replay.Req{Method: "POST", Path: create, Auth: a, Body: `{"lessonId":"32040112"}`})
	s.Step("join: force as a string", replay.Req{Method: "POST", Path: create, Auth: a, Body: `{"lessonId":32040112,"forceSign":"yes"}`})
	s.Step("join: not JSON", replay.Req{Method: "POST", Path: create, Auth: a, Body: `lessonId=1`, Want: 400})
	s.Step("join: anonymous", replay.Req{Method: "POST", Path: create, Auth: replay.Anonymous, JSON: map[string]any{"lessonId": lesson}, Want: 401})
	s.Step("ben cancels ann's entry", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/{{annEntry}}/cancel", Auth: b, Want: 403})
	s.Step("ben satisfies ann's entry", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/{{annEntry}}/mark-satisfied", Auth: b, Want: 403})
	s.Step("cancel an entry nobody has", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/999999999/cancel", Auth: b, Want: 404})
	s.Step("cancel an entry id that is not a number", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/abc/cancel", Auth: b,
		Op: "POST /api/sport/free-sign/entry/{id}/cancel"})
	s.Step("cancel by a lesson ben has no entry for", replay.Req{Method: "POST", Path: sportLessonPath("/api/sport/free-sign/lesson/%d/cancel", fake.SportLessonSwim), Auth: b})
	s.Step("satisfy by a lesson ben has no entry for", replay.Req{Method: "POST", Path: sportLessonPath("/api/sport/free-sign/lesson/%d/mark-satisfied", fake.SportLessonSwim), Auth: b})

	sportQuiet(25 * time.Second)
	s.Step("ann cancels", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/{{annEntry}}/cancel", Auth: a, Want: 200})
	s.Step("ann cancels again", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/{{annEntry}}/cancel", Auth: a})
	s.Step("ann's entries after cancelling", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: a, Want: 200})
	s.Step("ben moved up", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: b, Want: 200})
	s.Step("ann joins once more: at the end", replay.Req{Method: "POST", Path: create, Auth: a, Want: 200,
		JSON: map[string]any{"lessonId": lesson, "forceSign": false}}).Capture("annEntry2", "data.id")
	s.Step("ann satisfies the cancelled entry", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/{{annEntry}}/mark-satisfied", Auth: a})
	s.Step("ben satisfies his", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/{{benEntry}}/mark-satisfied", Auth: b, Want: 200})
	s.Step("ben satisfies again", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/{{benEntry}}/mark-satisfied", Auth: b})
	s.Step("ben cancels the satisfied entry", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/{{benEntry}}/cancel", Auth: b})
	s.Step("ben joins after being satisfied", replay.Req{Method: "POST", Path: create, Auth: b, JSON: map[string]any{"lessonId": lesson}})
	s.Step("cid satisfies by lesson", replay.Req{Method: "POST", Path: sportLessonPath("/api/sport/free-sign/lesson/%d/mark-satisfied", lesson), Auth: c, Want: 200})
	s.Step("cid cancels by lesson", replay.Req{Method: "POST", Path: sportLessonPath("/api/sport/free-sign/lesson/%d/cancel", fake.SportLessonVolley), Auth: c, Want: 200})
	s.Step("cid's entries", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: c, Want: 200})
	s.Step("the current free queues after", replay.Req{Method: "GET", Path: "/api/sport/free-sign/queue/current", Auth: a, Want: 200})
	s.Step("ann's entries at the end", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: a, Want: 200})

	sportQuiet(15 * time.Second)
	s.Step("sync: ann books the lesson", replay.Req{Method: "POST", Path: "/api/sport/sign/sync", Auth: a, JSON: []int64{lesson}, Want: 200})
	s.Step("ann's entry is satisfied by the sync", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: a, Want: 200})
	s.Step("sync: ann's booking is gone", replay.Req{Method: "POST", Path: "/api/sport/sign/sync", Auth: a, JSON: []int64{}, Want: 200})
	s.Step("ann's entry after the booking went", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: a, Want: 200})
}

func sportAutoQueue(s *replay.S) {
	sportEnsureCatalog(s)
	dan, eve, fay := s.User(isuSportAutoDan), s.User(isuSportAutoEve), s.User(isuSportAutoFay)
	dan.Enroll()
	eve.Enroll()
	fay.Enroll()
	d, e, f := dan.Bearer(), eve.Bearer(), fay.Bearer()
	admin := s.User(isuSportAdmin)
	create := "/api/sport/auto-sign/entry/create"

	sportQuiet(25 * time.Second)
	s.Step("dan's limits", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/limits", Auth: d, Want: 200})
	s.Step("dan: no entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: d, Want: 200})
	s.Step("dan queues the noon lesson", replay.Req{Method: "POST", Path: create, Auth: d, Want: 200,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonNoon}}).Capture("danNoon", "data.id")
	s.Step("dan queues it again", replay.Req{Method: "POST", Path: create, Auth: d, Want: 200,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonNoon}})
	s.Step("eve queues the noon lesson", replay.Req{Method: "POST", Path: create, Auth: e, Want: 200,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonNoon}}).Capture("eveNoon", "data.id")
	s.Step("fay queues the noon lesson", replay.Req{Method: "POST", Path: create, Auth: f, Want: 200,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonNoon}}).Capture("fayNoon", "data.id")
	s.Step("dan queues the volleyball lesson (a venue outside the filters)", replay.Req{Method: "POST", Path: create, Auth: d,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonVolley}})
	s.Step("dan queues the lesson with a normalized end", replay.Req{Method: "POST", Path: create, Auth: d,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonBadEnd}})
	s.Step("dan queues an extra lesson (type 5)", replay.Req{Method: "POST", Path: create, Auth: d,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonExtra}})
	s.Step("dan queues a lesson not in the catalog", replay.Req{Method: "POST", Path: create, Auth: d,
		JSON: map[string]any{"prototypeLessonId": 32049998}})
	s.Step("dan queues without a lesson", replay.Req{Method: "POST", Path: create, Auth: d, JSON: map[string]any{}})
	s.Step("dan's entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: d, Want: 200})
	s.Step("eve's entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: e, Want: 200})
	s.Step("fay's entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: f, Want: 200})
	s.Step("the current auto queues", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/queue/current", Auth: f, Want: 200})
	s.Step("dan's limits after", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/limits", Auth: d, Want: 200})

	sportQuiet(25 * time.Second)
	s.Step("eve cancels dan's entry", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/{{danNoon}}/cancel", Auth: e, Want: 403})
	s.Step("eve satisfies dan's entry", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/{{danNoon}}/mark-satisfied", Auth: e, Want: 403})
	s.Step("cancel an entry nobody has", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/999999999/cancel", Auth: e, Want: 404})
	s.Step("eve cancels hers", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/{{eveNoon}}/cancel", Auth: e, Want: 200})
	s.Step("eve cancels again", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/{{eveNoon}}/cancel", Auth: e})
	s.Step("fay moved up", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: f, Want: 200})
	s.Step("eve queues again: at the end", replay.Req{Method: "POST", Path: create, Auth: e, Want: 200,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonNoon}})
	s.Step("eve's limits", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/limits", Auth: e, Want: 200})
	s.Step("fay satisfies hers", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/{{fayNoon}}/mark-satisfied", Auth: f, Want: 200})
	s.Step("fay satisfies again", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/{{fayNoon}}/mark-satisfied", Auth: f})
	s.Step("fay queues after being satisfied", replay.Req{Method: "POST", Path: create, Auth: f, JSON: map[string]any{"prototypeLessonId": fake.SportLessonNoon}})
	s.Step("fay cancels by a lesson that is no entry's real lesson", replay.Req{Method: "POST",
		Path: sportLessonPath("/api/sport/auto-sign/lesson/%d/cancel", fake.SportLessonNoon), Auth: f})
	s.Step("fay satisfies by a lesson that is no entry's real lesson", replay.Req{Method: "POST",
		Path: sportLessonPath("/api/sport/auto-sign/lesson/%d/mark-satisfied", fake.SportLessonNoon), Auth: f})
	s.Step("fay's entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: f, Want: 200})
	s.Step("dan's entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: d, Want: 200})

	// The quota: an admin lowers it to what dan has queued, then to 0, then back.
	sportQuiet(25 * time.Second)
	s.Step("admin: sport settings", replay.Req{Method: "GET", Path: "/api/admin/system/sport/settings", Auth: admin.Bearer(), Want: 200})
	s.Step("admin: limit 101", replay.Req{Method: "PUT", Path: "/api/admin/system/sport/settings", Auth: admin.Bearer(), Want: 400,
		JSON: map[string]any{"autoSignLimit": 101}})
	s.Step("admin: limit 3", replay.Req{Method: "PUT", Path: "/api/admin/system/sport/settings", Auth: admin.Bearer(), Want: 200,
		JSON: map[string]any{"autoSignLimit": 3}})
	s.Step("dan's limits at 3", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/limits", Auth: d, Want: 200})
	s.Step("dan over the limit", replay.Req{Method: "POST", Path: create, Auth: d, JSON: map[string]any{"prototypeLessonId": fake.SportLessonSoon}})
	s.Step("dan repeats an entry he has: no quota needed", replay.Req{Method: "POST", Path: create, Auth: d, Want: 200,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonNoon}})
	s.Step("admin: limit 0", replay.Req{Method: "PUT", Path: "/api/admin/system/sport/settings", Auth: admin.Bearer(), Want: 200,
		JSON: map[string]any{"autoSignLimit": 0}})
	s.Step("eve's limits at 0", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/limits", Auth: e, Want: 200})
	s.Step("eve at limit 0", replay.Req{Method: "POST", Path: create, Auth: e, JSON: map[string]any{"prototypeLessonId": fake.SportLessonSoon}})
	s.Step("admin: limit back to 10", replay.Req{Method: "PUT", Path: "/api/admin/system/sport/settings", Auth: admin.Bearer(), Want: 200,
		JSON: map[string]any{"autoSignLimit": 10}})
	s.Step("dan cancels the noon entry", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/{{danNoon}}/cancel", Auth: d, Want: 200})
	s.Step("dan's limits after cancelling", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/limits", Auth: d, Want: 200})
	s.Step("the current auto queues at the end", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/queue/current", Auth: d, Want: 200})
}
