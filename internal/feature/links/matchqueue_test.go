package links

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestMatchPUTReturnsAndCanBeRepeatedWhileTheWorkbookIsBlocked(t *testing.T) {
	w := newWorld(t)
	jobs := sched.New(w.clock, nil, nil)
	deps := w.deps()
	deps.Trigger = jobs.Trigger
	w.m = New(deps)
	job := w.m.Jobs()[0]
	if job.Scope != sched.Leader || job.Every <= 0 {
		t.Fatal("matches need a leader tick")
	}
	if err := jobs.Add(job); err != nil {
		t.Fatal(err)
	}
	jobs.StartManual(t.Context())
	defer jobs.Stop(context.Background())
	server := apitest.New(t, w.m)
	author := &ports.User{ID: server.Enroll(viewerISU), ISU: viewerISU, Name: ptr("Synthetic user")}
	if _, err := w.db.Pool().Exec(t.Context(), `INSERT INTO users (id, isu, name, created_at) VALUES ($1, $2, $3, $4)`,
		author.ID, author.ISU, author.Name, testNow); err != nil {
		t.Fatal(err)
	}
	w.users[author.ID] = author
	w.matchRoster(author, 7001)
	viewer := w.practice(w.user(), 7001)
	deadline, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	started, release := make(chan struct{}), make(chan struct{})
	reads := 0
	w.m.s.fetchMatch = func(ctx context.Context, _ string, _ []matchFlow, _ []ports.FlowMember) []wire.LinkMatchOption {
		reads++
		if reads == 1 {
			close(started)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-deadline.Done():
			t.Error("PUT waited for the workbook")
			return nil
		case <-release:
			return []wire.LinkMatchOption{{FlowID: ptr(int64(7001)), Level: "STRONG"}}
		}
	}
	id := uuid.New()
	req := wire.SaveSubjectLinkRequest{SubjectID: testSubject, SubjectName: "Subject", PeriodKey: testPeriod,
		URL: matchURL, Category: wire.LinkCategoryScores, Visibility: wire.LinkVisibilityFlow, FlowID: ptr(int64(7001))}
	put := func() {
		t.Helper()
		result := server.Do(t, "PUT", "/api/links/"+id.String(), req, apitest.Bearer(author.ISU))
		if result.Status != 200 {
			t.Fatalf("PUT: %d %s", result.Status, result.Body)
		}
		var saved wire.SubjectLink
		result.Data(t, &saved)
		if saved.ID != id || saved.Status != wire.SubjectLinkStatusPending {
			t.Fatal("expected a pending submission")
		}
	}
	put()
	select {
	case <-started: // No scheduled tick yet: the committed PUT kicked the worker.
	case <-deadline.Done():
		t.Fatal("missing post-commit kick")
	}
	put()
	rev := w.pending(id)
	if rev.Number != 1 || matchVerdict(t, w, rev) != nil || len(w.links(viewer).Shared) != 0 || len(due(t, w)) != 0 {
		t.Fatal("the pending check became visible, was duplicated or bypassed moderation")
	}
	close(release)
	if err := jobs.WaitIdle(deadline); err != nil {
		t.Fatal(err)
	}
	runMatchJob(t, w)
	checks := due(t, w)
	if reads != 1 || w.kicks != 1 || len(checks) != 1 || checks[0].RevisionID != rev.ID || len(w.links(viewer).Shared) != 0 {
		t.Fatal("a positive match should only queue one ISU check, not publish")
	}
	if ok, err := w.m.IsuQueue().Approve(t.Context(), checks[0], 7); err != nil || !ok || len(w.links(viewer).Shared) != 1 {
		t.Fatal("the verified link was not published", err)
	}
}

func TestMatchIgnoresResultsOvertakenByAnEditOrModeration(t *testing.T) {
	for _, action := range []string{"delete", "private", "edit", "approve", "reject", "hide", "revert", "delete account"} {
		t.Run(action, func(t *testing.T) {
			w := newWorld(t)
			author, viewer := w.user(), w.user()
			csv := w.matchRoster(author, 7001)
			w.premoderation(false)
			old := w.save(author, wire.LinkVisibilityAll, saveOpts{})
			w.premoderation(true)
			w.save(author, wire.LinkVisibilityFlow, saveOpts{id: old.ID, url: matchURL, flowID: ptr(int64(7001))})
			rev := w.pending(old.ID)
			reads := 0
			w.m.s.fetchMatch = func(ctx context.Context, _ string, flows []matchFlow, students []ports.FlowMember) []wire.LinkMatchOption {
				reads++
				if got := w.links(viewer).Shared; len(got) != 1 || got[0].URL != old.URL {
					t.Fatal("the previous approved version was not preserved")
				}
				switch action {
				case "delete":
					if err := w.m.s.delete(ctx, author.ID, old.ID); err != nil {
						t.Fatal(err)
					}
				case "private":
					w.save(author, wire.LinkVisibilityPrivate, saveOpts{id: old.ID, url: matchURL})
				case "edit":
					w.save(author, wire.LinkVisibilityAll, saveOpts{id: old.ID})
				case "approve":
					w.decideLink(old.ID, wire.ModerationActionApprove, nil)
				case "reject":
					w.decideLink(old.ID, wire.ModerationActionReject, nil)
				case "hide":
					w.decideLink(old.ID, wire.ModerationActionHide, nil)
				case "revert":
					if err := w.revert(w.decideLink(old.ID, wire.ModerationActionReject, nil)); err != nil {
						t.Fatal(err)
					}
				case "delete account":
					if err := w.db.InTx(ctx, func(ctx context.Context) error {
						_, err := w.m.AccountDeletion().DeleteAccount(ctx, author.ID, viewer.ID, w.clock.Now())
						return err
					}); err != nil {
						t.Fatal(err)
					}
				}
				return sheetSample(t, flows, students, csv)
			}
			runMatchJob(t, w)
			runMatchJob(t, w)
			stored, err := w.m.s.st.findRevision(t.Context(), rev.ID)
			if err != nil || (stored != nil && stored.Match != nil) || reads != 1 || w.kicks != 0 || len(due(t, w)) != 0 {
				t.Fatal("a stale result changed the revision or queued ISU", err)
			}
		})
	}
}

