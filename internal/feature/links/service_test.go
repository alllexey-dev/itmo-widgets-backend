package links

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// saveOpts are the optional fields of a test save.
type saveOpts struct {
	url      string
	category wire.LinkCategory
	title    *string
	period   string
	id       uuid.UUID
	flowID   *int64
	options  *[]wire.LinkAudience
}

func ptr[T any](v T) *T { return &v }

func (w *world) trySave(owner *ports.User, vis wire.LinkVisibility, o saveOpts) (wire.SubjectLink, error) {
	if o.url == "" {
		o.url = "https://example.org/" + uuid.NewString()
	}
	if o.category == "" {
		o.category = wire.LinkCategoryMaterials
	}
	if o.period == "" {
		o.period = testPeriod
	}
	if o.id == uuid.Nil {
		o.id = uuid.New()
	}
	var options *[]*wire.LinkAudience
	if o.options != nil {
		list := []*wire.LinkAudience{}
		for _, a := range *o.options {
			list = append(list, &a)
		}
		options = &list
	}
	return w.m.s.save(w.ctx(), owner.ID, o.id, wire.SaveSubjectLinkRequest{SubjectID: testSubject, SubjectName: "Предмет",
		PeriodKey: o.period, Category: o.category, URL: o.url, Title: o.title, Visibility: vis, FlowID: o.flowID,
		FlowOptions: options})
}

func (w *world) save(owner *ports.User, vis wire.LinkVisibility, o saveOpts) wire.SubjectLink {
	w.t.Helper()
	out, err := w.trySave(owner, vis, o)
	if err != nil {
		w.t.Fatalf("save: %v", err)
	}
	return out
}

func (w *world) links(viewer *ports.User) wire.SubjectLinksResponse {
	w.t.Helper()
	out, err := w.m.s.links(w.ctx(), viewer.ID, testSubject, testPeriod)
	if err != nil {
		w.t.Fatalf("links: %v", err)
	}
	return out
}

func (w *world) pending(linkID uuid.UUID) *revision {
	w.t.Helper()
	r, err := w.m.s.st.pending(w.ctx(), linkID)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) latestApproved(linkID uuid.UUID) *revision {
	w.t.Helper()
	r, err := w.m.s.st.latestApproved(w.ctx(), linkID)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

func (w *world) latest(linkID uuid.UUID) *revision {
	w.t.Helper()
	r, err := w.m.s.st.latest(w.ctx(), linkID)
	if err != nil {
		w.t.Fatal(err)
	}
	return r
}

// decideLink decides the open case of the link's pending revision.
func (w *world) decideLink(linkID uuid.UUID, action wire.ModerationAction, note *string) ports.ModerationDecision {
	w.t.Helper()
	r := w.pending(linkID)
	if r == nil {
		w.t.Fatal("no pending revision")
	}
	d, err := w.decide(r.ID, action, note, nil)
	if err != nil {
		w.t.Fatalf("decide: %v", err)
	}
	return d
}

func (w *world) premoderation(on bool) {
	w.setPolicy(func(p *wire.ModerationPolicy) { p.Premoderation = on })
}

func ids(links []wire.SubjectLink) []uuid.UUID {
	out := []uuid.UUID{}
	for _, l := range links {
		out = append(out, l.ID)
	}
	return out
}

func urls(links []wire.SubjectLink) []string {
	out := []string{}
	for _, l := range links {
		out = append(out, l.URL)
	}
	return out
}

func sameSet[T comparable](a, b []T) bool {
	if len(a) != len(b) {
		return false
	}
	for _, x := range a {
		if !slices.Contains(b, x) {
			return false
		}
	}
	return true
}

func wantCode(t *testing.T, err error, status int, message string) {
	t.Helper()
	var e *apierr.Error
	if !errors.As(err, &e) {
		t.Fatalf("want %d %q, got %v", status, message, err)
	}
	if e.Status != status || message != "" && e.Message != message {
		t.Fatalf("want %d %q, got %d %q", status, message, e.Status, e.Message)
	}
}

func TestLinksPrivateLinkIsVisibleToNobodyButItsOwnerAndCreatesNoRevision(t *testing.T) {
	w := newWorld(t)
	owner := w.practice(w.user(), 7002)
	classmate := w.practice(w.user(), 7002)
	id := w.save(owner, wire.LinkVisibilityPrivate, saveOpts{}).ID

	if got := w.links(owner).Mine; len(got) != 1 || got[0].Status != wire.SubjectLinkStatusPrivate {
		t.Fatalf("mine = %+v", got)
	}
	if w.latest(id) != nil {
		t.Fatal("a private link has a revision")
	}
	if len(w.links(classmate).Shared) != 0 {
		t.Fatal("a private link is shared")
	}
	_, err := w.m.s.vote(w.ctx(), classmate.ID, id, 1)
	wantCode(t, err, 404, "Link not found")
	_, err = w.m.s.pin(w.ctx(), classmate.ID, testSubject, wire.PinSubjectLinkRequest{PeriodKey: testPeriod, LinkID: &id})
	wantCode(t, err, 404, "Link not found")
}

func TestLinksFlowLinkReachesItsFlowAtOnceButNotAnotherIntake(t *testing.T) {
	w := newWorld(t)
	w.premoderation(false)
	author := w.lecture(w.practice(w.user(), 7002), 7001, "P3119")
	classmate := w.practice(w.user(), 7002)
	lectureOnly := w.lecture(w.user(), 7001, "P3119, P3120")
	otherIntake := w.practice(w.user(), 9002)
	saved := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002))})

	if saved.Status != wire.SubjectLinkStatusPublished || *saved.FlowID != 7002 || *saved.AudienceLabel != "P3119" {
		t.Fatalf("saved = %+v", saved)
	}
	if r := w.latestApproved(saved.ID); r == nil || *r.FlowID != 7002 {
		t.Fatalf("approved = %+v", r)
	}
	shared := w.links(classmate).Shared
	if len(shared) != 1 {
		t.Fatalf("shared = %+v", shared)
	}
	seen := shared[0]
	if seen.ID != saved.ID || seen.Visibility != wire.LinkVisibilityFlow || *seen.FlowID != 7002 ||
		*seen.AudienceLabel != "P3119" || seen.Author.ISU != author.ISU || seen.IsMine {
		t.Fatalf("seen = %+v", seen)
	}
	if len(w.links(lectureOnly).Shared) != 0 || len(w.links(otherIntake).Shared) != 0 {
		t.Fatal("a flow link leaks out of its flow")
	}
	c := w.caseOf(w.latest(saved.ID).ID)
	if c == nil || c.Status != "RESOLVED" {
		t.Fatalf("policy case = %+v", c)
	}
	if w.kicks != 0 {
		t.Fatal("an automatic approval needs no ISU check")
	}
}

