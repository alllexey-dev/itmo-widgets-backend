package links

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const matchURL = "https://docs.google.com/spreadsheets/d/example/edit#gid=42"

func matchSheet() wire.LinkMatchRequest {
	return wire.LinkMatchRequest{SubjectID: testSubject, PeriodKey: testPeriod, URL: matchURL}
}

func runMatchJob(t *testing.T, w *world) {
	t.Helper()
	if err := w.m.Jobs()[0].Run(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func matchVerdict(t *testing.T, w *world, r *revision) []wire.LinkMatchOption {
	t.Helper()
	target, err := w.m.Target().Describe(w.ctx(), r.ID, w.moderator)
	if err != nil {
		t.Fatal(err)
	}
	match := target.(wire.SubjectLinkTarget).Revision.Match
	if match == nil {
		return nil
	}
	return *match
}

// Give the caller a verified group and return a synthetic export with exactly its members.
func (w *world) matchRoster(author *ports.User, id int64) string {
	w.practice(author, id)
	var csv strings.Builder
	fmt.Fprintf(&csv, "ISU\n%d\n", author.ISU)
	for range 5 {
		fmt.Fprintf(&csv, "%d\n", w.practice(w.user(), id).ISU)
	}
	return csv.String()
}

func TestMatchPreviewScopesAndPermissions(t *testing.T) {
	w := newWorld(t)
	server := apitest.New(t, w.m)
	req := matchSheet()
	post := func(req wire.LinkMatchRequest, status int) *apitest.Result {
		t.Helper()
		res := server.Do(t, "POST", "/api/links/match", req, apitest.Bearer(viewerISU))
		if res.Status != status {
			t.Fatalf("status %d instead of %d: %s", res.Status, status, res.Body)
		}
		return res
	}
	post(req, 403) // not enrolled
	viewer := &ports.User{ID: server.Enroll(viewerISU), ISU: viewerISU}
	w.users[viewer.ID] = viewer
	post(req, 403)                                         // no schedule for this subject
	w.flow(viewer, 7002, 3, "Group 1.1", testPeriod, true) // uploaded, not corroborated by ISU
	unknown := post(req, 200)
	var options []wire.LinkMatchOption
	unknown.Data(t, &options)
	if len(options) != 2 || options[1].AudienceSize != nil {
		t.Fatal("unverified audience disclosed")
	}
	assertSheetUnknown(t, options[1], "NO_AUDIENCE")
	csv := w.matchRoster(viewer, 7001)
	w.flow(viewer, 7003, 1, "Other term", "2026-2", false)
	calls := 0
	w.m.s.fetchMatch = func(ctx context.Context, id string, flows []matchFlow, students []ports.FlowMember) []wire.LinkMatchOption {
		calls++
		if db.Active(ctx) || id != "example" || len(flows) != 2 || flows[0].ID != 7001 || flows[1].ID != 7002 || flows[1].Members != nil {
			t.Fatal("wrong workbook or rosters")
		}
		return sheetSample(t, flows, students, csv)
	}
	res := post(req, 200)
	res.Data(t, &options)
	if len(options) != 3 || options[0].AudienceSize != nil || options[2].AudienceSize != nil {
		t.Fatal("union exposed a hidden roster")
	}
	assertSheetResult(t, options[1], "STRONG", 6, 6, 6, true)
	assertSheetUnknown(t, options[0], "NO_AUDIENCE")
	assertSheetUnknown(t, options[2], "NO_AUDIENCE")
	if strings.Contains(string(res.Body), "example") || strings.Contains(string(res.Body), fmt.Sprint(viewerISU)) {
		t.Fatal("URL or ISU in response")
	}
	nonGoogle := req
	nonGoogle.URL = "https://example.org/a"
	post(nonGoogle, 200).Data(t, &options)
	assertSheetUnknown(t, options[1], "NOT_GOOGLE")
	bad := req
	bad.PeriodKey = "wrong"
	post(bad, 400)
	bad = req
	bad.URL = "http://example.org/"
	post(bad, 400)
	w.restrict(viewer, wire.RestrictionCapabilitySubmitResources)
	post(req, 403)
	if calls != 1 {
		t.Fatalf("downloads: %d", calls)
	}
}

func TestMatchPreviewAndRevisionAreIndependentAndOnlyAggregatesReachModeration(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	csv := w.matchRoster(author, 7001)
	other := w.matchRoster(author, 7002)
	calls := 0
	w.m.s.fetchMatch = func(ctx context.Context, id string, flows []matchFlow, students []ports.FlowMember) []wire.LinkMatchOption {
		if db.Active(ctx) || id != "example" {
			t.Fatal("expected parsed id outside a transaction")
		}
		calls++
		return sheetSample(t, flows, students, csv)
	}
	preview, err := w.m.s.match(w.ctx(), author.ID, matchSheet())
	if err != nil {
		t.Fatal(err)
	}
	assertSheetResult(t, preview[1], "STRONG", 6, 6, 6, true)
	csv = other // the workbook changed after the preview
	opts := saveOpts{category: wire.LinkCategoryScores, url: matchURL, flowID: ptr(int64(7001))}
	saved := w.save(author, wire.LinkVisibilityFlow, opts)
	opts.id = saved.ID
	w.save(author, wire.LinkVisibilityFlow, opts) // unchanged: no new revision and no new check
	if calls != 1 || matchVerdict(t, w, w.pending(saved.ID)) != nil || len(due(t, w)) != 0 {
		t.Fatal("save downloaded the sheet, exposed the queue marker or trusted the preview")
	}
	runMatchJob(t, w)
	runMatchJob(t, w)
	if len(due(t, w)) != 0 || w.kicks != 0 || calls != 2 {
		t.Fatalf("mismatch reached ISU or extra downloads: %d", calls)
	}
	rev := w.pending(saved.ID)
	if rev.Number != 1 || rev.Match == nil || strings.Contains(string(rev.Match), fmt.Sprint(author.ISU)) || strings.Contains(string(rev.Match), "example") {
		t.Fatal("missing or unsafe verdict")
	}
	target, err := w.m.Target().Describe(w.ctx(), rev.ID, w.moderator)
	if err != nil {
		t.Fatal(err)
	}
	summaries, err := w.m.Target().Summaries(w.ctx(), []uuid.UUID{rev.ID})
	if err != nil {
		t.Fatal(err)
	}
	for _, match := range []*[]wire.LinkMatchOption{target.(wire.SubjectLinkTarget).Revision.Match, summaries[rev.ID].Revision.Match} {
		if match == nil || len(*match) != 3 {
			t.Fatal("no verdict")
		}
		assertSheetResult(t, (*match)[1], "NONE", 6, 6, 1, false)
		assertSheetResult(t, (*match)[2], "STRONG", 6, 6, 6, true)
	}
	body, err := jsonx.Marshal(w.links(author).Mine)
	if err != nil || strings.Contains(string(body), "matched") {
		t.Fatal("moderation data on an ordinary link", err)
	}
	opts.flowID = ptr(int64(7002))
	w.save(author, wire.LinkVisibilityFlow, opts)
	runMatchJob(t, w)
	checks := due(t, w)
	if len(checks) != 1 || checks[0].FlowID != 7002 || w.kicks != 1 || checks[0].RevisionID == rev.ID {
		t.Fatal("matching revision not queued")
	}
	if ok, err := w.m.IsuQueue().Approve(w.ctx(), checks[0], 6); err != nil || !ok {
		t.Fatal("ISU approval failed", err)
	}
	if w.latestApproved(saved.ID).Match == nil {
		t.Fatal("approval lost match")
	}
}

func TestMatchDoesNotFetchPrivateInvalidOrForeignSubmissions(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	w.matchRoster(author, 7001)
	other := w.user()
	w.matchRoster(other, 7001)
	opts := saveOpts{url: matchURL, category: wire.LinkCategoryScores}
	saved := w.save(author, wire.LinkVisibilityPrivate, opts)
	if w.latest(saved.ID) != nil {
		t.Fatal("private revision")
	}
	opts.id = saved.ID
	_, err := w.trySave(other, wire.LinkVisibilityAll, opts)
	wantCode(t, err, 403, "")
	opts.flowID = ptr(int64(7008))
	_, err = w.trySave(author, wire.LinkVisibilityFlow, opts)
	wantCode(t, err, 400, "audience_unavailable")
	opts.flowID = ptr(int64(7001))
	queued := w.save(author, wire.LinkVisibilityFlow, opts)
	w.restrict(author, wire.RestrictionCapabilityAll)
	_, err = w.trySave(author, wire.LinkVisibilityFlow, opts)
	wantCode(t, err, 403, "")
	runMatchJob(t, w) // unexpected workbook reads fail the test
	assertSheetUnknown(t, matchVerdict(t, w, w.pending(queued.ID))[0], "UNAVAILABLE")
}

func TestMatchLimitIsSharedWithSavesWithoutBlockingManualReview(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	csv := w.matchRoster(author, 7001)
	calls := 0
	w.m.s.fetchMatch = func(_ context.Context, _ string, flows []matchFlow, students []ports.FlowMember) []wire.LinkMatchOption {
		calls++
		return sheetSample(t, flows, students, csv)
	}
	for range matchesPerHour {
		if _, err := w.m.s.match(w.ctx(), author.ID, matchSheet()); err != nil {
			t.Fatal(err)
		}
	}
	_, err := w.m.s.match(w.ctx(), author.ID, matchSheet())
	wantCode(t, err, 429, "")
	saved := w.save(author, wire.LinkVisibilityFlow, saveOpts{url: matchURL, flowID: ptr(int64(7001))})
	runMatchJob(t, w)
	assertSheetUnknown(t, matchVerdict(t, w, w.pending(saved.ID))[1], "RATE_LIMITED")
	if len(due(t, w)) != 0 || w.kicks != 0 || calls != matchesPerHour {
		t.Fatal("rate limit changed the save or triggered ISU")
	}
	w.clock.Advance(time.Hour)
	if _, err := w.m.s.match(w.ctx(), author.ID, matchSheet()); err != nil || calls != matchesPerHour+1 {
		t.Fatal("limit did not reset", err)
	}
}

func TestUnknownSheetNeedsAModeratorOnlyWithPremoderation(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	w.matchRoster(author, 7001)
	opts := saveOpts{url: "https://example.org/file", category: wire.LinkCategoryScores, flowID: ptr(int64(7001))}
	pending := w.save(author, wire.LinkVisibilityFlow, opts)
	runMatchJob(t, w)
	assertSheetUnknown(t, matchVerdict(t, w, w.pending(pending.ID))[1], "NOT_GOOGLE")
	if len(due(t, w)) != 0 || w.kicks != 0 {
		t.Fatal("unknown scores sheet queued")
	}
	w.premoderation(false)
	opts.url = "https://example.org/other"
	approved := w.save(author, wire.LinkVisibilityFlow, opts)
	if approved.Status != wire.SubjectLinkStatusPublished {
		t.Fatal("premoderation setting ignored")
	}
	runMatchJob(t, w)
	assertSheetUnknown(t, matchVerdict(t, w, w.latestApproved(approved.ID))[1], "NOT_GOOGLE")
}

func TestMatchRechecksSubmitPermissionAfterTheDownload(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	csv := w.matchRoster(author, 7001)
	w.m.s.fetchMatch = func(_ context.Context, _ string, flows []matchFlow, students []ports.FlowMember) []wire.LinkMatchOption {
		w.restrict(author, wire.RestrictionCapabilitySubmitResources)
		return sheetSample(t, flows, students, csv)
	}
	saved := w.save(author, wire.LinkVisibilityFlow, saveOpts{url: matchURL, flowID: ptr(int64(7001))})
	runMatchJob(t, w)
	assertSheetUnknown(t, matchVerdict(t, w, w.pending(saved.ID))[0], "UNAVAILABLE")
	if len(due(t, w)) != 0 || w.kicks != 0 {
		t.Fatal("the restriction arrived before the match was recorded")
	}
}

func TestMatchRefusesTooManyFlowsAndLimitsConcurrentWork(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	w.matchRoster(author, 7001)
	for range maxConcurrentMatches {
		w.m.s.matchSlots <- struct{}{}
	}
	options, err := w.m.s.match(w.ctx(), author.ID, matchSheet())
	if err != nil || len(options) != 2 {
		t.Fatal("missing verdict on saturation", err)
	}
	assertSheetUnknown(t, options[1], "UNAVAILABLE")
	for range maxConcurrentMatches {
		<-w.m.s.matchSlots
	}
	for n := range maxFlowOptions {
		w.flow(author, int64(8000+n), 1, "Class", testPeriod, true)
	}
	_, err = w.m.s.match(w.ctx(), author.ID, matchSheet())
	wantCode(t, err, 400, "Too many subject flows")
}

func TestMatchRateLimitedResponse(t *testing.T) {
	w := newWorld(t)
	server := apitest.New(t, w.m)
	author := &ports.User{ID: server.Enroll(viewerISU), ISU: viewerISU}
	w.users[author.ID] = author
	w.practice(author, 7001)
	for range matchesPerHour {
		if _, err := w.m.s.match(w.ctx(), author.ID, matchSheet()); err != nil {
			t.Fatal(err)
		}
	}
	res := server.Do(t, "POST", "/api/links/match", matchSheet(), apitest.Bearer(viewerISU))
	if res.Status != 429 || !strings.Contains(string(res.Body), `"code":"rate_limited"`) {
		t.Fatal(res.Status)
	}
}

func TestMatchEstimatesEveryoneFromStudentsOfOtherFlows(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	csv := w.matchRoster(author, 7001) // six students
	for range 14 {                     // of flows the author is not in, known only from their schedules
		w.flow(w.user(), 7050, 3, "Group 9.1", testPeriod, true)
	}
	w.flow(w.user(), 7051, 3, "Last year", "2025-1", true)
	w.m.s.fetchMatch = func(_ context.Context, _ string, flows []matchFlow, students []ports.FlowMember) []wire.LinkMatchOption {
		return sheetSample(t, flows, students, csv)
	}
	options, err := w.m.s.match(w.ctx(), author.ID, matchSheet())
	if err != nil {
		t.Fatal(err)
	}
	assertSheetResult(t, options[0], "NONE", 14, 6, 0, false) // the author's six are not in the sample
	assertSheetResult(t, options[1], "STRONG", 6, 6, 6, true)
}
