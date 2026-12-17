package scenarios

import (
	"fmt"
	"strconv"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
)

// The automation through the jobs: My ITMO's free places (a stub of the limits) make the minute pass (J3) reserve
// attempts on both sides, for devices (pushes, only logged on the stand: no Firebase key) and for a self-hosted
// agent (an event in its log); the devices report attempts; the debounce holds a second attempt until the entry's
// last attempt is moved back 16 minutes in both databases; a forecast whose real lesson appears is given an
// attempt or moved to the free queue; a place taken (available 0) reserves nothing.
const (
	isuSportAutoLeo = 320440 // free queue, a phone
	isuSportAutoMia = 320441 // free queue with force, a phone
	isuSportAutoNed = 320442 // free queue, no device: never an attempt
	isuSportAutoOli = 320443 // auto-sign, an agent
	isuSportAutoPia = 320444 // auto-sign, a phone
	isuSportAutoQin = 320445 // auto-sign, a phone, later in the queue
)

func init() {
	replay.Register(replay.Scenario{Name: "sport/automation", Run: sportAutomation})
}

// sportAttempts is the number of attempts reserved for the entries of a user, on one side.
func sportAttempts(s *replay.S, side replay.Side, isu int, queue string) string {
	return sportCount(s, side, `SELECT count(*) FROM sport_attempts a JOIN users u ON u.id = a.user_id WHERE u.isu = $1 AND a.queue = $2`, isu, queue)
}

func sportWaitAttempts(s *replay.S, what string, isu int, queue, want string, timeout time.Duration) {
	s.WaitFor(what, timeout, func() bool {
		return sportAttempts(s, replay.Kotlin, isu, queue) == want && sportAttempts(s, replay.Go, isu, queue) == want
	})
}

// sportComparePushes compares the FCM messages both sides sent since mark: as many as the attempts for devices
// reserved since then (Kotlin's count; a different count on Go shows in the comparison).
func sportComparePushes(s *replay.S, name string, mark int64, since time.Time) {
	n, _ := strconv.Atoi(sportCount(s, replay.Kotlin, `SELECT count(*) FROM sport_attempts WHERE executor = 'PUSH' AND reserved_at >= $1`, since))
	devicesComparePushes(s, name, mark, n)
}

// sportAlignPasses puts Kotlin's alternation of the minute pass in step with Go's. Kotlin flips a per-process flag
// after each successful pass and starts with the free queue; Go serves the free queue in even minutes. A failed pass
// flips nothing, so the limits fail from before a restart until the second half of an odd minute: the first
// successful pass on both sides is then the free one of the next even minute, and the two alternate together.
func sportAlignPasses(s *replay.S) {
	s.Stub(fake.Stub{Host: "my.itmo.ru", Method: "GET", Path: "/api/sport/sign/schedule/limits", Status: 500,
		Header: map[string]string{"Content-Type": "application/json"}, Body: `{"error":"replay"}`})
	s.RestartBackends()
	for {
		t := time.Now().In(fake.SportMSK)
		if t.Minute()%2 == 1 && t.Second() >= 35 && t.Second() < 55 {
			break
		}
		time.Sleep(time.Second)
	}
	s.Stub(fake.Stub{Host: "my.itmo.ru", Method: "GET", Path: "/api/sport/sign/schedule/limits", Status: 200,
		Header: map[string]string{"Content-Type": "application/json"}, Body: fake.SportLimitsBody(nil)})
}

