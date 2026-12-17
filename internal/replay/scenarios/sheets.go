package scenarios

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Sheet rules of shared Google sheets (docs/contracts/sheet-rules.md). The stand runs both backends with the
// production default SHEET_RULES_ENABLED=false and no analyzer socket, so POST answers sheet_rules_disabled and the
// job never runs. What the GET answers for each stored state is compared by seeding sheet_rules rows in both
// databases, as the job would have left them.
const (
	isuSheetAuthor   = 320360
	isuSheetViewer   = 320361
	isuSheetStranger = 320362
	isuSheetMod      = 320363
	isuSheetAdmin    = 320364

	sheetReady        = "1ReplaySheetReadyAAAAAAAAAAAAAAAAAAAAAAAAAA"
	sheetFailed       = "1ReplaySheetFailedAAAAAAAAAAAAAAAAAAAAAAAAA"
	sheetInsufficient = "1ReplaySheetInsufficientAAAAAAAAAAAAAAAAAAA"
	sheetPending      = "1ReplaySheetPendingAAAAAAAAAAAAAAAAAAAAAAAA"
	sheetNone         = "1ReplaySheetNoneAAAAAAAAAAAAAAAAAAAAAAAAAAA"

	linkSheetReady   = "5e7a0c10-0006-4a00-8000-000000000001"
	linkSheetDrive   = "5e7a0c10-0006-4a00-8000-000000000002"
	linkSheetNone    = "5e7a0c10-0006-4a00-8000-000000000003"
	linkSheetPending = "5e7a0c10-0006-4a00-8000-000000000004"
	linkSheetInsuff  = "5e7a0c10-0006-4a00-8000-000000000005"
	linkSheetPrivate = "5e7a0c10-0006-4a00-8000-000000000006"
	linkSheetWaiting = "5e7a0c10-0006-4a00-8000-000000000007"
	linkSheetPlain   = "5e7a0c10-0006-4a00-8000-000000000008"
	linkSheetFlow    = "5e7a0c10-0006-4a00-8000-000000000009"
	linkSheetEdited  = "5e7a0c10-0006-4a00-8000-00000000000a"
)

// studyRule is a rule as the analyzer returns it (the contract sample), with a few number literals jsonb keeps.
const studyRule = `{"schema_version": 1, "decision": "mixed", "summary": "Сумма баллов за работы и экзамен",
 "tabs": [{"sheet": "Группа 1", "gid": "0", "role": "active_roster"}, {"sheet": "Шаблон", "gid": null, "role": "template"}],
 "routes": [{"id": "r1", "purpose": "current_accumulated", "kind": "compute", "sheet": "Группа 1", "gid": "0",
   "identity": [{"sheet": "Группа 1", "gid": "0", "isu_column": "B", "name_column": "C", "first_student_row": 4}],
   "source": null,
   "calculation": {"op": "sum", "args": [{"op": "cell", "sheet": "Группа 1", "gid": "0", "column": "D"},
     {"op": "round", "arg": {"op": "cell", "sheet": "Группа 1", "gid": "0", "column": "E"}, "digits": 1},
     {"op": "number", "value": 0.5}, {"op": "number", "value": 2.50}, {"op": "number", "value": 10}, {"op": "number", "value": 1e2}]},
   "blank_policy": "ignore_blank_inputs", "explanation": "Сумма работ и бонуса", "review_required": true, "warnings": []},
  {"id": "r2", "purpose": "official_total", "kind": "direct", "sheet": "Группа 1", "gid": "0",
   "identity": [{"sheet": "Группа 1", "gid": "0", "isu_column": null, "name_column": "C", "first_student_row": 4}],
   "source": {"sheet": "Группа 1", "gid": "0", "column": "R"}, "calculation": null, "blank_policy": "preserve",
   "explanation": "Итог преподавателя", "review_required": true, "warnings": ["Итог может быть 0 при недопуске"]}]}`

const studyFingerprint = "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef"

func init() {
	replay.Register(replay.Scenario{Name: "sheets/rules", Run: sheetsRules})
}

