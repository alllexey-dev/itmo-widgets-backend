package scenarios

import (
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
)

// Sport: the catalog and the automation. The catalog comes from the canned My ITMO of the fake
// (fake/myitmo_sport.go) through the technical credential an admin stores on both sides with the admin route; the
// jobs then run on their own schedules, the same on both sides (J2 every ten minutes, J3 every minute at :30), so a
// scenario that needs their effect waits for it in both databases.
//
// Made-up ISU numbers of the sport files: 3204xx (320490-320499 for the admin and the catalog's teachers).
const (
	isuSportAdmin = 320499
)

func init() {
	replay.Register(
		replay.Scenario{Name: "sport/catalog", Run: sportCatalogScenario},
		replay.Scenario{Name: "sport/bookings", Run: sportBookings},
		replay.Scenario{Name: "sport/zz-catalog-failures", Run: sportCatalogFailures},
	)
}

// sportLessonPath is a lesson id in a path.
func sportLessonPath(format string, id int64) string { return fmt.Sprintf(format, id) }

// sportCount is a number one side's database answers.
func sportCount(s *replay.S, side replay.Side, sql string, args ...any) string {
	rows := s.Query(side, sql, args...)
	if len(rows) == 0 {
		return ""
	}
	return rows[0]
}

// sportBoth holds when the query answers want on both sides.
func sportBoth(s *replay.S, want, sql string, args ...any) bool {
	for _, side := range replay.Sides {
		if sportCount(s, side, sql, args...) != want {
			return false
		}
	}
	return true
}

// sportEnsureCatalog makes the catalog of the fake available on both sides: an admin stores the technical My ITMO
// credential through PUT /api/admin/system/credentials (the admin role is SQL only, the same row in both
// databases), then the next lesson refresh (J2, every ten minutes on both) loads the catalog. A scenario run after
// another finds it there and does nothing.
func sportEnsureCatalog(s *replay.S) {
	ready := fmt.Sprintf("SELECT count(*) FROM sport_lessons WHERE id = %d", fake.SportLessonSwim)
	if sportBoth(s, "1", ready) && sportBoth(s, "1", "SELECT count(*) FROM sport_lessons WHERE places_limit IS NOT NULL AND id = $1", fake.SportLessonSwim) {
		return
	}
	stored := "SELECT count(*) FROM service_credentials WHERE key = 'MY_ITMO_REFRESH_TOKEN' AND value IS NOT NULL"
	if !sportBoth(s, "1", stored) {
		admin := s.User(isuSportAdmin)
		admin.Enroll()
		admin.GrantRole("ADMIN")
		s.Step("admin: credentials before", replay.Req{Method: "GET", Path: "/api/admin/system/credentials", Auth: admin.Bearer(), Want: 200})
		s.Step("admin: a refresh token too short", replay.Req{Method: "PUT", Path: "/api/admin/system/credentials/MY_ITMO_REFRESH_TOKEN",
			Auth: admin.Bearer(), JSON: map[string]any{"value": "short"}, Want: 400})
		s.Step("admin: stores the My ITMO refresh token", replay.Req{Method: "PUT", Path: "/api/admin/system/credentials/MY_ITMO_REFRESH_TOKEN",
			Auth: admin.Bearer(), JSON: map[string]any{"value": fake.SportRefreshToken}, Want: 200})
		// Kotlin wrote a FAILED AUTH update log before the credential existed and Go did not (platform.md "Sport
		// catalog without a My ITMO credential"): the logs from here on get the same ids on both sides.
		s.SeedSQL(`SELECT setval('sport_update_logs_id_seq', 1000)`)
		// Both run the dictionaries (J1) and the lessons (J2) at startup, Go once its lease term starts: a restart
		// loads the catalog at once instead of at the next tenth minute.
		s.RestartBackends()
	}
	// Else J2 runs at every tenth minute, J3 every minute: both done within eleven minutes.
	s.WaitFor("the sport catalog on both sides", 11*time.Minute+30*time.Second, func() bool { return sportBoth(s, "1", ready) })
	s.WaitFor("the places of the catalog on both sides", 2*time.Minute, func() bool {
		return sportBoth(s, "1", "SELECT count(*) FROM sport_lessons WHERE places_limit IS NOT NULL AND id = $1", fake.SportLessonSwim)
	})
}

