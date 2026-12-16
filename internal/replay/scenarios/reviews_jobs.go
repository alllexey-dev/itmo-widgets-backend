package scenarios

import (
	"fmt"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
)

// The Reviews sync and the AI summaries (docs/ops/reviews-sync.md, docs/ops/ai-summaries.md). Both are off unless
// the stand runs with REPLAY_REVIEWS_SYNC=true and REPLAY_AI_SUMMARY=true (deploy/replay/compose.yaml); the scenario
// reads the switches from the admin pages and checks the off behavior of every route, or runs the jobs against the
// canned Reviews project and Gemini of the fake.
//
// Made-up ISU numbers of this file: 320550-320569 (the Reviews teachers 320555-320558 are in fake/reviews_project.go).
const (
	reviewsIsuJobAdmin  = 320550
	reviewsIsuJobViewer = 320551
	reviewsIsuJobAuthor = 320552
)

const reviewsJobWait = 60 * time.Second

func init() {
	replay.Register(replay.Scenario{Name: "reviews/sync-and-summaries", Run: reviewsJobs})
}

// reviewsAll holds when every check holds.
func reviewsAll(checks ...func(*replay.Resp) bool) func(*replay.Resp) bool {
	return func(r *replay.Resp) bool {
		for _, c := range checks {
			if !c(r) {
				return false
			}
		}
		return true
	}
}

