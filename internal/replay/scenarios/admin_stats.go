package scenarios

import (
	"fmt"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Made-up ISU numbers of this file: 320660-320689; the coach 320689 is no user. Sport catalog ids 920660-920662.
const (
	isuAdminSAdmin = 320660 + iota
	isuAdminSModerator
	isuAdminSOne
	isuAdminSTwo
	isuAdminSThree
	isuAdminSFour
	isuAdminSCoach  = 320689
	adminSSportBase = 920660
	adminSSubject   = 920670
)

func init() {
	replay.Register(replay.Scenario{Name: "admin/stats", Run: adminStats})
}

// adminStats makes traffic that fills every statistics table (friendship changes, pairings, client headers, links,
// reports, sport entries, HTTP answers of several groups and classes), restarts both backends so the counters reach
// both databases, then reads every statistics route for several periods and its error paths.
func adminStats(s *replay.S) {
	admin, mod := s.User(isuAdminSAdmin), s.User(isuAdminSModerator)
	one, two, three, four := s.User(isuAdminSOne), s.User(isuAdminSTwo), s.User(isuAdminSThree), s.User(isuAdminSFour)
	two.Groups = []replay.Group{adminGroup("P3110", 1, 900004, "ФПИ")}
	three.Groups = []replay.Group{adminGroup("P3310", 3, 900004, "ФПИ"), adminGroup("P3110", 1, 900004, "ФПИ")}
	four.Groups = nil
	for _, u := range []*replay.Actor{admin, mod, one, two, three, four} {
		u.Enroll()
	}
	admin.GrantRole("ADMIN")
	a := admin.Bearer()
	s.Step("moderator", replay.Req{Method: "PUT", Path: fmt.Sprintf("/api/admin/users/%d/roles/MODERATOR", isuAdminSModerator), Auth: a, Want: 200})

	// Clients and devices: the active-user tables.
	for i, u := range []*replay.Actor{one, two, three} {
		install := fmt.Sprintf("8c4e2a10-5b6d-4e7f-9a8b-32066%d000001", 2+i)
		s.Step(fmt.Sprintf("%d registers", u.ISU), replay.Req{Method: "POST", Path: "/api/device/register-device", Auth: u.Bearer(),
			Header: adminXClient("2.3.9", install), Want: 200,
			JSON: map[string]any{"deviceName": "Phone", "fcmToken": fmt.Sprintf("replay-fcm-%d", u.ISU), "appVersion": "2.3.9", "platform": "ANDROID"}})
		s.Step(fmt.Sprintf("%d reads with a client header", u.ISU), replay.Req{Method: "GET", Path: "/api/friends", Auth: u.Bearer(),
			Header: map[string]string{"X-Client": fmt.Sprintf("kind=android; version=2.3.%d; install=%s; build=23%d; channel=stable; source=play", 7+i, install, 7+i)}, Want: 200})
	}
	s.Step("an iOS client", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: four.Bearer(),
		Header: map[string]string{"X-Client": "kind=ios; version=1.0.0; install=8c4e2a10-5b6d-4e7f-9a8b-320665000001; os=iOS 18.2"}, Want: 200})
	admin.ConnectWeb("admstatsweb")
	one.ConnectAgent("admstatsagent", nil)
	s.Step("a pairing that is never claimed", replay.Req{Method: "POST", Path: "/api/pair/challenges", Want: 200,
		JSON: map[string]any{"kind": "CONNECT", "client": "mcp", "name": "Replay mcp", "keyCommitment": "q2Yt6uU4v1d0mF9jH3kL5nP7rS8tV0wX2yZ4aB6cD8e"}})

	// Friendship changes of every kind.
	f := func(from *replay.Actor, verb string, to int) {
		s.Step(fmt.Sprintf("%d %s %d", from.ISU, verb, to), replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/%s", to, verb), Auth: from.Bearer()})
	}
	f(one, "request", isuAdminSTwo)
	f(two, "accept", isuAdminSOne)
	f(one, "request", isuAdminSThree)
	f(three, "reject", isuAdminSOne)
	f(two, "request", isuAdminSThree)
	f(two, "cancel", isuAdminSThree)
	f(three, "request", isuAdminSFour)
	f(four, "request", isuAdminSThree) // crossed: accepts
	f(one, "request", isuAdminSFour)
	s.Step("two removes one", replay.Req{Method: "DELETE", Path: fmt.Sprintf("/api/friends/%d", isuAdminSOne), Auth: two.Bearer()})
	f(one, "request", isuAdminSTwo)
	f(two, "accept", isuAdminSOne)
	s.Step("privacy of two", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: two.Bearer(), Want: 200,
		JSON: map[string]any{"scheduleVisibility": "ALL", "sportVisibility": "NOBODY", "friendsVisibility": "NOBODY"}})

	// Schedule, links, votes, reports, a case.
	s.Step("schedule of one", replay.Req{Method: "POST", Path: "/api/schedule/lessons/sync", Auth: one.Bearer(), Want: 200,
		JSON: map[string]any{"from": adminDaysAgo(1), "to": adminToday(), "lessons": []any{
			adminLesson(92067001, adminSSubject, 920671, "Программирование", 320688, adminDaysAgo(1)),
			adminLesson(92067002, adminSSubject, 920671, "Программирование", 320688, adminToday())}}})
	ms := "/api/admin/moderation/settings"
	policy := func(pre bool) map[string]any {
		return map[string]any{"premoderation": pre, "reportThreshold": 2, "voteThreshold": -3, "dailySubmissionLimit": 20, "dailyReportLimit": 10}
	}
	s.Step("link premoderation off", replay.Req{Method: "PUT", Path: ms, Auth: a, Want: 200,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": policy(false), "TEACHER_REVIEW": policy(true)}}})
	linkID := "5d2c4b6a-8e9f-4a1b-9c3d-320662000001"
	s.Step("one's public link", replay.Req{Method: "PUT", Path: "/api/links/" + linkID, Auth: one.Bearer(), Want: 200,
		JSON: map[string]any{"subjectId": adminSSubject, "subjectName": "Программирование", "periodKey": "2026-1",
			"category": "QUEUE", "url": "https://example.invalid/queue", "visibility": "ALL"}})
	s.Step("link premoderation back on", replay.Req{Method: "PUT", Path: ms, Auth: a, Want: 200,
		JSON: map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": map[string]any{"premoderation": true, "reportThreshold": 3,
			"voteThreshold": -3, "dailySubmissionLimit": 20, "dailyReportLimit": 10}, "TEACHER_REVIEW": policy(true)}}})
	s.Step("two votes", replay.Req{Method: "PUT", Path: "/api/links/" + linkID + "/vote", Auth: two.Bearer(), JSON: map[string]any{"value": 1}})
	s.Step("three votes", replay.Req{Method: "PUT", Path: "/api/links/" + linkID + "/vote", Auth: three.Bearer(), JSON: map[string]any{"value": -1}})
	s.Step("two reports", replay.Req{Method: "POST", Path: "/api/links/" + linkID + "/report", Auth: two.Bearer(),
		JSON: map[string]any{"reason": "BROKEN", "comment": "не открывается"}})
	s.Step("four reports", replay.Req{Method: "POST", Path: "/api/links/" + linkID + "/report", Auth: four.Bearer(),
		JSON: map[string]any{"reason": "SPAM"}})
	s.Step("three reports", replay.Req{Method: "POST", Path: "/api/links/" + linkID + "/report", Auth: three.Bearer(),
		JSON: map[string]any{"reason": "OTHER"}})
	s.Step("report cases", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?reason=REPORTS&size=100", Auth: mod.Bearer(), Want: 200})

	// Sport: queue and auto entries, one satisfied, one cancelled; a section subscription.
	adminSportCatalog(s, adminSSportBase, isuAdminSCoach, "Бокс (replay)")
	s.Step("one queues", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/create", Auth: one.Bearer(),
		JSON: map[string]any{"lessonId": adminSSportBase + 1, "forceSign": false}, Want: 200}).Capture("free1", "data.id")
	s.Step("two queues", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/create", Auth: two.Bearer(),
		JSON: map[string]any{"lessonId": adminSSportBase + 1, "forceSign": false}, Want: 200}).Capture("free2", "data.id")
	s.Step("one is signed up", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/{{free1}}/mark-satisfied", Auth: one.Bearer(), Want: 200})
	s.Step("two cancels", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/{{free2}}/cancel", Auth: two.Bearer(), Want: 200})
	s.Step("three auto-signs", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/create", Auth: three.Bearer(),
		JSON: map[string]any{"prototypeLessonId": adminSSportBase + 1}, Want: 200})
	// A section starts from a lesson the user booked in My ITMO, which the sign sync would have stored.
	s.SeedSQL(`INSERT INTO sport_bookings (user_id, lesson_id) SELECT id, $2 FROM users WHERE isu = $1 ON CONFLICT DO NOTHING`,
		isuAdminSFour, adminSSportBase+1)
	s.Step("four subscribes", replay.Req{Method: "POST", Path: "/api/sport/sections/create", Auth: four.Bearer(),
		JSON: map[string]any{"lessonId": adminSSportBase + 1}, Want: 200})

	// HTTP answers of several groups and classes.
	s.Step("a 404 of users", replay.Req{Method: "GET", Path: "/api/users/999994", Auth: one.Bearer(), Want: 404})
	s.Step("a 401 of friends", replay.Req{Method: "GET", Path: "/api/friends", Auth: replay.Anonymous, Want: 401})
	s.Step("a 403 of admin", replay.Req{Method: "GET", Path: "/api/admin/stats/server", Auth: one.Bearer(), Want: 403})
	s.Step("a 400 of admin", replay.Req{Method: "GET", Path: "/api/admin/users?size=0", Auth: a, Want: 400})
	s.Step("an unknown route", replay.Req{Method: "GET", Path: "/api/nothing-here", Auth: one.Bearer(), Want: 404})
	s.Step("an unknown route anonymously", replay.Req{Method: "GET", Path: "/api/nothing-here/either", Auth: replay.Anonymous})
	s.Step("a wrong method", replay.Req{Method: "DELETE", Path: "/api/friends", Auth: one.Bearer(), Want: 405})
	s.Step("app version, public", replay.Req{Method: "GET", Path: "/api/app/version-info", Auth: replay.Anonymous, Want: 200})

	// Both backends add their counts to stats_daily once a minute, each on its own phase, and once more on shutdown.
	// A restart of both writes every count of the traffic above, and neither writes again for a minute: the reads
	// below see the same counters on both sides.
	s.RestartBackends()

	stats := []string{"server", "features", "audience", "sport", "moderation"}
	periods := []struct{ name, query string }{
		{"default", ""},
		{"today", fmt.Sprintf("?from=%s&to=%s", adminToday(), adminToday())},
		{"7 days", fmt.Sprintf("?from=%s&to=%s", adminDaysAgo(6), adminToday())},
		{"yesterday", fmt.Sprintf("?from=%s&to=%s", adminDaysAgo(1), adminDaysAgo(1))},
		{"1100 days", fmt.Sprintf("?from=%s&to=%s", adminDaysAgo(1099), adminToday())},
		{"from only", "?from=" + adminDaysAgo(3)},
		{"to only", "?to=" + adminDaysAgo(2)},
		{"empty parameters", "?from=&to="},
	}
	for _, st := range stats {
		for _, p := range periods {
			s.Step(st+", "+p.name, replay.Req{Method: "GET", Path: "/api/admin/stats/" + st + p.query, Auth: a, Want: 200})
		}
	}
	future := time.Now().In(adminMoscow).AddDate(0, 0, 1).Format("2006-01-02")
	for _, st := range stats {
		for _, p := range []struct{ name, query string }{
			{"from after to", fmt.Sprintf("?from=%s&to=%s", adminToday(), adminDaysAgo(1))},
			{"to in the future", "?to=" + future},
			{"1101 days", fmt.Sprintf("?from=%s&to=%s", adminDaysAgo(1100), adminToday())},
			{"unreadable date", "?from=2026-13-01"},
			{"a 5-digit year", "?from=%2B10000-01-01&to=%2B10000-01-02"},
			{"a 5-digit year in from", "?from=%2B10000-01-01"},
			{"a 5-digit year in to", "?from=" + adminToday() + "&to=%2B10000-01-01"},
			{"a 5-digit negative year", "?from=-10000-01-01"},
			{"a plus that decodes to a space", "?from=+10000-01-01"},
			{"a 5-digit year without a sign", "?to=10000-01-01"},
			{"from long ago", "?from=0001-01-01"},
			{"a date with time", "?to=" + adminToday() + "T00:00:00"},
		} {
			s.Step(st+", "+p.name, replay.Req{Method: "GET", Path: "/api/admin/stats/" + st + p.query, Auth: a})
		}
		s.Step(st+" as a moderator", replay.Req{Method: "GET", Path: "/api/admin/stats/" + st, Auth: mod.Bearer(), Want: 403})
		s.Step(st+" anonymously", replay.Req{Method: "GET", Path: "/api/admin/stats/" + st, Auth: replay.Anonymous, Want: 401})
	}
	s.Step("dashboard", replay.Req{Method: "GET", Path: "/api/admin/dashboard", Auth: a, Want: 200})
	s.Step("dashboard as a moderator", replay.Req{Method: "GET", Path: "/api/admin/dashboard", Auth: mod.Bearer(), Want: 403})
	s.Step("clients", replay.Req{Method: "GET", Path: "/api/admin/system/clients", Auth: a, Want: 200})
	s.Step("client versions", replay.Req{Method: "GET", Path: "/api/admin/system/client-versions", Auth: a, Want: 200})
	s.Step("card with clients", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/users/%d", isuAdminSThree), Auth: a, Want: 200})
	s.Step("friends graph", replay.Req{Method: "GET", Path: "/api/admin/friends/graph", Auth: a, Want: 200})
}
