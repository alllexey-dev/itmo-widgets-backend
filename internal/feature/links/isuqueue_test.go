package links

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The ISU check queue as the ISU verification job drives it (Kotlin FlowLinkIsuCheckTest, the queue side; the ISU
// requests themselves are the job's).

func flowLink(t *testing.T, w *world) (*ports.User, wire.SubjectLink) {
	t.Helper()
	author := w.practice(w.user(), 7002)
	return author, w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002))})
}

func due(t *testing.T, w *world) []ports.FlowLinkCheck {
	t.Helper()
	checks, err := w.m.IsuQueue().Due(context.Background(), w.clock.Now(), 10)
	if err != nil {
		t.Fatal(err)
	}
	return checks
}

func TestLinksIsuApprovesAFlowLinkAndRecordsTheFlowSizeInTheDecision(t *testing.T) {
	w := newWorld(t)
	author, saved := flowLink(t, w)
	classmate := w.practice(w.user(), 7002)
	everybody := w.save(author, wire.LinkVisibilityAll, saveOpts{})
	if r := w.pending(everybody.ID); r.IsuCheckDueAt != nil {
		t.Fatal("only FLOW links are checked")
	}

	checks := due(t, w)
	rev := w.pending(saved.ID)
	if len(checks) != 1 || checks[0] != (ports.FlowLinkCheck{RevisionID: rev.ID, AuthorISU: author.ISU, FlowID: 7002,
		DueAt: *rev.IsuCheckDueAt, Attempts: 0}) {
		t.Fatalf("due = %+v", checks)
	}
	ok, err := w.m.IsuQueue().Approve(context.Background(), checks[0], 3)
	if err != nil || !ok {
		t.Fatalf("approve: %v %v", ok, err)
	}
	r, _ := w.m.s.st.findRevision(context.Background(), rev.ID)
	if r.Status != wire.LinkRevisionStatusApproved || r.IsuCheckDueAt != nil || r.IsuCheckAttempts != 0 {
		t.Fatalf("revision = %+v", r)
	}
	d := w.decisions[len(w.decisions)-1]
	if d.Actor != wire.ModerationActorPolicy || *d.Note != "ISU check: the author is in flow 7002 of 3 members" {
		t.Fatalf("decision = %+v", d)
	}
	if w.caseOf(rev.ID).Status != "RESOLVED" {
		t.Fatal("case")
	}
	if got := ids(w.links(classmate).Shared); len(got) != 1 || got[0] != saved.ID {
		t.Fatalf("shared = %v", got)
	}
	if len(due(t, w)) != 0 {
		t.Fatal("a finished check is due again")
	}
}

func TestLinksIsuLeavesALinkToModeratorsAndPostponesAFailedCheck(t *testing.T) {
	w := newWorld(t)
	_, saved := flowLink(t, w)
	q := w.m.IsuQueue()
	ctx := context.Background()
	check := due(t, w)[0]

	later := w.clock.Now().Add(30 * time.Minute)
	if ok, err := q.Postpone(ctx, check, later); err != nil || !ok {
		t.Fatalf("postpone: %v %v", ok, err)
	}
	if r := w.pending(saved.ID); !r.IsuCheckDueAt.Equal(later) || r.IsuCheckAttempts != 1 {
		t.Fatalf("postponed = %+v", r)
	}
	if ok, _ := q.Postpone(ctx, check, later); ok {
		t.Fatal("a stale check moved")
	}
	if len(due(t, w)) != 0 {
		t.Fatal("due before its time")
	}
	w.clock.Set(later)
	check = due(t, w)[0]
	if ok, err := q.LeaveToModerators(ctx, check); err != nil || !ok {
		t.Fatalf("leave: %v %v", ok, err)
	}
	if r := w.pending(saved.ID); r.IsuCheckDueAt != nil || r.IsuCheckAttempts != 1 || w.openCaseOf(r.ID) == nil {
		t.Fatalf("left = %+v", r)
	}
	if ok, _ := q.Approve(ctx, check, 1); ok {
		t.Fatal("a finished check approved")
	}
	if n, err := q.RescheduleAllPending(ctx, w.clock.Now()); err != nil || n != 0 {
		t.Fatalf("reschedule of a finished check: %d %v", n, err)
	}
}