func reviewsJobs(s *replay.S) {
	admin := reviewsAdmin(s, reviewsIsuJobAdmin)
	viewer := s.User(reviewsIsuJobViewer)
	viewer.Enroll()
	ab, vb := admin.Bearer(), viewer.Bearer()
	syncPage := replay.Req{Method: "GET", Path: "/api/admin/reviews/sync", Auth: ab, Want: 200}
	aiPage := replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries", Auth: ab, Want: 200}
	teachers := replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers", Auth: ab, Want: 200}
	levels := replay.Req{Method: "GET", Path: "/api/teachers/summary-levels?isu=320555&isu=320556&isu=320558", Auth: vb, Want: 200}
	sync := s.Step("the sync page", syncPage)
	ai := s.Step("the summaries page", aiPage)
	s.Step("the summary teachers", teachers)
	s.Step("the summary teachers, failed", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers?status=FAILED", Auth: ab, Want: 200})
	s.Step("the summary teachers, a bad status", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers?status=GONE", Auth: ab, Want: 400})
	s.Step("the summary teachers, size 101", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers?size=101", Auth: ab, Want: 400})
	s.Step("an admin stores the Gemini key", replay.Req{Method: "PUT", Path: "/api/admin/system/credentials/GEMINI_API_KEY", Auth: ab,
		JSON: map[string]any{"value": fake.GeminiKey}, Want: 200})
	syncOn := sync.Str(replay.Kotlin, "data.enabled") == "true" && sync.Str(replay.Go, "data.enabled") == "true"
	aiOn := ai.Str(replay.Kotlin, "data.enabled") == "true" && ai.Str(replay.Go, "data.enabled") == "true"

	if !syncOn {
		s.Step("a sync while it is off", replay.Req{Method: "POST", Path: "/api/admin/reviews/sync", Auth: ab, Want: 409})
		// Copies as a sync would have stored them, so the summaries have input.
		for i, text := range []string{"Лекции интересные, спрашивает теорию.", "Много лабораторных, но понятно.",
			"Объясняет понятно, отвечает быстро.", "Строгий на защитах.", "Даёт бонусные баллы."} {
			reviewsSeedCopy(s, fmt.Sprintf("5f1d0a52-3205-4a16-8000-00000032055%d", i), int64(93205550+i), 320555, "Физика",
				"до 2024", nil, 2024, text, false)
		}
	} else {
		reviewsSyncRuns(s, ab, syncPage)
	}
	s.Step("the copies of the first teacher", replay.Req{Method: "GET", Path: reviewsPath(320555, ""), Auth: vb, Want: 200})
	s.Step("the copies of the second teacher", replay.Req{Method: "GET", Path: reviewsPath(320556, ""), Auth: vb, Want: 200})
	s.Step("the sync page after", syncPage)

	if !aiOn {
		s.Step("a summary run while it is off", replay.Req{Method: "POST", Path: "/api/admin/reviews/summaries/run", Auth: ab, Want: 409})
		s.Step("a regeneration while it is off", replay.Req{Method: "POST", Path: "/api/admin/reviews/summaries/320555/regenerate",
			Op: "POST /api/admin/reviews/summaries/{isu}/regenerate", Auth: ab})
		s.Step("hide a summary that does not exist", replay.Req{Method: "PUT", Path: "/api/admin/reviews/summaries/320555/hidden",
			Op: "PUT /api/admin/reviews/summaries/{isu}/hidden", Auth: ab, JSON: map[string]any{"hidden": true}})
		s.Step("the summary page while it is off", aiPage)
		s.Step("no levels", levels)
		return
	}
	reviewsSummaryRuns(s, ab, vb, aiPage, teachers, levels)
}

func reviewsSyncRuns(s *replay.S, ab replay.Auth, syncPage replay.Req) {
	start := replay.Req{Method: "POST", Path: "/api/admin/reviews/sync", Auth: ab, Want: 200}
	done := func(outcome string) func(*replay.Resp) bool {
		return reviewsAll(reviewsField("data.running", "false"), reviewsField("data.lastOutcome", outcome))
	}
	s.Step("start a sync", start)
	s.Step("a second start while it runs", replay.Req{Method: "POST", Path: "/api/admin/reviews/sync", Auth: ab})
	s.Await("the first sync", syncPage, reviewsJobWait, done("UPDATED"), "reviews.work.gd")
	s.Step("start again: the registry did not change", start)
	s.Await("the second sync", syncPage, reviewsJobWait, done("UNCHANGED"), "reviews.work.gd")

	// A newer registry without the second teacher and a changed first one: a review changes, one is new, the rest of
	// the second teacher's are removed.
	reg := `{"original":{"Отзывов Тест Первый":320555,"Отзывов Тест Четвёртый":320558},"normalized":{}}`
	s.Stub(reviewsStub("/registry", 200, reg, map[string]string{"ETag": `"replay-registry-2"`}))
	first := `{"id":320555,"name":"Отзывов Тест Первый","comments":[` +
		`{"id":93205551,"date":"12:18 25.01.2025","text":"Лекции интересные, экзамен строгий.","subject":{"title":"Физика"},"source":null},` +
		`{"id":93205553,"date":"весной","text":"Объясняет понятно, отвечает в чате быстро.","subject":null,"source":null},` +
		`{"id":93205557,"date":"до 2025","text":"Новый отзыв после обновления реестра.","subject":null,"source":null}]}`
	s.Stub(reviewsStub("/teacher/320555", 200, first, nil))
	s.Step("start a sync of the newer registry", start)
	s.Await("the third sync", syncPage, reviewsJobWait, done("UPDATED"), "reviews.work.gd")

	// The upstream fails: nothing is applied and the ETag stays.
	s.Stub(reviewsStub("/registry", 200, reg, map[string]string{"ETag": `"replay-registry-3"`}))
	s.Stub(reviewsStub("/teacher/320558", 503, `{"detail":"down"}`, nil))
	s.Step("start a sync that fails", start)
	s.Await("the failed sync", syncPage, reviewsJobWait, done("FAILED"), "reviews.work.gd")
	s.ClearStubs()
}

func reviewsStub(p string, status int, body string, header map[string]string) fake.Stub {
	if header == nil {
		header = map[string]string{}
	}
	header["Content-Type"] = "application/json"
	return fake.Stub{Host: "reviews.work.gd", Method: "GET", Path: p, Status: status, Body: body, Header: header}
}

func reviewsSummaryRuns(s *replay.S, ab, vb replay.Auth, aiPage, teachers, levels replay.Req) {
	author := s.User(reviewsIsuJobAuthor)
	author.Enroll()
	run := replay.Req{Method: "POST", Path: "/api/admin/reviews/summaries/run", Auth: ab, Want: 200}
	finished := func(outcome string) func(*replay.Resp) bool {
		return reviewsAll(reviewsField("data.running", "false"), reviewsField("data.lastOutcome", outcome))
	}
	hosts := []string{"generativelanguage.googleapis.com"}
	s.Step("start a summary run", run)
	s.Step("a second start while it runs", replay.Req{Method: "POST", Path: "/api/admin/reviews/summaries/run", Auth: ab})
	s.Await("the first run", aiPage, reviewsJobWait, finished("COMPLETED"), hosts...)
	s.Step("the teachers after the run", teachers)
	s.Step("the summary in the list", replay.Req{Method: "GET", Path: reviewsPath(320555, ""), Auth: vb, Want: 200})
	s.Step("the summary of three reviews", replay.Req{Method: "GET", Path: reviewsPath(320556, ""), Auth: vb, Want: 200})
	s.Step("the levels", levels)

	s.Step("hide the first summary", replay.Req{Method: "PUT", Path: "/api/admin/reviews/summaries/320555/hidden",
		Op: "PUT /api/admin/reviews/summaries/{isu}/hidden", Auth: ab, JSON: map[string]any{"hidden": true}, Want: 200})
	s.Step("hidden from users", replay.Req{Method: "GET", Path: reviewsPath(320555, ""), Auth: vb, Want: 200})
	s.Step("the hidden teachers", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers?status=HIDDEN", Auth: ab, Want: 200})
	s.Step("show it again", replay.Req{Method: "PUT", Path: "/api/admin/reviews/summaries/320555/hidden",
		Op: "PUT /api/admin/reviews/summaries/{isu}/hidden", Auth: ab, JSON: map[string]any{"hidden": false}, Want: 200})
	s.Step("hide a teacher without a summary", replay.Req{Method: "PUT", Path: "/api/admin/reviews/summaries/320569/hidden",
		Op: "PUT /api/admin/reviews/summaries/{isu}/hidden", Auth: ab, JSON: map[string]any{"hidden": true}})
	s.Step("regenerate the first", replay.Req{Method: "POST", Path: "/api/admin/reviews/summaries/320555/regenerate",
		Op: "POST /api/admin/reviews/summaries/{isu}/regenerate", Auth: ab, Want: 200})
	s.Await("the second run: the request and the rejected one again", aiPage, reviewsJobWait, reviewsField("data.running", "false"), hosts...)
	s.Step("start a run over the budget", run)
	s.Await("the budget is spent", aiPage, reviewsJobWait, finished("BUDGET_EXHAUSTED"), hosts...)
	s.Step("the failed teachers", replay.Req{Method: "GET", Path: "/api/admin/reviews/summaries/teachers?status=FAILED", Auth: ab, Want: 200})
	s.Step("regenerate a teacher without input", replay.Req{Method: "POST", Path: "/api/admin/reviews/summaries/320569/regenerate",
		Op: "POST /api/admin/reviews/summaries/{isu}/regenerate", Auth: ab})
	s.Step("the levels after", levels)
}
