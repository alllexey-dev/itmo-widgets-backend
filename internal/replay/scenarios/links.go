package scenarios

import (
	"fmt"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Subject links through their whole life (docs/contracts/subject-links.md): audiences from the uploaded schedule,
// revisions under premoderation, the moderator's decisions (approve, approve for another flow, narrow a public link,
// reject, hide, restore), votes, reports, pins, deletion, and what the author, a flow member, a member of another
// flow, a stranger and the moderator see at each point.
//
// No ISU cookie is stored on the stand, so the ISU check of FLOW links never runs and a FLOW link stays hidden from
// other viewers (no member list); both sides must agree on that too.
const (
	isuLinkAuthor   = 320320
	isuLinkMember   = 320321
	isuLinkOtherLab = 320322
	isuLinkStranger = 320323
	isuLinkMod      = 320324
	isuLinkAdmin    = 320325
	isuLinkSecond   = 320326
	isuLinkValid    = 320327
	isuLinkRestrict = 320328
	isuLinkPolicy   = 320329
	isuLinkPolicyB  = 320330

	studyPeriod     = "2026-1"
	studyPrevPeriod = "2025-2"
)

// Client-generated link ids, the same on both sides.
const (
	linkPrivate  = "5e7a0c10-0001-4a00-8000-000000000001"
	linkFlow     = "5e7a0c10-0001-4a00-8000-000000000002"
	linkChat     = "5e7a0c10-0001-4a00-8000-000000000003"
	linkSheet    = "5e7a0c10-0001-4a00-8000-000000000004"
	linkDupe     = "5e7a0c10-0001-4a00-8000-000000000005"
	linkMemberAl = "5e7a0c10-0001-4a00-8000-000000000006"
	linkPrevious = "5e7a0c10-0001-4a00-8000-000000000007"
	linkMoved    = "5e7a0c10-0001-4a00-8000-000000000008"
	linkUnknown  = "5e7a0c10-0001-4a00-8000-0000000000ff"
	linkValid    = "5e7a0c10-0002-4a00-8000-000000000001"
	linkValidB   = "5e7a0c10-0002-4a00-8000-000000000002"
	linkPolicyA  = "5e7a0c10-0003-4a00-8000-000000000001"
	linkPolicyB  = "5e7a0c10-0003-4a00-8000-000000000002"
	linkPolicyC  = "5e7a0c10-0003-4a00-8000-000000000003"
	linkPolicyD  = "5e7a0c10-0003-4a00-8000-000000000004"
)

func init() {
	replay.Register(
		replay.Scenario{Name: "links/lifecycle", Run: linksLifecycle},
		replay.Scenario{Name: "links/save-invalid", Run: linksSaveInvalid},
		replay.Scenario{Name: "links/policy", Run: linksPolicy},
	)
}

// studyAudiences are the physics flows of a student of the lab 3.2.1 as the app offers them.
func studyAudiences(lab int64, labGroup string) []map[string]any {
	return []map[string]any{
		{"flowId": studyFlowLecture, "label": studyLectureGroup, "typeId": 1, "depth": 1},
		{"flowId": studyFlowPractice, "label": studyPracticeGroup, "typeId": 3, "depth": 2},
		{"flowId": lab, "label": labGroup, "typeId": 2, "depth": 3},
	}
}

// studyLink is a SaveSubjectLinkRequest of physics in the current period.
func studyLink(category, url, visibility string, flowID any, kv ...any) map[string]any {
	l := map[string]any{"subjectId": studySubjectPhys, "subjectName": studyPhysName, "periodKey": studyPeriod,
		"category": category, "url": url, "title": nil, "visibility": visibility, "flowId": flowID}
	return studyWith(l, kv...)
}

func studySave(s *replay.S, name string, a *replay.Actor, id string, body map[string]any, want int) *replay.Result {
	return s.Step(name, replay.Req{Method: "PUT", Path: "/api/links/" + id, Auth: a.Bearer(), JSON: body, Want: want})
}

func studyLinks(s *replay.S, name string, a *replay.Actor, subject int64, period string) *replay.Result {
	return s.Step(name, replay.Req{Method: "GET", Path: fmt.Sprintf("/api/subjects/%d/links?period=%s", subject, period), Auth: a.Bearer(), Want: 200})
}

// studyCase finds the open case of the link's newest revision in the moderation queue and keeps its id per side as
// the variable name. Other areas' cases may be in the queue too, so the link id picks it.
func studyCase(s *replay.S, mod *replay.Actor, name, linkID, reason string) {
	res := s.Step("the queue for "+name, replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=OPEN&size=100&reason=" + reason,
		Auth: mod.Bearer(), Want: 200})
	ids := [2]string{}
	for _, side := range replay.Sides {
		resp := res.Resp[side]
		if resp == nil || resp.JSON == nil {
			continue
		}
		items := resp.JSON.At("data.items")
		if items == nil {
			continue
		}
		for _, it := range items.Items {
			if l := it.At("link.id"); l != nil && l.Text == linkID {
				ids[side] = it.At("id").Text
			}
		}
		if ids[side] == "" {
			s.Failf("no open %s case of link %s on %s", reason, linkID, side)
		}
	}
	s.Set(name, ids[replay.Kotlin], ids[replay.Go])
}

