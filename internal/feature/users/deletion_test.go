package users

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/fakes"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// signedInAt signs the request as isu with an ITMO.ID token whose auth_time is at (whole seconds).
func signedInAt(isu int, at time.Time) apitest.With {
	return func(t testing.TB, s *apitest.Server, r *http.Request) {
		claims := fakes.Claims(isu, "sid-"+strconv.Itoa(isu))
		claims["auth_time"] = at.Unix()
		r.Header.Set("Authorization", "Bearer "+s.Realm.Sign(t, claims))
	}
}

// withoutAuthTime signs the request as isu with an ITMO.ID token that carries no auth_time.
func withoutAuthTime(isu int) apitest.With {
	return func(t testing.TB, s *apitest.Server, r *http.Request) {
		claims := fakes.Claims(isu, "sid-"+strconv.Itoa(isu))
		delete(claims, "auth_time")
		r.Header.Set("Authorization", "Bearer "+s.Realm.Sign(t, claims))
	}
}

func TestGoldenDeleteMyAccount(t *testing.T) {
	api := &fakeAPI{t: t}
	c := clock.Default()
	m := New(Deps{Clock: c, Log: slog.New(slog.DiscardHandler)})
	m.api = api
	s := apitest.New(t, m)
	viewer := s.Enroll(100001)

	res := s.Do(t, http.MethodDelete, "/api/users/me", nil, signedInAt(100001, c.Now().Add(-time.Minute)))

	if res.Status != http.StatusOK {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	if err := contract.Equal(contract.Read(t, "http/users/deleteMyAccount.json"), res.Body); err != nil {
		t.Error(err)
	}
	if want := []string{"ISUOf " + viewer.String(), "DeleteAccount 100001"}; !slices.Equal(api.calls, want) {
		t.Errorf("calls %v, want %v", api.calls, want)
	}
}

// The Kotlin AccountDeletionControllerSecurityTest: only a sign-in or a web approval within ten minutes deletes.
func TestDeleteMyAccountSecurity(t *testing.T) {
	const isu = 970001
	// Whole seconds: auth_time has no fraction, and "at the limit" must be exactly ten minutes.
	now := time.Now().UTC().Truncate(time.Second)
	limit := 10 * time.Minute
	const webToken = "iwc_web_synthetic"
	cookie := apitest.Header("Cookie", auth.CookieName+"="+webToken)
	web := apitest.Header(auth.WebRequestHeader, "1")
	cases := []struct {
		name    string
		web     *time.Time // the web connection's approval; nil without one
		with    []apitest.With
		status  int
		code    string
		deleted bool
	}{
		{name: "fresh bearer", with: []apitest.With{signedInAt(isu, now.Add(-30*time.Second))}, status: 200, deleted: true},
		{name: "bearer at the limit", with: []apitest.With{signedInAt(isu, now.Add(-limit))}, status: 200, deleted: true},
		{name: "older bearer", with: []apitest.With{signedInAt(isu, now.Add(-limit-time.Second))}, status: 403,
			code: "recent_sign_in_required"},
		{name: "bearer without auth_time", with: []apitest.With{withoutAuthTime(isu)}, status: 403,
			code: "recent_sign_in_required"},
		{name: "web approved at the limit", web: ptr(now.Add(-limit)), with: []apitest.With{cookie, web}, status: 200,
			deleted: true},
		{name: "older web approval", web: ptr(now.Add(-limit - time.Second)), with: []apitest.With{cookie, web},
			status: 403, code: "recent_sign_in_required"},
		{name: "fresh web without the web header", web: ptr(now), with: []apitest.With{cookie}, status: 403,
			code: "csrf"},
		{name: "anonymous", status: 401, code: "unauthorized"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			api := &fakeAPI{t: t}
			m := New(Deps{Clock: clock.At(now), Log: slog.New(slog.DiscardHandler), RecentAuth: limit})
			m.api = api
			s := apitest.New(t, m)
			user := s.Enroll(isu)
			if tc.web != nil {
				s.Connections.Add(webToken, &auth.Connection{UserID: user, ConnectionID: uuid.New(), Client: "web",
					Name: "Web", Scopes: []string{"user"}, ApprovedAt: *tc.web})
			}

			res := s.Do(t, http.MethodDelete, "/api/users/me", nil, tc.with...)

			if res.Status != tc.status || res.ErrorCode(t) != tc.code {
				t.Fatalf("%d %s, want %d %q", res.Status, res.Body, tc.status, tc.code)
			}
			deleted := slices.Contains(api.calls, fmt.Sprintf("DeleteAccount %d", 100001))
			if deleted != tc.deleted {
				t.Errorf("deleted %v, want %v (%v)", deleted, tc.deleted, api.calls)
			}
		})
	}
}

