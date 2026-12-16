package scenarios

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// FLOW links as their readers see them, and the moderation actions links.go does not take (votes to the threshold,
// a restriction, hiding all of an author's links, dismissing reports, undoing a decision).
//
// A reader of a FLOW link must be among the ISU members of the flow. The stand has no ISU session (no cookie is
// stored), so the member lists are seeded into the ISU cache of both databases as the ISU job would have stored them
// a moment ago: fresh lists are answered from the cache and nothing calls ISU.
const (
	isuFlowAuthor    = 320340
	isuFlowLabMate   = 320341
	isuFlowOtherLab  = 320342
	isuFlowStranger  = 320343
	isuFlowForged    = 320344 // uploads the lab flow, but ISU does not list her
	isuFlowMod       = 320345
	isuLinkModAuthor = 320350
	isuModVoter1     = 320351
	isuModVoter2     = 320352
	isuModVoter3     = 320353
	isuModMod        = 320354
	isuModMod2       = 320355
	isuModAdmin      = 320356

	linkFlowLab     = "5e7a0c10-0004-4a00-8000-000000000001"
	linkFlowLecture = "5e7a0c10-0004-4a00-8000-000000000002"
	linkFlowNarrow  = "5e7a0c10-0004-4a00-8000-000000000003"
	linkFlowWiden   = "5e7a0c10-0004-4a00-8000-000000000004"
	linkModVoted    = "5e7a0c10-0005-4a00-8000-000000000001"
	linkModSecond   = "5e7a0c10-0005-4a00-8000-000000000002"
	linkModPrivate  = "5e7a0c10-0005-4a00-8000-000000000003"
	linkModPending  = "5e7a0c10-0005-4a00-8000-000000000004"
	linkModOwn      = "5e7a0c10-0005-4a00-8000-000000000005"
)

func init() {
	replay.Register(
		replay.Scenario{Name: "links/flow-readers", Run: linksFlowReaders},
		replay.Scenario{Name: "links/moderation", Run: linksModeration},
	)
}

// studyMembers seeds a fresh ISU member list of a flow in both databases.
func studyMembers(s *replay.S, flowID int64, isus ...int) {
	s.SeedSQL(`INSERT INTO isu_flows (potok_id, members_checked_at) VALUES ($1, now())
		ON CONFLICT (potok_id) DO UPDATE SET members_checked_at = now()`, flowID)
	s.SeedSQL(`DELETE FROM isu_flow_members WHERE potok_id = $1`, flowID)
	for _, isu := range isus {
		s.SeedSQL(`INSERT INTO isu_flow_members (potok_id, isu) VALUES ($1, $2)`, flowID, isu)
	}
}

