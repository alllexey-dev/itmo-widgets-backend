package scenarios

import (
	"fmt"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Own teacher reviews (docs/contracts/teacher-reviews.md): writing, editing, deleting, anonymity, validation, the
// lists other users see, votes and reports, the Reviews copies, the coach rule, hints and summary levels.
//
// Made-up ISU numbers of this file: 320500-320534.
const (
	isuRevAuthor  = 320501
	isuRevSecond  = 320502
	isuRevViewer  = 320503
	isuRevAdmin   = 320504
	isuRevTeacher = 320505 // a teacher who also has an account
	isuRevPlain   = 320506 // a teacher without an account

	isuRevVoteAuthor  = 320510
	isuRevVoter       = 320511
	isuRevVoter2      = 320512
	isuRevVoter3      = 320513
	isuRevVoteAdmin   = 320514
	isuRevVoteTeacher = 320515 // has an account: votes on reviews about themselves are refused
	isuRevCopyTeacher = 320516

	isuRevOrderViewer  = 320520
	isuRevOrderAuthor  = 320521
	isuRevOrderAdmin   = 320522
	isuRevOrderTeacher = 320523
	isuRevKnownPair    = 320524 // known only through a loaded academic pair
	isuRevKnownOther   = 320525 // in a pair of another flow type only

	isuRevCoachAuthor = 320530
	isuRevCoachAdmin  = 320531
	isuRevCoach       = 320532
	isuRevCoachLater  = 320533 // reaches the sport catalog after the review was written
)

func init() {
	replay.Register(
		replay.Scenario{Name: "reviews/own-review", Run: revOwnReview},
		replay.Scenario{Name: "reviews/validation", Run: revValidation},
		replay.Scenario{Name: "reviews/votes-and-reports", Run: revVotesReports},
		replay.Scenario{Name: "reviews/copies-order-and-hints", Run: revCopiesOrder},
		replay.Scenario{Name: "reviews/coach", Run: revCoach},
	)
}

func revPath(isu int, rest string) string {
	return fmt.Sprintf("/api/teachers/%d/reviews%s", isu, rest)
}

func revOwnReview(s *replay.S) {
	a, b, v := s.User(isuRevAuthor), s.User(isuRevSecond), s.User(isuRevViewer)
	a.Enroll()
	b.Enroll()
	v.Enroll()
	t := s.User(isuRevTeacher)
	t.Enroll()
	admin := revAdmin(s, isuRevAdmin)
	mod := admin.Bearer()

	s.Step("reviews of a teacher nobody wrote about", replay.Req{Method: "GET", Path: revPath(isuRevPlain, ""), Auth: a.Bearer(), Want: 200})
	s.Step("anonymous caller", replay.Req{Method: "GET", Path: revPath(isuRevPlain, ""), Auth: replay.Anonymous, Want: 401})

	textA := revText("ведёт матанализ")
	s.Step("write a review under the name", replay.Req{Method: "PUT", Path: revPath(isuRevTeacher, "/mine"), Auth: a.Bearer(), Want: 200,
		JSON: revSave("  Математический анализ  ", strings.ReplaceAll(textA, " на ", "\r\nна "), false, 3205001, 3205001)}).
		Capture("revA", "data.mine.id")
	textA = strings.ReplaceAll(textA, " на ", "\nна ")
	s.Step("the author sees it pending", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: a.Bearer(), Want: 200})
	s.Step("a viewer does not see it yet", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: v.Bearer(), Want: 200})
	s.Step("the teacher cannot write about themselves", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: t.Bearer(), Want: 200})
	s.Step("save the same content again", replay.Req{Method: "PUT", Path: revPath(isuRevTeacher, "/mine"), Auth: a.Bearer(), Want: 200,
		JSON: revSave("Математический анализ", textA, false)})
	s.Step("a vote on an unapproved review", replay.Req{Method: "PUT", Path: "/api/reviews/{{revA}}/vote", Op: "PUT /api/reviews/{id}/vote",
		Auth: v.Bearer(), JSON: map[string]any{"value": 1}, Want: 404})
	s.Step("a report on an unapproved review", replay.Req{Method: "POST", Path: "/api/reviews/{{revA}}/report", Op: "POST /api/reviews/{id}/report",
		Auth: v.Bearer(), JSON: map[string]any{"reason": "SPAM"}, Want: 404})

	revCase(s, "the case of the first revision", mod, textA, "caseA")
	s.Step("the case in the admin queue", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/{{caseA}}",
		Op: "GET /api/admin/moderation/cases/{id}", Auth: mod, Want: 200})
	revDecide(s, "approve", mod, "caseA", map[string]any{"action": "APPROVE", "note": "Проверено"}, 200)
	s.Step("a viewer sees the published review with the author", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: v.Bearer(), Want: 200})
	s.Step("the author sees it published", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: a.Bearer(), Want: 200})
	s.Step("the teacher sees reviews about themselves", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: t.Bearer(), Want: 200})

	textA2 := revText("ведёт матанализ строго, но справедливо")
	s.Step("edit the text", replay.Req{Method: "PUT", Path: revPath(isuRevTeacher, "/mine"), Auth: a.Bearer(), Want: 200,
		JSON: revSave("Математический анализ", textA2, false, 3205002)})
	s.Step("a viewer still sees the approved text", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: v.Bearer(), Want: 200})
	textA3 := revText("ведёт матанализ строго")
	s.Step("edit again: the pending revision is withdrawn", replay.Req{Method: "PUT", Path: revPath(isuRevTeacher, "/mine"), Auth: a.Bearer(), Want: 200,
		JSON: revSave(nil, textA3, false)})
	s.Step("the withdrawn case", replay.Req{Method: "GET", Path: "/api/moderation/cases?status=WITHDRAWN", Auth: mod, Want: 200})
	revCase(s, "the case of the third revision", mod, textA3, "caseA3")
	revDecide(s, "reject with a note", mod, "caseA3", map[string]any{"action": "REJECT", "note": "Без оценок личности, пожалуйста"}, 200)
	s.Step("the author sees the rejection", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: a.Bearer(), Want: 200})
	s.Step("a viewer still sees the first approved text", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: v.Bearer(), Want: 200})

	s.Step("switch to anonymous: no revision", replay.Req{Method: "PUT", Path: revPath(isuRevTeacher, "/mine"), Auth: a.Bearer(), Want: 200,
		JSON: revSave(nil, textA3, true)})
	s.Step("a viewer sees no author now", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: v.Bearer(), Want: 200})
	s.Step("only new flows: no revision", replay.Req{Method: "PUT", Path: revPath(isuRevTeacher, "/mine"), Auth: a.Bearer(), Want: 200,
		JSON: revSave(nil, textA3, true, 3205003, 3205004)})
	s.Step("anonymous left out means true", replay.Req{Method: "PUT", Path: revPath(isuRevTeacher, "/mine"), Auth: a.Bearer(), Want: 200,
		JSON: revSave(nil, textA3, nil)})

	textB := revText("ведёт практику по матанализу")
	s.Step("a second author writes anonymously", replay.Req{Method: "PUT", Path: revPath(isuRevTeacher, "/mine"), Auth: b.Bearer(), Want: 200,
		JSON: revSave("Математический анализ", textB, true)}).Capture("revB", "data.mine.id")
	revCase(s, "the case of the second author", mod, textB, "caseB")
	s.Step("the case before the decision", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/{{caseB}}",
		Op: "GET /api/admin/moderation/cases/{id}", Auth: mod, Want: 200})
	revDecide(s, "approve the second", mod, "caseB", map[string]any{"action": "APPROVE"}, 200)
	s.Step("the first author sees the second's review", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: a.Bearer(), Want: 200})
	s.Step("the viewer upvotes the second", replay.Req{Method: "PUT", Path: "/api/reviews/{{revB}}/vote", Op: "PUT /api/reviews/{id}/vote",
		Auth: v.Bearer(), JSON: map[string]any{"value": 1}, Want: 200})
	s.Step("a viewer sees both", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: v.Bearer(), Want: 200})
	s.Step("the reviewed teacher is known now", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, "/hints"), Auth: v.Bearer(), Want: 200})

	s.Step("delete the first author's review", replay.Req{Method: "DELETE", Path: revPath(isuRevTeacher, "/mine"), Auth: a.Bearer(), Want: 200})
	s.Step("delete again: no-op", replay.Req{Method: "DELETE", Path: revPath(isuRevTeacher, "/mine"), Auth: a.Bearer(), Want: 200})
	s.Step("delete of a teacher with ISU 0", replay.Req{Method: "DELETE", Path: revPath(0, "/mine"), Auth: a.Bearer(), Want: 400})
	s.Step("a viewer sees only the second", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: v.Bearer(), Want: 200})
	s.Step("the resolved cases keep their decisions", replay.Req{Method: "GET", Path: "/api/moderation/cases?status=RESOLVED", Auth: mod, Want: 200})
	s.Step("the deleted review's case", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/{{caseA}}",
		Op: "GET /api/admin/moderation/cases/{id}", Auth: mod, Want: 200})
	s.Step("a vote on the deleted review", replay.Req{Method: "PUT", Path: "/api/reviews/{{revA}}/vote", Op: "PUT /api/reviews/{id}/vote",
		Auth: v.Bearer(), JSON: map[string]any{"value": 1}, Want: 404})
	s.Step("write anew after the delete", replay.Req{Method: "PUT", Path: revPath(isuRevTeacher, "/mine"), Auth: a.Bearer(), Want: 200,
		JSON: revSave("Матанализ", revText("снова о матанализе"), false)})
	revCase(s, "the new review's case", mod, revText("снова о матанализе"), "caseA4")
	revDecide(s, "hide the second author's review", mod, "caseB", map[string]any{"action": "HIDE", "note": "Скрыто"}, 0)
	revDecide(s, "reject the rewrite", mod, "caseA4", map[string]any{"action": "REJECT", "note": "Повтор"}, 200)
	s.Step("the author's own view after the rejection", replay.Req{Method: "GET", Path: revPath(isuRevTeacher, ""), Auth: a.Bearer(), Want: 200})
}