func ptr[T any](v T) *T { return &v }

// deletionLog records the calls of the other features' parts of a deletion, in order.
type deletionLog struct {
	calls []string
	// flows are what the links part answers.
	flows []ports.ScheduleFlowKey
	// fail, when set, is the answer of the call named by failAt.
	failAt string
	fail   error
	// inTx is whether every call ran in a transaction.
	inTx bool
}

func (l *deletionLog) record(ctx context.Context, format string, a ...any) error {
	call := fmt.Sprintf(format, a...)
	l.calls = append(l.calls, call)
	if !db.Active(ctx) {
		l.inTx = false
	}
	if l.failAt != "" && len(call) >= len(l.failAt) && call[:len(l.failAt)] == l.failAt {
		return l.fail
	}
	return nil
}

func (l *deletionLog) deleters() AccountDeleters {
	return AccountDeleters{
		Cases: fakeCases{l}, Links: fakeLinksDeletion{l}, Reviews: fakeReviewsDeletion{l},
		Moderation: fakeModerationDeletion{l}, Schedule: fakeScheduleDeletion{l},
		Social: fakeUserDeletion{l, "Social"}, Push: fakeUserDeletion{l, "Push"},
		SportQueue: fakeUserDeletion{l, "SportQueue"}, SportCatalog: fakeUserDeletion{l, "SportCatalog"},
		Connections: fakeUserDeletion{l, "Connections"}, Activity: fakeUserDeletion{l, "Activity"},
		Services: fakeServicesDeletion{l},
	}
}

type fakeCases struct{ l *deletionLog }

func (f fakeCases) Lock(ctx context.Context, targetType wire.ModerationTargetType) error {
	return f.l.record(ctx, "Lock %s", targetType)
}

func (fakeCases) OpenCase(context.Context, wire.ModerationTargetType, uuid.UUID, wire.ModerationCaseReason) (uuid.UUID, error) {
	return uuid.Nil, errors.New("not used")
}

func (fakeCases) ApproveByPolicy(context.Context, wire.ModerationTargetType, uuid.UUID) (ports.ModerationDecision, error) {
	return ports.ModerationDecision{}, errors.New("not used")
}

func (fakeCases) ApproveOpenByPolicy(context.Context, wire.ModerationTargetType, uuid.UUID, string) (bool, error) {
	return false, errors.New("not used")
}

func (fakeCases) Withdraw(context.Context, wire.ModerationTargetType, uuid.UUID, *ports.ModerationDecision) error {
	return errors.New("not used")
}

func (fakeCases) DecidableCases(context.Context, wire.ModerationTargetType, []uuid.UUID) (map[uuid.UUID]uuid.UUID, error) {
	return nil, errors.New("not used")
}

type fakeLinksDeletion struct{ l *deletionLog }

func (f fakeLinksDeletion) DeleteAccount(ctx context.Context, user, placeholder uuid.UUID, now time.Time) ([]ports.ScheduleFlowKey, error) {
	if err := f.l.record(ctx, "Links %s %s %s", user, placeholder, now.Format(time.RFC3339Nano)); err != nil {
		return nil, err
	}
	return f.l.flows, nil
}

type fakeReviewsDeletion struct{ l *deletionLog }