func linksFlowReaders(s *replay.S) {
	author, mate, other, stranger, forged := s.User(isuFlowAuthor), s.User(isuFlowLabMate), s.User(isuFlowOtherLab), s.User(isuFlowStranger), s.User(isuFlowForged)
	for _, u := range []*replay.Actor{author, mate, other, stranger, forged} {
		u.Enroll()
	}
	mod := s.User(isuFlowMod)
	studyStaff(s, mod, nil)
	week := func(lab int64, group string) []map[string]any {
		return studyWeeks(100, studyDate("2026-11-30"), 3, lab, group)
	}
	studySync(s, "the author's weeks", author, "2026-11-30", "2026-12-20", week(studyFlowLab, studyLabGroup), 200)
	studySync(s, "the lab mate's weeks", mate, "2026-11-30", "2026-12-20", week(studyFlowLab, studyLabGroup), 200)
	studySync(s, "the other lab's weeks", other, "2026-11-30", "2026-12-20", week(studyFlowOtherLab, studyOtherLabGroup), 200)
	studySync(s, "the forged weeks", forged, "2026-11-30", "2026-12-20", week(studyFlowLab, studyLabGroup), 200)
	studyMembers(s, studyFlowLecture, isuFlowAuthor, isuFlowLabMate, isuFlowOtherLab)
	studyMembers(s, studyFlowPractice, isuFlowAuthor, isuFlowLabMate, isuFlowOtherLab)
	studyMembers(s, studyFlowLab, isuFlowAuthor, isuFlowLabMate)
	studyMembers(s, studyFlowOtherLab, isuFlowOtherLab)

	view := func(tag string) {
		for _, u := range []struct {
			name string
			a    *replay.Actor
		}{{"the author", author}, {"the lab mate", mate}, {"the other lab", other}, {"the stranger", stranger}, {"the forged member", forged}} {
			studyLinks(s, tag+": "+u.name, u.a, studySubjectPhys, studyPeriod)
		}
	}
	aud := studyAudiences(studyFlowLab, studyLabGroup)
	studySave(s, "a lab link", author, linkFlowLab, studyLink("QUEUE", "https://example.org/lab-queue", "FLOW", studyFlowLab, "flowOptions", aud), 200)
	studySave(s, "a lecture link", author, linkFlowLecture, studyLink("RECORDINGS", "https://example.org/lectures", "FLOW", studyFlowLecture), 200)
	studySave(s, "a public link to narrow", author, linkFlowNarrow, studyLink("TASKS", "https://example.org/tasks", "ALL", nil, "flowOptions", aud), 200)
	studySave(s, "a lab link to widen later", author, linkFlowWiden, studyLink("NOTES", "https://example.org/notes", "FLOW", studyFlowLab, "flowOptions", aud), 200)
	view("pending")
	for _, c := range []struct{ v, id string }{{"labCase", linkFlowLab}, {"lectureCase", linkFlowLecture}, {"narrowCase", linkFlowNarrow}, {"widenCase", linkFlowWiden}} {
		studyCase(s, mod, c.v, c.id, "SUBMISSION")
	}
	studyDecide(s, "approve the lab link", mod, "labCase", map[string]any{"action": "APPROVE"}, 200)
	studyDecide(s, "approve the lecture link", mod, "lectureCase", map[string]any{"action": "APPROVE"}, 200)
	studyDecide(s, "narrow the public link to the practice", mod, "narrowCase", map[string]any{"action": "APPROVE", "flowId": studyFlowPractice, "note": "Только для практики"}, 200)
	studyDecide(s, "approve the link to widen", mod, "widenCase", map[string]any{"action": "APPROVE", "flowId": studyFlowLab}, 200)
	view("approved")

	// Readers act on what they see.
	vote := func(name string, a *replay.Actor, id string, value, want int) {
		s.Step(name, replay.Req{Method: "PUT", Path: "/api/links/" + id + "/vote", Auth: a.Bearer(), JSON: map[string]any{"value": value}, Want: want})
	}
	vote("the lab mate votes on the lab link", mate, linkFlowLab, 1, 200)
	vote("the other lab votes on the lab link", other, linkFlowLab, 1, 404)
	vote("the forged member votes on the lab link", forged, linkFlowLab, 1, 404)
	vote("the other lab votes on the lecture link", other, linkFlowLecture, -1, 200)
	vote("the other lab votes on the narrowed link", other, linkFlowNarrow, 1, 200)
	vote("the stranger votes on the narrowed link", stranger, linkFlowNarrow, 1, 404)
	s.Step("the lab mate pins the lab link", replay.Req{Method: "PUT", Path: "/api/subjects/9100001/links/pin", Auth: mate.Bearer(), Want: 200,
		JSON: map[string]any{"periodKey": studyPeriod, "linkId": linkFlowLab}})
	s.Step("the forged member pins the lab link", replay.Req{Method: "PUT", Path: "/api/subjects/9100001/links/pin", Auth: forged.Bearer(), Want: 404,
		JSON: map[string]any{"periodKey": studyPeriod, "linkId": linkFlowLab}})
	s.Step("the lab mate reports the lab link", replay.Req{Method: "POST", Path: "/api/links/" + linkFlowLab + "/report", Auth: mate.Bearer(), Want: 200,
		JSON: map[string]any{"reason": "BROKEN"}})

	// Widening a lab link to everybody: the lab keeps it, nobody else sees it before the review.
	studySave(s, "widen the lab link", author, linkFlowWiden, studyLink("NOTES", "https://example.org/notes", "ALL", nil, "flowOptions", aud), 200)
	view("widening pending")
	studyCase(s, mod, "widenAgain", linkFlowWiden, "SUBMISSION")
	studyDecide(s, "approve the widening", mod, "widenAgain", map[string]any{"action": "APPROVE"}, 200)
	view("widened")

	// The ISU list changes: the lab mate leaves the lab.
	studyMembers(s, studyFlowLab, isuFlowAuthor)
	studyLinks(s, "the lab mate after leaving the lab", mate, studySubjectPhys, studyPeriod)
	vote("the lab mate votes after leaving", mate, linkFlowLab, -1, 404)

	// The author moves the lecture link to the lab; the old approved content stays until the review.
	studySave(s, "the lecture link to the lab", author, linkFlowLecture, studyLink("RECORDINGS", "https://example.org/lectures", "FLOW", studyFlowLab), 200)
	studyLinks(s, "the other lab during the move", other, studySubjectPhys, studyPeriod)
	studyCase(s, mod, "moveCase", linkFlowLecture, "SUBMISSION")
	studyDecide(s, "reject the move", mod, "moveCase", map[string]any{"action": "REJECT"}, 200)
	studyLinks(s, "the other lab after the rejected move", other, studySubjectPhys, studyPeriod)
	studyLinks(s, "the author after the rejected move", author, studySubjectPhys, studyPeriod)
}

