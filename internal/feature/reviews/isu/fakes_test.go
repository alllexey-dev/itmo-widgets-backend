package isu

import (
	"context"
	"slices"
	"sort"
	"strconv"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// fakeClient is an in-memory ISU: flow teachers and members by flow number, scripted failures and a call log.
type fakeClient struct {
	mu            sync.Mutex
	teachers      map[int64][]int
	members       map[int64][]int
	loginFailure  Category
	rotated       *string
	rotatedExpiry *time.Time
	failAlways    map[string]Category
	failOnce      map[string]Category
	beforeRequest func(where string)
	calls         []string
	identities    []string
	sessions      int
	inTx          bool // set when a request arrived inside a transaction
}

func newFakeClient() *fakeClient {
	f := &fakeClient{}
	f.reset()
	return f
}

func (f *fakeClient) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.teachers, f.members = map[int64][]int{}, map[int64][]int{}
	f.loginFailure, f.rotated, f.rotatedExpiry = "", nil, nil
	f.failAlways, f.failOnce = map[string]Category{}, map[string]Category{}
	f.beforeRequest = func(string) {}
	f.calls, f.identities = nil, nil
}

func (f *fakeClient) callLog() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

func (f *fakeClient) clearCalls() {
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
}

func (f *fakeClient) Login(ctx context.Context, identity string) (*Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.inTx = f.inTx || db.Active(ctx)
	f.calls = append(f.calls, "login")
	f.identities = append(f.identities, identity)
	if f.loginFailure != "" {
		return nil, &Failure{Category: f.loginFailure, Where: "login"}
	}
	f.sessions++
	return NewSession(strconv.Itoa(f.sessions), f.rotated, f.rotatedExpiry), nil
}

func (f *fakeClient) Members(ctx context.Context, _ *Session, flowID int64, _ jsonx.LocalDate) ([]ports.FlowMember, error) {
	ids, err := f.answer(ctx, "members/"+strconv.FormatInt(flowID, 10), func() []int { return f.members[flowID] })
	return rosterOf(ids...), err
}

func rosterOf(ids ...int) []ports.FlowMember {
	out := make([]ports.FlowMember, len(ids))
	for i, id := range ids {
		out[i].ISU = id
	}
	return out
}

func (f *fakeClient) Teachers(ctx context.Context, _ *Session, flowID int64) ([]int, error) {
	return f.answer(ctx, "teachers/"+strconv.FormatInt(flowID, 10), func() []int { return f.teachers[flowID] })
}

func (f *fakeClient) answer(ctx context.Context, where string, result func() []int) ([]int, error) {
	f.mu.Lock()
	f.inTx = f.inTx || db.Active(ctx)
	f.calls = append(f.calls, where)
	before := f.beforeRequest
	f.mu.Unlock()
	before(where)
	f.mu.Lock()
	defer f.mu.Unlock()
	if c, ok := f.failOnce[where]; ok {
		delete(f.failOnce, where)
		return nil, &Failure{Category: c, Where: where}
	}
	if c, ok := f.failAlways[where]; ok {
		return nil, &Failure{Category: c, Where: where}
	}
	out := slices.Clone(result())
	if out == nil {
		out = []int{}
	}
	return out, nil
}

// fakeCredentials keeps the service_credentials rows the way ServiceCredentialStore writes them.
type fakeCredentials struct {
	mu        sync.Mutex
	clock     func() time.Time
	rows      map[wire.ServiceCredential]*credentialRow
	listeners []ports.CredentialReplacedListener
}

type credentialRow struct {
	value         *string
	status        wire.ServiceCredentialStatus
	expiresAt     *time.Time
	lastUsedAt    *time.Time
	lastRenewedAt *time.Time
	lastErrorAt   *time.Time
	lastError     *string
	source        *wire.CredentialSource
}

func newFakeCredentials(now func() time.Time) *fakeCredentials {
	f := &fakeCredentials{clock: now, rows: map[wire.ServiceCredential]*credentialRow{}}
	for _, c := range []wire.ServiceCredential{wire.ServiceCredentialIsuKeycloakIdentity, wire.ServiceCredentialGeminiApiKey,
		wire.ServiceCredentialMyItmoRefreshToken} {
		f.rows[c] = &credentialRow{status: wire.ServiceCredentialStatusMissing}
	}
	return f
}