func TestLinksScheduleUploadWithoutIsuDoesNotRevealFlowLinks(t *testing.T) {
	w := newWorld(t)
	w.premoderation(false)
	author := w.practice(w.user(), 7002)
	classmate := w.practice(w.user(), 7002)
	forger := w.user()
	w.flow(forger, 7002, 3, "P3119", testPeriod, true)
	saved := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002))})

	if len(w.links(forger).Shared) != 0 {
		t.Fatal("the uploaded schedule alone reveals a flow link")
	}
	_, err := w.m.s.vote(w.ctx(), forger.ID, saved.ID, 1)
	wantCode(t, err, 404, "Link not found")
	if got := ids(w.links(classmate).Shared); !slices.Equal(got, []uuid.UUID{saved.ID}) {
		t.Fatalf("classmate sees %v", got)
	}
	if got := ids(w.links(author).Mine); !slices.Equal(got, []uuid.UUID{saved.ID}) {
		t.Fatalf("author owns %v", got)
	}
}

func TestLinksNestedFlowsLimitALinkToTheChosenFlowAndAudiencesListThemByDepth(t *testing.T) {
	w := newWorld(t)
	w.premoderation(false)
	lab := func(u *ports.User, id int64, g string) *ports.User { w.flow(u, id, 2, g, testPeriod, false); return u }
	practice := func(u *ports.User, id int64, g string) *ports.User { w.flow(u, id, 3, g, testPeriod, false); return u }
	lecture := func(u *ports.User, id int64, g string) *ports.User { w.flow(u, id, 1, g, testPeriod, false); return u }
	author := lecture(practice(lab(w.user(), 7103, "ФИЗ ПИИКТ 3.2.1"), 7102, "ФИЗ ПИИКТ 3.2"), 7101, "ФИЗ ПИИКТ 3")
	labMate := lab(practice(lecture(w.user(), 7101, "ФИЗ ПИИКТ 3"), 7102, "ФИЗ ПИИКТ 3.2"), 7103, "ФИЗ ПИИКТ 3.2.1")
	otherLab := lab(practice(lecture(w.user(), 7101, "ФИЗ ПИИКТ 3"), 7102, "ФИЗ ПИИКТ 3.2"), 7104, "ФИЗ ПИИКТ 3.2.2")
	otherPractice := lab(practice(lecture(w.user(), 7101, "ФИЗ ПИИКТ 3"), 7105, "ФИЗ ПИИКТ 3.1"), 7106, "ФИЗ ПИИКТ 3.1.1")
	otherStream := lecture(w.user(), 7201, "ФИЗ ПИИКТ 4")
	l1 := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7103)), url: "https://example.org/lab"})
	l2 := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7102)), url: "https://example.org/practice"})
	l3 := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7101)), url: "https://example.org/lecture"})

	if *l1.AudienceLabel != "ФИЗ ПИИКТ 3.2.1" || *l2.AudienceLabel != "ФИЗ ПИИКТ 3.2" || *l3.AudienceLabel != "ФИЗ ПИИКТ 3" {
		t.Fatal("labels")
	}
	for _, tc := range []struct {
		viewer *ports.User
		want   []uuid.UUID
	}{
		{labMate, []uuid.UUID{l1.ID, l2.ID, l3.ID}}, {otherLab, []uuid.UUID{l2.ID, l3.ID}},
		{otherPractice, []uuid.UUID{l3.ID}}, {otherStream, []uuid.UUID{}},
	} {
		if got := ids(w.links(tc.viewer).Shared); !sameSet(got, tc.want) {
			t.Fatalf("viewer %d sees %v, want %v", tc.viewer.ISU, got, tc.want)
		}
	}
	want := []wire.LinkAudience{
		{FlowID: 7101, Label: "ФИЗ ПИИКТ 3", TypeID: 1, Depth: 1},
		{FlowID: 7102, Label: "ФИЗ ПИИКТ 3.2", TypeID: 3, Depth: 2},
		{FlowID: 7103, Label: "ФИЗ ПИИКТ 3.2.1", TypeID: 2, Depth: 3},
	}
	if got := w.links(author).Audiences; !slices.Equal(got, want) {
		t.Fatalf("audiences = %+v", got)
	}
	if got := w.links(w.user()).Audiences; got == nil || len(got) != 0 {
		t.Fatalf("audiences of nobody = %#v", got)
	}
}

func TestLinksPublicLinkWaitsForApprovalUnderPremoderationAndIsPublishedAtOnceWithout(t *testing.T) {
	w := newWorld(t)
	author, reader := w.user(), w.user()
	pending := w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/reviewed"})

	if pending.Status != wire.SubjectLinkStatusPending || len(w.links(reader).Shared) != 0 || !w.links(reader).Premoderation {
		t.Fatalf("pending = %+v", pending)
	}
	w.decideLink(pending.ID, wire.ModerationActionApprove, nil)
	if got := urls(w.links(reader).Shared); !slices.Equal(got, []string{"https://example.org/reviewed"}) {
		t.Fatalf("shared = %v", got)
	}
	if w.links(author).Mine[0].Status != wire.SubjectLinkStatusPublished {
		t.Fatal("not published for the owner")
	}

	w.premoderation(false)
	instant := w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/instant"})
	if instant.Status != wire.SubjectLinkStatusPublished || w.links(reader).Premoderation {
		t.Fatalf("instant = %+v", instant)
	}
	if got := urls(w.links(reader).Shared); !sameSet(got, []string{"https://example.org/reviewed", "https://example.org/instant"}) {
		t.Fatalf("shared = %v", got)
	}
}

func TestLinksFlowLinkWaitsForApprovalAndIsQueuedForTheIsuCheck(t *testing.T) {
	w := newWorld(t)
	author := w.practice(w.user(), 7002)
	classmate := w.practice(w.user(), 7002)
	pending := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002))})

	if pending.Status != wire.SubjectLinkStatusPending || len(w.links(classmate).Shared) != 0 {
		t.Fatalf("pending = %+v", pending)
	}
	r := w.pending(pending.ID)
	if c := w.openCaseOf(r.ID); c == nil || c.Reason != wire.ModerationCaseReasonSubmission {
		t.Fatalf("case = %+v", c)
	}
	if r.IsuCheckDueAt == nil || !r.IsuCheckDueAt.Equal(testNow) || w.kicks != 1 {
		t.Fatalf("ISU check due %v, kicks %d", r.IsuCheckDueAt, w.kicks)
	}
	w.decideLink(pending.ID, wire.ModerationActionApprove, nil)
	if got := ids(w.links(classmate).Shared); !slices.Equal(got, []uuid.UUID{pending.ID}) {
		t.Fatalf("shared = %v", got)
	}
}

