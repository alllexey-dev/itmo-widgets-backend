package scenarios

import (
	"fmt"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Made-up ISU numbers of this file: 320601-320629; the coach 320629 is no user. Sport catalog ids 920600-920602.
const (
	isuAdminPAdmin = 320601 + iota
	isuAdminPModerator
	isuAdminPAnna
	isuAdminPBoris
	isuAdminPVera
	isuAdminPGleb
	isuAdminPCoach   = 320629
	adminPSportBase  = 920600
	adminPSubject    = 920610
	adminPFlow       = 920611
	adminPInstallOne = "6a1d6f0e-1c2b-4a3d-9e8f-320601000001"
	adminPInstallTwo = "6a1d6f0e-1c2b-4a3d-9e8f-320603000002"
)

func init() {
	replay.Register(replay.Scenario{Name: "admin/pages", Run: adminPages})
}

// adminPages builds state with several users through the public routes, then reads every admin page and list over
// it with its filters, pages and error paths.
func adminPages(s *replay.S) {
	admin := s.User(isuAdminPAdmin)
	moderator := s.User(isuAdminPModerator)
	anna, boris, vera, gleb := s.User(isuAdminPAnna), s.User(isuAdminPBoris), s.User(isuAdminPVera), s.User(isuAdminPGleb)
	boris.Groups = []replay.Group{adminGroup("M3201", 3, 900002, "ФИТИП"), adminGroup("M3101", 1, 900002, "ФИТИП")}
	vera.Groups = []replay.Group{adminGroup("K3240", 4, 900003, "ФПИиКТ")}
	gleb.Groups = nil
	for _, u := range []*replay.Actor{admin, moderator, anna, boris, vera, gleb} {
		u.Enroll()
	}
	admin.GrantRole("ADMIN")
	a := admin.Bearer()

	s.Step("moderator granted", replay.Req{Method: "PUT", Path: fmt.Sprintf("/api/admin/users/%d/roles/MODERATOR", isuAdminPModerator),
		Auth: a, Want: 200})

	// Devices and client headers.
	s.Step("anna registers a device", replay.Req{Method: "POST", Path: "/api/device/register-device", Auth: anna.Bearer(),
		Header: adminXClient("2.3.9", adminPInstallTwo), Want: 200,
		JSON: map[string]any{"deviceName": "Pixel 8", "fcmToken": "replay-fcm-320603", "appVersion": "2.3.9", "platform": "ANDROID"}})
	s.Step("anna's request with the client header", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: anna.Bearer(),
		Header: adminXClient("2.3.9", adminPInstallTwo), Want: 200})
	s.Step("admin registers a device of an old app", replay.Req{Method: "POST", Path: "/api/device/register-device", Auth: a,
		Want: 200, JSON: map[string]any{"deviceName": "Redmi Note", "fcmToken": "replay-fcm-320601", "appVersion": "2.2.0"}})
	s.Step("admin's request with the client header", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: a,
		Header: adminXClient("2.3.8", adminPInstallOne), Want: 200})
	s.Step("boris registers an iOS device", replay.Req{Method: "POST", Path: "/api/device/register-device", Auth: boris.Bearer(),
		Want: 200, JSON: map[string]any{"deviceName": "iPhone", "fcmToken": "replay-fcm-320604", "platform": "IOS"}})

	// Friends: accepted and pending.
	s.Step("anna asks boris", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/request", isuAdminPBoris), Auth: anna.Bearer(), Want: 200})
	s.Step("boris accepts", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/accept", isuAdminPAnna), Auth: boris.Bearer(), Want: 200})
	s.Step("vera asks anna", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/request", isuAdminPAnna), Auth: vera.Bearer(), Want: 200})
	s.Step("gleb asks boris", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/request", isuAdminPBoris), Auth: gleb.Bearer(), Want: 200})
	s.Step("vera's privacy", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: vera.Bearer(), Want: 200,
		JSON: map[string]any{"scheduleVisibility": "NOBODY", "sportVisibility": "ALL", "friendsVisibility": "FRIENDS"}})

	// Connections: the admin's web, an agent of anna.
	web := admin.ConnectWeb("admweb")
	anna.ConnectAgent("admagent", nil)

	// Schedule with a teacher, a link that waits for a moderator.
	s.Step("anna's schedule", replay.Req{Method: "POST", Path: "/api/schedule/lessons/sync", Auth: anna.Bearer(), Want: 200,
		JSON: map[string]any{"from": adminToday(), "to": adminToday(), "lessons": []any{
			adminLesson(92061001, adminPSubject, adminPFlow, "Математический анализ", 320628, adminToday())}}})
	s.Step("anna's public link", replay.Req{Method: "PUT", Path: "/api/links/0f6a3c8e-2d1b-4e5f-8a7b-320603000001", Auth: anna.Bearer(),
		Want: 200, JSON: map[string]any{"subjectId": adminPSubject, "subjectName": "Математический анализ", "periodKey": "2026-1",
			"category": "MATERIALS", "url": "https://example.invalid/matan", "title": "Конспекты", "visibility": "ALL"}})
	s.Step("boris's private link", replay.Req{Method: "PUT", Path: "/api/links/0f6a3c8e-2d1b-4e5f-8a7b-320604000001", Auth: boris.Bearer(),
		Want: 200, JSON: map[string]any{"subjectId": adminPSubject, "subjectName": "Математический анализ", "periodKey": "2026-1",
			"category": "CHAT", "url": "https://example.invalid/chat", "visibility": "PRIVATE"}})

	// Sport: a catalog, queue and auto-sign entries, a section subscription.
	adminSportCatalog(s, adminPSportBase, isuAdminPCoach, "Плавание (replay)")
	s.Step("anna joins the queue", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/create", Auth: anna.Bearer(),
		JSON: map[string]any{"lessonId": adminPSportBase + 1, "forceSign": false}, Want: 200})
	s.Step("boris joins the queue", replay.Req{Method: "POST", Path: "/api/sport/free-sign/entry/create", Auth: boris.Bearer(),
		JSON: map[string]any{"lessonId": adminPSportBase + 1, "forceSign": true}, Want: 200})
	s.Step("vera auto-signs", replay.Req{Method: "POST", Path: "/api/sport/auto-sign/entry/create", Auth: vera.Bearer(),
		JSON: map[string]any{"prototypeLessonId": adminPSportBase + 1}})
	s.Step("gleb subscribes to the section", replay.Req{Method: "POST", Path: "/api/sport/sections/create", Auth: gleb.Bearer(),
		JSON: map[string]any{"lessonId": adminPSportBase + 1}})

	// Reviews of the coach: premoderated, so each opens a case.
	for _, u := range []*replay.Actor{anna, boris, vera} {
		s.Step(fmt.Sprintf("%d reviews the coach", u.ISU), replay.Req{Method: "PUT", Path: fmt.Sprintf("/api/teachers/%d/reviews/mine", isuAdminPCoach),
			Auth: u.Bearer(), Want: 200, JSON: map[string]any{"anonymous": u == vera, "flowIds": []int{},
				"subjectTitle": "Физическая культура", "text": fmt.Sprintf("Тренер объясняет технику подробно и терпеливо, отзыв %d.", u.ISU)}})
	}

	// Pages.
	s.Step("dashboard", replay.Req{Method: "GET", Path: "/api/admin/dashboard", Auth: a, Want: 200})
	s.Step("dashboard with the web cookie", replay.Req{Method: "GET", Path: "/api/admin/dashboard", Auth: web, Want: 200})
	s.Step("friends graph", replay.Req{Method: "GET", Path: "/api/admin/friends/graph", Auth: a, Want: 200})

	users := []struct{ name, query string }{
		{"users", ""},
		{"users, page 1 of 2", "?page=1&size=2"},
		{"users, last page", "?page=3&size=2"},
		{"users, past the end", "?page=50&size=2"},
		{"users by ISU prefix", "?query=32060"},
		{"users by name", "?query=%D1%82%D0%B5%D1%81%D1%82%D0%BE%D0%B2320604"},
		{"users by group", "?query=m32"},
		{"users by a literal percent", "?query=%25"},
		{"users by a literal underscore", "?query=_"},
		{"users with an empty query", "?query="},
		{"users with a blank query", "?query=%20%20"},
		{"admins", "?role=ADMIN"},
		{"moderators", "?role=MODERATOR"},
		{"restricted", "?restricted=true"},
		{"not restricted", "?restricted=false&size=100"},
		{"restricted as yes", "?restricted=yes"},
		{"restricted, empty", "?restricted="},
		{"moderators by query", "?role=MODERATOR&query=320602"},
	}
	for _, q := range users {
		s.Step(q.name, replay.Req{Method: "GET", Path: "/api/admin/users" + q.query, Auth: a, Want: 200})
	}
	for _, q := range []struct{ name, query string }{
		{"users, unknown role", "?role=OWNER"},
		{"users, role in lower case", "?role=admin"},
		{"users, restricted maybe", "?restricted=maybe"},
		{"users, size 0", "?size=0"},
		{"users, size 101", "?size=101"},
		{"users, negative page", "?page=-1"},
		{"users, page not a number", "?page=x"},
		{"users, size a fraction", "?size=1.5"},
		{"users, a query of 101", "?query=" + strings.Repeat("a", 101)},
		{"users, page beyond int", "?page=3000000000"},
	} {
		s.Step(q.name, replay.Req{Method: "GET", Path: "/api/admin/users" + q.query, Auth: a})
	}
	s.Step("users, a query of 100", replay.Req{Method: "GET", Path: "/api/admin/users?query=" + strings.Repeat("a", 100), Auth: a, Want: 200})

	for _, u := range []*replay.Actor{admin, moderator, anna, boris, vera, gleb} {
		s.Step(fmt.Sprintf("card of %d", u.ISU), replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/users/%d", u.ISU), Auth: a, Want: 200})
	}
	s.Step("card of nobody", replay.Req{Method: "GET", Path: "/api/admin/users/999997", Auth: a, Want: 404})
	s.Step("card of ISU 0", replay.Req{Method: "GET", Path: "/api/admin/users/0", Auth: a})
	s.Step("card of a word", replay.Req{Method: "GET", Path: "/api/admin/users/anna", Auth: a})
	s.Step("card of a huge ISU", replay.Req{Method: "GET", Path: "/api/admin/users/99999999999", Auth: a})

	s.Step("connection clients", replay.Req{Method: "GET", Path: "/api/admin/connection-clients", Auth: a, Want: 200})
	s.Step("system sport", replay.Req{Method: "GET", Path: "/api/admin/system/sport", Auth: a, Want: 200})
	s.Step("sport settings", replay.Req{Method: "GET", Path: "/api/admin/system/sport/settings", Auth: a, Want: 200})
	s.Step("app version", replay.Req{Method: "GET", Path: "/api/admin/system/app-version", Auth: a, Want: 200})
	s.Step("app version ANDROID", replay.Req{Method: "GET", Path: "/api/admin/system/app-version?platform=ANDROID", Auth: a, Want: 200})
	s.Step("app version IOS", replay.Req{Method: "GET", Path: "/api/admin/system/app-version?platform=IOS", Auth: a, Want: 200})
	s.Step("app version, unknown platform", replay.Req{Method: "GET", Path: "/api/admin/system/app-version?platform=WEB", Auth: a, Want: 400})
	s.Step("app version, lower case", replay.Req{Method: "GET", Path: "/api/admin/system/app-version?platform=ios", Auth: a})
	s.Step("app version, empty platform", replay.Req{Method: "GET", Path: "/api/admin/system/app-version?platform=", Auth: a})
	s.Step("client versions", replay.Req{Method: "GET", Path: "/api/admin/system/client-versions", Auth: a, Want: 200})
	s.Step("clients", replay.Req{Method: "GET", Path: "/api/admin/system/clients", Auth: a, Want: 200})
	s.Step("sheet rules", replay.Req{Method: "GET", Path: "/api/admin/system/sheet-rules", Auth: a, Want: 200})
	s.Step("credentials", replay.Req{Method: "GET", Path: "/api/admin/system/credentials", Auth: a, Want: 200})
	s.Step("reviews sync", replay.Req{Method: "GET", Path: "/api/admin/reviews/sync", Auth: a, Want: 200})
	s.Step("review verification", replay.Req{Method: "GET", Path: "/api/admin/reviews/verification", Auth: a, Want: 200})
	s.Step("ai summaries", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries", Auth: a, Want: 200})
	s.Step("summary teachers", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers", Auth: a, Want: 200})
	for _, st := range []string{"READY", "PENDING", "FAILED", "HIDDEN"} {
		s.Step("summary teachers "+st, replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers?status=" + st, Auth: a, Want: 200})
	}
	s.Step("summary teachers, unknown status", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers?status=GONE", Auth: a, Want: 400})
	s.Step("summary teachers, size 101", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers?size=101", Auth: a, Want: 400})

	// Moderation over the cases the state opened.
	s.Step("open cases", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases", Auth: a, Want: 200}).
		Capture("case0", "data.items.0.id")
	s.Step("open cases as the moderator", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=OPEN&size=2", Auth: moderator.Bearer(), Want: 200})
	s.Step("open submission cases", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=OPEN&reason=SUBMISSION", Auth: a, Want: 200})
	s.Step("open report cases", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?reason=REPORTS", Auth: a, Want: 200})
	s.Step("resolved cases", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=RESOLVED", Auth: a, Want: 200})
	s.Step("withdrawn cases", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=WITHDRAWN", Auth: a, Want: 200})
	s.Step("cases, unknown status", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=CLOSED", Auth: a, Want: 400})
	s.Step("cases, unknown reason", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?reason=OTHER", Auth: a, Want: 400})
	s.Step("cases, page -1", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?page=-1", Auth: a, Want: 400})
	s.Step("a case", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/{{case0}}", Auth: a, Want: 200})
	s.Step("an unknown case", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/00000000-0000-4000-8000-000000000000", Auth: a, Want: 404})
	s.Step("a case that is no uuid", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/42", Auth: a})
	s.Step("restrictions", replay.Req{Method: "GET", Path: "/api/admin/moderation/restrictions", Auth: a, Want: 200})
	s.Step("restrictions, all states", replay.Req{Method: "GET", Path: "/api/admin/moderation/restrictions?active=false", Auth: a, Want: 200})
	s.Step("restrictions of a user", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/moderation/restrictions?isu=%d", isuAdminPAnna), Auth: a, Want: 200})
	s.Step("restrictions by q", replay.Req{Method: "GET", Path: "/api/admin/moderation/restrictions?q=3206", Auth: a, Want: 200})
	s.Step("restrictions, q of 101", replay.Req{Method: "GET", Path: "/api/admin/moderation/restrictions?q=" + strings.Repeat("b", 101), Auth: a, Want: 400})
	s.Step("restrictions, active maybe", replay.Req{Method: "GET", Path: "/api/admin/moderation/restrictions?active=maybe", Auth: a, Want: 400})
	s.Step("restrictions, isu a word", replay.Req{Method: "GET", Path: "/api/admin/moderation/restrictions?isu=x", Auth: a, Want: 400})
	s.Step("moderation settings", replay.Req{Method: "GET", Path: "/api/admin/moderation/settings", Auth: a, Want: 200})
	s.Step("moderation settings, legacy", replay.Req{Method: "GET", Path: "/api/moderation/settings", Auth: moderator.Bearer(), Want: 200})
	s.Step("moderation settings as the moderator", replay.Req{Method: "GET", Path: "/api/admin/moderation/settings", Auth: moderator.Bearer(), Want: 403})

	s.Step("audit", replay.Req{Method: "GET", Path: "/api/admin/audit", Auth: a, Want: 200})
}