func (f fakeReviewsDeletion) DeleteAccount(ctx context.Context, user, placeholder uuid.UUID, now time.Time) error {
	return f.l.record(ctx, "Reviews %s %s %s", user, placeholder, now.Format(time.RFC3339Nano))
}

type fakeModerationDeletion struct{ l *deletionLog }

func (f fakeModerationDeletion) DeleteAccount(ctx context.Context, user, placeholder uuid.UUID) error {
	return f.l.record(ctx, "Moderation %s %s", user, placeholder)
}

type fakeScheduleDeletion struct{ l *deletionLog }

func (f fakeScheduleDeletion) DeleteAccount(ctx context.Context, user uuid.UUID, isu int, placeholder uuid.UUID,
	kept []ports.ScheduleFlowKey) error {
	return f.l.record(ctx, "Schedule %s %d %s %v", user, isu, placeholder, kept)
}

type fakeServicesDeletion struct{ l *deletionLog }

func (f fakeServicesDeletion) DeleteAccount(ctx context.Context, isu, placeholderISU int) error {
	return f.l.record(ctx, "Services %d %d", isu, placeholderISU)
}

type fakeUserDeletion struct {
	l    *deletionLog
	name string
}

func (f fakeUserDeletion) DeleteAccount(ctx context.Context, user uuid.UUID) error {
	return f.l.record(ctx, "%s %s", f.name, user)
}

// deletionFixture is the users module over a fresh database with the other features' parts of a deletion faked.
type deletionFixture struct {
	*fixture
	log *deletionLog
}

func setupDeletion(t *testing.T) *deletionFixture {
	t.Helper()
	f := setup(t)
	l := &deletionLog{inTx: true}
	f.s.deleters = l.deleters()
	return &deletionFixture{fixture: f, log: l}
}

func (f *deletionFixture) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	f.scalar(t, &n, sql, args...)
	return n
}