func TestLinksEditingAnApprovedPublicLinkKeepsTheOldContentForOthersUntilADecision(t *testing.T) {
	w := newWorld(t)
	author, reader := w.user(), w.user()
	id := w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/first"}).ID
	w.decideLink(id, wire.ModerationActionApprove, nil)

	edited := w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/second", title: ptr("Новое"), id: id})
	if edited.Status != wire.SubjectLinkStatusPending || edited.URL != "https://example.org/second" {
		t.Fatalf("edited = %+v", edited)
	}
	seen := w.links(reader).Shared[0]
	if seen.URL != "https://example.org/first" || seen.Title != nil {
		t.Fatalf("seen = %+v", seen)
	}
	w.decideLink(id, wire.ModerationActionApprove, nil)
	if got := w.links(reader).Shared[0].Title; got == nil || *got != "Новое" {
		t.Fatalf("title = %v", got)
	}

	w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/third", id: id})
	w.decideLink(id, wire.ModerationActionReject, ptr("Не тот предмет"))
	rejected := w.links(author).Mine[0]
	if rejected.Status != wire.SubjectLinkStatusRejected || *rejected.ReviewNote != "Не тот предмет" {
		t.Fatalf("rejected = %+v", rejected)
	}
	if got := w.links(reader).Shared[0].URL; got != "https://example.org/second" {
		t.Fatalf("seen = %s", got)
	}
}

func TestLinksWideningAFlowLinkToEverybodyKeepsItInsideTheFlowUntilApproval(t *testing.T) {
	w := newWorld(t)
	author := w.practice(w.user(), 7002)
	classmate := w.practice(w.user(), 7002)
	stranger := w.user()
	id := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002)), url: "https://example.org/group"}).ID
	w.decideLink(id, wire.ModerationActionApprove, nil)
	widened := w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/public", id: id})

	if widened.Status != wire.SubjectLinkStatusPending || widened.FlowID != nil || widened.AudienceLabel != nil {
		t.Fatalf("widened = %+v", widened)
	}
	if len(w.links(stranger).Shared) != 0 {
		t.Fatal("a pending widening leaks")
	}
	seen := w.links(classmate).Shared[0]
	if seen.URL != "https://example.org/group" || seen.Visibility != wire.LinkVisibilityFlow || *seen.FlowID != 7002 {
		t.Fatalf("seen = %+v", seen)
	}
	w.decideLink(id, wire.ModerationActionApprove, nil)
	if got := w.links(stranger).Shared; len(got) != 1 || got[0].URL != "https://example.org/public" {
		t.Fatalf("stranger sees %+v", got)
	}
	if w.links(classmate).Shared[0].FlowID != nil {
		t.Fatal("still a flow link")
	}

	w.save(author, wire.LinkVisibilityPrivate, saveOpts{url: "https://example.org/public", id: id})
	if len(w.links(stranger).Shared) != 0 || len(w.links(classmate).Shared) != 0 {
		t.Fatal("a private link is still shared")
	}
}

func TestLinksHiddenLinkIsVisibleToNobodyButItsOwnerWhoSeesHidden(t *testing.T) {
	w := newWorld(t)
	w.premoderation(false)
	author, reader := w.user(), w.user()
	id := w.save(author, wire.LinkVisibilityAll, saveOpts{}).ID
	rev := w.latestApproved(id).ID
	if err := w.db.InTx(w.ctx(), func(ctx context.Context) error {
		_, err := w.OpenCase(ctx, targetType, rev, wire.ModerationCaseReasonReports)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.decide(rev, wire.ModerationActionHide, nil, nil); err != nil {
		t.Fatal(err)
	}
	if len(w.links(reader).Shared) != 0 || w.links(author).Mine[0].Status != wire.SubjectLinkStatusHidden {
		t.Fatal("hide")
	}
	_, err := w.m.s.vote(w.ctx(), reader.ID, id, 1)
	wantCode(t, err, 404, "Link not found")
	w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/edited", id: id})
	if len(w.links(reader).Shared) != 0 {
		t.Fatal("an edit unhides")
	}
	if c := w.caseOf(rev); c != nil {
		c.Status = "OPEN"
	}
	if _, err := w.decide(rev, wire.ModerationActionRestore, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := ids(w.links(reader).Shared); !slices.Equal(got, []uuid.UUID{id}) {
		t.Fatalf("restored: %v", got)
	}
}

func TestLinksSharedContentIsTheApprovedRevisionTheViewerSees(t *testing.T) {
	w := newWorld(t)
	author := w.practice(w.user(), 7002)
	classmate := w.practice(w.user(), 7002)
	stranger := w.user()
	first := "https://docs.google.com/spreadsheets/d/sheet-first"
	second := "https://docs.google.com/spreadsheets/d/sheet-second"
	id := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002)), url: first + "/edit#gid=0"}).ID
	sh := w.m.Shared()
	content := func(viewer uuid.UUID) *ports.SharedLinkContent {
		c, err := sh.SharedContent(w.ctx(), viewer, id)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	isShared := func(url string) bool {
		ok, err := sh.IsShared(w.ctx(), url)
		if err != nil {
			t.Fatal(err)
		}
		return ok
	}

	if content(classmate.ID) != nil || content(author.ID) != nil || isShared(first) {
		t.Fatal("pending content is shown")
	}
	w.decideLink(id, wire.ModerationActionApprove, nil)
	want := ports.SharedLinkContent{Visibility: wire.LinkVisibilityFlow, NormalizedURL: first}
	if c := content(classmate.ID); c == nil || *c != want {
		t.Fatalf("classmate: %+v", c)
	}
	if c := content(author.ID); c == nil || *c != want {
		t.Fatalf("author: %+v", c)
	}
	if content(stranger.ID) != nil || !isShared(first) {
		t.Fatal("stranger or shared")
	}
	if c, _ := sh.SharedContent(w.ctx(), classmate.ID, uuid.New()); c != nil {
		t.Fatal("unknown link")
	}

	w.save(author, wire.LinkVisibilityAll, saveOpts{url: second, id: id})
	if c := content(classmate.ID); c.NormalizedURL != first || !isShared(first) || isShared(second) {
		t.Fatal("a pending edit changes something")
	}
	w.decideLink(id, wire.ModerationActionApprove, nil)
	if c := content(stranger.ID); c == nil || *c != (ports.SharedLinkContent{Visibility: wire.LinkVisibilityAll, NormalizedURL: second}) {
		t.Fatalf("stranger: %+v", c)
	}
	if isShared(first) || !isShared(second) {
		t.Fatal("only the newest approved revision counts")
	}

	w.save(author, wire.LinkVisibilityPrivate, saveOpts{url: second, id: id})
	if content(author.ID) != nil || isShared(second) {
		t.Fatal("a private link is shared")
	}
}

