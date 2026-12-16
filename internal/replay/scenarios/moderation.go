package scenarios

import (
	"fmt"
	"net/url"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Moderation of teacher reviews (docs/ops/moderation.md, docs/contracts/admin.md#moderation): the role checks of
// every moderation route, the life of a case (decisions, the revert window, notices to the author), restrictions and
// what a restricted user gets on each write route, and the policy settings.
//
// Made-up ISU numbers of this file: 320570-320589.
const (
	isuModAdmin      = 320570
	isuModModerator  = 320571
	isuModUser       = 320572
	isuModWeb        = 320573 // a moderator who signs in on the web and loses the role
	isuModSetTeacher = 320574

	isuModLifeAdmin = 320575
	isuModLifeMod   = 320576
	isuModAuthor    = 320577
	isuModReporter  = 320578
	isuModOtherMod  = 320579
	isuModTeacher1  = 320580
	isuModTeacher2  = 320581
	isuModTeacher3  = 320582

	isuModRestrAdmin = 320583
	isuModRestricted = 320584
	isuModRestrOther = 320585
	isuModRestrT     = 320586

	isuModSetAdmin = 320587
	isuModSetMod   = 320588
	isuModSetUser  = 320589
)

func init() {
	replay.Register(
		replay.Scenario{Name: "moderation/roles", Run: modRoles},
		replay.Scenario{Name: "moderation/case-life", Run: modCaseLife},
		replay.Scenario{Name: "moderation/restrictions", Run: modRestrictions},
		replay.Scenario{Name: "moderation/settings", Run: modSettings},
	)
}

// modPolicy is a ModerationPolicy.
func modPolicy(pre bool, reports, votes, submissions, reportsPerDay int) map[string]any {
	return map[string]any{"premoderation": pre, "reportThreshold": reports, "voteThreshold": votes,
		"dailySubmissionLimit": submissions, "dailyReportLimit": reportsPerDay}
}

// modDefaults are the stored defaults of both types.
func modDefaults() map[string]any {
	return map[string]any{"policies": map[string]any{
		"SUBJECT_RESOURCE": modPolicy(true, 3, -3, 20, 10),
		"TEACHER_REVIEW":   modPolicy(true, 3, -3, 20, 10),
	}}
}

// modReadRoutes are the moderation reads and the admin reads of this area; {{isu}} is a user to list restrictions of.
var modReadRoutes = []struct{ path, op string }{
	{"/api/moderation/cases", ""},
	{"/api/moderation/cases?status=RESOLVED", ""},
	{"/api/moderation/settings", ""},
	{"/api/moderation/restrictions?isu=%d", ""},
	{"/api/admin/moderation/cases", ""},
	{"/api/admin/moderation/cases/00000000-0000-4000-8000-000000320570", "GET /api/admin/moderation/cases/{id}"},
	{"/api/admin/moderation/restrictions", ""},
	{"/api/admin/moderation/settings", ""},
	{"/api/admin/reviews/sync", ""},
	{"/api/admin/reviews/verification", ""},
	{"/api/admin/reviews/summaries", ""},
	{"/api/admin/reviews/summaries/teachers", ""},
	{"/api/admin/stats/moderation", ""},
}

// modWriteRoutes are the writes with a body that a role check refuses before reading anything.
var modWriteRoutes = []struct {
	method, path, op string
	body             any
}{
	{"POST", "/api/moderation/cases/00000000-0000-4000-8000-000000320570/decisions", "POST /api/moderation/cases/{id}/decisions",
		map[string]any{"action": "APPROVE"}},
	{"POST", "/api/moderation/restrictions/00000000-0000-4000-8000-000000320570/revoke", "POST /api/moderation/restrictions/{id}/revoke", nil},
	{"PUT", "/api/moderation/settings", "", modDefaults()},
	{"POST", "/api/admin/moderation/cases/00000000-0000-4000-8000-000000320570/decisions", "POST /api/admin/moderation/cases/{id}/decisions",
		map[string]any{"action": "APPROVE"}},
	{"POST", "/api/admin/moderation/cases/00000000-0000-4000-8000-000000320570/decisions/00000000-0000-4000-8000-000000320571/revert",
		"POST /api/admin/moderation/cases/{id}/decisions/{decisionId}/revert", nil},
	{"POST", "/api/admin/moderation/restrictions/00000000-0000-4000-8000-000000320570/revoke", "POST /api/admin/moderation/restrictions/{id}/revoke", nil},
	{"PUT", "/api/admin/moderation/settings", "", modDefaults()},
	{"POST", "/api/admin/reviews/sync", "", nil},
	{"POST", "/api/admin/reviews/summaries/run", "", nil},
	{"PUT", "/api/admin/reviews/summaries/320580/hidden", "PUT /api/admin/reviews/summaries/{isu}/hidden", map[string]any{"hidden": true}},
	{"POST", "/api/admin/reviews/summaries/320580/regenerate", "POST /api/admin/reviews/summaries/{isu}/regenerate", nil},
}

// modMatrix sends every moderation route with one credential.
func modMatrix(s *replay.S, who string, auth replay.Auth, isu int) {
	for _, r := range modReadRoutes {
		path := r.path
		if path == "/api/moderation/restrictions?isu=%d" {
			path = fmt.Sprintf(path, isu)
		}
		s.Step(who+": GET "+path, replay.Req{Method: "GET", Path: path, Op: r.op, Auth: auth})
	}
	for _, r := range modWriteRoutes {
		s.Step(who+": "+r.method+" "+r.path, replay.Req{Method: r.method, Path: r.path, Op: r.op, Auth: auth, JSON: r.body})
	}
}

func modRoles(s *replay.S) {
	admin := revAdmin(s, isuModAdmin)
	mod := revModerator(s, admin, isuModModerator)
	user := s.User(isuModUser)
	user.Enroll()
	for _, a := range []*replay.Actor{admin, mod, user} {
		s.Step(fmt.Sprintf("roles of %d", a.ISU), replay.Req{Method: "GET", Path: "/api/users/me/roles", Auth: a.Bearer(), Want: 200})
	}
	modMatrix(s, "anonymous", replay.Anonymous, isuModUser)
	modMatrix(s, "user", user.Bearer(), isuModUser)
	modMatrix(s, "moderator", mod.Bearer(), isuModUser)
	s.Step("admin: the settings", replay.Req{Method: "GET", Path: "/api/admin/moderation/settings", Auth: admin.Bearer(), Want: 200})
	s.Step("admin: an unknown case", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/00000000-0000-4000-8000-000000320570",
		Op: "GET /api/admin/moderation/cases/{id}", Auth: admin.Bearer(), Want: 404})
	s.Step("admin: a case id that is no UUID", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/abc",
		Op: "GET /api/admin/moderation/cases/{id}", Auth: admin.Bearer(), Want: 400})
	s.Step("admin: a decision on an unknown case", replay.Req{Method: "POST", Path: "/api/moderation/cases/00000000-0000-4000-8000-000000320570/decisions",
		Op: "POST /api/moderation/cases/{id}/decisions", Auth: admin.Bearer(), JSON: map[string]any{"action": "APPROVE"}, Want: 404})
	s.Step("admin: revoke an unknown restriction", replay.Req{Method: "POST", Path: "/api/moderation/restrictions/00000000-0000-4000-8000-000000320570/revoke",
		Op: "POST /api/moderation/restrictions/{id}/revoke", Auth: admin.Bearer()})
	s.Step("admin: restrictions without isu", replay.Req{Method: "GET", Path: "/api/moderation/restrictions", Auth: admin.Bearer()})
	s.Step("admin: restrictions of an empty isu", replay.Req{Method: "GET", Path: "/api/moderation/restrictions?isu=", Auth: admin.Bearer()})
	s.Step("admin: restrictions of nobody", replay.Req{Method: "GET", Path: "/api/moderation/restrictions?isu=999997", Auth: admin.Bearer()})
	s.Step("admin: cases of an unknown status", replay.Req{Method: "GET", Path: "/api/moderation/cases?status=CLOSED", Auth: admin.Bearer(), Want: 400})
	s.Step("admin: admin cases of an unknown reason", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?reason=OTHER", Auth: admin.Bearer(), Want: 400})
	s.Step("admin: admin cases, size 0", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?size=0", Auth: admin.Bearer(), Want: 400})
	s.Step("admin: admin cases, size 101", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?size=101", Auth: admin.Bearer(), Want: 400})
	s.Step("admin: admin cases, page -1", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?page=-1", Auth: admin.Bearer(), Want: 400})
	s.Step("admin: restrictions, q of 101", replay.Req{Method: "GET", Path: "/api/admin/moderation/restrictions?q=" + url.QueryEscape(revLong(101)), Auth: admin.Bearer(), Want: 400})
	s.Step("admin: moderation stats", replay.Req{Method: "GET", Path: "/api/admin/stats/moderation", Auth: admin.Bearer(), Want: 200})
	s.Step("admin: moderation stats of a period", replay.Req{Method: "GET", Path: "/api/admin/stats/moderation?from=2026-11-01&to=2026-11-30", Auth: admin.Bearer(), Want: 200})
	s.Step("admin: moderation stats, from after to", replay.Req{Method: "GET", Path: "/api/admin/stats/moderation?from=2026-12-31&to=2026-12-01", Auth: admin.Bearer()})

	// A moderator signed in on the web keeps the cookie after an admin takes the role away.
	web := revModerator(s, admin, isuModWeb)
	cookie := web.ConnectWeb("web")
	s.Step("the cookie reads the queue", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases", Auth: cookie, Want: 200})
	s.Step("a decision without X-Web-Request", replay.Req{Method: "POST", Path: "/api/admin/moderation/cases/00000000-0000-4000-8000-000000320570/decisions",
		Op: "POST /api/admin/moderation/cases/{id}/decisions", Auth: cookie, JSON: map[string]any{"action": "APPROVE"}, Want: 403})
	s.Step("a decision with X-Web-Request", replay.Req{Method: "POST", Path: "/api/admin/moderation/cases/00000000-0000-4000-8000-000000320570/decisions",
		Op: "POST /api/admin/moderation/cases/{id}/decisions", Auth: cookie.WithHeader("X-Web-Request", "1"), JSON: map[string]any{"action": "APPROVE"}, Want: 404})
	s.Step("the legacy queue with the cookie", replay.Req{Method: "GET", Path: "/api/moderation/cases", Auth: cookie})
	s.Step("the admin takes the role", replay.Req{Method: "DELETE", Path: fmt.Sprintf("/api/admin/users/%d/roles/MODERATOR", isuModWeb), Auth: admin.Bearer(), Want: 200})
	s.Step("the stale cookie on the queue", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases", Auth: cookie, Want: 403})
	s.Step("the stale cookie on the legacy queue", replay.Req{Method: "GET", Path: "/api/moderation/cases", Auth: cookie})
	s.Step("the stale cookie on restrictions", replay.Req{Method: "GET", Path: "/api/admin/moderation/restrictions", Auth: cookie, Want: 403})
	s.Step("roles through the cookie", replay.Req{Method: "GET", Path: "/api/users/me/roles", Auth: cookie})
	s.Step("sign out", replay.Req{Method: "DELETE", Path: "/api/client/self", Auth: cookie.WithHeader("X-Web-Request", "1"), Want: 200})
	s.Step("the signed-out cookie on the queue", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases", Auth: cookie, Want: 401})
}

// modAgo moves the decisions on the author's reviews, their revisions and notices back by d, as if the revert
// window had passed. Each row gets the same instant on both sides (a second apart, in their order), so the answers
// still compare and keep their order.
func modAgo(s *replay.S, author int, d time.Duration) {
	at := time.Now().Add(-d).UTC().Truncate(time.Second)
	s.SQL(`UPDATE moderation_decisions m SET created_at = $2::timestamptz + x.n * interval '1 second'
		FROM (SELECT d.id, row_number() OVER (ORDER BY d.created_at, d.id) AS n FROM moderation_decisions d
			JOIN moderation_cases c ON c.id = d.case_id JOIN teacher_review_revisions r ON r.id = c.target_id
			JOIN teacher_reviews t ON t.id = r.review_id JOIN users u ON u.id = t.author_id WHERE u.isu = $1) x
		WHERE m.id = x.id`, author, at)
	s.SQL(`UPDATE teacher_review_revisions v SET decided_at = $2::timestamptz + x.n * interval '1 second'
		FROM (SELECT r.id, row_number() OVER (ORDER BY r.decided_at, r.id) AS n FROM teacher_review_revisions r
			JOIN teacher_reviews t ON t.id = r.review_id JOIN users u ON u.id = t.author_id
			WHERE u.isu = $1 AND r.decided_at IS NOT NULL) x
		WHERE v.id = x.id`, author, at)
	s.SQL(`UPDATE moderation_notices m SET decided_at = $2::timestamptz + x.n * interval '1 second',
			due_at = $2::timestamptz + x.n * interval '1 second' + interval '10 minutes'
		FROM (SELECT n.decision_id, row_number() OVER (ORDER BY n.decided_at, n.decision_id) AS n FROM moderation_notices n
			JOIN users u ON u.id = n.recipient_id WHERE u.isu = $1) x
		WHERE m.decision_id = x.decision_id`, author, at)
}

func modCaseLife(s *replay.S) {
	admin := revAdmin(s, isuModLifeAdmin)
	mod := revModerator(s, admin, isuModLifeMod)
	other := revModerator(s, admin, isuModOtherMod)
	author, reporter := s.User(isuModAuthor), s.User(isuModReporter)
	author.Enroll()
	reporter.Enroll()
	mb, ab := mod.Bearer(), admin.Bearer()
	revSeedCopy(s, "5f1d0a52-3205-4a16-8000-000000320580", 9320580, isuModTeacher1, "Химия", "до 2023", nil, 2023,
		"Копия, по которой staff видят имя преподавателя в очереди и в уведомлениях.", false)

	t1, t2, t3 := revText("ведёт химию"), revText("ведёт биологию"), revText("ведёт геологию")
	s.Step("write the first", replay.Req{Method: "PUT", Path: revPath(isuModTeacher1, "/mine"), Auth: author.Bearer(), Want: 200,
		JSON: revSave("Химия", t1, false)}).Capture("r1", "data.mine.id")
	s.Step("write the second", replay.Req{Method: "PUT", Path: revPath(isuModTeacher2, "/mine"), Auth: author.Bearer(), Want: 200,
		JSON: revSave(nil, t2, true)})
	s.Step("write the third", replay.Req{Method: "PUT", Path: revPath(isuModTeacher3, "/mine"), Auth: author.Bearer(), Want: 200,
		JSON: revSave(nil, t3, true)})
	s.Step("the admin queue", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases", Auth: mb, Want: 200})
	s.Step("the admin queue of submissions, page size 1", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?reason=SUBMISSION&size=1&page=1", Auth: mb, Want: 200})
	revCase(s, "the first case", mb, t1, "c1")
	revCase(s, "the second case", mb, t2, "c2")
	revCase(s, "the third case", mb, t3, "c3")

	res := revDecide(s, "approve the first", mb, "c1", map[string]any{"action": "APPROVE", "note": "Ок"}, 200)
	res.Capture("d1", "data.decisions.0.id")
	s.Step("the case for another moderator: no revertibleUntil", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/{{c1}}",
		Op: "GET /api/admin/moderation/cases/{id}", Auth: other.Bearer(), Want: 200})
	revert := func(name, caseVar, decisionVar string, who replay.Auth, want int) *replay.Result {
		return s.Step(name, replay.Req{Method: "POST", Path: "/api/admin/moderation/cases/{{" + caseVar + "}}/decisions/{{" + decisionVar + "}}/revert",
			Op: "POST /api/admin/moderation/cases/{id}/decisions/{decisionId}/revert", Auth: who, Want: want})
	}
	revert("another moderator reverts", "c1", "d1", other.Bearer(), 403)
	revert("a decision of another case", "c2", "d1", mb, 404)
	revert("the moderator reverts their approval", "c1", "d1", mb, 200)
	s.Step("the review is pending again", replay.Req{Method: "GET", Path: revPath(isuModTeacher1, ""), Auth: author.Bearer(), Want: 200})
	revert("revert it again", "c1", "d1", mb, 409)
	res = revDecide(s, "reject instead", mb, "c1", map[string]any{"action": "REJECT", "note": "Уберите оценку внешности"}, 200)
	res.Capture("d1b", "data.decisions.1.id")
	revert("the reverted decision is not the latest", "c1", "d1", ab, 409)
	revert("the admin reverts the moderator's rejection", "c1", "d1b", ab, 200)
	revDecide(s, "approve after all", mb, "c1", map[string]any{"action": "APPROVE"}, 200).Capture("d1c", "data.decisions.2.id")
	s.Step("published for others", replay.Req{Method: "GET", Path: revPath(isuModTeacher1, ""), Auth: reporter.Bearer(), Want: 200})

	revDecide(s, "a decision on a resolved case", mb, "c1", map[string]any{"action": "REJECT"}, 409)
	revDecide(s, "hide the published review", mb, "c1", map[string]any{"action": "HIDE", "note": "Скрыто до выяснения"}, 0)
	s.Step("the author sees it hidden", replay.Req{Method: "GET", Path: revPath(isuModTeacher1, ""), Auth: author.Bearer(), Want: 200})
	s.Step("others do not", replay.Req{Method: "GET", Path: revPath(isuModTeacher1, ""), Auth: reporter.Bearer(), Want: 200})
	revDecide(s, "restore it", mb, "c1", map[string]any{"action": "RESTORE"}, 0)
	revDecide(s, "an unknown action", mb, "c2", map[string]any{"action": "PUBLISH"}, 400)
	revDecide(s, "no action", mb, "c2", map[string]any{"note": "?"}, 400)
	revDecide(s, "a note of 501 characters", mb, "c2", map[string]any{"action": "REJECT", "note": revLong(501)}, 400)
	revDecide(s, "restrict without a restriction", mb, "c2", map[string]any{"action": "RESTRICT_USER"}, 400)
	revDecide(s, "restrict for 0 days", mb, "c2", map[string]any{"action": "RESTRICT_USER", "restriction": map[string]any{"capability": "VOTE", "days": 0}}, 400)
	revDecide(s, "a flow on a review", mb, "c2", map[string]any{"action": "APPROVE", "flowId": 3205901}, 0)
	revDecide(s, "reject the second", mb, "c2", map[string]any{"action": "REJECT", "note": "Слишком коротко по делу"}, 200)
	revDecide(s, "approve the third", other.Bearer(), "c3", map[string]any{"action": "APPROVE"}, 200).Capture("d3", "data.decisions.0.id")

	s.Step("no notices inside the undo window", replay.Req{Method: "GET", Path: "/api/users/me/moderation-notices", Auth: author.Bearer(), Want: 200})
	// The window of these decisions has passed: they cannot be undone, and the notices are due.
	modAgo(s, isuModAuthor, 11*time.Minute)
	revert("the window has passed", "c3", "d3", other.Bearer(), 409)
	s.Step("the notices", replay.Req{Method: "GET", Path: "/api/users/me/moderation-notices", Auth: author.Bearer(), Want: 200})
	s.Step("the reporter has none", replay.Req{Method: "GET", Path: "/api/users/me/moderation-notices", Auth: reporter.Bearer(), Want: 200})
	s.Step("the resolved queue", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=RESOLVED", Auth: ab, Want: 200})

	// An edit after a decision refuses its revert; the edit opens a new case.
	t2b := revText("ведёт биологию, исправленный отзыв")
	s.Step("the author edits the rejected review", replay.Req{Method: "PUT", Path: revPath(isuModTeacher2, "/mine"), Auth: author.Bearer(), Want: 200,
		JSON: revSave(nil, t2b, true)})
	revCase(s, "the new case", mb, t2b, "c2b")
	res = revDecide(s, "approve the edit", mb, "c2b", map[string]any{"action": "APPROVE"}, 200)
	res.Capture("d2b", "data.decisions.0.id")
	s.Step("the author edits again", replay.Req{Method: "PUT", Path: revPath(isuModTeacher2, "/mine"), Auth: author.Bearer(), Want: 200,
		JSON: revSave("Биология", t2b, true)})
	revert("an edit since the decision", "c2b", "d2b", mb, 409)
	s.Step("the author deletes the third review", replay.Req{Method: "DELETE", Path: revPath(isuModTeacher3, "/mine"), Auth: author.Bearer(), Want: 200})
	s.Step("notices of a deleted review are left out", replay.Req{Method: "GET", Path: "/api/users/me/moderation-notices", Auth: author.Bearer(), Want: 200})
	s.Step("the withdrawn queue", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=WITHDRAWN", Auth: ab, Want: 200})

	// HIDE_ALL_BY_USER hides the published reviews, rejects the pending ones and withdraws their cases; its own case
	// stays open.
	revCase(s, "the case of the second edit", mb, t2b, "c2c")
	revDecide(s, "hide everything of the author", mb, "c2c", map[string]any{"action": "HIDE_ALL_BY_USER", "note": "Серия нарушений"}, 200).
		Capture("dAll", "data.decisions.0.id")
	revert("hide-all cannot be undone", "c2c", "dAll", ab, 409)
	s.Step("the author's reviews", replay.Req{Method: "GET", Path: revPath(isuModTeacher1, ""), Auth: author.Bearer(), Want: 200})
	s.Step("the other's view", replay.Req{Method: "GET", Path: revPath(isuModTeacher1, ""), Auth: reporter.Bearer(), Want: 200})
	revDecide(s, "close the case", mb, "c2c", map[string]any{"action": "REJECT", "note": "Закрыто"}, 0)
	s.Step("the moderation stats", replay.Req{Method: "GET", Path: "/api/admin/stats/moderation", Auth: ab, Want: 200})
	s.Step("the closed queue", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=RESOLVED", Auth: ab, Want: 200})
}

func modRestrictions(s *replay.S) {
	admin := revAdmin(s, isuModRestrAdmin)
	ab := admin.Bearer()
	user, other := s.User(isuModRestricted), s.User(isuModRestrOther)
	user.Enroll()
	other.Enroll()
	ub := user.Bearer()
	tOther, tUser := revText("ведёт черчение"), revText("ведёт начертательную геометрию")
	s.Step("another author writes", replay.Req{Method: "PUT", Path: revPath(isuModRestrT, "/mine"), Auth: other.Bearer(), Want: 200,
		JSON: revSave(nil, tOther, true)}).Capture("otherRev", "data.mine.id")
	revCase(s, "its case", ab, tOther, "co")
	revDecide(s, "approve it", ab, "co", map[string]any{"action": "APPROVE"}, 200)
	s.Step("the user writes", replay.Req{Method: "PUT", Path: revPath(isuModRestrT, "/mine"), Auth: ub, Want: 200,
		JSON: revSave(nil, tUser, false)})
	revCase(s, "the user's case", ab, tUser, "cu")

	restrict := func(name, capability string, days any, want int) *replay.Result {
		return revDecide(s, name, ab, "cu", map[string]any{"action": "RESTRICT_USER", "note": "Нарушение правил",
			"restriction": map[string]any{"capability": capability, "days": days}}, want)
	}
	writes := func(prefix string) {
		s.Step(prefix+": the page", replay.Req{Method: "GET", Path: revPath(isuModRestrT, ""), Auth: ub, Want: 200})
		s.Step(prefix+": a new text", replay.Req{Method: "PUT", Path: revPath(isuModRestrT, "/mine"), Auth: ub,
			JSON: revSave(nil, tUser+" "+prefix+".", false)})
		s.Step(prefix+": only anonymity", replay.Req{Method: "PUT", Path: revPath(isuModRestrT, "/mine"), Auth: ub,
			JSON: revSave(nil, tUser, true)})
		s.Step(prefix+": a vote", replay.Req{Method: "PUT", Path: "/api/reviews/{{otherRev}}/vote", Op: "PUT /api/reviews/{id}/vote", Auth: ub,
			JSON: map[string]any{"value": 1}})
		s.Step(prefix+": a report", replay.Req{Method: "POST", Path: "/api/reviews/{{otherRev}}/report", Op: "POST /api/reviews/{id}/report", Auth: ub,
			JSON: map[string]any{"reason": "SPAM"}})
		s.Step(prefix+": a public link", replay.Req{Method: "PUT", Path: "/api/links/5f1d0a52-3205-4a16-8000-000000320584", Op: "PUT /api/links/{id}", Auth: ub,
			JSON: map[string]any{"subjectId": 3205841, "subjectName": "Черчение", "periodKey": "2026-1", "category": "OTHER",
				"url": "https://example.invalid/notes", "title": "Конспект", "visibility": "ALL"}})
		s.Step(prefix+": restrictions", replay.Req{Method: "GET", Path: "/api/users/me/restrictions", Auth: ub, Want: 200})
	}
	writes("before")
	revCase(s, "the user's case after the edits", ab, tUser, "cu")
	restrict("restrict writing reviews for 7 days", "WRITE_REVIEWS", 7, 200).Capture("rw", "data.decisions.0.id")
	writes("write restricted")
	restrict("restrict votes for good", "VOTE", nil, 200)
	restrict("restrict reports for 1 day", "REPORT", 1, 200)
	writes("three restrictions")
	restrict("restrict an admin", "ALL", 3, 0)
	res := s.Step("the user's restrictions", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/moderation/restrictions?isu=%d", isuModRestricted), Auth: ab, Want: 200})
	revPick(s, res, "data", "capability", "VOTE", "id", "rVote")
	revPick(s, res, "data", "capability", "WRITE_REVIEWS", "id", "rWrite")
	s.Step("the admin list", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/moderation/restrictions?isu=%d", isuModRestricted), Auth: ab, Want: 200})
	s.Step("the admin list by name", replay.Req{Method: "GET", Path: "/api/admin/moderation/restrictions?q=" + url.QueryEscape(fmt.Sprintf("тестов%d", isuModRestricted)), Auth: ab, Want: 200})
	s.Step("the admin list by an ISU prefix", replay.Req{Method: "GET", Path: "/api/admin/moderation/restrictions?q=32058", Auth: ab, Want: 200})
	s.Step("revoke the vote restriction", replay.Req{Method: "POST", Path: "/api/moderation/restrictions/{{rVote}}/revoke",
		Op: "POST /api/moderation/restrictions/{id}/revoke", Auth: ab, Want: 200})
	s.Step("revoke it twice", replay.Req{Method: "POST", Path: "/api/admin/moderation/restrictions/{{rVote}}/revoke",
		Op: "POST /api/admin/moderation/restrictions/{id}/revoke", Auth: ab, Want: 200})
	s.Step("revoke the write restriction in the admin", replay.Req{Method: "POST", Path: "/api/admin/moderation/restrictions/{{rWrite}}/revoke",
		Op: "POST /api/admin/moderation/restrictions/{id}/revoke", Auth: ab, Want: 200})
	writes("one restriction left")
	revCase(s, "the user's case after more edits", ab, tUser, "cu")
	s.Step("the admin list with inactive", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/admin/moderation/restrictions?isu=%d&active=false", isuModRestricted), Auth: ab, Want: 200})
	restrict("restrict everything", "ALL", 2, 200)
	writes("everything restricted")
	s.Step("the restriction decisions are not revertible", replay.Req{Method: "POST", Path: "/api/admin/moderation/cases/{{cu}}/decisions/{{rw}}/revert",
		Op: "POST /api/admin/moderation/cases/{id}/decisions/{decisionId}/revert", Auth: ab, Want: 409})
	revDecide(s, "reject the user's review, closing the case", ab, "cu", map[string]any{"action": "REJECT", "note": "Нарушение"}, 200)
	s.Step("the case with its restrictions", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/{{cu}}",
		Op: "GET /api/admin/moderation/cases/{id}", Auth: ab, Want: 200})
	s.Step("delete is always allowed", replay.Req{Method: "DELETE", Path: revPath(isuModRestrT, "/mine"), Auth: ub, Want: 200})
}

func modSettings(s *replay.S) {
	admin := revAdmin(s, isuModSetAdmin)
	mod := revModerator(s, admin, isuModSetMod)
	user := s.User(isuModSetUser)
	user.Enroll()
	ab := admin.Bearer()
	put := func(name, path string, body any, want int) {
		s.Step(name, replay.Req{Method: "PUT", Path: path, Auth: ab, JSON: body, Want: want})
	}
	s.Step("the moderator reads the settings", replay.Req{Method: "GET", Path: "/api/moderation/settings", Auth: mod.Bearer(), Want: 200})
	s.Step("the admin reads the settings", replay.Req{Method: "GET", Path: "/api/admin/moderation/settings", Auth: ab, Want: 200})
	put("the defaults again", "/api/moderation/settings", modDefaults(), 200)
	bad := func(name string, edit func(review map[string]any)) {
		body := modDefaults()
		edit(body["policies"].(map[string]any)["TEACHER_REVIEW"].(map[string]any))
		put(name, "/api/admin/moderation/settings", body, 0)
	}
	bad("review premoderation off", func(p map[string]any) { p["premoderation"] = false })
	bad("report threshold 0", func(p map[string]any) { p["reportThreshold"] = 0 })
	bad("vote threshold 0", func(p map[string]any) { p["voteThreshold"] = 0 })
	bad("vote threshold 3", func(p map[string]any) { p["voteThreshold"] = 3 })
	bad("submission limit 0", func(p map[string]any) { p["dailySubmissionLimit"] = 0 })
	bad("report limit 10000", func(p map[string]any) { p["dailyReportLimit"] = 10000 })
	bad("a field missing", func(p map[string]any) { delete(p, "dailyReportLimit") })
	bad("a field as a string", func(p map[string]any) { p["reportThreshold"] = "3" })
	put("one type only", "/api/admin/moderation/settings", map[string]any{"policies": map[string]any{
		"TEACHER_REVIEW": modPolicy(true, 3, -3, 20, 10)}}, 0)
	put("an unknown type", "/api/admin/moderation/settings", map[string]any{"policies": map[string]any{
		"SUBJECT_RESOURCE": modPolicy(true, 3, -3, 20, 10), "TEACHER_REVIEW": modPolicy(true, 3, -3, 20, 10),
		"COMMENT": modPolicy(true, 3, -3, 20, 10)}}, 0)
	put("no policies", "/api/admin/moderation/settings", map[string]any{}, 0)

	// One report is enough and one report a day is the limit.
	strict := modDefaults()
	strict["policies"].(map[string]any)["TEACHER_REVIEW"] = modPolicy(true, 1, -1, 2, 1)
	put("strict review policy", "/api/admin/moderation/settings", strict, 200)
	s.Step("the moderator sees it", replay.Req{Method: "GET", Path: "/api/moderation/settings", Auth: mod.Bearer(), Want: 200})
	text := revText("ведёт сопромат")
	s.Step("the moderator writes", replay.Req{Method: "PUT", Path: revPath(isuModSetTeacher, "/mine"), Auth: mod.Bearer(), Want: 200,
		JSON: revSave(nil, text, true)}).Capture("rev", "data.mine.id")
	revCase(s, "the case of the moderator's own review", ab, text, "own")
	revDecide(s, "the moderator decides about their own review", mod.Bearer(), "own", map[string]any{"action": "APPROVE"}, 403)
	revDecide(s, "the moderator restricts themselves", mod.Bearer(), "own", map[string]any{"action": "RESTRICT_USER",
		"restriction": map[string]any{"capability": "VOTE", "days": 1}}, 403)
	revDecide(s, "the admin approves it", ab, "own", map[string]any{"action": "APPROVE"}, 200)
	s.Step("a single report opens a case", replay.Req{Method: "POST", Path: "/api/reviews/{{rev}}/report", Op: "POST /api/reviews/{id}/report",
		Auth: user.Bearer(), JSON: map[string]any{"reason": "OFFENSIVE"}, Want: 200})
	revCase(s, "the REPORTS case", ab, text, "rep")
	revDecide(s, "a moderator cannot restrict a moderator", mod.Bearer(), "rep", map[string]any{"action": "RESTRICT_USER",
		"restriction": map[string]any{"capability": "VOTE", "days": 1}}, 403)
	revDecide(s, "the admin dismisses", ab, "rep", map[string]any{"action": "DISMISS"}, 200)
	s.Step("a second report the same day", replay.Req{Method: "POST", Path: "/api/reviews/{{rev}}/report", Op: "POST /api/reviews/{id}/report",
		Auth: user.Bearer(), JSON: map[string]any{"reason": "SPAM"}, Want: 409})
	s.Step("a downvote reaches -1", replay.Req{Method: "PUT", Path: "/api/reviews/{{rev}}/vote", Op: "PUT /api/reviews/{id}/vote",
		Auth: user.Bearer(), JSON: map[string]any{"value": -1}, Want: 200})
	revCase(s, "the VOTES case", ab, text, "votes")
	revDecide(s, "the admin restricts the moderator", ab, "votes", map[string]any{"action": "RESTRICT_USER",
		"restriction": map[string]any{"capability": "VOTE", "days": 1}}, 200)
	revDecide(s, "the admin keeps it", ab, "votes", map[string]any{"action": "APPROVE"}, 0)
	s.Step("the moderator's second revision", replay.Req{Method: "PUT", Path: revPath(isuModSetTeacher, "/mine"), Auth: mod.Bearer(), Want: 200,
		JSON: revSave(nil, text+" Ещё.", true)})
	s.Step("the moderator's third revision is over the limit", replay.Req{Method: "PUT", Path: revPath(isuModSetTeacher, "/mine"), Auth: mod.Bearer(), Want: 409,
		JSON: revSave(nil, text+" И ещё.", true)})
	adminText := revText("ведёт теоретическую механику")
	s.Step("the admin writes", replay.Req{Method: "PUT", Path: revPath(isuModSetTeacher, "/mine"), Auth: ab, Want: 200,
		JSON: revSave(nil, adminText, true)})
	revCase(s, "the admin's own case", ab, adminText, "adminOwn")
	revDecide(s, "the admin restricts themselves", ab, "adminOwn", map[string]any{"action": "RESTRICT_USER",
		"restriction": map[string]any{"capability": "VOTE", "days": 1}}, 403)
	revDecide(s, "the moderator decides about the admin's review", mod.Bearer(), "adminOwn", map[string]any{"action": "REJECT", "note": "Нет"}, 0)
	revDecide(s, "the admin approves their own review", ab, "adminOwn", map[string]any{"action": "APPROVE"}, 0)
	put("back to the defaults", "/api/admin/moderation/settings", modDefaults(), 200)
	s.Step("the defaults", replay.Req{Method: "GET", Path: "/api/moderation/settings", Auth: ab, Want: 200})
	revCase(s, "the moderator's pending edit", ab, text+" Ещё.", "edit")
	revDecide(s, "reject the edit", ab, "edit", map[string]any{"action": "REJECT"}, 200)
}