func ptr[T any](v T) *T { return &v }

func (f *fakeCredentials) set(c wire.ServiceCredential, value string, status wire.ServiceCredentialStatus, renewedAt *time.Time) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.rows[c] = &credentialRow{value: &value, status: status, lastRenewedAt: renewedAt, source: ptr(wire.CredentialSource("SEED"))}
}

func (f *fakeCredentials) row(c wire.ServiceCredential) credentialRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.rows[c]
}

func (f *fakeCredentials) InitializeFromBootstrap(_ context.Context, c wire.ServiceCredential, seed *string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if seed == nil || *seed == "" || f.rows[c].value != nil {
		return nil
	}
	f.rows[c] = &credentialRow{value: ptr(*seed), status: wire.ServiceCredentialStatusUnknown, source: ptr(wire.CredentialSource("SEED"))}
	return nil
}

func (f *fakeCredentials) Value(_ context.Context, c wire.ServiceCredential) (*string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rows[c].value, nil
}

func (f *fakeCredentials) State(_ context.Context, c wire.ServiceCredential) (ports.ServiceCredentialState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.stateLocked(c), nil
}

func (f *fakeCredentials) stateLocked(c wire.ServiceCredential) ports.ServiceCredentialState {
	r := f.rows[c]
	return ports.ServiceCredentialState{Credential: c, Present: r.value != nil, Status: r.status, ExpiresAt: r.expiresAt,
		LastUsedAt: r.lastUsedAt, LastRenewedAt: r.lastRenewedAt, LastErrorAt: r.lastErrorAt, LastError: r.lastError,
		UpdatedSource: r.source}
}

func (f *fakeCredentials) RecordRenewal(_ context.Context, c wire.ServiceCredential, rotated *string, expiresAt *time.Time) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.renewLocked(c, rotated, expiresAt)
	return nil
}

func (f *fakeCredentials) renewLocked(c wire.ServiceCredential, rotated *string, expiresAt *time.Time) {
	r := f.rows[c]
	now := f.clock()
	if rotated != nil {
		r.value, r.expiresAt, r.source = ptr(*rotated), expiresAt, ptr(wire.CredentialSource("ROTATION"))
	}
	if r.value == nil {
		return
	}
	r.status, r.lastUsedAt, r.lastRenewedAt, r.lastError = wire.ServiceCredentialStatusOk, &now, &now, nil
}

func (f *fakeCredentials) RecordUse(_ context.Context, c wire.ServiceCredential) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.rows[c]
	if r.value == nil {
		return nil
	}
	now := f.clock()
	r.status, r.lastUsedAt = wire.ServiceCredentialStatusOk, &now
	return nil
}

func (f *fakeCredentials) RecordFailure(_ context.Context, c wire.ServiceCredential, status wire.ServiceCredentialStatus, summary string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.rows[c]
	if r.value != nil {
		r.status = status
	}
	now := f.clock()
	r.lastErrorAt, r.lastError = &now, ptr(summary)
	return nil
}

func (f *fakeCredentials) Rotate(ctx context.Context, c wire.ServiceCredential,
	use func(context.Context, string, ports.ServiceCredentialState) (*string, *time.Time, error),
) (bool, error) {
	f.mu.Lock()
	r := f.rows[c]
	if r.value == nil {
		f.mu.Unlock()
		return false, nil
	}
	value, state := *r.value, f.stateLocked(c)
	f.mu.Unlock()
	rotated, expiresAt, err := use(db.NoTx(ctx), value, state)
	if err != nil {
		return true, err
	}
	f.mu.Lock()
	f.renewLocked(c, rotated, expiresAt)
	f.mu.Unlock()
	return true, nil
}

// replace is what an admin's replacement does, then the listeners hear about it.
func (f *fakeCredentials) replace(ctx context.Context, c wire.ServiceCredential, value string) error {
	f.mu.Lock()
	f.rows[c] = &credentialRow{value: &value, status: wire.ServiceCredentialStatusUnknown, source: ptr(wire.CredentialSource("ADMIN"))}
	listeners := slices.Clone(f.listeners)
	f.mu.Unlock()
	for _, l := range listeners {
		if err := l.CredentialReplaced(ctx, c); err != nil {
			return err
		}
	}
	return nil
}