func TestLinksDuplicateURLsCollapseIntoTheHigherScoreAndGroupLinksComeFirst(t *testing.T) {
	w := newWorld(t)
	w.premoderation(false)
	reader := w.practice(w.user(), 7002)
	low := w.save(w.user(), wire.LinkVisibilityAll, saveOpts{url: "https://example.org/dup?utm_source=chat"})
	high := w.save(w.user(), wire.LinkVisibilityAll, saveOpts{url: "https://example.org/dup/"})
	other := w.save(w.user(), wire.LinkVisibilityAll, saveOpts{url: "https://example.org/other"})
	group := w.save(w.practice(w.user(), 7002), wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002)), url: "https://example.org/group"})
	for _, v := range []struct{ link uuid.UUID }{{high.ID}, {other.ID}, {other.ID}} {
		if _, err := w.m.s.vote(w.ctx(), w.user().ID, v.link, 1); err != nil {
			t.Fatal(err)
		}
	}

	got := ids(w.links(reader).Shared)
	if !slices.Equal(got, []uuid.UUID{group.ID, other.ID, high.ID}) || slices.Contains(got, low.ID) {
		t.Fatalf("shared = %v", got)
	}
}

func TestLinksPreviousPeriodsOfferOnlyApprovedPublicLinksOfReusableCategories(t *testing.T) {
	w := newWorld(t)
	w.premoderation(false)
	senior := w.user()
	w.flow(senior, 5002, 3, "P3119", "2025-1", false)
	notes := w.save(senior, wire.LinkVisibilityAll, saveOpts{category: wire.LinkCategoryNotes, period: "2025-1", url: "https://example.org/notes"})
	w.save(senior, wire.LinkVisibilityAll, saveOpts{category: wire.LinkCategoryChat, period: "2025-1", url: "https://t.me/chat"})
	w.save(senior, wire.LinkVisibilityAll, saveOpts{category: wire.LinkCategoryScores, period: "2025-1", url: "https://example.org/scores"})
	w.save(senior, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(5002)), category: wire.LinkCategoryExam, period: "2025-1",
		url: "https://example.org/group-exam"})
	w.save(senior, wire.LinkVisibilityPrivate, saveOpts{category: wire.LinkCategoryTasks, period: "2025-1", url: "https://example.org/private"})
	w.save(senior, wire.LinkVisibilityAll, saveOpts{category: wire.LinkCategoryMaterials, period: "2026-2", url: "https://example.org/later"})

	r := w.links(w.user())
	if got := ids(r.Previous); !slices.Equal(got, []uuid.UUID{notes.ID}) || r.Previous[0].Status != wire.SubjectLinkStatusPublished {
		t.Fatalf("previous = %v", got)
	}
	if len(r.Shared) != 0 {
		t.Fatal("shared")
	}
}

func TestLinksFlowLinkNeedsOneOfTheAuthorsFlowsOfTheSubjectAndPeriod(t *testing.T) {
	w := newWorld(t)
	nobody := w.user()
	practiceOnly := w.practice(w.user(), 7002)
	w.flow(practiceOnly, 5002, 3, "P3119", "2025-2", false)
	w.practice(w.user(), 9002)
	for _, tc := range []struct {
		author *ports.User
		flow   int64
	}{{nobody, 7002}, {practiceOnly, 9002}, {practiceOnly, 5002}} {
		_, err := w.trySave(tc.author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(tc.flow)})
		wantCode(t, err, 400, "audience_unavailable")
	}
	_, err := w.trySave(practiceOnly, wire.LinkVisibilityFlow, saveOpts{})
	wantCode(t, err, 400, "A flow is required with FLOW visibility and only with it")
	for _, vis := range []wire.LinkVisibility{wire.LinkVisibilityPrivate, wire.LinkVisibilityAll} {
		_, err := w.trySave(practiceOnly, vis, saveOpts{flowID: ptr(int64(7002))})
		wantCode(t, err, 400, "A flow is required with FLOW visibility and only with it")
	}
	if len(w.links(nobody).Mine) != 0 || len(w.links(practiceOnly).Mine) != 0 {
		t.Fatal("something was saved")
	}
}

func TestLinksInvalidInputAndOtherOwnersLinksAreRefused(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	id := w.save(author, wire.LinkVisibilityPrivate, saveOpts{}).ID
	_, err := w.trySave(w.user(), wire.LinkVisibilityPrivate, saveOpts{id: id})
	wantCode(t, err, 403, "Only the owner can change this link")
	_, err = w.trySave(author, wire.LinkVisibilityPrivate, saveOpts{id: id, period: "2025-2"})
	wantCode(t, err, 400, "The subject and period of a link cannot change")
	_, err = w.trySave(author, wire.LinkVisibilityPrivate, saveOpts{url: "http://example.org"})
	wantCode(t, err, 400, "Only HTTPS links without credentials or a custom port are allowed")
	_, err = w.trySave(author, wire.LinkVisibilityPrivate, saveOpts{title: ptr(strings.Repeat("x", 121))})
	wantCode(t, err, 400, "Title is too long")
	_, err = w.trySave(author, wire.LinkVisibilityPrivate, saveOpts{period: "2026-3"})
	wantCode(t, err, 400, "Invalid subject or period")
	_, err = w.m.s.links(w.ctx(), author.ID, 0, testPeriod)
	wantCode(t, err, 400, "Invalid subject or period")
	if got := w.save(author, wire.LinkVisibilityPrivate, saveOpts{title: ptr("  Заголовок  "), id: id}).Title; *got != "Заголовок" {
		t.Fatalf("title = %q", *got)
	}
	if got := w.save(author, wire.LinkVisibilityPrivate, saveOpts{title: ptr("   "), id: id}).Title; got != nil {
		t.Fatalf("title = %q", *got)
	}
	_, err = w.m.s.save(w.ctx(), author.ID, uuid.New(), wire.SaveSubjectLinkRequest{SubjectID: testSubject, SubjectName: " ",
		PeriodKey: testPeriod, Category: wire.LinkCategoryOther, URL: "https://example.org", Visibility: wire.LinkVisibilityPrivate})
	wantCode(t, err, 400, "Invalid subject name")
}