func TestDeleteAccountOrderAndPlaceholder(t *testing.T) {
	f := setupDeletion(t)
	ctx := context.Background()
	registered := time.Date(2026, 9, 1, 8, 0, 0, 0, time.UTC)
	account := f.insert(t, 975001, userOpts{name: "Synthetic deleted", createdAt: registered})
	other := f.insert(t, 975002, userOpts{name: "Synthetic other"})
	f.exec(t, `INSERT INTO user_roles (user_id, role, granted_at) VALUES ($1, 'MODERATOR', $2)`, account, now)
	f.exec(t, `INSERT INTO qualifications (code, name) VALUES (975001, 'Synthetic')`)
	f.exec(t, `INSERT INTO faculties (id, name, short_name) VALUES (975001, 'Synthetic', 'SYN')`)
	group := uuid.New()
	f.exec(t, `INSERT INTO study_groups (id, name, course, qualification_id, faculty_id) VALUES ($1, 'K3221', 3, 975001, 975001)`, group)
	for _, user := range []uuid.UUID{account, other} {
		f.exec(t, `INSERT INTO user_study_groups (user_id, group_id) VALUES ($1, $2)`, user, group)
	}
	audit := func(actor uuid.UUID, target string) uuid.UUID {
		id := uuid.New()
		f.exec(t, `INSERT INTO admin_audit (id, actor_id, action, target, details, created_at)
			VALUES ($1, $2, 'ROLE_GRANTED', $3, 'role MODERATOR', $4)`, id, actor, target, now)
		return id
	}
	byAccount := audit(account, "user:975002")
	aboutAccount := audit(other, "user:975001")
	f.log.flows = []ports.ScheduleFlowKey{{SubjectID: 975001, PeriodKey: "2026-1", FlowID: 975100}}
	deletedAt := now.Add(time.Hour)
	f.clock.Set(deletedAt)

	if err := f.s.DeleteAccount(ctx, 975001); err != nil {
		t.Fatal(err)
	}

	var placeholder uuid.UUID
	var placeholderISU int
	var name string
	var picture *string
	var created time.Time
	f.scalar(t, &placeholder, `SELECT id FROM users WHERE isu < 0`)
	if err := f.d.Q(ctx).QueryRow(ctx, `SELECT isu, name, picture_url, created_at FROM users WHERE id = $1`, placeholder).
		Scan(&placeholderISU, &name, &picture, &created); err != nil {
		t.Fatal(err)
	}
	if placeholderISU != -1 || name != PlaceholderName || picture != nil || !created.Equal(registered) {
		t.Errorf("placeholder %d %q %v %s", placeholderISU, name, picture, created)
	}
	var settings string
	f.scalar(t, &settings, `SELECT auto_sign_limit || ' ' || sport_visibility || ' ' || schedule_visibility || ' ' ||
		friends_visibility FROM user_settings WHERE user_id = $1`, placeholder)
	if settings != "0 NOBODY NOBODY NOBODY" {
		t.Errorf("placeholder settings %q", settings)
	}
	at := deletedAt.Format(time.RFC3339Nano)
	want := []string{
		"Lock SUBJECT_RESOURCE",
		"Lock TEACHER_REVIEW",
		fmt.Sprintf("Links %s %s %s", account, placeholder, at),
		fmt.Sprintf("Reviews %s %s %s", account, placeholder, at),
		fmt.Sprintf("Moderation %s %s", account, placeholder),
		fmt.Sprintf("Schedule %s 975001 %s [{975001 2026-1 975100}]", account, placeholder),
		"Social " + account.String(),
		"Push " + account.String(),
		"SportQueue " + account.String(),
		"SportCatalog " + account.String(),
		"Connections " + account.String(),
		"Activity " + account.String(),
		fmt.Sprintf("Services 975001 %d", placeholderISU),
	}
	if !slices.Equal(f.log.calls, want) {
		t.Errorf("calls\n%v\nwant\n%v", f.log.calls, want)
	}
	if !f.log.inTx {
		t.Error("a part of the deletion ran outside the transaction")
	}
	for _, q := range []string{
		`SELECT count(*) FROM users WHERE id = $1`,
		`SELECT count(*) FROM user_settings WHERE user_id = $1`,
		`SELECT count(*) FROM user_roles WHERE user_id = $1`,
		`SELECT count(*) FROM user_study_groups WHERE user_id = $1`,
	} {
		if n := f.count(t, q, account); n != 0 {
			t.Errorf("%s: %d", q, n)
		}
	}
	if n := f.count(t, `SELECT count(*) FROM user_study_groups WHERE user_id = $1`, other); n != 1 {
		t.Errorf("the other's groups: %d", n)
	}
	var actor uuid.UUID
	f.scalar(t, &actor, `SELECT actor_id FROM admin_audit WHERE id = $1`, byAccount)
	if actor != placeholder {
		t.Errorf("the account's audit entry names %s", actor)
	}
	var target string
	f.scalar(t, &target, `SELECT target FROM admin_audit WHERE id = $1`, aboutAccount)
	if target != "user:-1" {
		t.Errorf("the audit target %q", target)
	}
	var recorded string
	f.scalar(t, &recorded, `SELECT actor_id || ' ' || target || ' ' || (details IS NULL) || ' ' || (created_at = $1)
		FROM admin_audit WHERE action = 'ACCOUNT_DELETED'`, deletedAt)
	if recorded != placeholder.String()+" user:-1 true true" {
		t.Errorf("the deletion's audit row %q", recorded)
	}
	if n := f.count(t, `SELECT count(*) FROM admin_audit WHERE target LIKE '%975001%'`); n != 0 {
		t.Errorf("the audit names the account's ISU %d times", n)
	}

	// A second call finds no account and changes nothing.
	f.log.calls = nil
	if err := f.s.DeleteAccount(ctx, 975001); err != nil {
		t.Fatal(err)
	}
	if want := []string{"Lock SUBJECT_RESOURCE", "Lock TEACHER_REVIEW"}; !slices.Equal(f.log.calls, want) {
		t.Errorf("second call: %v", f.log.calls)
	}
	if n := f.count(t, `SELECT count(*) FROM users WHERE isu < 0`); n != 1 {
		t.Errorf("placeholders after a second call: %d", n)
	}

	// An account recreated after the deletion goes into a new placeholder.
	f.insert(t, 975001, userOpts{})
	if err := f.s.DeleteAccount(ctx, 975001); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT count(*) FROM users WHERE isu < 0`); n != 2 {
		t.Errorf("placeholders after a recreated account: %d", n)
	}
	if n := f.count(t, `SELECT count(*) FROM users WHERE isu = 975001`); n != 0 {
		t.Errorf("the recreated account is still there")
	}
}

func TestDeleteAccountRefusals(t *testing.T) {
	f := setupDeletion(t)
	ctx := context.Background()
	f.insert(t, 975001, userOpts{})

	for _, isu := range []int{0, -975001} {
		if err := f.s.DeleteAccount(ctx, isu); !errors.Is(err, errNotPositiveISU) {
			t.Errorf("isu %d: %v", isu, err)
		}
	}
	if len(f.log.calls) != 0 {
		t.Errorf("calls %v", f.log.calls)
	}

	// A missing part refuses before anything changes.
	f.s.deleters.Activity = nil
	if err := f.s.DeleteAccount(ctx, 975001); err == nil {
		t.Error("a deletion without its activity part")
	}
	f.s.deleters = f.log.deleters()

	// A part that fails rolls the whole deletion back.
	f.log.failAt, f.log.fail = "Connections", apierr.Internal()
	if err := f.s.DeleteAccount(ctx, 975001); err == nil {
		t.Error("a failed part did not fail the deletion")
	}
	if n := f.count(t, `SELECT count(*) FROM users WHERE isu = 975001`); n != 1 {
		t.Error("the account is gone after a failed deletion")
	}
	if n := f.count(t, `SELECT count(*) FROM users WHERE isu < 0`); n != 0 {
		t.Error("a placeholder stayed after a failed deletion")
	}
	// A user nobody knows changes nothing.
	f.log.calls, f.log.failAt = nil, ""
	if err := f.s.DeleteAccount(ctx, 975009); err != nil {
		t.Fatal(err)
	}
	if n := f.count(t, `SELECT count(*) FROM users WHERE isu < 0`); n != 0 {
		t.Error("a placeholder for an unknown ISU")
	}
}

// The route answers 404 for a caller whose user row is gone (Kotlin UserService.isuOf) and deletes nothing.
func TestDeleteMyAccountOfUnknownUser(t *testing.T) {
	f := setupDeletion(t)
	f.clock.Set(time.Now().UTC().Truncate(time.Second))
	srv := apitest.New(t, f.m)
	srv.Enroll(975001)

	res := srv.Do(t, http.MethodDelete, "/api/users/me", nil, signedInAt(975001, f.clock.Now()))

	if res.Status != http.StatusNotFound {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	if len(f.log.calls) != 0 {
		t.Errorf("calls %v", f.log.calls)
	}
}

// Through the real identity: the caller's account is deleted and a second request of the same token is
// 403 not_enrolled, as for anybody without an account.
func TestDeleteMyAccountThroughTheIdentity(t *testing.T) {
	f := setupDeletion(t)
	f.clock.Set(time.Now().UTC().Truncate(time.Second))
	f.insert(t, 975001, userOpts{})
	sign := signedInAt(975001, f.clock.Now())

	res := f.srv.Do(t, http.MethodDelete, "/api/users/me", nil, sign)

	if res.Status != http.StatusOK {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	if n := f.count(t, `SELECT count(*) FROM users WHERE isu = 975001`); n != 0 {
		t.Error("the account is still there")
	}
	again := f.srv.Do(t, http.MethodDelete, "/api/users/me", nil, sign)
	if again.Status != http.StatusForbidden || again.ErrorCode(t) != "not_enrolled" {
		t.Errorf("again: %d %s", again.Status, again.Body)
	}
}