func revValidation(s *replay.S) {
	a := s.User(isuRevAuthor + 7) // 320508
	a.Enroll()
	b := a.Bearer()
	ok := revText("для проверки ограничений")
	put := func(name string, isu int, body any, want int) {
		s.Step(name, replay.Req{Method: "PUT", Path: revPath(isu, "/mine"), Auth: b, JSON: body, Want: want})
	}
	s.Step("GET with ISU 0", replay.Req{Method: "GET", Path: revPath(0, ""), Auth: b, Want: 400})
	s.Step("GET with a negative ISU", replay.Req{Method: "GET", Path: revPath(-3, ""), Auth: b, Want: 400})
	s.Step("GET with a non-numeric ISU", replay.Req{Method: "GET", Path: "/api/teachers/abc/reviews", Op: "GET /api/teachers/{isu}/reviews", Auth: b, Want: 400})
	s.Step("GET with an ISU below the range", replay.Req{Method: "GET", Path: revPath(99999, ""), Auth: b, Want: 200})
	s.Step("GET with an ISU over int", replay.Req{Method: "GET", Path: "/api/teachers/99999999999/reviews", Op: "GET /api/teachers/{isu}/reviews", Auth: b, Want: 400})
	s.Step("hints with ISU 0", replay.Req{Method: "GET", Path: revPath(0, "/hints"), Auth: b, Want: 400})
	s.Step("hints of an unknown teacher", replay.Req{Method: "GET", Path: revPath(isuRevPlain, "/hints"), Auth: b, Want: 200})
	put("PUT below the range", 99999, revSave(nil, ok, true), 400)
	put("PUT above the range", 10000000, revSave(nil, ok, true), 400)
	put("PUT of oneself", a.ISU, revSave(nil, ok, true), 400)
	put("text of 29 characters", isuRevPlain, revSave(nil, revLong(29), true), 400)
	put("text of 29 characters and spaces", isuRevPlain, revSave(nil, "   "+revLong(29)+"\n\n", true), 400)
	put("text of 3001 characters", isuRevPlain, revSave(nil, revLong(3001), true), 400)
	put("text with a control character", isuRevPlain, revSave(nil, ok+"\u0007", true), 400)
	put("text with a tab and a no-break space at the end", isuRevPlain, revSave(nil, ok+"\tконец ", true), 200)
	put("subject of 201 characters", isuRevPlain, revSave(revLong(201), ok, true), 400)
	put("subject of 200 characters", isuRevPlain, revSave(revLong(200), ok, true), 200)
	put("blank subject", isuRevPlain, revSave("   ", ok+" Ещё.", true), 200)
	put("emoji count as one character", isuRevPlain, revSave(nil, strings.Repeat("😀", 30), true), 200)
	flows := make([]int64, 51)
	for i := range flows {
		flows[i] = int64(3205100 + i)
	}
	put("51 flows", isuRevPlain, revSave(nil, ok, true, flows...), 400)
	put("50 flows with repeats", isuRevPlain, revSave(nil, ok, true, append(flows[:49], flows[0])...), 200)
	put("flow 0", isuRevPlain, revSave(nil, ok, true, 0), 400)
	put("flows null", isuRevPlain, map[string]any{"text": ok, "flowIds": nil}, 0)
	put("anonymous as a string", isuRevPlain, map[string]any{"text": ok, "anonymous": "true"}, 400)
	put("anonymous null", isuRevPlain, map[string]any{"text": ok, "anonymous": nil}, 0)
	put("anonymous as a number", isuRevPlain, map[string]any{"text": ok, "anonymous": 1}, 400)
	put("text missing", isuRevPlain, map[string]any{"subjectTitle": "Физика"}, 400)
	put("text null", isuRevPlain, map[string]any{"text": nil}, 400)
	put("text as a number", isuRevPlain, map[string]any{"text": 12345}, 400)
	put("subject as a number", isuRevPlain, map[string]any{"text": ok, "subjectTitle": 5}, 0)
	put("unknown field", isuRevPlain, map[string]any{"text": ok, "rating": 5}, 200)
	s.Step("not JSON", replay.Req{Method: "PUT", Path: revPath(isuRevPlain, "/mine"), Auth: b, Body: "{text:", Want: 400})
	s.Step("no body", replay.Req{Method: "PUT", Path: revPath(isuRevPlain, "/mine"), Auth: b, Want: 400, ContentType: "application/json"})
	s.Step("a list as the body", replay.Req{Method: "PUT", Path: revPath(isuRevPlain, "/mine"), Auth: b, Body: "[]", Want: 400})
	s.Step("vote with a bad id", replay.Req{Method: "PUT", Path: "/api/reviews/not-a-uuid/vote", Op: "PUT /api/reviews/{id}/vote",
		Auth: b, JSON: map[string]any{"value": 1}, Want: 400})
	s.Step("vote of 2", replay.Req{Method: "PUT", Path: "/api/reviews/00000000-0000-4000-8000-000000320508/vote", Op: "PUT /api/reviews/{id}/vote",
		Auth: b, JSON: map[string]any{"value": 2}, Want: 400})
	s.Step("vote as a string", replay.Req{Method: "PUT", Path: "/api/reviews/00000000-0000-4000-8000-000000320508/vote", Op: "PUT /api/reviews/{id}/vote",
		Auth: b, JSON: map[string]any{"value": "1"}})
	s.Step("vote of 1.0", replay.Req{Method: "PUT", Path: "/api/reviews/00000000-0000-4000-8000-000000320508/vote", Op: "PUT /api/reviews/{id}/vote",
		Auth: b, Body: `{"value":1.0}`})
	s.Step("vote without a value", replay.Req{Method: "PUT", Path: "/api/reviews/00000000-0000-4000-8000-000000320508/vote", Op: "PUT /api/reviews/{id}/vote",
		Auth: b, JSON: map[string]any{}})
	s.Step("vote on an unknown review", replay.Req{Method: "PUT", Path: "/api/reviews/00000000-0000-4000-8000-000000320508/vote", Op: "PUT /api/reviews/{id}/vote",
		Auth: b, JSON: map[string]any{"value": 1}, Want: 404})
	s.Step("report on an unknown review", replay.Req{Method: "POST", Path: "/api/reviews/00000000-0000-4000-8000-000000320508/report", Op: "POST /api/reviews/{id}/report",
		Auth: b, JSON: map[string]any{"reason": "SPAM"}, Want: 404})
	s.Step("report with a link reason", replay.Req{Method: "POST", Path: "/api/reviews/00000000-0000-4000-8000-000000320508/report", Op: "POST /api/reviews/{id}/report",
		Auth: b, JSON: map[string]any{"reason": "BROKEN"}})
	s.Step("report with an unknown reason", replay.Req{Method: "POST", Path: "/api/reviews/00000000-0000-4000-8000-000000320508/report", Op: "POST /api/reviews/{id}/report",
		Auth: b, JSON: map[string]any{"reason": "RUDE"}, Want: 400})
	s.Step("report with a comment of 501 characters", replay.Req{Method: "POST", Path: "/api/reviews/00000000-0000-4000-8000-000000320508/report", Op: "POST /api/reviews/{id}/report",
		Auth: b, JSON: map[string]any{"reason": "OTHER", "comment": revLong(501)}})

	levels := func(name, query string, want int) {
		s.Step(name, replay.Req{Method: "GET", Path: "/api/teachers/summary-levels" + query, Auth: b, Want: want})
	}
	levels("levels without isu", "", 400)
	levels("levels with an empty isu", "?isu=", 400)
	levels("levels of one", fmt.Sprintf("?isu=%d", isuRevPlain), 200)
	levels("levels with repeats and a comma list", fmt.Sprintf("?isu=%d,%d", isuRevPlain, isuRevPlain), 200)
	levels("levels with repeated parameters", fmt.Sprintf("?isu=%d&isu=%d&isu=%d", isuRevPlain, isuRevTeacher, isuRevPlain), 200)
	levels("levels below the range", "?isu=99999", 400)
	levels("levels non-numeric", "?isu=abc", 400)
	levels("levels with a space", fmt.Sprintf("?isu=%%20%d", isuRevPlain), 0)
	many := make([]string, 51)
	for i := range many {
		many[i] = fmt.Sprint(100000 + i)
	}
	levels("levels of 51", "?isu="+strings.Join(many, ","), 400)
	levels("levels of 50 and a repeat", "?isu="+strings.Join(append(many[:50], many[0]), ","), 200)
	s.Step("levels anonymously", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/teachers/summary-levels?isu=%d", isuRevPlain), Auth: replay.Anonymous, Want: 401})

	// The daily submission limit of TEACHER_REVIEW (20 revisions over a rolling day) counts every new revision of the
	// author, whatever the teacher.
	limited := s.User(isuRevAuthor + 8) // 320509
	limited.Enroll()
	b = limited.Bearer()
	put("a first revision for another teacher", isuRevPlain, revSave(nil, ok, true), 200)
	for i := 0; i < 19; i++ {
		put(fmt.Sprintf("revision %d of the day", i+1), isuRevPlain+1, revSave(nil, ok+fmt.Sprintf(" Правка %d.", i), true), 0)
	}
	put("the revision over the limit", isuRevPlain+1, revSave(nil, ok+" Лишняя правка.", true), 409)
	put("an anonymity switch over the limit", isuRevPlain+1, revSave(nil, ok+" Правка 18.", false), 200)
	s.Step("delete over the limit", replay.Req{Method: "DELETE", Path: revPath(isuRevPlain+1, "/mine"), Auth: b, Want: 200})
}

func revVotesReports(s *replay.S) {
	author, v1, v2, v3 := s.User(isuRevVoteAuthor), s.User(isuRevVoter), s.User(isuRevVoter2), s.User(isuRevVoter3)
	for _, u := range []*replay.Actor{author, v1, v2, v3} {
		u.Enroll()
	}
	teacher := s.User(isuRevVoteTeacher)
	teacher.Enroll()
	admin := revAdmin(s, isuRevVoteAdmin)
	mod := admin.Bearer()

	const copyID = "5f1d0a52-3205-4a16-8000-000000320516"
	revSeedCopy(s, copyID, 9320516, isuRevVoteTeacher, "Физика", "12:18 25.01.2025", "2025-01-25", nil,
		"Отзыв из проекта Reviews: лекции интересные, экзамен честный.", false)

	text := revText("ведёт физику")
	s.Step("write", replay.Req{Method: "PUT", Path: revPath(isuRevVoteTeacher, "/mine"), Auth: author.Bearer(), Want: 200,
		JSON: revSave("Физика", text, false)}).Capture("rev", "data.mine.id")
	revCase(s, "the case", mod, text, "case")
	revDecide(s, "approve", mod, "case", map[string]any{"action": "APPROVE"}, 200)

	vote := func(name string, who replay.Auth, id string, value any, want int) {
		s.Step(name, replay.Req{Method: "PUT", Path: "/api/reviews/" + id + "/vote", Op: "PUT /api/reviews/{id}/vote", Auth: who,
			JSON: map[string]any{"value": value}, Want: want})
	}
	report := func(name string, who replay.Auth, id string, body map[string]any, want int) {
		s.Step(name, replay.Req{Method: "POST", Path: "/api/reviews/" + id + "/report", Op: "POST /api/reviews/{id}/report", Auth: who,
			JSON: body, Want: want})
	}
	vote("the author votes on their own review", author.Bearer(), "{{rev}}", 1, 409)
	vote("the teacher votes on a review about them", teacher.Bearer(), "{{rev}}", 1, 409)
	vote("the teacher votes on a copy about them", teacher.Bearer(), copyID, 1, 409)
	vote("upvote", v1.Bearer(), "{{rev}}", 1, 200)
	vote("upvote again", v1.Bearer(), "{{rev}}", 1, 200)
	vote("change to a downvote", v1.Bearer(), "{{rev}}", -1, 200)
	vote("remove the vote", v1.Bearer(), "{{rev}}", 0, 200)
	vote("remove a vote that is not there", v1.Bearer(), "{{rev}}", 0, 200)
	vote("vote on the copy", v1.Bearer(), copyID, 1, 200)
	vote("another vote on the copy", v2.Bearer(), copyID, -1, 200)
	s.Step("the copy's score and my vote", replay.Req{Method: "GET", Path: revPath(isuRevVoteTeacher, ""), Auth: v1.Bearer(), Want: 200})
	// Three downvotes reach the default vote threshold -3 and open a VOTES case on the shown revision.
	vote("downvote 1", v1.Bearer(), "{{rev}}", -1, 200)
	vote("downvote 2", v2.Bearer(), "{{rev}}", -1, 200)
	vote("downvote 3", v3.Bearer(), "{{rev}}", -1, 200)
	s.Step("the VOTES case", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?reason=VOTES", Auth: mod, Want: 200})

	report("the author reports their own review", author.Bearer(), "{{rev}}", map[string]any{"reason": "SPAM"}, 409)
	report("report a copy", v1.Bearer(), copyID, map[string]any{"reason": "SPAM"}, 409)
	report("report with a link reason", v1.Bearer(), "{{rev}}", map[string]any{"reason": "WRONG_SUBJECT"}, 400)
	report("report with a comment of 501 characters", v1.Bearer(), "{{rev}}", map[string]any{"reason": "OTHER", "comment": revLong(501)}, 400)
	report("report", v1.Bearer(), "{{rev}}", map[string]any{"reason": "OFFENSIVE", "comment": "Грубо"}, 200)
	report("report again", v1.Bearer(), "{{rev}}", map[string]any{"reason": "SPAM"}, 409)
	s.Step("reportedByMe", replay.Req{Method: "GET", Path: revPath(isuRevVoteTeacher, ""), Auth: v1.Bearer(), Want: 200})
	report("second reporter", v2.Bearer(), "{{rev}}", map[string]any{"reason": "WRONG_TEACHER"}, 200)
	report("third reporter: a REPORTS case", v3.Bearer(), "{{rev}}", map[string]any{"reason": "OTHER", "comment": nil}, 200)
	report("the teacher reports a review about them", teacher.Bearer(), "{{rev}}", map[string]any{"reason": "WRONG_TEACHER"}, 200)
	s.Step("the REPORTS case", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?reason=REPORTS", Auth: mod, Want: 200})
	res := s.Step("the moderator's queue", replay.Req{Method: "GET", Path: "/api/moderation/cases", Auth: mod, Want: 200})
	// The reports join the open VOTES case of the revision: one open case per revision.
	revPick(s, res, "data", "reason", "VOTES", "id", "votes")
	s.Step("the case with its reports", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/{{votes}}",
		Op: "GET /api/admin/moderation/cases/{id}", Auth: mod, Want: 200})
	revDecide(s, "dismiss the reports", mod, "votes", map[string]any{"action": "DISMISS", "note": "Нарушений нет"}, 200)
	s.Step("reportedByMe after the dismissal", replay.Req{Method: "GET", Path: revPath(isuRevVoteTeacher, ""), Auth: v1.Bearer(), Want: 200})
	report("report after the dismissal", v1.Bearer(), "{{rev}}", map[string]any{"reason": "SPAM"}, 0)
	report("another report after the dismissal", v2.Bearer(), "{{rev}}", map[string]any{"reason": "SPAM"}, 0)
	report("a third report after the dismissal", v3.Bearer(), "{{rev}}", map[string]any{"reason": "SPAM"}, 0)
	revDecide(s, "reject on the resolved case", mod, "votes", map[string]any{"action": "REJECT", "note": "Снято по голосам"}, 0)
	vote("take a downvote back", v1.Bearer(), "{{rev}}", 0, 200)
	vote("downvote again: a new VOTES case", v1.Bearer(), "{{rev}}", -1, 200)
	revCase(s, "a new case of the revision", mod, text, "again")
	revDecide(s, "reject the approved revision", mod, "again", map[string]any{"action": "REJECT", "note": "Снято по жалобам"}, 200)
	s.Step("the review is gone for others", replay.Req{Method: "GET", Path: revPath(isuRevVoteTeacher, ""), Auth: v1.Bearer(), Want: 200})
	s.Step("the author's view", replay.Req{Method: "GET", Path: revPath(isuRevVoteTeacher, ""), Auth: author.Bearer(), Want: 200})
	vote("vote on a review without an approved revision", v1.Bearer(), "{{rev}}", 1, 404)
	report("report on a review without an approved revision", v2.Bearer(), "{{rev}}", map[string]any{"reason": "SPAM"}, 404)

	const removedID = "5f1d0a52-3205-4a16-8000-000000320517"
	revSeedCopy(s, removedID, 9320517, isuRevCopyTeacher, nil, "до 2024", nil, 2024,
		"Удалённый отзыв из проекта Reviews, его больше нет у источника.", true)
	vote("vote on a removed copy", v1.Bearer(), removedID, 1, 404)
	report("report a removed copy", v1.Bearer(), removedID, map[string]any{"reason": "SPAM"}, 404)
	s.Step("the removed copy is not listed", replay.Req{Method: "GET", Path: revPath(isuRevCopyTeacher, ""), Auth: v1.Bearer(), Want: 200})
}

func revCopiesOrder(s *replay.S) {
	viewer, author := s.User(isuRevOrderViewer), s.User(isuRevOrderAuthor)
	viewer.Enroll()
	author.Enroll()
	admin := revAdmin(s, isuRevOrderAdmin)
	mod := admin.Bearer()
	// Copies with every kind of date: a real date, a before-year, none; equal scores tie on the date, then the kind,
	// then the id.
	revSeedCopy(s, "5f1d0a52-3205-4a16-8000-000000320601", 9320601, isuRevOrderTeacher, "Программирование",
		"12:18 25.01.2025", "2025-01-25", nil, "Копия с точной датой: много лабораторных, но интересно.", false)
	revSeedCopy(s, "5f1d0a52-3205-4a16-8000-000000320602", 9320602, isuRevOrderTeacher, nil,
		"до 2025", nil, 2025, "Копия с годом: принимает строго, к защите готовиться заранее.", false)
	revSeedCopy(s, "5f1d0a52-3205-4a16-8000-000000320603", 9320603, isuRevOrderTeacher, "Программирование",
		"давно", nil, nil, "Копия без даты: объясняет хорошо, отвечает в чате.", false)
	revSeedCopy(s, "5f1d0a52-3205-4a16-8000-000000320604", 9320604, isuRevOrderTeacher, nil,
		"01:00 01.01.2025", "2025-01-01", nil, "Копия первого января: та же дата, что у года до 2025.", false)
	text := revText("ведёт программирование")
	s.Step("write", replay.Req{Method: "PUT", Path: revPath(isuRevOrderTeacher, "/mine"), Auth: author.Bearer(), Want: 200,
		JSON: revSave("Программирование", text, false)})
	revCase(s, "the case", mod, text, "case")
	revDecide(s, "approve", mod, "case", map[string]any{"action": "APPROVE"}, 200)
	s.Step("the ranked list", replay.Req{Method: "GET", Path: revPath(isuRevOrderTeacher, ""), Auth: viewer.Bearer(), Want: 200})
	s.Step("upvote the undated copy", replay.Req{Method: "PUT", Path: "/api/reviews/5f1d0a52-3205-4a16-8000-000000320603/vote",
		Op: "PUT /api/reviews/{id}/vote", Auth: viewer.Bearer(), JSON: map[string]any{"value": 1}, Want: 200})
	s.Step("the ranked list after the vote", replay.Req{Method: "GET", Path: revPath(isuRevOrderTeacher, ""), Auth: author.Bearer(), Want: 200})
	s.Step("hints of a teacher with copies only", replay.Req{Method: "GET", Path: revPath(isuRevOrderTeacher, "/hints"), Auth: viewer.Bearer(), Want: 200})

	// A teacher is known through the viewer's loaded academic pairs; other lesson kinds do not count.
	s.Step("upload a schedule", replay.Req{Method: "POST", Path: "/api/schedule/lessons/sync", Auth: viewer.Bearer(), Want: 200,
		JSON: map[string]any{"from": "2026-09-01", "to": "2026-12-31", "lessons": []any{
			revLesson(320524001, "2026-10-05", 3205241, "Линейная алгебра", isuRevKnownPair, 3205241, 2),
			revLesson(320524002, "2026-11-09", 3205242, "Дискретная математика", isuRevKnownPair, 3205242, 2),
			revLesson(320524003, "2026-11-10", 3205241, "Линейная алгебра", isuRevKnownPair, 3205241, 2),
			revLesson(320524004, "2026-11-11", 3205243, "Бронирование аудитории", isuRevKnownOther, 3205243, 3),
		}}})
	s.Step("a teacher of an academic pair", replay.Req{Method: "GET", Path: revPath(isuRevKnownPair, ""), Auth: author.Bearer(), Want: 200})
	s.Step("hints of a teacher of academic pairs", replay.Req{Method: "GET", Path: revPath(isuRevKnownPair, "/hints"), Auth: author.Bearer(), Want: 200})
	s.Step("a person of another lesson kind", replay.Req{Method: "GET", Path: revPath(isuRevKnownOther, ""), Auth: author.Bearer(), Want: 200})
	s.Step("hints of that person", replay.Req{Method: "GET", Path: revPath(isuRevKnownOther, "/hints"), Auth: author.Bearer(), Want: 200})
}

func revCoach(s *replay.S) {
	author := s.User(isuRevCoachAuthor)
	author.Enroll()
	admin := revAdmin(s, isuRevCoachAdmin)
	mod := admin.Bearer()
	revSeedCoach(s, isuRevCoach)
	s.Step("a coach is known", replay.Req{Method: "GET", Path: revPath(isuRevCoach, ""), Auth: author.Bearer(), Want: 200})
	s.Step("hints of a coach", replay.Req{Method: "GET", Path: revPath(isuRevCoach, "/hints"), Auth: author.Bearer(), Want: 200})
	text := revText("ведёт физкультуру")
	s.Step("a review of a coach is verified at once", replay.Req{Method: "PUT", Path: revPath(isuRevCoach, "/mine"), Auth: author.Bearer(), Want: 200,
		JSON: revSave("Физическая культура", text, true)})
	revCase(s, "the case shows the sport basis", mod, text, "case")
	revDecide(s, "approve", mod, "case", map[string]any{"action": "APPROVE"}, 200)
	s.Step("verified for others", replay.Req{Method: "GET", Path: revPath(isuRevCoach, ""), Auth: admin.Bearer(), Want: 200})

	// A review written before the teacher reached the sport catalog stays pending until the queue marks it.
	text2 := revText("ведёт секцию плавания")
	s.Step("a review of a future coach", replay.Req{Method: "PUT", Path: revPath(isuRevCoachLater, "/mine"), Auth: author.Bearer(), Want: 200,
		JSON: revSave(nil, text2, true)})
	revSeedCoach(s, isuRevCoachLater)
	s.Step("an edit verifies it", replay.Req{Method: "PUT", Path: revPath(isuRevCoachLater, "/mine"), Auth: author.Bearer(), Want: 200,
		JSON: revSave("Плавание", text2, true)})
	revCase(s, "its case", mod, text2, "case2")
	revDecide(s, "reject it", mod, "case2", map[string]any{"action": "REJECT", "note": "Секции не называем"}, 200)
	s.Step("hints of the later coach", replay.Req{Method: "GET", Path: revPath(isuRevCoachLater, "/hints"), Auth: author.Bearer(), Want: 200})
}