func TestLinksIsuPostponesAndReschedulesAllChecks(t *testing.T) {
	w := newWorld(t)
	_, first := flowLink(t, w)
	_, second := flowLink(t, w)
	q := w.m.IsuQueue()
	ctx := context.Background()
	until := w.clock.Now().Add(6 * time.Hour)

	if n, err := q.PostponeAllDue(ctx, w.clock.Now(), until); err != nil || n != 2 {
		t.Fatalf("postpone all: %d %v", n, err)
	}
	if !w.pending(first.ID).IsuCheckDueAt.Equal(until) || len(due(t, w)) != 0 {
		t.Fatal("postponed")
	}
	if _, err := q.Postpone(ctx, ports.FlowLinkCheck{RevisionID: w.pending(second.ID).ID, DueAt: until}, until); err != nil {
		t.Fatal(err)
	}
	if n, err := q.RescheduleAllPending(ctx, w.clock.Now()); err != nil || n != 2 {
		t.Fatalf("reschedule: %d %v", n, err)
	}
	for _, id := range []wire.SubjectLink{first, second} {
		if r := w.pending(id.ID); !r.IsuCheckDueAt.Equal(w.clock.Now()) || r.IsuCheckAttempts != 0 {
			t.Fatalf("rescheduled = %+v", r)
		}
	}
}

func TestLinksModeratorDecisionDuringTheCheckWinsOverIsu(t *testing.T) {
	w := newWorld(t)
	_, saved := flowLink(t, w)
	check := due(t, w)[0]
	w.decideLink(saved.ID, wire.ModerationActionReject, nil)

	if ok, err := w.m.IsuQueue().Approve(context.Background(), check, 1); err != nil || ok {
		t.Fatalf("approve: %v %v", ok, err)
	}
	r, _ := w.m.s.st.findRevision(context.Background(), check.RevisionID)
	if r.Status != wire.LinkRevisionStatusRejected {
		t.Fatalf("revision = %+v", r)
	}
}

func TestLinksNewerRevisionOrHiddenLinkWinsOverIsu(t *testing.T) {
	w := newWorld(t)
	author, saved := flowLink(t, w)
	check := due(t, w)[0]
	w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002)), id: saved.ID, url: "https://example.org/newer"})
	if ok, _ := w.m.IsuQueue().Approve(context.Background(), check, 1); ok {
		t.Fatal("a withdrawn revision approved")
	}

	newer := due(t, w)[0]
	if _, err := w.db.Pool().Exec(context.Background(), `UPDATE subject_links SET hidden_at = $2 WHERE id = $1`, saved.ID, testNow); err != nil {
		t.Fatal(err)
	}
	if ok, err := w.m.IsuQueue().Approve(context.Background(), newer, 1); err != nil || ok {
		t.Fatalf("a hidden link approved: %v %v", ok, err)
	}
	if r := w.pending(saved.ID); r == nil || r.IsuCheckDueAt != nil {
		t.Fatalf("the check stays: %+v", r)
	}
}

func TestLinksIsuApprovalIsFencedByTheLeaderLease(t *testing.T) {
	w := newWorld(t)
	lost := errors.New("lease lost")
	deps := w.deps()
	deps.Fence = func(context.Context) error { return lost }
	m := New(deps)
	_, saved := flowLink(t, w)
	check := due(t, w)[0]

	if _, err := m.IsuQueue().Approve(context.Background(), check, 1); !errors.Is(err, lost) {
		t.Fatalf("approve without the lease: %v", err)
	}
	if r := w.pending(saved.ID); r == nil || r.IsuCheckDueAt == nil {
		t.Fatal("the check moved without the lease")
	}
}

func TestLinksWithoutPremoderationAFlowLinkNeverReachesIsu(t *testing.T) {
	w := newWorld(t)
	w.premoderation(false)
	_, saved := flowLink(t, w)
	if saved.Status != wire.SubjectLinkStatusPublished || w.kicks != 0 || len(due(t, w)) != 0 {
		t.Fatalf("saved = %+v, kicks %d", saved, w.kicks)
	}
}