func studyDecide(s *replay.S, name string, mod *replay.Actor, caseVar string, body map[string]any, want int) *replay.Result {
	return s.Step(name, replay.Req{Method: "POST", Path: "/api/admin/moderation/cases/{{" + caseVar + "}}/decisions", Auth: mod.Bearer(),
		JSON: body, Want: want, Op: "POST /api/admin/moderation/cases/{id}/decisions"})
}

// studyStaff enrolls a moderator and an admin and grants the roles in both databases.
func studyStaff(s *replay.S, mod, admin *replay.Actor) {
	if mod != nil {
		mod.Enroll()
		mod.GrantRole("MODERATOR")
	}
	if admin != nil {
		admin.Enroll()
		admin.GrantRole("ADMIN")
	}
}

func linksLifecycle(s *replay.S) {
	author, member, otherLab, stranger := s.User(isuLinkAuthor), s.User(isuLinkMember), s.User(isuLinkOtherLab), s.User(isuLinkStranger)
	mod, second := s.User(isuLinkMod), s.User(isuLinkSecond)
	for _, u := range []*replay.Actor{author, member, otherLab, stranger, second} {
		u.Enroll()
	}
	studyStaff(s, mod, nil)

	semester := func(base int64, lab int64, group string) []map[string]any {
		return studyWeeks(base, studyDate("2026-09-01"), 18, lab, group)
	}
	studySync(s, "the author's semester", author, "2026-09-01", "2027-01-31", semester(1000, studyFlowLab, studyLabGroup), 200)
	studySync(s, "the member's semester", member, "2026-09-01", "2027-01-31", semester(1000, studyFlowLab, studyLabGroup), 200)
	studySync(s, "the other lab's semester", otherLab, "2026-09-01", "2027-01-31", semester(1000, studyFlowOtherLab, studyOtherLabGroup), 200)
	studySync(s, "the second author's semester", second, "2026-09-01", "2027-01-31", semester(1000, studyFlowLab, studyLabGroup), 200)
	studySync(s, "the stranger's math", stranger, "2026-09-01", "2026-09-30", []map[string]any{
		studyLesson(77001, "2026-09-02", "10:00", studySubjectMath, studyMathName, studyFlowMath, "МАТ АН 2", 1)}, 200)

	view := func(tag string) {
		studyLinks(s, tag+": the author", author, studySubjectPhys, studyPeriod)
		studyLinks(s, tag+": the member", member, studySubjectPhys, studyPeriod)
		studyLinks(s, tag+": the other lab", otherLab, studySubjectPhys, studyPeriod)
		studyLinks(s, tag+": the stranger", stranger, studySubjectPhys, studyPeriod)
	}
	view("empty")
	studyLinks(s, "the stranger's math", stranger, studySubjectMath, studyPeriod)
	studyLinks(s, "the author in spring", author, studySubjectPhys, "2026-2")

	// The author keeps a private link, shares one with the lab, a chat with everybody and a sheet with everybody.
	aud := studyAudiences(studyFlowLab, studyLabGroup)
	studySave(s, "a private link", author, linkPrivate, studyLink("MATERIALS", "https://drive.google.com/drive/folders/1AbCdEfGhIjKlMnOpQrStUv", "PRIVATE", nil,
		"title", "  Методички  "), 200)
	studySave(s, "a link for the lab", author, linkFlow, studyLink("QUEUE", "https://Example.org/queue/?utm_source=tg&group=3.2.1#top", "FLOW", studyFlowLab,
		"title", "Очередь на сдачу лаб", "flowOptions", aud), 200)
	studySave(s, "a chat for everybody", author, linkChat, studyLink("CHAT", "https://t.me/+AbCdEf123456", "ALL", nil, "flowOptions", aud), 200)
	studySave(s, "a sheet for everybody", author, linkSheet, studyLink("SCORES",
		"https://docs.google.com/spreadsheets/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/edit?gid=123456#gid=123456", "ALL", nil, "flowOptions", aud), 200)
	studySave(s, "the member's own link of the chat", member, linkDupe, studyLink("CHAT", "https://t.me/+AbCdEf123456/", "ALL", nil), 200)
	view("pending")

	// The moderator works the queue: the chat is approved, the lab link moved to the practice, the sheet narrowed to
	// the lecture flow, the member's duplicate approved too.
	studyCase(s, mod, "chatCase", linkChat, "SUBMISSION")
	studyCase(s, mod, "flowCase", linkFlow, "SUBMISSION")
	studyCase(s, mod, "sheetCase", linkSheet, "SUBMISSION")
	studyCase(s, mod, "dupeCase", linkDupe, "SUBMISSION")
	s.Step("the chat's case", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/{{chatCase}}", Auth: mod.Bearer(), Want: 200,
		Op: "GET /api/admin/moderation/cases/{id}"})
	s.Step("the author may not decide", replay.Req{Method: "POST", Path: "/api/admin/moderation/cases/{{chatCase}}/decisions", Auth: author.Bearer(),
		JSON: map[string]any{"action": "APPROVE"}, Want: 403, Op: "POST /api/admin/moderation/cases/{id}/decisions"})
	studyDecide(s, "approve the chat for a flow it has no options of", mod, "dupeCase", map[string]any{"action": "APPROVE", "flowId": studyFlowLab}, 400)
	studyDecide(s, "approve the chat for a flow not in its options", mod, "chatCase", map[string]any{"action": "APPROVE", "flowId": studyFlowMath}, 400)
	studyDecide(s, "reject the chat's flow with a flow", mod, "chatCase", map[string]any{"action": "REJECT", "flowId": studyFlowLab}, 400)
	studyDecide(s, "approve the chat", mod, "chatCase", map[string]any{"action": "APPROVE", "note": "ок"}, 200)
	studyDecide(s, "approve the lab link for the practice", mod, "flowCase", map[string]any{"action": "APPROVE", "flowId": studyFlowPractice}, 200)
	studyDecide(s, "narrow the sheet to the lecture flow", mod, "sheetCase", map[string]any{"action": "APPROVE", "flowId": studyFlowLecture}, 200)
	studyDecide(s, "approve the duplicate", mod, "dupeCase", map[string]any{"action": "APPROVE"}, 200)
	studyDecide(s, "decide a resolved case", mod, "chatCase", map[string]any{"action": "APPROVE"}, 0)
	s.Step("resolved cases", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=RESOLVED&reason=SUBMISSION&size=100", Auth: mod.Bearer(), Want: 200})
	view("approved")
	s.Step("the moved link's case", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/{{flowCase}}", Auth: mod.Bearer(), Want: 200,
		Op: "GET /api/admin/moderation/cases/{id}"})

	// An edit of the approved chat waits for review; everybody else keeps the old content.
	studySave(s, "edit the chat", author, linkChat, studyLink("CHAT", "https://t.me/+NewInvite999", "ALL", nil, "title", "Чат потока"), 200)
	studySave(s, "save the same content again", author, linkChat, studyLink("CHAT", "https://t.me/+NewInvite999", "ALL", nil, "title", "Чат потока "), 200)
	studySave(s, "rename the subject only", author, linkChat, studyLink("CHAT", "https://t.me/+NewInvite999", "ALL", nil, "title", "Чат потока",
		"subjectName", "Физика (2 семестр)"), 200)
	view("edit pending")
	studyCase(s, mod, "editCase", linkChat, "SUBMISSION")
	studyDecide(s, "reject the edit", mod, "editCase", map[string]any{"action": "REJECT", "note": "Ссылка не открывается"}, 200)
	view("edit rejected")

	// Private hides it from everybody at once; public again waits again.
	studySave(s, "the chat private", author, linkChat, studyLink("CHAT", "https://t.me/+NewInvite999", "PRIVATE", nil), 200)
	studyLinks(s, "the member after private", member, studySubjectPhys, studyPeriod)
	studySave(s, "the chat for everybody again", author, linkChat, studyLink("CHAT", "https://t.me/+NewInvite999", "ALL", nil), 200)
	studyCase(s, mod, "againCase", linkChat, "SUBMISSION")
	studyDecide(s, "approve the chat again", mod, "againCase", map[string]any{"action": "APPROVE"}, 200)

	// Votes.
	vote := func(name string, a *replay.Actor, id string, value any, want int) {
		s.Step(name, replay.Req{Method: "PUT", Path: "/api/links/" + id + "/vote", Auth: a.Bearer(), JSON: map[string]any{"value": value}, Want: want})
	}
	vote("the member votes up", member, linkChat, 1, 200)
	vote("the other lab votes down", otherLab, linkChat, -1, 200)
	vote("the stranger votes up", stranger, linkChat, 1, 200)
	vote("the member votes down", member, linkChat, -1, 200)
	vote("the member takes the vote back", member, linkChat, 0, 200)
	vote("a vote of 2", member, linkChat, 2, 400)
	vote("a vote as a string", member, linkChat, "1", 0)
	vote("the author votes on her own", author, linkChat, 1, 409)
	vote("the stranger votes on the private link", stranger, linkPrivate, 1, 404)
	vote("the stranger votes on the lab link", stranger, linkFlow, 1, 404)
	vote("a vote on an unknown link", member, linkUnknown, 1, 404)
	vote("the author votes on the member's duplicate", author, linkDupe, 1, 200)
	view("voted")

	// Reports: three reporters open a REPORTS case.
	report := func(name string, a *replay.Actor, id string, body map[string]any, want int) {
		s.Step(name, replay.Req{Method: "POST", Path: "/api/links/" + id + "/report", Auth: a.Bearer(), JSON: body, Want: want})
	}
	report("the member reports the chat", member, linkChat, map[string]any{"reason": "BROKEN", "comment": "Приглашение истекло"}, 200)
	report("the member reports again", member, linkChat, map[string]any{"reason": "SPAM"}, 0)
	report("the author reports her own", author, linkChat, map[string]any{"reason": "SPAM"}, 409)
	report("an unknown reason", otherLab, linkChat, map[string]any{"reason": "UGLY"}, 400)
	report("no reason", otherLab, linkChat, map[string]any{"comment": "x"}, 400)
	report("a report of the private link", stranger, linkPrivate, map[string]any{"reason": "OTHER"}, 404)
	report("a report of an unknown link", stranger, linkUnknown, map[string]any{"reason": "OTHER"}, 404)
	report("the other lab reports", otherLab, linkChat, map[string]any{"reason": "WRONG_SUBJECT", "comment": strings.Repeat("Не та ссылка. ", 10)}, 200)
	report("the stranger reports", stranger, linkChat, map[string]any{"reason": "OFFENSIVE"}, 200)
	studyLinks(s, "the member after reporting", member, studySubjectPhys, studyPeriod)
	studyCase(s, mod, "reportsCase", linkChat, "REPORTS")
	s.Step("the reports case", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/{{reportsCase}}", Auth: mod.Bearer(), Want: 200,
		Op: "GET /api/admin/moderation/cases/{id}"})
	studyDecide(s, "hide the chat", mod, "reportsCase", map[string]any{"action": "HIDE", "note": "Жалобы"}, 200)
	view("hidden")
	vote("a vote on the hidden chat", member, linkChat, 1, 404)
	studyDecide(s, "restore the chat", mod, "reportsCase", map[string]any{"action": "RESTORE"}, 200)
	studyLinks(s, "the member after the restore", member, studySubjectPhys, studyPeriod)

	// Pins.
	pin := func(name string, a *replay.Actor, body map[string]any, want int) {
		s.Step(name, replay.Req{Method: "PUT", Path: fmt.Sprintf("/api/subjects/%d/links/pin", studySubjectPhys), Auth: a.Bearer(), JSON: body, Want: want})
	}
	pin("the member pins the chat", member, map[string]any{"periodKey": studyPeriod, "linkId": linkChat}, 200)
	pin("the member pins her duplicate", member, map[string]any{"periodKey": studyPeriod, "linkId": linkDupe}, 200)
	pin("the member pins the private link", member, map[string]any{"periodKey": studyPeriod, "linkId": linkPrivate}, 404)
	pin("the member pins an unknown link", member, map[string]any{"periodKey": studyPeriod, "linkId": linkUnknown}, 404)
	pin("the member pins in another period", member, map[string]any{"periodKey": "2026-2", "linkId": linkChat}, 404)
	pin("a pin with a bad period", member, map[string]any{"periodKey": "2026-3", "linkId": linkChat}, 400)
	pin("a pin without a period", member, map[string]any{"linkId": linkChat}, 400)
	pin("the author pins her private link", author, map[string]any{"periodKey": studyPeriod, "linkId": linkPrivate}, 200)
	studyLinks(s, "the member with a pin", member, studySubjectPhys, studyPeriod)
	pin("the member clears the pin", member, map[string]any{"periodKey": studyPeriod}, 200)
	pin("the member clears with null", member, map[string]any{"periodKey": studyPeriod, "linkId": nil}, 200)
	pin("the member pins the chat again", member, map[string]any{"periodKey": studyPeriod, "linkId": linkChat}, 200)

	// Earlier periods: an approved ALL link of materials shows under previous.
	studySave(s, "materials of the previous period", second, linkPrevious, studyLink("MATERIALS", "https://github.com/example/physics-labs", "ALL", nil,
		"periodKey", studyPrevPeriod, "title", "Решения лаб"), 200)
	studyCase(s, mod, "prevCase", linkPrevious, "SUBMISSION")
	studyDecide(s, "approve the previous period's materials", mod, "prevCase", map[string]any{"action": "APPROVE"}, 200)
	studyLinks(s, "the member sees the previous period", member, studySubjectPhys, studyPeriod)
	studyLinks(s, "the author in the previous period", author, studySubjectPhys, studyPrevPeriod)

	// A link of the member for everybody, then deletion.
	studySave(s, "the member's materials for everybody", member, linkMemberAl, studyLink("MATERIALS", "https://xn--80aswg.xn--p1ai/files", "ALL", nil), 200)
	s.Step("the author may not delete the member's link", replay.Req{Method: "DELETE", Path: "/api/links/" + linkMemberAl, Auth: author.Bearer(), Want: 403})
	s.Step("the author may not edit the member's link", replay.Req{Method: "PUT", Path: "/api/links/" + linkMemberAl, Auth: author.Bearer(), Want: 403,
		JSON: studyLink("MATERIALS", "https://example.org/x", "PRIVATE", nil)})
	s.Step("the member deletes her pending link", replay.Req{Method: "DELETE", Path: "/api/links/" + linkMemberAl, Auth: member.Bearer(), Want: 200})
	s.Step("the author deletes the private link", replay.Req{Method: "DELETE", Path: "/api/links/" + linkPrivate, Auth: author.Bearer(), Want: 200})
	s.Step("the author deletes it again", replay.Req{Method: "DELETE", Path: "/api/links/" + linkPrivate, Auth: author.Bearer(), Want: 200})
	s.Step("the author deletes the chat", replay.Req{Method: "DELETE", Path: "/api/links/" + linkChat, Auth: author.Bearer(), Want: 200})
	s.Step("delete with a bad id", replay.Req{Method: "DELETE", Path: "/api/links/not-a-uuid", Auth: author.Bearer(), Want: 400})
	view("after deletion")
	s.Step("withdrawn cases", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=WITHDRAWN&size=100", Auth: mod.Bearer(), Want: 200})
	s.Step("the deleted chat's case", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/{{reportsCase}}", Auth: mod.Bearer(), Want: 200,
		Op: "GET /api/admin/moderation/cases/{id}"})
	studyLinks(s, "the moderator's own view", mod, studySubjectPhys, studyPeriod)

	// A lab link moved by a moderator, then the author moves it herself to the lecture: a new revision.
	studySave(s, "the lab link to the lecture flow", author, linkFlow, studyLink("QUEUE", "https://example.org/queue?group=3.2.1", "FLOW", studyFlowLecture,
		"title", "Очередь на сдачу лаб", "flowOptions", aud), 200)
	studySave(s, "a flow the author is not in", author, linkMoved, studyLink("QUEUE", "https://example.org/q2", "FLOW", studyFlowOtherLab), 400)
	studySave(s, "a flow of another subject", author, linkMoved, studyLink("QUEUE", "https://example.org/q2", "FLOW", studyFlowMath), 400)
	studyLinks(s, "the author's lab links", author, studySubjectPhys, studyPeriod)
	s.Step("the author's restrictions", replay.Req{Method: "GET", Path: "/api/users/me/restrictions", Auth: author.Bearer(), Want: 200})
}