func sportAutomation(s *replay.S) {
	sportEnsureCatalog(s)
	defer s.ClearStubs()
	sportAlignPasses(s)
	leo, mia, ned := s.User(isuSportAutoLeo), s.User(isuSportAutoMia), s.User(isuSportAutoNed)
	oli, pia, qin := s.User(isuSportAutoOli), s.User(isuSportAutoPia), s.User(isuSportAutoQin)
	for _, u := range []*replay.Actor{leo, mia, ned, oli, pia, qin} {
		u.Enroll()
	}
	for _, u := range []*replay.Actor{leo, mia, oli, pia, qin} {
		sportDevice(s, u)
	}
	agent := oli.ConnectAgent("sportAgent", []string{"sport"})
	free := fake.SportLessonTomorrow
	limits := func(avail map[int64]int) {
		s.Stub(fake.Stub{Host: "my.itmo.ru", Method: "GET", Path: "/api/sport/sign/schedule/limits", Status: 200,
			Header: map[string]string{"Content-Type": "application/json"}, Body: fake.SportLimitsBody(avail)})
	}

	// The free queue: no place yet.
	sportQuiet(20 * time.Second)
	s.Step("leo joins the free queue", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/create", Auth: leo.Bearer(), Want: 200,
		JSON: map[string]any{"lessonId": free, "forceSign": false}}).Capture("leoFree", "data.id")
	s.Step("ned joins without a device", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/create", Auth: ned.Bearer(), Want: 200,
		JSON: map[string]any{"lessonId": free, "forceSign": false}}).Capture("nedFree", "data.id")
	s.Step("mia joins with force", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/create", Auth: mia.Bearer(), Want: 200,
		JSON: map[string]any{"lessonId": free, "forceSign": true}}).Capture("miaFree", "data.id")

	// One place appears: each free pass reserves one attempt, the head first; ned is skipped (no device), mia next.
	mark, since := s.OutsideMark(), time.Now()
	limits(map[int64]int{free: 1})
	sportWaitAttempts(s, "leo's first free attempt", isuSportAutoLeo, "FREE", "1", 4*time.Minute)
	sportWaitAttempts(s, "mia's first free attempt", isuSportAutoMia, "FREE", "1", 4*time.Minute)
	sportComparePushes(s, "the first free attempts", mark, since)
	sportQuiet(25 * time.Second)
	s.Step("leo's entry after the attempt", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: leo.Bearer(), Want: 200})
	s.Step("ned's entry: no attempt", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: ned.Bearer(), Want: 200})
	s.Step("mia's entry after the attempt", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: mia.Bearer(), Want: 200})
	s.Step("the free queues", replay.Req{Method: "GET", Path: "/api/sport/free-sign/queue/current", Auth: ned.Bearer(), Want: 200})

	// Attempt reports from leo's phone.
	now := time.Now().UTC()
	report := func(attempt string, lesson int64, outcome string, reason any) map[string]any {
		return map[string]any{"attempt": attempt, "lessonId": lesson, "outcome": outcome, "reason": reason,
			"receivedAt": now.Add(-50 * time.Second).Format(time.RFC3339Nano), "startedAt": now.Add(-49 * time.Second).Format(time.RFC3339Nano),
			"finishedAt": now.Add(-45 * time.Second).Format(time.RFC3339Nano), "priority": "NORMAL", "originalPriority": "HIGH"}
	}
	leoKey := "sport-free:{{leoFree}}:1"
	phone := map[string]string{"X-Client": "kind=android; version=2.3.9; install=6a1f0c2e-3b4d-4e5f-8a9b-0c1d2e3f4a5b"}
	tablet := map[string]string{"X-Client": "kind=android; version=2.3.8; install=7b2e1d3f-4c5e-4f60-9bac-1d2e3f4a5b6c"}
	path := "/api/sport/attempts/report"
	s.Step("leo reports: full", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: phone, Want: 200,
		JSON: report(leoKey, free, "FULL", nil)})
	s.Step("leo reports again from the same phone", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: phone, Want: 200,
		JSON: report(leoKey, free, "BOOKED", nil)})
	s.Step("leo reports from a second phone", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: tablet, Want: 200,
		JSON: report(leoKey, free, "FAILED", "timeout")})
	s.Step("a report without X-Client, with X-App-Version", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(),
		Header: map[string]string{"X-App-Version": "2.3.9 (239); android; github"}, JSON: report(leoKey, free, "SKIPPED", "opt_out")})
	s.Step("a report of the wrong lesson", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: phone, Want: 400,
		JSON: report(leoKey, fake.SportLessonSwim, "FULL", nil)})
	s.Step("a report of an attempt not reserved", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: phone, Want: 404,
		JSON: report("sport-free:{{leoFree}}:7", free, "FULL", nil)})
	s.Step("a report of mia's attempt by leo", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: phone, Want: 404,
		JSON: report("sport-free:{{miaFree}}:1", free, "FULL", nil)})
	s.Step("a report with a key Backend does not issue", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: phone, Want: 400,
		JSON: report("free:1:1", free, "FULL", nil)})
	s.Step("a report with a bad reason", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: phone, Want: 400,
		JSON: report(leoKey, free, "FAILED", "Network Down")})
	s.Step("a report with an unknown outcome", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: phone, Want: 400,
		JSON: report(leoKey, free, "booked", nil)})
	s.Step("a report with an unknown priority", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: phone, Want: 400,
		JSON: func() map[string]any { r := report(leoKey, free, "FULL", nil); r["priority"] = "LOW"; return r }()})
	s.Step("a report from 1999", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: phone, Want: 400,
		JSON: func() map[string]any {
			r := report(leoKey, free, "FULL", nil)
			r["receivedAt"] = "1999-12-31T23:59:59Z"
			return r
		}()})
	s.Step("a report without finishedAt", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: phone, Want: 400,
		JSON: func() map[string]any { r := report(leoKey, free, "FULL", nil); delete(r, "finishedAt"); return r }()})
	s.Step("a report from iOS without priorities", replay.Req{Method: "POST", Path: path, Auth: mia.Bearer(), Want: 200,
		Header: map[string]string{"X-Client": "kind=ios; version=2.3.9; install=8c3f2e4a-5d6f-4a71-8bcd-2e3f4a5b6c7d"},
		JSON: map[string]any{"attempt": "sport-free:{{miaFree}}:1", "lessonId": free, "outcome": "BOOKED",
			"receivedAt": "2026-12-17T10:00:00.120+03:00", "finishedAt": "2026-12-17T10:00:05+03:00"}})
	s.Step("a report through the agent's connection", replay.Req{Method: "POST", Path: path, Auth: agent, Want: 403,
		JSON: report("sport-free:{{miaFree}}:1", free, "FULL", nil)})
	s.Step("a report without a bearer", replay.Req{Method: "POST", Path: path, Auth: replay.Anonymous, Want: 401,
		JSON: report(leoKey, free, "FULL", nil)})

	// mia's phone booked: it marks the lesson; leo's debounce holds until his last attempt is 16 minutes old.
	sportQuiet(20 * time.Second)
	s.Step("mia marks the lesson booked", replay.Req{Method: "POST", Path: sportLessonPath("/api/sport/free-sign/lesson/%d/mark-satisfied", free),
		Auth: mia.Bearer(), Want: 200})
	// The same instant on both sides, so the moved rows still compare.
	moved := time.Now().Add(-16 * time.Minute).Truncate(time.Second).UTC()
	s.SeedSQL(`UPDATE sport_free_sign_entries e SET last_notified_at = $2, first_notified_at = $2
		FROM users u WHERE u.id = e.user_id AND u.isu = $1`, isuSportAutoLeo, moved)
	s.SeedSQL(`UPDATE sport_attempts a SET reserved_at = $2 FROM users u WHERE u.id = a.user_id AND u.isu = $1`, isuSportAutoLeo, moved)
	mark, since = s.OutsideMark(), time.Now()
	sportWaitAttempts(s, "leo's second free attempt", isuSportAutoLeo, "FREE", "2", 4*time.Minute)
	sportComparePushes(s, "leo's second free attempt", mark, since)
	sportQuiet(20 * time.Second)
	s.Step("leo's entry after the second attempt", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: leo.Bearer(), Want: 200})
	s.Step("leo reports the second attempt", replay.Req{Method: "POST", Path: path, Auth: leo.Bearer(), Header: phone, Want: 200,
		JSON: report("sport-free:{{leoFree}}:2", free, "REJECTED", "myitmo_error")})

	// The place is taken: no attempts while available is 0.
	limits(map[int64]int{})
	sportQuiet(20 * time.Second)
	s.Step("leo cancels: My ITMO refused", replay.Req{Method: "POST", Path: sportLessonPath("/api/sport/free-sign/lesson/%d/cancel", free),
		Auth: leo.Bearer(), Want: 200})

	// Auto-sign whose real lesson is in the catalog: with two places the forecast pass gives one attempt (to the
	// head, pia) and moves the rest to the free queue; oli's agent gets its attempt as an event.
	mark, since = s.OutsideMark(), time.Now()
	limits(map[int64]int{fake.SportLessonSwimNext: 3})
	sportQuiet(20 * time.Second)
	s.Step("oli's agent polls: a heartbeat with ITMO ok", replay.Req{Method: "GET", Path: "/api/client/events?after=0&itmo=ok", Auth: agent, Want: 200})
	s.Step("pia queues the morning lesson", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/create", Auth: pia.Bearer(), Want: 200,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonSwim}}).Capture("piaAuto", "data.id")
	s.Step("the agent may not queue (sport:queue is the MCP's)", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/create", Auth: agent, Want: 403,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonSwim}})
	s.Step("oli queues the morning lesson on his phone", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/create", Auth: oli.Bearer(), Want: 200,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonSwim}}).Capture("oliAuto", "data.id")
	s.Step("qin queues the morning lesson", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/create", Auth: qin.Bearer(), Want: 200,
		JSON: map[string]any{"prototypeLessonId": fake.SportLessonSwim}}).Capture("qinAuto", "data.id")
	s.WaitFor("the forecasts resolved on both sides", 3*time.Minute, func() bool {
		q := `SELECT count(*) FROM sport_auto_sign_entries WHERE prototype_lesson_id = $1 AND real_lesson_id IS NOT NULL`
		return sportBoth(s, "3", q, fake.SportLessonSwim)
	})
	// The forecast pass moved qin to the free queue; the next free pass gives him an attempt.
	sportWaitAttempts(s, "qin's free attempt", isuSportAutoQin, "FREE", "1", 4*time.Minute)
	sportQuiet(25 * time.Second)
	s.Step("pia's entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: pia.Bearer(), Want: 200})
	s.Step("oli's entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: agent, Want: 200})
	s.Step("qin's entries", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: qin.Bearer(), Want: 200})
	s.Step("qin's free entries", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: qin.Bearer(), Want: 200})
	s.Step("oli's agent reads its events", replay.Req{Method: "GET", Path: "/api/client/events", Auth: agent, Want: 200})
	s.Step("the auto queues", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/queue/current", Auth: pia.Bearer(), Want: 200})

	// The agent booked: it marks the real lesson; pia's phone was refused and she cancels by the real lesson.
	sportComparePushes(s, "the forecast attempts", mark, since)
	mark = s.OutsideMark()
	s.Step("oli's agent marks the real lesson booked", replay.Req{Method: "POST",
		Path: sportLessonPath("/api/sport/auto-sign/lesson/%d/mark-satisfied", fake.SportLessonSwimNext), Auth: agent})
	s.Step("pia cancels by the real lesson", replay.Req{Method: "POST",
		Path: sportLessonPath("/api/sport/auto-sign/lesson/%d/cancel", fake.SportLessonSwimNext), Auth: pia.Bearer()})
	devicesComparePushes(s, "the agent booked: oli's phone hears of it", mark, 1)
	s.Step("oli's entries after", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: oli.Bearer(), Want: 200})
	s.Step("pia's entries after", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: pia.Bearer(), Want: 200})
	s.Step("sync: qin booked the real lesson by hand", replay.Req{Method: "POST", Path: "/api/sport/sign/sync", Auth: qin.Bearer(),
		JSON: []int64{fake.SportLessonSwimNext}, Want: 200})
	s.Step("qin's entries after the sync", replay.Req{Method: "GET", Path: "/api/sport/auto-sign/entry/my", Auth: qin.Bearer(), Want: 200})
	s.Step("qin's free entries after the sync", replay.Req{Method: "GET", Path: "/api/sport/free-sign/entry/my", Auth: qin.Bearer(), Want: 200})
	s.Step(fmt.Sprintf("%d's attempts are not reportable through the agent", isuSportAutoOli), replay.Req{Method: "POST", Path: path,
		Auth: oli.Bearer(), JSON: report("sport-auto:{{oliAuto}}:1", fake.SportLessonSwimNext, "BOOKED", nil)})
}