// fakeReviews is the verification queue of teacher_reviews.
type fakeReviews struct {
	mu      sync.Mutex
	reviews map[uuid.UUID]*reviewRow
	coaches map[int]bool
}

type reviewRow struct {
	authorID     uuid.UUID
	authorISU    int
	teacher      int
	verification string
	basis        string
	flow         *int64
	dueAt        *time.Time
	attempts     int
	checkedAt    *time.Time
	flows        []int64
}

func newFakeReviews() *fakeReviews {
	return &fakeReviews{reviews: map[uuid.UUID]*reviewRow{}, coaches: map[int]bool{}}
}

func (f *fakeReviews) add(authorISU, teacher int, flows []int64, dueAt time.Time) uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := uuid.New()
	f.reviews[id] = &reviewRow{authorID: uuid.New(), authorISU: authorISU, teacher: teacher, verification: "PENDING",
		dueAt: &dueAt, flows: flows}
	return id
}

func (f *fakeReviews) get(id uuid.UUID) reviewRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.reviews[id]
}

func (f *fakeReviews) update(id uuid.UUID, fn func(*reviewRow)) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.reviews[id]; r != nil {
		fn(r)
	}
}

func (f *fakeReviews) delete(id uuid.UUID) {
	f.mu.Lock()
	defer f.mu.Unlock()
	delete(f.reviews, id)
}

func (f *fakeReviews) Due(_ context.Context, now time.Time, limit int) ([]ports.VerificationTask, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ports.VerificationTask
	for id, r := range f.reviews {
		if r.verification == "PENDING" && r.dueAt != nil && !r.dueAt.After(now) {
			out = append(out, ports.VerificationTask{ReviewID: id, AuthorID: r.authorID, AuthorISU: r.authorISU,
				TeacherISU: r.teacher, DueAt: *r.dueAt, Attempts: r.attempts})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DueAt.Before(out[j].DueAt) })
	return out[:min(limit, len(out))], nil
}

func (f *fakeReviews) Candidates(_ context.Context, t ports.VerificationTask) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if r := f.reviews[t.ReviewID]; r != nil {
		return slices.Clone(r.flows), nil
	}
	return nil, nil
}

func (f *fakeReviews) IsSportTeacher(_ context.Context, t ports.VerificationTask) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.coaches[t.TeacherISU], nil
}

// started is the guard of every write: the review is still pending at the due time the run read.
func (f *fakeReviews) started(t ports.VerificationTask) *reviewRow {
	r := f.reviews[t.ReviewID]
	if r == nil || r.verification != "PENDING" || r.dueAt == nil || !r.dueAt.Equal(t.DueAt) {
		return nil
	}
	return r
}

func (f *fakeReviews) MarkVerified(_ context.Context, t ports.VerificationTask, flow int64, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.started(t)
	if r == nil {
		return false, nil
	}
	r.verification, r.basis, r.flow, r.dueAt, r.checkedAt = "VERIFIED", "ISU_FLOW", &flow, nil, &now
	return true, nil
}

func (f *fakeReviews) MarkSportTeacher(_ context.Context, t ports.VerificationTask, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.started(t)
	if r == nil {
		return false, nil
	}
	r.verification, r.basis, r.flow, r.dueAt, r.checkedAt = "VERIFIED", "SPORT_TEACHER", nil, nil, &now
	return true, nil
}

func (f *fakeReviews) MarkUnverified(_ context.Context, t ports.VerificationTask, now time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.started(t)
	if r == nil {
		return false, nil
	}
	r.verification, r.dueAt, r.checkedAt = "UNVERIFIED", nil, &now
	return true, nil
}

func (f *fakeReviews) Postpone(_ context.Context, t ports.VerificationTask, until time.Time, countAttempt bool) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.started(t)
	if r == nil {
		return false, nil
	}
	r.dueAt = &until
	if countAttempt {
		r.attempts++
	}
	return true, nil
}