func linksSaveInvalid(s *replay.S) {
	u := s.User(isuLinkValid)
	u.Enroll()
	studySync(s, "a week", u, "2026-12-07", "2026-12-13", studyWeek(100, studyDate("2026-12-07"), studyFlowLab, studyLabGroup), 200)
	ok := studyLink("MATERIALS", "https://example.org/materials", "PRIVATE", nil)
	bad := func(name string, body map[string]any) {
		studySave(s, name, u, linkValid, body, 400)
	}
	probe := func(name string, body map[string]any) {
		studySave(s, name, u, linkValid, body, 0)
	}
	without := func(field string) map[string]any {
		out := studyWith(ok)
		delete(out, field)
		return out
	}
	aud := studyAudiences(studyFlowLab, studyLabGroup)

	// URL policy.
	for _, url := range []string{"http://example.org/x", "ftp://example.org/x", "https://user:pw@example.org/x", "https://example.org:8443/x",
		"https://example.org/a b", "https://example.org/\u0007", "https://" + strings.Repeat("a", 1990) + ".org", "javascript:alert(1)", "", "   ",
		"https://", "example.org/x", "https:///x"} {
		bad("url "+fmt.Sprintf("%.40q", url), studyWith(ok, "url", url))
	}
	for _, url := range []string{"https://example.org:443/x", "https://EXAMPLE.org/Path/?b=2&a=1&utm_medium=x&fbclid=y#frag", "https://пример.рф/путь",
		"https://drive.google.com/file/d/1AbCdEfGhIjKlMnOpQrStUvWxYz012345/view?usp=sharing", "https://drive.google.com/open?id=1AbCdEfGhIjKlMnOpQrStUvWxYz012345",
		"https://docs.google.com/spreadsheets/d/1BxiMVs0XRA5nFMdKvBdBZjgmUUqptlbs74OgvE2upms/edit#gid=0", " https://example.org/trim "} {
		probe("url "+fmt.Sprintf("%.60q", url), studyWith(ok, "url", url))
	}

	// Text fields and the scope.
	bad("a title of 121 characters", studyWith(ok, "title", strings.Repeat("т", 121)))
	probe("a title of 120 characters", studyWith(ok, "title", strings.Repeat("т", 120)))
	probe("a blank title", studyWith(ok, "title", "   "))
	bad("a blank subject name", studyWith(ok, "subjectName", "  "))
	bad("a subject name of 201 characters", studyWith(ok, "subjectName", strings.Repeat("ф", 201)))
	probe("a subject name of 200 characters", studyWith(ok, "subjectName", strings.Repeat("ф", 200)))
	bad("a period of 2026-3", studyWith(ok, "periodKey", "2026-3"))
	bad("a period of 26-1", studyWith(ok, "periodKey", "26-1"))
	bad("a period with spaces", studyWith(ok, "periodKey", " 2026-1"))
	bad("a subject id of 0", studyWith(ok, "subjectId", 0))
	bad("a negative subject id", studyWith(ok, "subjectId", -1))

	// Binding.
	bad("an unknown category", studyWith(ok, "category", "LECTURES"))
	bad("a category in lower case", studyWith(ok, "category", "materials"))
	bad("a category as an ordinal", studyWith(ok, "category", 2))
	bad("a visibility as an ordinal", studyWith(ok, "visibility", 0))
	bad("no category", without("category"))
	bad("no url", without("url"))
	bad("no visibility", without("visibility"))
	bad("no subject name", without("subjectName"))
	bad("no period", without("periodKey"))
	probe("no subject id", without("subjectId"))
	probe("no title", without("title"))
	s.Step("a link id that is not a UUID", replay.Req{Method: "PUT", Path: "/api/links/123", Auth: u.Bearer(), JSON: ok, Want: 400})

	// Audiences.
	bad("FLOW without a flow", studyLink("QUEUE", "https://example.org/q", "FLOW", nil))
	bad("ALL with a flow", studyLink("QUEUE", "https://example.org/q", "ALL", studyFlowLab))
	bad("PRIVATE with a flow", studyLink("QUEUE", "https://example.org/q", "PRIVATE", studyFlowLab))
	bad("FLOW for a flow not of the author", studyLink("QUEUE", "https://example.org/q", "FLOW", studyFlowOtherLab))
	bad("FLOW in a period without flows", studyLink("QUEUE", "https://example.org/q", "FLOW", studyFlowLab, "periodKey", "2026-2"))
	bad("flow options of 33", studyLink("QUEUE", "https://example.org/q", "ALL", nil, "flowOptions", func() []map[string]any {
		var out []map[string]any
		for i := range 33 {
			out = append(out, map[string]any{"flowId": 1000 + i, "label": fmt.Sprint("Поток ", i), "typeId": 1, "depth": 1})
		}
		return out
	}()))
	bad("repeated flow options", studyLink("QUEUE", "https://example.org/q", "ALL", nil, "flowOptions", append(aud, aud[0])))
	bad("a flow option without a positive id", studyLink("QUEUE", "https://example.org/q", "ALL", nil, "flowOptions",
		[]map[string]any{{"flowId": 0, "label": "x", "typeId": 1, "depth": 1}}))
	bad("a flow option with a blank label", studyLink("QUEUE", "https://example.org/q", "ALL", nil, "flowOptions",
		[]map[string]any{{"flowId": studyFlowLab, "label": "  ", "typeId": 1, "depth": 1}}))
	bad("a flow option of depth 11", studyLink("QUEUE", "https://example.org/q", "ALL", nil, "flowOptions",
		[]map[string]any{{"flowId": studyFlowLab, "label": studyLabGroup, "typeId": 2, "depth": 11}}))
	bad("a flow option with a negative type", studyLink("QUEUE", "https://example.org/q", "ALL", nil, "flowOptions",
		[]map[string]any{{"flowId": studyFlowLab, "label": studyLabGroup, "typeId": -1, "depth": 3}}))
	bad("a null flow option", studyLink("QUEUE", "https://example.org/q", "ALL", nil, "flowOptions", []any{nil}))
	bad("a flow option without a label", studyLink("QUEUE", "https://example.org/q", "ALL", nil, "flowOptions",
		[]map[string]any{{"flowId": studyFlowLab, "typeId": 2, "depth": 3}}))
	bad("FLOW for a flow not in its options", studyLink("QUEUE", "https://example.org/q", "FLOW", studyFlowLab, "flowOptions", aud[:2]))
	bad("flow options with a flow not of the author", studyLink("QUEUE", "https://example.org/q", "ALL", nil, "flowOptions",
		append(aud[:2:2], map[string]any{"flowId": studyFlowOtherLab, "label": studyOtherLabGroup, "typeId": 2, "depth": 3})))
	probe("flow options on a private link are not checked", studyLink("QUEUE", "https://example.org/q", "PRIVATE", nil, "flowOptions",
		[]map[string]any{{"flowId": 1, "label": "чужой", "typeId": 1, "depth": 1}}))
	probe("flow options with other labels", studyLink("QUEUE", "https://example.org/q2", "ALL", nil, "flowOptions",
		[]map[string]any{{"flowId": studyFlowLab, "label": " Моя лаба ", "typeId": 7, "depth": 1}}))
	probe("empty flow options", studyLink("QUEUE", "https://example.org/q3", "FLOW", studyFlowLab, "flowOptions", []any{}))

	// The subject and period of a link never change.
	studySave(s, "a link of physics", u, linkValidB, studyLink("NOTES", "https://example.org/notes", "PRIVATE", nil), 200)
	studySave(s, "the link moved to math", u, linkValidB, studyLink("NOTES", "https://example.org/notes", "PRIVATE", nil, "subjectId", studySubjectMath), 400)
	studySave(s, "the link moved to spring", u, linkValidB, studyLink("NOTES", "https://example.org/notes", "PRIVATE", nil, "periodKey", "2026-2"), 400)
	studyLinks(s, "what the probes left", u, studySubjectPhys, studyPeriod)

	// Reads.
	s.Step("links without a period", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/subjects/%d/links", studySubjectPhys), Auth: u.Bearer(), Want: 400})
	s.Step("links with a bad period", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/subjects/%d/links?period=2026", studySubjectPhys), Auth: u.Bearer(), Want: 400})
	s.Step("links of a bad subject", replay.Req{Method: "GET", Path: "/api/subjects/phys/links?period=2026-1", Auth: u.Bearer(), Want: 400})
	s.Step("links of subject 0", replay.Req{Method: "GET", Path: "/api/subjects/0/links?period=2026-1", Auth: u.Bearer()})
	s.Step("links anonymously", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/subjects/%d/links?period=2026-1", studySubjectPhys), Auth: replay.Anonymous, Want: 401})
	web := u.ConnectWeb("web")
	s.Step("links through the web", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/subjects/%d/links?period=2026-1", studySubjectPhys), Auth: web, Want: 200})
	s.Step("a save through the web", replay.Req{Method: "PUT", Path: "/api/links/" + linkValidB, Auth: web.WithHeader("X-Web-Request", "1"), Want: 200,
		JSON: studyLink("NOTES", "https://example.org/notes2", "PRIVATE", nil)})
	agent := u.ConnectAgent("agent", nil)
	s.Step("links through an agent", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/subjects/%d/links?period=2026-1", studySubjectPhys), Auth: agent})
	s.Step("a save through an agent", replay.Req{Method: "PUT", Path: "/api/links/" + linkValidB, Auth: agent,
		JSON: studyLink("NOTES", "https://example.org/notes3", "PRIVATE", nil)})
}

// linksPolicy changes the moderation settings (premoderation off, then a submission limit) and puts them back, so the
// scenarios after it see the defaults.
func linksPolicy(s *replay.S) {
	a, b, restricted := s.User(isuLinkPolicy), s.User(isuLinkPolicyB), s.User(isuLinkRestrict)
	a.Enroll()
	b.Enroll()
	restricted.Enroll()
	admin, mod := s.User(isuLinkAdmin), s.User(isuLinkMod+50)
	studyStaff(s, mod, admin)
	studySync(s, "a's week", a, "2026-12-07", "2026-12-13", studyWeek(100, studyDate("2026-12-07"), studyFlowLab, studyLabGroup), 200)
	studySync(s, "b's week", b, "2026-12-07", "2026-12-13", studyWeek(100, studyDate("2026-12-07"), studyFlowLab, studyLabGroup), 200)

	policy := func(premod bool, limit int) map[string]any {
		p := func() map[string]any {
			return map[string]any{"premoderation": premod, "reportThreshold": 3, "voteThreshold": -3, "dailySubmissionLimit": limit, "dailyReportLimit": 10}
		}
		return map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": p(), "TEACHER_REVIEW": map[string]any{"premoderation": true,
			"reportThreshold": 3, "voteThreshold": -3, "dailySubmissionLimit": 20, "dailyReportLimit": 10}}}
	}
	settings := func(name string, body map[string]any, want int) {
		s.Step(name, replay.Req{Method: "PUT", Path: "/api/admin/moderation/settings", Auth: admin.Bearer(), JSON: body, Want: want})
	}
	s.Step("the settings", replay.Req{Method: "GET", Path: "/api/admin/moderation/settings", Auth: admin.Bearer(), Want: 200})
	s.Step("a moderator may not read the settings", replay.Req{Method: "GET", Path: "/api/admin/moderation/settings", Auth: mod.Bearer(), Want: 403})

	// A pending link, then premoderation off: the open case is approved by the admin's switch.
	studySave(s, "a pending link", a, linkPolicyA, studyLink("TASKS", "https://example.org/tasks", "ALL", nil), 200)
	studySave(s, "a pending flow link", a, linkPolicyD, studyLink("TASKS", "https://example.org/tasks-lab", "FLOW", studyFlowLab), 200)
	settings("premoderation off", policy(false, 20), 200)
	studyLinks(s, "b sees the switched link", b, studySubjectPhys, studyPeriod)
	studyLinks(s, "a's links after the switch", a, studySubjectPhys, studyPeriod)
	studySave(s, "a link approved at once", a, linkPolicyB, studyLink("RECORDINGS", "https://youtube.com/playlist?list=PL123", "ALL", nil), 200)
	studySave(s, "a flow link approved at once", a, linkPolicyC, studyLink("QUEUE", "https://example.org/q", "FLOW", studyFlowLab), 200)
	studyLinks(s, "b with premoderation off", b, studySubjectPhys, studyPeriod)
	s.Step("resolved policy cases", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=RESOLVED&size=100", Auth: mod.Bearer(), Want: 200})

	// A submission limit of 2 in 24 hours: a has made 4 revisions.
	settings("a limit of 2", policy(false, 2), 200)
	studySave(s, "a fifth revision over the limit", a, linkPolicyB, studyLink("RECORDINGS", "https://youtube.com/playlist?list=PL456", "ALL", nil), 409)
	studySave(s, "a private save is not limited", a, linkPolicyB, studyLink("RECORDINGS", "https://youtube.com/playlist?list=PL456", "PRIVATE", nil), 200)
	studySave(s, "the same content is not limited", a, linkPolicyA, studyLink("TASKS", "https://example.org/tasks", "ALL", nil, "subjectName", "Физика!"), 200)

	// Invalid settings.
	settings("a report threshold of 0", policy(false, 0), 400)
	settings("a missing type", map[string]any{"policies": map[string]any{"SUBJECT_RESOURCE": policy(true, 20)["policies"].(map[string]any)["SUBJECT_RESOURCE"]}}, 400)
	settings("an unknown type", studyWith(policy(true, 20), "policies", studyWith(policy(true, 20)["policies"].(map[string]any), "OTHER", map[string]any{})), 400)
	s.Step("a moderator may not change them", replay.Req{Method: "PUT", Path: "/api/admin/moderation/settings", Auth: mod.Bearer(), JSON: policy(true, 20), Want: 403})

	// Votes down to the threshold open a VOTES case; restrictions stop voting and submitting.
	settings("back to the defaults", policy(true, 20), 200)
	s.Step("the settings at the end", replay.Req{Method: "GET", Path: "/api/admin/moderation/settings", Auth: admin.Bearer(), Want: 200})
	studyLinks(s, "b at the end", b, studySubjectPhys, studyPeriod)
	s.Step("the admin's audit of settings", replay.Req{Method: "GET", Path: "/api/admin/audit?action=MODERATION_SETTINGS_UPDATED", Auth: admin.Bearer()})
}
