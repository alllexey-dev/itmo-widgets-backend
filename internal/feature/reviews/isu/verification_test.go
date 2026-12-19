package isu

import (
	"context"
	"log/slog"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var vNow = time.Date(2026, 9, 24, 9, 0, 0, 0, time.UTC)

const (
	firstISU     = 966100
	teacher      = 142415
	otherTeacher = 471029
	coach        = 471031
	flow         = int64(93724)
	isuCred      = wire.ServiceCredentialIsuKeycloakIdentity
)

type harness struct {
	t       *testing.T
	ctx     context.Context
	db      *db.DB
	clock   *testclock.Fake
	isu     *fakeClient
	creds   *fakeCredentials
	reviews *fakeReviews
	links   *fakeLinks
	users   *fakeUsers
	module  *Module
	held    atomic.Bool
	next    int
	running atomic.Bool
}

// newHarness serves the module over the fakes; its kick runs the job at once on this goroutine, as the Kotlin test's
// synchronous executor did, and is dropped while a run is going.
func newHarness(t *testing.T, maxMembers int) *harness {
	h := &harness{t: t, ctx: context.Background(), db: pgtest.New(t), clock: testclock.At(vNow), isu: newFakeClient(),
		reviews: newFakeReviews(), links: newFakeLinks(), users: &fakeUsers{isus: map[uuid.UUID]int{}}, next: firstISU}
	h.creds = newFakeCredentials(h.clock.Now)
	h.held.Store(true)
	h.module = New(Deps{
		DB: h.db, Clock: h.clock, Log: slog.New(slog.DiscardHandler),
		Config: config.ISU{FlowLinkMaxMembers: maxMembers, BaseURL: "https://isu.invalid", IdentityURL: "https://id.invalid/auth/"},
		Gate:   gateFunc(h.held.Load),
		Trigger: func(name string) (bool, error) {
			if name != VerificationJob || !h.running.CompareAndSwap(false, true) {
				return false, nil
			}
			defer h.running.Store(false)
			return true, h.module.verifier.Run(context.Background())
		},
		Client: h.isu, Credentials: h.creds, Rotation: h.creds, Users: h.users, Reviews: h.reviews, Links: h.links,
	})
	h.creds.listeners = append(h.creds.listeners, h.module.CredentialListener())
	return h
}

type gateFunc func() bool

func (g gateFunc) Held() bool { return g() }

func (h *harness) kick() {
	h.t.Helper()
	if err := h.module.Kick().Kick(h.ctx); err != nil {
		h.t.Fatal(err)
	}
	if h.isu.inTx {
		h.t.Fatal("an ISU request inside a transaction")
	}
}

func (h *harness) author() int {
	h.next++
	return h.next - 1
}

func (h *harness) cookie(status wire.ServiceCredentialStatus, renewedAt *time.Time) {
	h.creds.set(isuCred, "synthetic-cookie", status, renewedAt)
}

func (h *harness) calls(want ...string) {
	h.t.Helper()
	if got := h.isu.callLog(); !slices.Equal(got, want) {
		h.t.Fatalf("ISU calls %v, want %v", got, want)
	}
}

type rowView struct {
	verification string
	flow         int64
	dueAt        time.Time
	attempts     int
	checkedAt    time.Time
}

func (h *harness) row(id uuid.UUID) rowView {
	r := h.reviews.get(id)
	v := rowView{verification: r.verification, attempts: r.attempts}
	if r.flow != nil {
		v.flow = *r.flow
	}
	if r.dueAt != nil {
		v.dueAt = r.dueAt.UTC()
	}
	if r.checkedAt != nil {
		v.checkedAt = r.checkedAt.UTC()
	}
	return v
}

func (h *harness) expect(id uuid.UUID, want rowView) {
	h.t.Helper()
	if got := h.row(id); got != want {
		h.t.Fatalf("review %+v, want %+v", got, want)
	}
}

func TestFlowWithTeacherAndAuthorVerifies(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	author := h.author()
	id := h.reviews.add(author, teacher, []int64{777, flow}, vNow)
	h.isu.teachers[777] = []int{otherTeacher}
	h.isu.teachers[flow] = []int{otherTeacher, teacher}
	h.isu.members[flow] = []int{author, author + 1}

	h.kick()

	h.expect(id, rowView{verification: "VERIFIED", flow: flow, checkedAt: vNow})
	if b := h.reviews.get(id).basis; b != "ISU_FLOW" {
		t.Fatal(b)
	}
	h.calls("login", "teachers/777", "teachers/93724", "members/93724")
	state := h.creds.row(isuCred)
	if state.status != wire.ServiceCredentialStatusOk || state.lastUsedAt == nil || !state.lastUsedAt.Equal(vNow) {
		t.Fatalf("%+v", state)
	}
}

func TestCoachIsVerifiedWithoutFlowRequests(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	h.reviews.coaches[coach] = true
	id := h.reviews.add(h.author(), coach, []int64{flow}, vNow)

	h.kick()

	h.expect(id, rowView{verification: "VERIFIED", checkedAt: vNow})
	if b := h.reviews.get(id).basis; b != "SPORT_TEACHER" {
		t.Fatal(b)
	}
	h.calls("login")
}

func TestTeacherWhoNeverTaughtTheAuthorIsUnverified(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	author := h.author()
	id := h.reviews.add(author, teacher, []int64{flow, 96388}, vNow)
	h.isu.teachers[flow] = []int{teacher}
	h.isu.members[flow] = []int{author + 1}
	h.isu.teachers[96388] = []int{otherTeacher}

	h.kick()

	h.expect(id, rowView{verification: "UNVERIFIED", checkedAt: vNow})
	if slices.Contains(h.isu.callLog(), "members/96388") {
		t.Fatal("the members of a flow without the teacher are not read")
	}
}

func TestMembersCachedADayTeachersThirtyDays(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	first, second, third := h.author(), h.author(), h.author()
	h.isu.teachers[flow] = []int{teacher}
	h.isu.members[flow] = []int{first, second, third}
	a := h.reviews.add(first, teacher, []int64{flow}, vNow)
	h.kick()
	h.calls("login", "teachers/93724", "members/93724")

	h.isu.clearCalls()
	h.clock.Set(vNow.Add(23 * time.Hour))
	b := h.reviews.add(second, teacher, []int64{flow}, h.clock.Now())
	h.kick()
	h.calls()

	h.clock.Set(vNow.Add(25 * time.Hour))
	c := h.reviews.add(third, teacher, []int64{flow}, h.clock.Now())
	h.kick()
	h.calls("members/93724")
	for _, id := range []uuid.UUID{a, b, c} {
		if v := h.row(id).verification; v != "VERIFIED" {
			t.Fatal(v)
		}
	}
}

func TestFlowReadersWaitForOneFetch(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	reader := h.author()
	readerID := h.users.add(reader)
	other := h.users.add(h.author())
	f := flow + 1
	h.isu.members[f] = []int{reader}

	read := func(id uuid.UUID) bool {
		t.Helper()
		var member bool
		err := h.db.InReadTx(h.ctx, func(ctx context.Context) error {
			var err error
			member, err = h.module.FlowMembers().IsMember(ctx, id, f)
			return err
		})
		if err != nil {
			t.Fatal(err)
		}
		return member
	}
	if !read(readerID) {
		t.Fatal("the reader is a member")
	}
	h.calls("login", "members/93725")
	if !read(readerID) || read(other) {
		t.Fatal("the cached list answers")
	}
	h.calls("login", "members/93725")
}

func TestWithoutCookieReadersQueueIsDropped(t *testing.T) {
	h := newHarness(t, 50)
	id := h.users.add(h.author())
	member, err := h.module.FlowMembers().IsMember(h.ctx, id, flow+2)
	if err != nil || member {
		t.Fatal(member, err)
	}
	h.calls()
	if h.module.readers.hasWanted() {
		t.Fatal("the queue is dropped")
	}
}

func TestWithoutCookieReviewsWaitSixHours(t *testing.T) {
	h := newHarness(t, 50)
	id := h.reviews.add(h.author(), teacher, []int64{flow}, vNow)

	h.kick()

	h.expect(id, rowView{verification: "PENDING", dueAt: vNow.Add(6 * time.Hour)})
	h.calls()
	if s := h.creds.row(isuCred).status; s != wire.ServiceCredentialStatusMissing {
		t.Fatal(s)
	}
}

func TestExpiredCookieHoldsReviewsUntilReplaced(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	author := h.author()
	id := h.reviews.add(author, teacher, []int64{flow}, vNow)
	h.isu.teachers[flow] = []int{teacher}
	h.isu.members[flow] = []int{author}
	h.isu.loginFailure = Expired

	h.kick()

	h.expect(id, rowView{verification: "PENDING", dueAt: vNow.Add(6 * time.Hour)})
	expired := h.creds.row(isuCred)
	if expired.status != wire.ServiceCredentialStatusExpired || *expired.lastError != "EXPIRED login" || !expired.lastErrorAt.Equal(vNow) {
		t.Fatalf("%+v", expired)
	}
	h.reviews.add(h.author(), teacher, []int64{flow}, vNow)
	h.kick()
	h.calls("login")

	h.isu.loginFailure = ""
	if err := h.creds.replace(h.ctx, isuCred, "synthetic-replaced-cookie"); err != nil {
		t.Fatal(err)
	}

	h.expect(id, rowView{verification: "VERIFIED", flow: flow, checkedAt: vNow})
	if !slices.Equal(h.isu.identities, []string{"synthetic-cookie", "synthetic-replaced-cookie"}) {
		t.Fatal(h.isu.identities)
	}
	if s := h.creds.row(isuCred).status; s != wire.ServiceCredentialStatusOk {
		t.Fatal(s)
	}
}

func TestSeededOrReplacedCookieIsCheckedByALogin(t *testing.T) {
	h := newHarness(t, 50)
	h.module.verifier.cfg.KeycloakIdentity = "synthetic-seed-cookie"

	h.kick()

	h.calls("login")
	state := h.creds.row(isuCred)
	if state.status != wire.ServiceCredentialStatusOk || !state.lastRenewedAt.Equal(vNow) || *state.value != "synthetic-seed-cookie" {
		t.Fatalf("%+v", state)
	}
	h.kick()
	h.calls("login")

	h.clock.Set(vNow.Add(time.Minute))
	if err := h.creds.replace(h.ctx, isuCred, "synthetic-replaced-cookie"); err != nil {
		t.Fatal(err)
	}
	h.calls("login", "login")
	if got := h.creds.row(isuCred).lastRenewedAt; !got.Equal(vNow.Add(time.Minute)) {
		t.Fatal(got)
	}
}

func TestNetworkFailureBacksOffUpToADay(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	id := h.reviews.add(h.author(), teacher, []int64{flow}, vNow)
	h.isu.teachers[flow] = []int{teacher}
	h.isu.failAlways["members/93724"] = Network

	h.kick()

	h.expect(id, rowView{verification: "PENDING", dueAt: vNow.Add(30 * time.Minute), attempts: 1})
	failed := h.creds.row(isuCred)
	if failed.status != wire.ServiceCredentialStatusFailed || *failed.lastError != "NETWORK members/93724" {
		t.Fatalf("%+v", failed)
	}

	h.clock.Set(vNow.Add(30 * time.Minute))
	h.kick()
	h.expect(id, rowView{verification: "PENDING", dueAt: vNow.Add(90 * time.Minute), attempts: 2})

	now := h.clock.Now()
	h.reviews.update(id, func(r *reviewRow) { r.attempts, r.dueAt = 10, &now })
	h.kick()
	h.expect(id, rowView{verification: "PENDING", dueAt: now.UTC().Add(24 * time.Hour), attempts: 11})
}

func TestMappingFailurePostponesOneReviewAndTheRunGoesOn(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	broken := h.reviews.add(h.author(), teacher, []int64{96388}, vNow)
	author := h.author()
	next := h.reviews.add(author, teacher, []int64{flow}, vNow.Add(time.Millisecond))
	h.clock.Set(vNow.Add(time.Millisecond))
	h.isu.failAlways["teachers/96388"] = Mapping
	h.isu.teachers[flow] = []int{teacher}
	h.isu.members[flow] = []int{author}

	h.kick()

	h.expect(broken, rowView{verification: "PENDING", dueAt: vNow.Add(time.Millisecond + 30*time.Minute), attempts: 1})
	if v := h.row(next).verification; v != "VERIFIED" {
		t.Fatal(v)
	}
	if s := h.creds.row(isuCred).status; s != wire.ServiceCredentialStatusOk {
		t.Fatal("a later successful request restores the status", s)
	}
}

func TestLostSessionGetsOneNewLogin(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	author := h.author()
	id := h.reviews.add(author, teacher, []int64{flow}, vNow)
	h.isu.teachers[flow] = []int{teacher}
	h.isu.members[flow] = []int{author}
	h.isu.failOnce["teachers/93724"] = SessionLost

	h.kick()

	h.calls("login", "teachers/93724", "login", "teachers/93724", "members/93724")
	if v := h.row(id).verification; v != "VERIFIED" {
		t.Fatal(v)
	}

	lost := h.reviews.add(h.author(), teacher, []int64{96388}, vNow)
	h.isu.failAlways["teachers/96388"] = SessionLost
	h.isu.clearCalls()
	h.kick()
	h.calls("teachers/96388", "login", "teachers/96388")
	h.expect(lost, rowView{verification: "PENDING", dueAt: vNow.Add(30 * time.Minute), attempts: 1})
	if e := h.creds.row(isuCred).lastError; *e != "SESSION_LOST teachers/96388" {
		t.Fatal(*e)
	}
}

func TestRotatedCookieIsStored(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	author := h.author()
	h.reviews.add(author, teacher, []int64{flow}, vNow)
	h.isu.teachers[flow] = []int{teacher}
	h.isu.members[flow] = []int{author}
	h.isu.rotated = ptr("synthetic-rotated-cookie")
	h.isu.rotatedExpiry = ptr(vNow.Add(90 * 24 * time.Hour))

	h.kick()

	state := h.creds.row(isuCred)
	if *state.value != "synthetic-rotated-cookie" || *state.source != "ROTATION" || !state.expiresAt.Equal(vNow.Add(90*24*time.Hour)) ||
		state.status != wire.ServiceCredentialStatusOk || !state.lastUsedAt.Equal(vNow) || !state.lastRenewedAt.Equal(vNow) {
		t.Fatalf("%+v", state)
	}
}

func TestReplacingAnotherCredentialKeepsTheSession(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	author := h.author()
	h.reviews.add(author, teacher, []int64{flow}, vNow)
	h.isu.teachers[flow] = []int{teacher}
	h.isu.members[flow] = []int{author}
	h.kick()
	later := h.reviews.add(h.author(), teacher, []int64{flow}, vNow.Add(time.Hour))

	if err := h.creds.replace(h.ctx, wire.ServiceCredentialMyItmoRefreshToken, "synthetic-refresh-token-value"); err != nil {
		t.Fatal(err)
	}

	if due := h.row(later).dueAt; !due.Equal(vNow.Add(time.Hour)) {
		t.Fatal(due)
	}
	h.reviews.add(h.author(), teacher, []int64{flow}, vNow)
	h.kick()
	n := 0
	for _, c := range h.isu.callLog() {
		if c == "login" {
			n++
		}
	}
	if n != 1 {
		t.Fatalf("%d logins", n)
	}
}

func TestSaveDuringTheCheckIsNotOverwritten(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	author := h.author()
	id := h.reviews.add(author, teacher, []int64{flow}, vNow)
	h.isu.teachers[flow] = []int{teacher}
	h.isu.members[flow] = []int{author}
	h.isu.beforeRequest = func(where string) {
		if where == "members/93724" {
			h.reviews.update(id, func(r *reviewRow) { r.dueAt = ptr(vNow.Add(time.Second)) })
		}
	}

	h.kick()

	h.expect(id, rowView{verification: "PENDING", dueAt: vNow.Add(time.Second)})
}

func TestReviewDeletedDuringTheCheckIsSkipped(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	author, other := h.author(), h.author()
	id := h.reviews.add(author, teacher, []int64{flow}, vNow.Add(-time.Second))
	next := h.reviews.add(other, teacher, []int64{flow}, vNow)
	h.isu.teachers[flow] = []int{teacher}
	h.isu.members[flow] = []int{author, other}
	h.isu.beforeRequest = func(where string) {
		if where == "members/93724" {
			h.reviews.delete(id)
		}
	}

	h.kick()

	if v := h.row(next).verification; v != "VERIFIED" {
		t.Fatal(v)
	}
}

func TestMaintenancePurgesAndRenewsAfterAWeek(t *testing.T) {
	h := newHarness(t, 50)
	cache := h.module.cache
	day := 24 * time.Hour
	for _, err := range []error{
		cache.SaveTeachers(h.ctx, 1, []int{teacher}, vNow.Add(-2*day)),
		cache.SaveMembers(h.ctx, 1, rosterOf(firstISU), vNow.Add(-2*day)),
		cache.SaveTeachers(h.ctx, 2, []int{teacher}, vNow.Add(-31*day)),
		cache.SaveTeachers(h.ctx, 3, []int{teacher}, vNow.Add(-31*day)),
		cache.SaveMembers(h.ctx, 3, rosterOf(firstISU), vNow.Add(-time.Hour)),
	} {
		if err != nil {
			t.Fatal(err)
		}
	}
	h.cookie(wire.ServiceCredentialStatusOk, ptr(vNow.Add(-8*day)))

	if err := h.module.verifier.Maintain(h.ctx); err != nil {
		t.Fatal(err)
	}

	if got := flowIDs(t, h.db); !slices.Equal(got, []int64{1, 3}) {
		t.Fatal(got)
	}
	if got, _ := cache.IsMember(h.ctx, 1, firstISU, vNow); got != nil {
		t.Fatal(*got)
	}
	if got, _ := cache.Teachers(h.ctx, 1, vNow); !slices.Equal(got, []int{teacher}) {
		t.Fatal(got)
	}
	if got, _ := cache.IsMember(h.ctx, 3, firstISU, vNow); boolOf(t, got) != "true" {
		t.Fatal(boolOf(t, got))
	}
	h.calls("login")
	if got := h.creds.row(isuCred).lastRenewedAt; !got.Equal(vNow) {
		t.Fatal(got)
	}

	h.cookie(wire.ServiceCredentialStatusOk, ptr(vNow.Add(-day)))
	_ = h.module.verifier.Maintain(h.ctx)
	h.cookie(wire.ServiceCredentialStatusExpired, ptr(vNow.Add(-30*day)))
	_ = h.module.verifier.Maintain(h.ctx)
	h.calls("login")
}

func TestNoRequestWithoutTheLeaderLease(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	id := h.reviews.add(h.author(), teacher, []int64{flow}, vNow)
	h.held.Store(false)

	h.kick()

	h.calls()
	h.expect(id, rowView{verification: "PENDING", dueAt: vNow})
}

func TestFlowLinkChecks(t *testing.T) {
	h := newHarness(t, 2)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	author := h.author()
	small := h.links.add(author, flow, vNow)
	large := h.links.add(author, flow+1, vNow)
	stranger := h.links.add(h.author(), flow, vNow)
	unknown := h.links.add(author, flow+2, vNow)
	h.isu.members[flow] = []int{author, author + 50}
	h.isu.members[flow+1] = []int{author, author + 51, author + 52}

	h.kick()

	if r := h.links.get(small); !r.approved || r.note != 2 {
		t.Fatalf("a member of a small flow is approved: %+v", r)
	}
	for _, id := range []uuid.UUID{large, stranger, unknown} {
		if r := h.links.get(id); r.approved || !r.pending || r.dueAt != nil {
			t.Fatalf("the check ends and the revision waits for a moderator: %+v", r)
		}
	}
	if n := len(h.isu.callLog()); n != 4 {
		t.Fatalf("one login and one members request per flow: %v", h.isu.callLog())
	}
}

func TestFlowLinkCheckPostponedUntilALaterSuccess(t *testing.T) {
	h := newHarness(t, 50)
	author := h.author()
	id := h.links.add(author, flow, vNow)
	h.isu.members[flow] = []int{author}

	h.kick()
	if r := h.links.get(id); !r.dueAt.Equal(vNow.Add(6*time.Hour)) || r.attempts != 0 {
		t.Fatalf("without a cookie the check waits: %+v", r)
	}

	h.cookie(wire.ServiceCredentialStatusOk, nil)
	h.clock.Set(vNow.Add(6 * time.Hour))
	h.isu.failOnce["members/93724"] = HTTP
	h.kick()
	if r := h.links.get(id); !r.dueAt.Equal(vNow.Add(6*time.Hour+30*time.Minute)) || r.attempts != 1 {
		t.Fatalf("a failed request counts an attempt: %+v", r)
	}

	h.clock.Set(vNow.Add(7 * time.Hour))
	h.kick()
	if r := h.links.get(id); !r.approved {
		t.Fatalf("a later success approves: %+v", r)
	}
}

func TestModeratorDecisionDuringTheCheckWins(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	author := h.author()
	id := h.links.add(author, flow, vNow)
	h.isu.members[flow] = []int{author}
	h.isu.beforeRequest = func(string) {
		h.links.mu.Lock()
		h.links.revisions[id].caseOpen = false
		h.links.mu.Unlock()
	}

	h.kick()

	if r := h.links.get(id); r.approved {
		t.Fatalf("%+v", r)
	}
}

func TestFlowTeachersPort(t *testing.T) {
	h := newHarness(t, 50)
	if err := h.module.cache.SaveTeachers(h.ctx, flow, []int{teacher}, vNow); err != nil {
		t.Fatal(err)
	}
	for isu, want := range map[int]bool{teacher: true, otherTeacher: false} {
		got, err := h.module.FlowTeachers().IsFlowTeacher(h.ctx, isu)
		if err != nil || got != want {
			t.Fatal(isu, got, err)
		}
	}
}

func TestBackoff(t *testing.T) {
	for attempts, want := range map[int]time.Duration{
		0: 30 * time.Minute, 1: time.Hour, 2: 2 * time.Hour, 5: 16 * time.Hour, 6: 24 * time.Hour, 30: 24 * time.Hour,
	} {
		if got := backoff(attempts); got != want {
			t.Fatalf("backoff(%d) = %s, want %s", attempts, got, want)
		}
	}
}

func TestJobs(t *testing.T) {
	h := newHarness(t, 50)
	jobs := h.module.Jobs()
	if len(jobs) != 2 || jobs[0].Every != 5*time.Minute || jobs[0].InitialDelay != time.Minute || jobs[0].Group != "isu" ||
		jobs[1].Cron != "0 40 4 * * *" || jobs[1].Group != "isu" {
		t.Fatalf("%+v", jobs)
	}
}

func TestMatchUsesOnlyTheViewersFreshRostersAndSharesTheReaderQueue(t *testing.T) {
	h := newHarness(t, 50)
	h.cookie(wire.ServiceCredentialStatusOk, nil)
	author := h.author()
	id := h.users.add(author)
	other := h.users.add(h.author())
	f := flow + 1
	h.isu.members[f] = []int{author}
	r := h.module.FlowMembers()
	got, err := r.MatchMembers(h.ctx, id, []int64{f})
	if err != nil || len(got[f]) != 1 || got[f][0].ISU != author {
		t.Fatal("missing verified roster", err)
	}
	if denied, err := r.MatchMembers(h.ctx, other, []int64{f}); err != nil || len(denied) != 0 {
		t.Fatal("unverified viewer saw members", err)
	}
	if ok, err := r.IsMember(h.ctx, id, f); err != nil || !ok {
		t.Fatal("reader failed", err)
	}
	h.calls("login", "members/93725")
}

func TestMatchNamesExpireWithTheMembers(t *testing.T) {
	h := newHarness(t, 50)
	author := h.author()
	id := h.users.add(author)
	name := "Семёнов   Иван Иванович"
	cache := NewCache(h.db)
	if err := cache.SaveMembers(h.ctx, flow, []ports.FlowMember{{ISU: author, Name: name}}, vNow); err != nil {
		t.Fatal(err)
	}
	got, err := h.module.FlowMembers().MatchMembers(h.ctx, id, []int64{flow})
	if err != nil || len(got[flow]) != 1 || got[flow][0].Name != name || got[flow][0].NameKey != "семенов и" {
		t.Fatal("wrong name or normalised key", err)
	}
	h.clock.Advance(MembersTTL + time.Second)
	// No ISU credential: the old list is still within ReadAge but cannot be used for matching.
	stale, err := h.module.FlowMembers().MatchMembers(h.ctx, id, []int64{flow})
	if err != nil || len(stale) != 0 {
		t.Fatal("stale roster used", err)
	}
	if err := cache.Purge(h.ctx, h.clock.Now()); err != nil {
		t.Fatal(err)
	}
	if count(t, h.db, `SELECT count(*) FROM isu_flow_members WHERE potok_id=$1`, flow) != 0 {
		t.Fatal("roster retained")
	}
}