func TestLinksRestrictionsBlockPublishingVotingAndReportingWhilePrivateLinksStayAvailable(t *testing.T) {
	w := newWorld(t)
	w.premoderation(false)
	published := w.save(w.user(), wire.LinkVisibilityAll, saveOpts{url: "https://example.org/published"})
	restricted := w.user()
	for _, c := range []wire.RestrictionCapability{wire.RestrictionCapabilitySubmitResources, wire.RestrictionCapabilityVote,
		wire.RestrictionCapabilityReport} {
		w.restrict(restricted, c)
	}

	_, err := w.trySave(restricted, wire.LinkVisibilityAll, saveOpts{})
	wantCode(t, err, 403, "")
	private := w.save(restricted, wire.LinkVisibilityPrivate, saveOpts{})
	_, err = w.trySave(restricted, wire.LinkVisibilityAll, saveOpts{id: private.ID})
	wantCode(t, err, 403, "")
	_, err = w.m.s.vote(w.ctx(), restricted.ID, published.ID, 1)
	wantCode(t, err, 403, "")
	_, err = w.m.s.report(w.ctx(), restricted.ID, published.ID, wire.ModerationReportRequest{Reason: wire.ReportReasonSpam})
	wantCode(t, err, 403, "")
}

func TestLinksDailyLimitCountsNewRevisionsOnly(t *testing.T) {
	w := newWorld(t)
	w.setPolicy(func(p *wire.ModerationPolicy) { p.Premoderation = false; p.DailySubmissionLimit = 2 })
	author := w.user()
	first := w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/1"})
	w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/2"})

	_, err := w.trySave(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/3"})
	wantCode(t, err, 409, "Daily submission limit reached")
	if got := w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/1", id: first.ID}).URL; got != first.URL {
		t.Fatal(got)
	}
	w.save(author, wire.LinkVisibilityPrivate, saveOpts{url: "https://example.org/private"})
	n := 0
	for _, l := range w.links(author).Mine {
		if l.Status == wire.SubjectLinkStatusPublished {
			n++
		}
	}
	if n != 2 {
		t.Fatalf("published = %d", n)
	}
	w.clock.Advance(dayPlusSecond)
	w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/3"})
}

const dayPlusSecond = day + 1e9

func TestLinksVotesReplaceAndRemoveEachOtherAndALowScoreOpensAVotesCase(t *testing.T) {
	w := newWorld(t)
	w.setPolicy(func(p *wire.ModerationPolicy) { p.Premoderation = false; p.VoteThreshold = -2 })
	author := w.user()
	id := w.save(author, wire.LinkVisibilityAll, saveOpts{}).ID
	voter := w.user()
	vote := func(u *ports.User, v int) (wire.SubjectLink, error) { return w.m.s.vote(w.ctx(), u.ID, id, v) }

	for _, tc := range []struct{ value, score int }{{1, 1}, {-1, -1}, {0, 0}} {
		got, err := vote(voter, tc.value)
		if err != nil || got.Score != tc.score || got.MyVote != tc.value {
			t.Fatalf("vote %d: %+v %v", tc.value, got, err)
		}
	}
	_, err := vote(voter, 2)
	wantCode(t, err, 400, "Vote must be -1, 0 or 1")
	_, err = vote(author, 1)
	wantCode(t, err, 409, "Not allowed on own links")
	rev := w.latestApproved(id).ID
	if _, err := vote(voter, -1); err != nil {
		t.Fatal(err)
	}
	if w.openCaseOf(rev) != nil {
		t.Fatal("a case above the threshold")
	}
	if _, err := vote(w.user(), -1); err != nil {
		t.Fatal(err)
	}
	if c := w.openCaseOf(rev); c == nil || c.Reason != wire.ModerationCaseReasonVotes {
		t.Fatalf("case = %+v", c)
	}
	seen := w.links(voter).Shared[0]
	if seen.Score != -2 || seen.MyVote != -1 {
		t.Fatalf("seen = %+v", seen)
	}
}

func TestLinksPinningAcceptsOnlyLinksTheViewerSees(t *testing.T) {
	w := newWorld(t)
	w.premoderation(false)
	viewer := w.user()
	shared := w.save(w.user(), wire.LinkVisibilityAll, saveOpts{url: "https://example.org/shared"})
	hidden := w.save(w.practice(w.user(), 7002), wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002)), url: "https://example.org/group"})
	own := w.save(viewer, wire.LinkVisibilityPrivate, saveOpts{url: "https://example.org/own"})
	pin := func(subject int64, id *uuid.UUID) (*uuid.UUID, error) {
		r, err := w.m.s.pin(w.ctx(), viewer.ID, subject, wire.PinSubjectLinkRequest{PeriodKey: testPeriod, LinkID: id})
		return r.PinnedID, err
	}

	if got, err := pin(testSubject, &shared.ID); err != nil || *got != shared.ID || *w.links(viewer).PinnedID != shared.ID {
		t.Fatalf("pin shared: %v %v", got, err)
	}
	if got, err := pin(testSubject, &own.ID); err != nil || *got != own.ID {
		t.Fatalf("pin own: %v %v", got, err)
	}
	_, err := pin(testSubject, &hidden.ID)
	wantCode(t, err, 404, "Link not found")
	_, err = pin(43, &shared.ID)
	wantCode(t, err, 404, "Link not found")
	if *w.links(viewer).PinnedID != own.ID {
		t.Fatal("the pin moved")
	}
	if got, err := pin(testSubject, nil); err != nil || got != nil || w.links(viewer).PinnedID != nil {
		t.Fatalf("unpin: %v %v", got, err)
	}
}

func TestLinksDeletingALinkWithdrawsItsOpenCasesAndRemovesItForEverybody(t *testing.T) {
	w := newWorld(t)
	author, reader := w.user(), w.user()
	id := w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/first"}).ID
	w.decideLink(id, wire.ModerationActionApprove, nil)
	if _, err := w.m.s.pin(w.ctx(), reader.ID, testSubject, wire.PinSubjectLinkRequest{PeriodKey: testPeriod, LinkID: &id}); err != nil {
		t.Fatal(err)
	}
	w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/second", id: id})
	pending := w.pending(id).ID
	if w.openCaseOf(pending) == nil {
		t.Fatal("no open case")
	}

	wantCode(t, w.m.s.delete(w.ctx(), reader.ID, id), 403, "Only the owner can delete this link")
	if err := w.m.s.delete(w.ctx(), author.ID, id); err != nil {
		t.Fatal(err)
	}
	if c := w.caseOf(pending); c.Status != "WITHDRAWN" {
		t.Fatalf("case = %+v", c)
	}
	if l, _ := w.m.s.st.findLink(w.ctx(), id); l != nil {
		t.Fatal("the link stays")
	}
	if r := w.links(reader); len(r.Shared) != 0 || r.PinnedID != nil {
		t.Fatalf("reader = %+v", r)
	}
	if err := w.m.s.delete(w.ctx(), author.ID, id); err != nil {
		t.Fatalf("a second delete: %v", err)
	}
}