type withdrawingReader struct {
	readersOf
	withdraw func()
}

func (r withdrawingReader) MatchMembers(ctx context.Context, owner uuid.UUID, ids []int64) (map[int64][]ports.FlowMember, error) {
	members, err := r.readersOf.MatchMembers(ctx, owner, ids)
	r.withdraw()
	return members, err
}

func TestMatchWithdrawalDuringRosterLoadStopsDownload(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	w.matchRoster(author, 7001)
	saved := w.save(author, wire.LinkVisibilityFlow, saveOpts{url: matchURL, flowID: ptr(int64(7001))})
	w.m.s.readers = withdrawingReader{readersOf{w}, func() {
		w.save(author, wire.LinkVisibilityPrivate, saveOpts{id: saved.ID, url: matchURL})
	}}
	runMatchJob(t, w) // unexpected workbook reads fail the test
	if w.pending(saved.ID) != nil || len(due(t, w)) != 0 {
		t.Fatal("a withdrawn check survived")
	}
}

type failedRosterRead struct {
	readersOf
	failure error
}

func (r failedRosterRead) MatchMembers(context.Context, uuid.UUID, []int64) (map[int64][]ports.FlowMember, error) {
	return nil, r.failure
}

func TestMatchRetriesAfterRosterCacheError(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	csv := w.matchRoster(author, 7001)
	saved := w.save(author, wire.LinkVisibilityFlow, saveOpts{url: matchURL, flowID: ptr(int64(7001))})
	failure := errors.New("roster cache unavailable")
	w.m.s.readers = failedRosterRead{readersOf{w}, failure}
	if err := w.m.Jobs()[0].Run(t.Context()); !errors.Is(err, failure) {
		t.Fatal("wanted a retryable database error, got", err)
	}
	if matchVerdict(t, w, w.pending(saved.ID)) != nil || len(due(t, w)) != 0 {
		t.Fatal("roster cache error finished the check")
	}
	w.m.s.readers = readersOf{w}
	w.m.s.fetchMatch = func(_ context.Context, _ string, flows []matchFlow, students []ports.FlowMember) []wire.LinkMatchOption {
		return sheetSample(t, flows, students, csv)
	}
	runMatchJob(t, w)
	if len(due(t, w)) != 1 || w.kicks != 1 {
		t.Fatal("check was lost after the cache recovered")
	}
}

func TestMatchRetriesAfterLeaderLossAndSaturationWithoutChargingEachTick(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	csv := w.matchRoster(author, 7001)
	deps := w.deps()
	lost := errors.New("lease lost")
	deps.Fence = func(ctx context.Context) error {
		if !db.Active(ctx) {
			t.Fatal("fence outside a transaction")
		}
		return lost
	}
	w.m = New(deps)
	reads := 0
	fetch := func(_ context.Context, _ string, flows []matchFlow, students []ports.FlowMember) []wire.LinkMatchOption {
		reads++
		return sheetSample(t, flows, students, csv)
	}
	w.m.s.fetchMatch = fetch
	saved := w.save(author, wire.LinkVisibilityFlow, saveOpts{url: matchURL, flowID: ptr(int64(7001))})
	if err := w.m.Jobs()[0].Run(t.Context()); !errors.Is(err, lost) || reads != 1 || w.kicks != 0 {
		t.Fatal("the old leader committed a result", err)
	}
	w.m = New(w.deps()) // no in-memory state survives
	w.m.s.fetchMatch = fetch
	for range maxConcurrentMatches {
		w.m.s.matchSlots <- struct{}{}
	}
	for range matchesPerHour {
		runMatchJob(t, w)
	}
	if reads != 1 || matchVerdict(t, w, w.pending(saved.ID)) != nil || len(due(t, w)) != 0 {
		t.Fatal("a busy tick lost the pending check")
	}
	<-w.m.s.matchSlots
	runMatchJob(t, w)
	runMatchJob(t, w)
	if reads != 2 || len(due(t, w)) != 1 || w.kicks != 1 {
		t.Fatal("the new leader did not finish the check exactly once")
	}
}

func TestMatchMissingVerdictAndAllAudienceStayWithModerators(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	csv := w.matchRoster(author, 7001)
	reads := 0
	w.m.s.fetchMatch = func(_ context.Context, id string, flows []matchFlow, students []ports.FlowMember) []wire.LinkMatchOption {
		reads++
		if id == "missing" {
			return nil
		}
		return sheetSample(t, flows, students, csv)
	}
	missing := w.save(author, wire.LinkVisibilityFlow, saveOpts{
		url: "https://docs.google.com/spreadsheets/d/missing", flowID: ptr(int64(7001))})
	all := w.save(author, wire.LinkVisibilityAll, saveOpts{url: matchURL})
	runMatchJob(t, w)
	runMatchJob(t, w)
	assertSheetUnknown(t, matchVerdict(t, w, w.pending(missing.ID))[0], "UNAVAILABLE")
	assertSheetResult(t, matchVerdict(t, w, w.pending(all.ID))[1], "STRONG", 6, 6, 6, true)
	if reads != 2 || len(due(t, w)) != 0 || w.kicks != 0 {
		t.Fatal("ineligible match was retried or queued for ISU")
	}
}