// sportStart is the RFC 3339 start of a catalog lesson, as the routes print it.
func sportStart(id int64) string { return fake.SportLessonStart(time.Now(), id).Format(time.RFC3339) }

// sportDevice registers an Android device with a made-up FCM token, so the owner can be sent attempts.
func sportDevice(s *replay.S, u *replay.Actor) {
	s.Step(fmt.Sprintf("%d registers a device", u.ISU), replay.Req{Method: "POST", Path: "/api/device/register-device", Auth: u.Bearer(),
		JSON: map[string]any{"fcmToken": fmt.Sprintf("replay-fcm-token-%d", u.ISU), "deviceName": "Replay Pixel", "platform": "ANDROID",
			"alertsAllowed": true}, Want: 200})
}

// sportSlow tells whether the scenarios that wait for several ten-minute refreshes run (REPLAY_SPORT_SLOW=1).
func sportSlow() bool { return strings.TrimSpace(os.Getenv("REPLAY_SPORT_SLOW")) == "1" }

func sportCatalogScenario(s *replay.S) {
	sportEnsureCatalog(s)
	admin := s.User(isuSportAdmin)
	s.Step("admin: credentials after the refresh", replay.Req{Method: "GET", Path: "/api/admin/system/credentials", Auth: admin.Bearer(), Want: 200})
	s.Step("admin: sport settings", replay.Req{Method: "GET", Path: "/api/admin/system/sport/settings", Auth: admin.Bearer(), Want: 200})
}

// Users of sport/bookings.
const (
	isuSportBookAlice = 320401
	isuSportBookBob   = 320402
	isuSportBookCarol = 320403
)