func (f *fakeReviews) PostponeAllDue(_ context.Context, now, until time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.reviews {
		if r.verification == "PENDING" && r.dueAt != nil && !r.dueAt.After(now) {
			r.dueAt = &until
			n++
		}
	}
	return n, nil
}

func (f *fakeReviews) RescheduleAllPending(_ context.Context, now time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.reviews {
		if r.verification == "PENDING" {
			r.dueAt, r.attempts = &now, 0
			n++
		}
	}
	return n, nil
}

// fakeLinks is the ISU check queue of pending FLOW revisions.
type fakeLinks struct {
	mu        sync.Mutex
	revisions map[uuid.UUID]*linkRow
}

type linkRow struct {
	authorISU int
	flow      int64
	pending   bool
	caseOpen  bool
	dueAt     *time.Time
	attempts  int
	approved  bool
	note      int // the flow size of the approval
}

func newFakeLinks() *fakeLinks { return &fakeLinks{revisions: map[uuid.UUID]*linkRow{}} }

func (f *fakeLinks) add(authorISU int, flow int64, dueAt time.Time) uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := uuid.New()
	f.revisions[id] = &linkRow{authorISU: authorISU, flow: flow, pending: true, caseOpen: true, dueAt: &dueAt}
	return id
}

func (f *fakeLinks) get(id uuid.UUID) linkRow {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.revisions[id]
}

func (f *fakeLinks) Due(_ context.Context, now time.Time, limit int) ([]ports.FlowLinkCheck, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []ports.FlowLinkCheck
	for id, r := range f.revisions {
		if r.pending && r.dueAt != nil && !r.dueAt.After(now) {
			out = append(out, ports.FlowLinkCheck{RevisionID: id, AuthorISU: r.authorISU, FlowID: r.flow, DueAt: *r.dueAt,
				Attempts: r.attempts})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].DueAt.Before(out[j].DueAt) })
	return out[:min(limit, len(out))], nil
}

func (f *fakeLinks) started(c ports.FlowLinkCheck) *linkRow {
	r := f.revisions[c.RevisionID]
	if r == nil || r.dueAt == nil || !r.dueAt.Equal(c.DueAt) {
		return nil
	}
	return r
}

func (f *fakeLinks) Approve(_ context.Context, c ports.FlowLinkCheck, size int) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.started(c)
	if r == nil || !r.pending {
		return false, nil
	}
	r.dueAt = nil
	if !r.caseOpen {
		return false, nil
	}
	r.approved, r.pending, r.note = true, false, size
	return true, nil
}

func (f *fakeLinks) LeaveToModerators(_ context.Context, c ports.FlowLinkCheck) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.started(c)
	if r == nil {
		return false, nil
	}
	r.dueAt = nil
	return true, nil
}

func (f *fakeLinks) Postpone(_ context.Context, c ports.FlowLinkCheck, until time.Time) (bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	r := f.started(c)
	if r == nil {
		return false, nil
	}
	r.dueAt = &until
	r.attempts++
	return true, nil
}

func (f *fakeLinks) PostponeAllDue(_ context.Context, now, until time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.revisions {
		if r.pending && r.dueAt != nil && !r.dueAt.After(now) {
			r.dueAt = &until
			n++
		}
	}
	return n, nil
}

func (f *fakeLinks) RescheduleAllPending(_ context.Context, now time.Time) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	n := 0
	for _, r := range f.revisions {
		if r.pending && r.dueAt != nil {
			r.dueAt, r.attempts = &now, 0
			n++
		}
	}
	return n, nil
}

// fakeUsers answers FindISUByID only, the one call the readers make.
type fakeUsers struct {
	ports.UserReader
	mu   sync.Mutex
	isus map[uuid.UUID]int
}

func (f *fakeUsers) add(isu int) uuid.UUID {
	f.mu.Lock()
	defer f.mu.Unlock()
	id := uuid.New()
	f.isus[id] = isu
	return id
}

func (f *fakeUsers) FindISUByID(_ context.Context, id uuid.UUID) (int, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	isu, ok := f.isus[id]
	return isu, ok, nil
}