func linksModeration(s *replay.S) {
	author, v1, v2, v3 := s.User(isuLinkModAuthor), s.User(isuModVoter1), s.User(isuModVoter2), s.User(isuModVoter3)
	for _, u := range []*replay.Actor{author, v1, v2, v3} {
		u.Enroll()
	}
	mod, mod2, admin := s.User(isuModMod), s.User(isuModMod2), s.User(isuModAdmin)
	studyStaff(s, mod, admin)
	studyStaff(s, mod2, nil)
	studySync(s, "the moderator's week", mod, "2026-12-07", "2026-12-13", studyWeek(100, studyDate("2026-12-07"), studyFlowLab, studyLabGroup), 200)

	studySave(s, "a link to vote down", author, linkModVoted, studyLink("OTHER", "https://example.org/bad", "ALL", nil), 200)
	studySave(s, "a second public link", author, linkModSecond, studyLink("EXAM", "https://example.org/exam", "ALL", nil), 200)
	studySave(s, "a private link", author, linkModPrivate, studyLink("NOTES", "https://example.org/private", "PRIVATE", nil), 200)
	studyCase(s, mod, "votedCase", linkModVoted, "SUBMISSION")
	studyCase(s, mod, "secondCase", linkModSecond, "SUBMISSION")
	studyDecide(s, "approve the link to vote down", mod, "votedCase", map[string]any{"action": "APPROVE"}, 200)
	studyDecide(s, "approve the second link", mod, "secondCase", map[string]any{"action": "APPROVE"}, 200)
	studySave(s, "a pending edit of the second link", author, linkModSecond, studyLink("EXAM", "https://example.org/exam-2", "ALL", nil), 200)
	studySave(s, "a pending link", author, linkModPending, studyLink("TASKS", "https://example.org/pending", "ALL", nil), 200)

	// Undo: the moderator takes back an approval within the window, another moderator may not.
	studyCase(s, mod, "pendingCase", linkModPending, "SUBMISSION")
	res := studyDecide(s, "approve the pending link", mod, "pendingCase", map[string]any{"action": "APPROVE"}, 200)
	res.Capture("approveDecision", "data.decisions.0.id")
	s.Step("another moderator may not undo it", replay.Req{Method: "POST", Path: "/api/admin/moderation/cases/{{pendingCase}}/decisions/{{approveDecision}}/revert",
		Auth: mod2.Bearer(), Want: 403, Op: "POST /api/admin/moderation/cases/{id}/decisions/{decisionId}/revert"})
	s.Step("the moderator undoes the approval", replay.Req{Method: "POST", Path: "/api/admin/moderation/cases/{{pendingCase}}/decisions/{{approveDecision}}/revert",
		Auth: mod.Bearer(), Want: 200, Op: "POST /api/admin/moderation/cases/{id}/decisions/{decisionId}/revert"})
	s.Step("undo twice", replay.Req{Method: "POST", Path: "/api/admin/moderation/cases/{{pendingCase}}/decisions/{{approveDecision}}/revert",
		Auth: mod.Bearer(), Op: "POST /api/admin/moderation/cases/{id}/decisions/{decisionId}/revert"})
	studyLinks(s, "the author after the undo", author, studySubjectPhys, studyPeriod)
	studyLinks(s, "a voter after the undo", v1, studySubjectPhys, studyPeriod)

	// Votes to the threshold open a VOTES case; a DISMISS of its reports, a REJECT of the shown revision.
	for i, v := range []*replay.Actor{v1, v2, v3} {
		s.Step("vote down "+string(rune('1'+i)), replay.Req{Method: "PUT", Path: "/api/links/" + linkModVoted + "/vote", Auth: v.Bearer(), Want: 200,
			JSON: map[string]any{"value": -1}})
	}
	studyCase(s, mod, "votesCase", linkModVoted, "VOTES")
	s.Step("the votes case", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases/{{votesCase}}", Auth: mod.Bearer(), Want: 200,
		Op: "GET /api/admin/moderation/cases/{id}"})
	s.Step("a report of the voted link", replay.Req{Method: "POST", Path: "/api/links/" + linkModVoted + "/report", Auth: v1.Bearer(), Want: 200,
		JSON: map[string]any{"reason": "SPAM", "comment": "реклама"}})
	studyDecide(s, "dismiss the reports", mod, "votesCase", map[string]any{"action": "DISMISS"}, 200)
	s.Step("the voted link's cases", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=RESOLVED&reason=VOTES&size=100", Auth: mod.Bearer(), Want: 200})
	studySave(s, "the author restores the score by a new revision", author, linkModVoted, studyLink("OTHER", "https://example.org/better", "ALL", nil), 200)
	studyCase(s, mod, "betterCase", linkModVoted, "SUBMISSION")
	studyDecide(s, "reject the new revision", mod, "betterCase", map[string]any{"action": "REJECT", "note": "Нет"}, 200)
	studyLinks(s, "a voter after the rejection", v2, studySubjectPhys, studyPeriod)

	// A restriction of submissions: private saves and deletion still work.
	studyCase(s, mod, "secondEdit", linkModSecond, "SUBMISSION")
	studyDecide(s, "restrict without a restriction", mod, "secondEdit", map[string]any{"action": "RESTRICT_USER"}, 400)
	studyDecide(s, "restrict submissions for 7 days", mod, "secondEdit", map[string]any{"action": "RESTRICT_USER", "note": "Спам",
		"restriction": map[string]any{"capability": "SUBMIT_RESOURCES", "days": 7}}, 200)
	s.Step("the author's restrictions", replay.Req{Method: "GET", Path: "/api/users/me/restrictions", Auth: author.Bearer(), Want: 200})
	studySave(s, "a restricted public save", author, linkModPrivate, studyLink("NOTES", "https://example.org/private", "ALL", nil), 403)
	studySave(s, "a restricted private save", author, linkModPrivate, studyLink("NOTES", "https://example.org/private-2", "PRIVATE", nil), 200)
	studyDecide(s, "restrict votes forever", mod, "secondEdit", map[string]any{"action": "RESTRICT_USER",
		"restriction": map[string]any{"capability": "VOTE"}}, 200)
	s.Step("a restricted vote", replay.Req{Method: "PUT", Path: "/api/links/" + linkModVoted + "/vote", Auth: author.Bearer(), Want: 0,
		JSON: map[string]any{"value": 1}})
	s.Step("the restrictions list", replay.Req{Method: "GET", Path: "/api/admin/moderation/restrictions?active=true&size=100", Auth: mod.Bearer(), Want: 200})

	// Hide everything of the author: published links hidden, the pending edit rejected, the private link stays.
	studyDecide(s, "hide all by the author", mod, "secondEdit", map[string]any{"action": "HIDE_ALL_BY_USER", "note": "Спамер"}, 200)
	studyLinks(s, "the author after hide all", author, studySubjectPhys, studyPeriod)
	studyLinks(s, "a voter after hide all", v3, studySubjectPhys, studyPeriod)
	s.Step("the withdrawn cases of hide all", replay.Req{Method: "GET", Path: "/api/admin/moderation/cases?status=WITHDRAWN&size=100", Auth: mod.Bearer(), Want: 200})

	// A moderator's own link waits for another moderator; switching premoderation off leaves it open.
	studySave(s, "the moderator's own link", mod, linkModOwn, studyLink("MATERIALS", "https://example.org/mod-own", "FLOW", studyFlowLab), 200)
	studyCase(s, mod2, "ownCase", linkModOwn, "SUBMISSION")
	studyDecide(s, "the moderator decides her own", mod, "ownCase", map[string]any{"action": "APPROVE"}, 403)
	studyDecide(s, "another moderator approves it", mod2, "ownCase", map[string]any{"action": "APPROVE"}, 200)
	studyLinks(s, "the moderator's links", mod, studySubjectPhys, studyPeriod)
}