func sportBookings(s *replay.S) {
	sportEnsureCatalog(s)
	alice, bob, carol := s.User(isuSportBookAlice), s.User(isuSportBookBob), s.User(isuSportBookCarol)
	alice.Enroll()
	bob.Enroll()
	carol.Enroll()
	ab, bb, cb := alice.Bearer(), bob.Bearer(), carol.Bearer()
	sync := "/api/sport/sign/sync"

	s.Step("sync: two lessons", replay.Req{Method: "POST", Path: sync, Auth: ab, Want: 200,
		JSON: []int64{fake.SportLessonSwim, fake.SportLessonOnline}})
	s.Step("own bookings", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/sport/users/%d/bookings", isuSportBookAlice), Auth: ab, Want: 200})
	s.Step("sync: the same again", replay.Req{Method: "POST", Path: sync, Auth: ab, Want: 200,
		JSON: []int64{fake.SportLessonSwim, fake.SportLessonOnline}})
	s.Step("sync: replaced, with a duplicate and a lesson the catalog does not have", replay.Req{Method: "POST", Path: sync, Auth: ab,
		JSON: []int64{fake.SportLessonSwim, fake.SportLessonSwim, fake.SportLessonVolley, 32049999}})
	s.Step("own bookings after the replace", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/sport/users/%d/bookings", isuSportBookAlice), Auth: ab, Want: 200})
	s.Step("sync: a rejected lesson of the catalog", replay.Req{Method: "POST", Path: sync, Auth: bb,
		JSON: []int64{fake.SportLessonGhost}})
	s.Step("sync: empty", replay.Req{Method: "POST", Path: sync, Auth: bb, JSON: []int64{}, Want: 200})
	s.Step("sync: not a list", replay.Req{Method: "POST", Path: sync, Auth: bb, Body: `{"lessonIds":[1]}`, Want: 400})
	s.Step("sync: strings", replay.Req{Method: "POST", Path: sync, Auth: bb, Body: `["32040101"]`})
	s.Step("sync: a null element", replay.Req{Method: "POST", Path: sync, Auth: bb, Body: `[32040101,null]`})
	s.Step("sync: a fraction", replay.Req{Method: "POST", Path: sync, Auth: bb, Body: `[32040101.5]`})
	s.Step("sync: null", replay.Req{Method: "POST", Path: sync, Auth: bb, Body: `null`})
	// Kotlin booked the lesson of the null-element body again (an ignored duplicate that still took an id), Go
	// refused the body: later bookings get the same ids on both sides again.
	s.SeedSQL(`SELECT setval(pg_get_serial_sequence('sport_bookings', 'id'), 2000)`)
	many := make([]int64, 501)
	for i := range many {
		many[i] = 32050000 + int64(i)
	}
	s.Step("sync: 501 lessons", replay.Req{Method: "POST", Path: sync, Auth: bb, JSON: many, Want: 400})
	s.Step("sync: 500 lessons", replay.Req{Method: "POST", Path: sync, Auth: bb, JSON: many[:500], Want: 200})
	s.Step("sync: anonymous", replay.Req{Method: "POST", Path: sync, Auth: replay.Anonymous, JSON: []int64{}, Want: 401})
	s.Step("sync: bob books the morning lesson", replay.Req{Method: "POST", Path: sync, Auth: bb, Want: 200,
		JSON: []int64{fake.SportLessonSwim}})

	// Privacy: carol is a stranger, bob becomes a friend.
	s.Step("a stranger reads alice's bookings", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/sport/users/%d/bookings", isuSportBookAlice), Auth: cb})
	s.Step("bookings of nobody", replay.Req{Method: "GET", Path: "/api/sport/users/999997/bookings", Auth: cb})
	s.Step("bookings of a bad ISU", replay.Req{Method: "GET", Path: "/api/sport/users/abc/bookings", Auth: cb, Op: "GET /api/sport/users/{isu}/bookings"})
	s.Step("alice asks bob", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/request", isuSportBookBob), Auth: ab, Want: 200})
	s.Step("bob's feed before accepting", replay.Req{Method: "GET", Path: "/api/sport/friends/sport-bookings", Auth: bb, Want: 200})
	s.Step("bob accepts", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/accept", isuSportBookAlice), Auth: bb, Want: 200})
	s.Step("bob reads alice's bookings", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/sport/users/%d/bookings", isuSportBookAlice), Auth: bb, Want: 200})
	s.Step("bob's feed", replay.Req{Method: "GET", Path: "/api/sport/friends/sport-bookings", Auth: bb, Want: 200})
	s.Step("alice's feed", replay.Req{Method: "GET", Path: "/api/sport/friends/sport-bookings", Auth: ab, Want: 200})
	s.Step("alice hides sport", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: ab, Want: 200,
		JSON: map[string]any{"scheduleVisibility": "FRIENDS", "sportVisibility": "NOBODY", "friendsVisibility": "FRIENDS"}})
	s.Step("bob reads alice's hidden bookings", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/sport/users/%d/bookings", isuSportBookAlice), Auth: bb})
	s.Step("bob's feed without alice", replay.Req{Method: "GET", Path: "/api/sport/friends/sport-bookings", Auth: bb, Want: 200})
	s.Step("alice still reads her own", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/sport/users/%d/bookings", isuSportBookAlice), Auth: ab, Want: 200})
	s.Step("alice shares sport with all", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: ab,
		JSON: map[string]any{"scheduleVisibility": "FRIENDS", "sportVisibility": "ALL", "friendsVisibility": "FRIENDS"}})
	s.Step("the stranger reads again", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/sport/users/%d/bookings", isuSportBookAlice), Auth: cb})
	s.Step("alice shares sport with friends", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: ab, Want: 200,
		JSON: map[string]any{"scheduleVisibility": "FRIENDS", "sportVisibility": "FRIENDS", "friendsVisibility": "FRIENDS"}})
	s.Step("sync: alice clears her bookings", replay.Req{Method: "POST", Path: sync, Auth: ab, JSON: []int64{}, Want: 200})
	s.Step("bob's feed after the clear", replay.Req{Method: "GET", Path: "/api/sport/friends/sport-bookings", Auth: bb, Want: 200})
	s.Step("sync: alice books again", replay.Req{Method: "POST", Path: sync, Auth: ab, JSON: []int64{fake.SportLessonSwim, fake.SportLessonTomorrow}, Want: 200})
	s.Step("bob unfriends alice", replay.Req{Method: "DELETE", Path: fmt.Sprintf("/api/friends/%d", isuSportBookAlice), Auth: bb, Want: 200})
	s.Step("bob reads alice's bookings as a stranger", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/sport/users/%d/bookings", isuSportBookAlice), Auth: bb})
}

// sportLogs is the number of update logs of one side that are not the FAILED AUTH rows Kotlin writes before a
// credential is stored (platform.md "Sport catalog without a My ITMO credential").
func sportLogs(s *replay.S, side replay.Side) string {
	return sportCount(s, side, `SELECT count(*) FROM sport_update_logs WHERE NOT (outcome = 'FAILED' AND error_category = 'AUTH'
		AND update_timestamp < (SELECT min(updated_at) FROM service_credentials WHERE key = 'MY_ITMO_REFRESH_TOKEN' AND updated_source = 'ADMIN'))`)
}

// sportNextRefresh waits for the next lesson refresh (J2) to write its log on both sides.
func sportNextRefresh(s *replay.S, what string) {
	before := [2]string{sportLogs(s, replay.Kotlin), sportLogs(s, replay.Go)}
	s.WaitFor(what, 11*time.Minute, func() bool {
		return sportLogs(s, replay.Kotlin) != before[replay.Kotlin] && sportLogs(s, replay.Go) != before[replay.Go]
	})
}

// sportCatalogFailures feeds the lesson refresh one failure of each kind, one refresh (ten minutes) each, and what
// each side records: the update log and the credential. It runs only with REPLAY_SPORT_SLOW=1.
func sportCatalogFailures(s *replay.S) {
	if !sportSlow() {
		return
	}
	sportEnsureCatalog(s)
	defer s.ClearStubs()
	schedule := func(status int, body string) {
		s.ClearStubs()
		s.Stub(fake.Stub{Host: "my.itmo.ru", Method: "GET", Path: "/api/sport/sign/schedule", Status: status,
			Header: map[string]string{"Content-Type": "application/json"}, Body: body})
	}
	admin := s.User(isuSportAdmin)
	cases := []struct {
		name   string
		status int
		body   string
	}{
		{"My ITMO answers 500", 500, `{"error_code":500,"error_message":"Internal Server Error"}`},
		{"My ITMO answers an error envelope", 200, `{"error_code":17,"error_message":"Сервис недоступен","result":null}`},
		{"My ITMO answers a body that is not the schedule", 200, `{"error_code":0,"result":{"lessons":"none"}}`},
		{"My ITMO answers an empty schedule", 200, `{"error_code":0,"error_message":null,"result":[]}`},
		{"My ITMO refuses the token", 401, `{"error_code":401,"error_message":"Unauthorized"}`},
	}
	for _, c := range cases {
		schedule(c.status, c.body)
		sportNextRefresh(s, "the refresh after: "+c.name)
		s.Step("admin: credentials after: "+c.name, replay.Req{Method: "GET", Path: "/api/admin/system/credentials", Auth: admin.Bearer(), Want: 200})
	}
	s.ClearStubs()
	sportNextRefresh(s, "the refresh after the failures")
	s.Step("admin: credentials at the end", replay.Req{Method: "GET", Path: "/api/admin/system/credentials", Auth: admin.Bearer(), Want: 200})
}