func TestLinksReportsTargetTheShownRevisionAndTheQueueDescribesIt(t *testing.T) {
	w := newWorld(t)
	w.premoderation(false)
	author := w.user()
	id := w.save(author, wire.LinkVisibilityAll, saveOpts{title: ptr("Материалы")}).ID
	rev := w.latestApproved(id).ID
	reporters := []*ports.User{w.user(), w.user(), w.user()}

	got, err := w.m.s.report(w.ctx(), reporters[0].ID, id, wire.ModerationReportRequest{Reason: wire.ReportReasonBroken,
		Comment: ptr("Не открывается")})
	if err != nil || !got.ReportedByMe {
		t.Fatalf("report: %+v %v", got, err)
	}
	if w.links(reporters[1]).Shared[0].ReportedByMe {
		t.Fatal("reportedByMe of another viewer")
	}
	_, err = w.m.s.report(w.ctx(), author.ID, id, wire.ModerationReportRequest{Reason: wire.ReportReasonSpam})
	wantCode(t, err, 409, "Not allowed on own links")
	for _, r := range reporters[1:] {
		if _, err := w.m.s.report(w.ctx(), r.ID, id, wire.ModerationReportRequest{Reason: wire.ReportReasonBroken}); err != nil {
			t.Fatal(err)
		}
	}

	c := w.openCaseOf(rev)
	if c == nil || c.Reason != wire.ModerationCaseReasonReports {
		t.Fatalf("case = %+v", c)
	}
	var described wire.ModerationCaseTarget
	if err := w.db.InReadTx(w.ctx(), func(ctx context.Context) error {
		var err error
		described, err = w.m.Target().Describe(ctx, rev, w.moderator)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	target := described.(wire.SubjectLinkTarget)
	if target.Revision.LinkID != id || target.Revision.Number != 1 || target.Link.ID != id ||
		target.Link.Status != wire.SubjectLinkStatusPublished || target.Author.ISU != author.ISU ||
		len(target.Reports) != 3 || target.SubmitterHistory.Approved != 1 {
		t.Fatalf("target = %+v", target)
	}
}

func TestLinksHidingEverythingByAnAuthorHidesPublishedLinksAndRejectsPendingRevisions(t *testing.T) {
	w := newWorld(t)
	author := w.practice(w.user(), 7002)
	classmate := w.practice(w.user(), 7002)
	group := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002)), url: "https://example.org/group"}).ID
	w.decideLink(group, wire.ModerationActionApprove, nil)
	pending := w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/pending"}).ID
	second := w.save(author, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/second"}).ID
	private := w.save(author, wire.LinkVisibilityPrivate, saveOpts{url: "https://example.org/private"}).ID
	pendingRev, secondRev := w.pending(pending).ID, w.pending(second).ID

	if _, err := w.decide(pendingRev, wire.ModerationActionHideAllByUser, ptr("Спам"), nil); err != nil {
		t.Fatal(err)
	}

	if len(w.links(classmate).Shared) != 0 {
		t.Fatal("still shared")
	}
	mine := map[uuid.UUID]wire.SubjectLink{}
	for _, l := range w.links(author).Mine {
		mine[l.ID] = l
	}
	if mine[group].Status != wire.SubjectLinkStatusHidden || mine[pending].Status != wire.SubjectLinkStatusRejected ||
		mine[private].Status != wire.SubjectLinkStatusPrivate {
		t.Fatalf("mine = %+v", mine)
	}
	if w.caseOf(pendingRev).Status != "OPEN" || w.caseOf(secondRev).Status != "WITHDRAWN" {
		t.Fatal("cases")
	}
}

func TestLinksFlowOptionsAreStoredAsBackendHasThemAndShownToModerators(t *testing.T) {
	w := newWorld(t)
	author := w.lecture(w.practice(w.user(), 7002), 7001, "P3119, P3120")
	options := []wire.LinkAudience{{FlowID: 7001, Label: "client label", TypeID: 9, Depth: 3}, {FlowID: 7002, Label: "P3119", TypeID: 3, Depth: 1}}
	id := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002)), options: &options}).ID

	r := w.pending(id)
	var described wire.ModerationCaseTarget
	if err := w.db.InReadTx(w.ctx(), func(ctx context.Context) error {
		var err error
		described, err = w.m.Target().Describe(ctx, r.ID, w.moderator)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	want := []wire.LinkAudience{{FlowID: 7001, Label: "P3119, P3120", TypeID: 1, Depth: 1}, {FlowID: 7002, Label: "P3119", TypeID: 3, Depth: 1}}
	if got := described.(wire.SubjectLinkTarget).Revision.FlowOptions; got == nil || !slices.Equal(*got, want) {
		t.Fatalf("options = %+v", got)
	}
}

func TestLinksFlowOptionsAreOptionalAndPrivateLinksAndUnchangedContentStoreNone(t *testing.T) {
	w := newWorld(t)
	author := w.lecture(w.practice(w.user(), 7002), 7001, "P3119")
	old := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002))}).ID
	if w.latest(old).FlowOptions != nil {
		t.Fatal("options without options")
	}
	one := []wire.LinkAudience{{FlowID: 7002, Label: "P3119", TypeID: 3, Depth: 1}}
	private := w.save(author, wire.LinkVisibilityPrivate, saveOpts{options: &one}).ID
	if w.latest(private) != nil {
		t.Fatal("a private revision")
	}
	url := "https://example.org/same"
	none := []wire.LinkAudience{}
	id := w.save(author, wire.LinkVisibilityAll, saveOpts{url: url, options: &none}).ID
	if got := string(w.latest(id).FlowOptions); got != "[]" {
		t.Fatalf("stored = %s", got)
	}
	w.save(author, wire.LinkVisibilityAll, saveOpts{url: url, id: id, options: &one})
	if all, _ := w.m.s.st.revisionsOf(w.ctx(), id); len(all) != 1 {
		t.Fatalf("revisions = %d", len(all))
	}
}