func sheetsRules(s *replay.S) {
	author, viewer, stranger := s.User(isuSheetAuthor), s.User(isuSheetViewer), s.User(isuSheetStranger)
	for _, u := range []*replay.Actor{author, viewer, stranger} {
		u.Enroll()
	}
	mod, admin := s.User(isuSheetMod), s.User(isuSheetAdmin)
	studyStaff(s, mod, admin)
	week := studyWeek(100, studyDate("2026-12-07"), studyFlowLab, studyLabGroup)
	studySync(s, "the author's week", author, "2026-12-07", "2026-12-13", week, 200)
	studySync(s, "the viewer's week", viewer, "2026-12-07", "2026-12-13", week, 200)
	studyMembers(s, studyFlowLab, isuSheetAuthor, isuSheetViewer)

	sheet := func(id string) string { return "https://docs.google.com/spreadsheets/d/" + id + "/edit#gid=0" }
	public := []struct{ name, id, url, category string }{
		{"a ready sheet", linkSheetReady, sheet(sheetReady), "SCORES"},
		{"a failed sheet on Drive", linkSheetDrive, "https://drive.google.com/file/d/" + sheetFailed + "/view?usp=sharing", "SCORES"},
		{"a sheet nobody asked about", linkSheetNone, sheet(sheetNone), "QUEUE"},
		{"a pending sheet", linkSheetPending, sheet(sheetPending), "SCORES"},
		{"an insufficient sheet", linkSheetInsuff, sheet(sheetInsufficient), "MATERIALS"},
		{"a page that is no sheet", linkSheetPlain, "https://example.org/scores", "SCORES"},
		{"a sheet to edit", linkSheetEdited, sheet(sheetReady), "SCORES"},
	}
	for _, l := range public {
		studySave(s, l.name, author, l.id, studyLink(l.category, l.url, "ALL", nil), 200)
		studyCase(s, mod, "case", l.id, "SUBMISSION")
		studyDecide(s, "approve "+l.name, mod, "case", map[string]any{"action": "APPROVE"}, 200)
	}
	studySave(s, "a sheet for the lab", author, linkSheetFlow, studyLink("SCORES", sheet(sheetReady), "FLOW", studyFlowLab), 200)
	studyCase(s, mod, "case", linkSheetFlow, "SUBMISSION")
	studyDecide(s, "approve the lab's sheet", mod, "case", map[string]any{"action": "APPROVE"}, 200)
	studySave(s, "a private sheet", author, linkSheetPrivate, studyLink("SCORES", sheet(sheetReady), "PRIVATE", nil), 200)
	studySave(s, "a sheet waiting for review", author, linkSheetWaiting, studyLink("SCORES", sheet(sheetReady), "ALL", nil), 200)
	// An approved sheet whose pending edit points elsewhere: the approved revision decides.
	studySave(s, "edit the sheet to a page", author, linkSheetEdited, studyLink("SCORES", "https://example.org/other", "ALL", nil), 200)

	get := func(name string, a *replay.Actor, id string, want int) {
		s.Step(name, replay.Req{Method: "GET", Path: "/api/links/" + id + "/sheet-rule", Auth: a.Bearer(), Want: want})
	}
	post := func(name string, a *replay.Actor, id string, want int) {
		s.Step(name, replay.Req{Method: "POST", Path: "/api/links/" + id + "/sheet-rule", Auth: a.Bearer(), Want: want})
	}
	get("nothing stored: the viewer", viewer, linkSheetReady, 200)
	get("nothing stored: the author", author, linkSheetReady, 200)
	post("a request while disabled", viewer, linkSheetReady, 409)
	post("a request of a page while disabled", viewer, linkSheetPlain, 409)
	post("a request of the private sheet while disabled", stranger, linkSheetPrivate, 409)

	// The stored states, as the job leaves them.
	seed := func(id, status string, rule *string, fingerprint *string, analyzed *string, lastError *string, attempts int) {
		var model *string
		if fingerprint != nil {
			m := "claude-sonnet-5-5"
			model = &m
		}
		s.SeedSQL(`INSERT INTO sheet_rules (sheet_id, status, rule, fingerprint, model, attempts, last_error, requested_at, checked_at, analyzed_at, updated_at)
			VALUES ($1, $2, $3::jsonb, $4, $8, $5, $6, '2026-12-15T08:00:00Z', $7::timestamptz, $7::timestamptz, '2026-12-15T08:01:00.5Z')`,
			id, status, rule, fingerprint, attempts, lastError, analyzed, model)
	}
	ptr := func(v string) *string { return &v }
	seed(sheetReady, "READY", ptr(studyRule), ptr(studyFingerprint), ptr("2026-12-15T08:00:59.120Z"), nil, 0)
	seed(sheetFailed, "FAILED", nil, nil, nil, ptr("closed"), 0)
	seed(sheetInsufficient, "INSUFFICIENT", nil, ptr(studyFingerprint), ptr("2026-12-14T21:00:00Z"), ptr("insufficient"), 0)
	seed(sheetPending, "PENDING", ptr(studyRule), ptr(studyFingerprint), ptr("2026-12-01T10:00:00.000001Z"), ptr("busy"), 2)

	get("ready: the viewer", viewer, linkSheetReady, 200)
	get("ready: the author", author, linkSheetReady, 200)
	get("ready: the stranger", stranger, linkSheetReady, 200)
	get("ready through the lab's link", viewer, linkSheetFlow, 200)
	get("the lab's link for the stranger", stranger, linkSheetFlow, 404)
	get("failed, through Drive", viewer, linkSheetDrive, 200)
	get("insufficient", viewer, linkSheetInsuff, 200)
	get("pending with the old rule", viewer, linkSheetPending, 200)
	get("none", viewer, linkSheetNone, 200)
	get("a page that is no sheet", viewer, linkSheetPlain, 409)
	get("the approved sheet under a pending edit", viewer, linkSheetEdited, 200)
	get("the private sheet: the author", author, linkSheetPrivate, 404)
	get("the private sheet: the viewer", viewer, linkSheetPrivate, 404)
	get("the sheet waiting for review: the author", author, linkSheetWaiting, 404)
	get("the sheet waiting for review: the viewer", viewer, linkSheetWaiting, 404)
	get("an unknown link", viewer, linkUnknown, 404)
	get("a link id that is not a UUID", viewer, "sheet", 400)
	post("a request of the ready sheet while disabled", viewer, linkSheetReady, 409)
	post("a request of an unknown link", viewer, linkUnknown, 409)
	post("a request with a bad id", viewer, "sheet", 400)
	s.Step("a rule anonymously", replay.Req{Method: "GET", Path: "/api/links/" + linkSheetReady + "/sheet-rule", Auth: replay.Anonymous, Want: 401})

	web := viewer.ConnectWeb("web")
	s.Step("a rule through the web", replay.Req{Method: "GET", Path: "/api/links/" + linkSheetReady + "/sheet-rule", Auth: web, Want: 200})
	s.Step("a request through the web", replay.Req{Method: "POST", Path: "/api/links/" + linkSheetReady + "/sheet-rule",
		Auth: web.WithHeader("X-Web-Request", "1"), Want: 409})
	agent := viewer.ConnectAgent("agent", nil)
	s.Step("a rule through an agent", replay.Req{Method: "GET", Path: "/api/links/" + linkSheetReady + "/sheet-rule", Auth: agent})

	// A moderator hides the ready link: the rule follows the link.
	studyCase(s, mod, "none", linkSheetEdited, "SUBMISSION")
	studyDecide(s, "hide the edited sheet", mod, "none", map[string]any{"action": "HIDE"}, 200)
	get("the hidden sheet: the viewer", viewer, linkSheetEdited, 404)
	get("the hidden sheet: the author", author, linkSheetEdited, 0)

	s.Step("the admin's sheet rules", replay.Req{Method: "GET", Path: "/api/admin/system/sheet-rules", Auth: admin.Bearer(), Want: 200})
	s.Step("a moderator's sheet rules", replay.Req{Method: "GET", Path: "/api/admin/system/sheet-rules", Auth: mod.Bearer(), Want: 403})
}