func TestLinksMalformedFlowOptionsAreRefusedBeforeAnythingIsSaved(t *testing.T) {
	w := newWorld(t)
	author := w.lecture(w.practice(w.user(), 7002), 7001, "P3119")
	w.practice(w.user(), 7003)
	good := wire.LinkAudience{FlowID: 7002, Label: "P3119", TypeID: 3, Depth: 1}
	with := func(f func(a *wire.LinkAudience)) wire.LinkAudience { a := good; f(&a); return a }
	many := []wire.LinkAudience{good}
	for i := int64(1); i <= 32; i++ {
		many = append(many, wire.LinkAudience{FlowID: 8000 + i, Label: fmt.Sprintf("P%d", i), TypeID: 3, Depth: 1})
	}
	for _, tc := range []struct {
		options []wire.LinkAudience
		message string
	}{
		{[]wire.LinkAudience{{FlowID: 7001, Label: "P3119", TypeID: 1, Depth: 1}}, "The flow must be one of the flow options"},
		{[]wire.LinkAudience{good, good}, "Invalid flow options"},
		{[]wire.LinkAudience{good, with(func(a *wire.LinkAudience) { a.FlowID = 0 })}, "Invalid flow options"},
		{[]wire.LinkAudience{with(func(a *wire.LinkAudience) { a.Label = " " })}, "Invalid flow options"},
		{[]wire.LinkAudience{with(func(a *wire.LinkAudience) { a.Label = strings.Repeat("x", 201) })}, "Invalid flow options"},
		{[]wire.LinkAudience{with(func(a *wire.LinkAudience) { a.TypeID = -1 })}, "Invalid flow options"},
		{[]wire.LinkAudience{with(func(a *wire.LinkAudience) { a.Depth = 0 })}, "Invalid flow options"},
		{[]wire.LinkAudience{with(func(a *wire.LinkAudience) { a.Depth = 11 })}, "Invalid flow options"},
		{many, "Invalid flow options"},
		{[]wire.LinkAudience{good, {FlowID: 7003, Label: "P3120", TypeID: 3, Depth: 1}}, "audience_unavailable"},
	} {
		_, err := w.trySave(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002)), options: &tc.options})
		wantCode(t, err, 400, tc.message)
	}
	if len(w.links(author).Mine) != 0 {
		t.Fatal("something was saved")
	}
}

func TestLinksModeratorApprovesAFlowLinkForAnotherFlowAndAnUndoMovesItBack(t *testing.T) {
	w := newWorld(t)
	author := w.lecture(w.practice(w.user(), 7002), 7001, "P3119, P3120")
	lectureOnly := w.lecture(w.user(), 7001, "P3119, P3120")
	options := []wire.LinkAudience{{FlowID: 7001, Label: "P3119, P3120", TypeID: 1, Depth: 1}, {FlowID: 7002, Label: "P3119", TypeID: 3, Depth: 1}}
	id := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002)), options: &options}).ID
	rev := w.pending(id).ID

	d, err := w.decide(rev, wire.ModerationActionApprove, nil, ptr(int64(7001)))
	if err != nil {
		t.Fatal(err)
	}
	if *d.FlowID != 7001 || *w.latestApproved(id).FlowID != 7001 || *d.Prior.Target.FlowID != 7002 {
		t.Fatalf("decision = %+v", d)
	}
	mine := w.links(author).Mine[0]
	if *mine.FlowID != 7001 || *mine.AudienceLabel != "P3119, P3120" || mine.Status != wire.SubjectLinkStatusPublished {
		t.Fatalf("mine = %+v", mine)
	}
	if got := ids(w.links(lectureOnly).Shared); !slices.Equal(got, []uuid.UUID{id}) {
		t.Fatalf("lecture sees %v", got)
	}

	if err := w.revert(d); err != nil {
		t.Fatal(err)
	}
	r, _ := w.m.s.st.findRevision(w.ctx(), rev)
	if *r.FlowID != 7002 || r.Status != wire.LinkRevisionStatusPending || *w.links(author).Mine[0].FlowID != 7002 {
		t.Fatalf("reverted = %+v", r)
	}
	if len(w.links(lectureOnly).Shared) != 0 {
		t.Fatal("still shared after the undo")
	}
}

func TestLinksModeratorNarrowsAPublicLinkToOneOfItsFlowOptionsAndAnUndoMakesItPublicAgain(t *testing.T) {
	w := newWorld(t)
	author := w.lecture(w.practice(w.user(), 7002), 7001, "P3119, P3120")
	groupmate := w.practice(w.user(), 7002)
	outsider := w.user()
	options := []wire.LinkAudience{{FlowID: 7001, Label: "P3119, P3120", TypeID: 1, Depth: 1}, {FlowID: 7002, Label: "P3119", TypeID: 3, Depth: 1}}
	id := w.save(author, wire.LinkVisibilityAll, saveOpts{options: &options}).ID
	rev := w.pending(id).ID

	d, err := w.decide(rev, wire.ModerationActionApprove, nil, ptr(int64(7002)))
	if err != nil {
		t.Fatal(err)
	}
	approved := w.latestApproved(id)
	if *d.FlowID != 7002 || approved.Visibility != wire.LinkVisibilityFlow || *approved.FlowID != 7002 || d.Prior.Target.FlowID != nil {
		t.Fatalf("approved = %+v", approved)
	}
	mine := w.links(author).Mine[0]
	if mine.Visibility != wire.LinkVisibilityFlow || *mine.FlowID != 7002 || mine.Status != wire.SubjectLinkStatusPublished {
		t.Fatalf("mine = %+v", mine)
	}
	if got := ids(w.links(groupmate).Shared); !slices.Equal(got, []uuid.UUID{id}) || len(w.links(outsider).Shared) != 0 {
		t.Fatal("audience")
	}

	if err := w.revert(d); err != nil {
		t.Fatal(err)
	}
	r, _ := w.m.s.st.findRevision(w.ctx(), rev)
	if r.Visibility != wire.LinkVisibilityAll || r.FlowID != nil || r.Status != wire.LinkRevisionStatusPending {
		t.Fatalf("reverted = %+v", r)
	}
	if l := w.links(author).Mine[0]; l.Visibility != wire.LinkVisibilityAll || l.FlowID != nil {
		t.Fatalf("link = %+v", l)
	}
	if len(w.links(groupmate).Shared) != 0 {
		t.Fatal("shared after the undo")
	}
	if _, err := w.decide(rev, wire.ModerationActionApprove, nil, nil); err != nil {
		t.Fatal(err)
	}
	if got := ids(w.links(outsider).Shared); !slices.Equal(got, []uuid.UUID{id}) {
		t.Fatalf("outsider sees %v", got)
	}
}

func TestLinksFlowOfAnApprovalMustBeOneOfTheOptionsOfAFlowOrPublicLink(t *testing.T) {
	w := newWorld(t)
	author := w.lecture(w.practice(w.user(), 7002), 7001, "P3119")
	w.practice(w.user(), 7003)
	options := []wire.LinkAudience{{FlowID: 7002, Label: "P3119", TypeID: 3, Depth: 1}}
	flow := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002)), options: &options}).ID
	public := w.save(author, wire.LinkVisibilityAll, saveOpts{options: &options}).ID
	without := w.save(author, wire.LinkVisibilityFlow, saveOpts{flowID: ptr(int64(7002))}).ID
	publicWithout := w.save(author, wire.LinkVisibilityAll, saveOpts{}).ID
	for _, tc := range []struct {
		link    uuid.UUID
		flow    int64
		message string
	}{
		{flow, 7001, "The flow must be one of the link's flow options"},
		{public, 7001, "The flow must be one of the link's flow options"},
		{public, 7003, "The flow must be one of the link's flow options"},
		{without, 7001, "The link has no flow options"},
		{publicWithout, 7002, "The link has no flow options"},
	} {
		r := w.pending(tc.link)
		_, err := w.decide(r.ID, wire.ModerationActionApprove, nil, ptr(tc.flow))
		wantCode(t, err, 400, tc.message)
		if w.openCaseOf(r.ID) == nil || w.pending(tc.link).Visibility != r.Visibility {
			t.Fatal("a refused approval changed something")
		}
	}

	r := w.pending(flow)
	d, err := w.decide(r.ID, wire.ModerationActionApprove, nil, ptr(int64(7002)))
	if err != nil || d.FlowID != nil || *w.latestApproved(flow).FlowID != 7002 {
		t.Fatalf("same flow: %+v %v", d, err)
	}
}

func TestLinksApprovalFlowRefusesAPrivateRevision(t *testing.T) {
	w := newWorld(t)
	author := w.user()
	id := w.save(author, wire.LinkVisibilityAll, saveOpts{}).ID
	rev := w.pending(id)
	if _, err := w.db.Pool().Exec(w.ctx(), `UPDATE subject_link_revisions SET visibility = 'PRIVATE' WHERE id = $1`, rev.ID); err != nil {
		t.Fatal(err)
	}
	_, err := w.m.Target().ApprovalFlow(w.ctx(), rev.ID, 7002)
	wantCode(t, err, 400, "Only a FLOW or ALL link can be approved for a flow")
	_, err = w.m.Target().OwnerID(w.ctx(), uuid.New())
	wantCode(t, err, 404, "Link revision not found")
}

func TestLinksNullFlowOptionIsRefusedAsInvalidOptions(t *testing.T) {
	w := newWorld(t)
	author := w.practice(w.user(), 7002)
	good := &wire.LinkAudience{FlowID: 7002, Label: "P3119", TypeID: 3, Depth: 1}
	options := []*wire.LinkAudience{good, nil}
	_, err := w.m.s.save(w.ctx(), author.ID, uuid.New(), wire.SaveSubjectLinkRequest{SubjectID: testSubject,
		SubjectName: "Предмет", PeriodKey: testPeriod, Category: wire.LinkCategoryOther, URL: "https://example.org/x",
		Visibility: wire.LinkVisibilityFlow, FlowID: ptr(int64(7002)), FlowOptions: &options})
	wantCode(t, err, 400, "Invalid flow options")
}

func TestLinksModeratorSeesTheOtherPublishedLinksOfTheSubject(t *testing.T) {
	w := newWorld(t)
	w.premoderation(false)
	first, second := w.practice(w.user(), 7001), w.user()
	sheet := "https://docs.google.com/spreadsheets/d/example/edit"
	popular := w.save(second, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/popular", category: wire.LinkCategoryNotes})
	if _, err := w.m.s.vote(w.ctx(), first.ID, popular.ID, 1); err != nil {
		t.Fatal(err)
	}
	plain := w.save(second, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/plain", category: wire.LinkCategoryNotes})
	// A flow link counts too, and a repeat goes first in whatever category.
	repeat := w.save(first, wire.LinkVisibilityFlow, saveOpts{url: sheet + "#gid=7", flowID: ptr(int64(7001)), category: wire.LinkCategoryOther})
	w.save(second, wire.LinkVisibilityPrivate, saveOpts{url: "https://example.org/private"})
	hidden := w.save(second, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/hidden"})
	hiddenRev := w.latestApproved(hidden.ID).ID
	if err := w.db.InTx(w.ctx(), func(ctx context.Context) error {
		_, err := w.OpenCase(ctx, targetType, hiddenRev, wire.ModerationCaseReasonReports)
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.decide(hiddenRev, wire.ModerationActionHide, nil, nil); err != nil {
		t.Fatal(err)
	}

	w.premoderation(true)
	w.save(second, wire.LinkVisibilityAll, saveOpts{url: "https://example.org/pending"})
	reviewed := w.save(w.user(), wire.LinkVisibilityAll, saveOpts{url: sheet + "#gid=42", category: wire.LinkCategoryScores})
	described, err := w.m.Target().Describe(w.ctx(), w.pending(reviewed.ID).ID, w.moderator)
	if err != nil {
		t.Fatal(err)
	}
	published := described.(wire.SubjectLinkTarget).Published
	want := []uuid.UUID{repeat.ID, popular.ID, plain.ID}
	if len(published) != len(want) {
		t.Fatalf("published %+v", published)
	}
	for i, p := range published {
		approved := w.latestApproved(p.Link.ID).ID
		if p.CaseID == nil || !slices.ContainsFunc(w.cases, func(c *fakeCase) bool { return c.ID == *p.CaseID && c.TargetID == approved }) {
			t.Fatalf("published[%d] has no case of its shown revision: %+v", i, p)
		}
		if p.Link.ID != want[i] || p.SameURL != (i == 0) || p.Link.Status != wire.SubjectLinkStatusPublished || p.Link.Author == nil {
			t.Fatalf("published[%d] = %+v", i, p)
		}
	}

	// The link's own approved version is not a repeat of its edit.
	w.decideLink(reviewed.ID, wire.ModerationActionApprove, nil)
	described, err = w.m.Target().Describe(w.ctx(), w.latestApproved(reviewed.ID).ID, w.moderator)
	if err != nil || len(described.(wire.SubjectLinkTarget).Published) != len(want) {
		t.Fatal("own link listed", err)
	}
}
