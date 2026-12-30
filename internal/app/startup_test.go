package app

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/users"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/fakes"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

// The port of the Kotlin BackendStartupTest: the whole process (New and Run) on PostgreSQL with every module on and
// every outside system faked on loopback, then requests of every module end to end with the real modules bound to
// each other. It also covers what wave 1 could not, each unit having run against fakes of its neighbours: a stale web
// cookie on /api/moderation, the consent route of the connections security test, phone-only friendship pushes
// beside a live agent, a report reaching moderation and a decision reaching back both targets, and the admin
// pages over the real ports.

const (
	ownerISU     = 920201
	friendISU    = 920202
	moderatorISU = 920203
	leaverISU    = 920204
)

// process is a running Backend in a faked outside world.
type process struct {
	*running
	o    *outside
	d    *db.DB
	http caller
}

func startProcess(t *testing.T, o *outside, url string, change func(cfg *config.Config)) *process {
	t.Helper()
	cfg := testConfig(t, url, "n-startup")
	o.configure(cfg)
	if change != nil {
		change(cfg)
	}
	opt := o.options(Options{})
	r := start(t, cfg, opt)
	eventually(t, 15*time.Second, "health 200", isStatus(t, r.url+"/api/health", 200))
	return &process{running: r, o: o, d: openDB(t, url), http: caller{t: t, url: r.url}}
}

func (p *process) count(t *testing.T, sql string, args ...any) int {
	t.Helper()
	var n int
	if err := p.d.Pool().QueryRow(context.Background(), sql, args...).Scan(&n); err != nil {
		t.Fatalf("%s: %v", sql, err)
	}
	return n
}

// runJob fires the job now (waiting for a busy group) and waits for every job to be idle; it fails on the job's error.
func (p *process) runJob(t *testing.T, name string) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		fired, err := p.sched.Trigger(name)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if fired {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s did not fire", name)
		}
		time.Sleep(50 * time.Millisecond)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := p.sched.WaitIdle(ctx); err != nil {
		t.Fatalf("%s: %v", name, err)
	}
	for _, j := range p.Jobs() {
		if j.Name == name && j.LastError != "" {
			t.Fatalf("%s failed: %s\nlog:\n%s", name, j.LastError, strings.Join(p.o.logs.lines(""), "\n"))
		}
	}
}

func bearer(t *testing.T, o *outside, isu int) string {
	return "Authorization: " + o.realm.Bearer(t, isu, "phone-"+fmt.Sprint(isu))
}

// freshBearer carries an auth_time of now: the account deletion asks for a recent sign-in.
func freshBearer(t *testing.T, o *outside, isu int) string {
	claims := fakes.Claims(isu, "phone-fresh")
	claims["auth_time"] = jwt.NewNumericDate(time.Now()).Unix()
	return "Authorization: Bearer " + o.realm.Sign(t, claims)
}

func TestStartupEndToEnd(t *testing.T) {
	o := newOutside(t)
	url := pgtest.URL(t)
	p := startProcess(t, o, url, nil)
	h := p.http

	// Every module is on, those with their own switch included, and says so once.
	for _, m := range p.Modules() {
		if !m.Enabled {
			t.Fatalf("%s is off", m.Name)
		}
		if got := o.logs.lines("INFO module on module=" + m.Name + " "); len(got) != 1 {
			t.Fatalf("startup log of %s: %q (off: %q)", m.Name, got, o.logs.lines("INFO module off"))
		}
	}

	// Anonymous routes.
	h.do("GET", "/api/app/version", "").expect(t, "app version", 200, "")
	h.do("GET", "/api/app/stats", "").expect(t, "app stats", 200, "")

	// The sport catalog of the startup run: the seeded refresh token is refreshed once, the lesson stored.
	p.runJob(t, "sport.startup")
	if n := p.count(t, `SELECT count(*) FROM sport_lessons WHERE id = $1`, startupLesson); n != 1 {
		t.Fatalf("lessons %d", n)
	}
	if got := o.refreshed(); len(got) != 1 || got[0] != bootstrapRefresh {
		t.Fatalf("refreshes %q", got)
	}
	if n := p.count(t, `SELECT count(*) FROM service_credentials WHERE key = 'MY_ITMO_REFRESH_TOKEN'
		AND value = 'synthetic-rotated-refresh' AND updated_source = 'ROTATION'`); n != 1 {
		t.Fatal("the rotated refresh token is not stored")
	}
	if n := p.count(t, `SELECT count(*) FROM sport_update_logs WHERE outcome = 'SUCCESS' AND new_lessons_added = 1`); n != 1 {
		t.Fatal("no SUCCESS log of the refresh")
	}
	p.runJob(t, "sport.limits")

	// The bearer through the real verifier and the real identity: not enrolled, consent, then served.
	h.do("GET", "/api/users/me/privacy", "").expect(t, "anonymous", 401, "unauthorized")
	h.do("GET", "/api/users/me/privacy", "", bearer(t, o, ownerISU)).expect(t, "not enrolled", 403, "not_enrolled")
	if n := p.count(t, `SELECT count(*) FROM users WHERE isu = $1`, ownerISU); n != 0 {
		t.Fatal("a bearer request created a user")
	}
	for _, isu := range []int{ownerISU, friendISU, moderatorISU, leaverISU} {
		h.do("PUT", "/api/users/me/consent", `{"version":1}`, bearer(t, o, isu)).expect(t, "consent", 200, "")
	}
	h.do("GET", "/api/users/me/privacy", "", bearer(t, o, ownerISU)).expect(t, "privacy", 200, "")
	owner := p.userID(t, ownerISU)
	friend := p.userID(t, friendISU)
	moderator := p.userID(t, moderatorISU)

	// Body cap: refused before authentication, declared or not.
	oversized := `{"from":"2026-09-21","to":"2026-09-21","lessons":[],"padding":"` + strings.Repeat("x", 3<<20) + `"}`
	h.do("POST", "/api/schedule/lessons/sync", oversized).expect(t, "oversized", 413, "invalid_request")
	h.do("POST", "/api/schedule/lessons/sync", `{"from":"2026-09-21","to":"2026-09-21","lessons":[]}`,
		bearer(t, o, ownerISU)).expect(t, "sync", 200, "")

	// The recording hooks: the reported build on the caller's device, the active week.
	exec(t, p.d, `INSERT INTO push_devices (id, user_id, fcm_token, device_name, last_login) VALUES ($1, $2, 'synthetic-owner-token', 'Synthetic phone', now())`,
		uuid.New(), owner)
	exec(t, p.d, `INSERT INTO push_devices (id, user_id, fcm_token, device_name, last_login) VALUES ($1, $2, 'synthetic-friend-token', 'Synthetic phone', now())`,
		uuid.New(), friend)
	h.do("GET", "/api/users/me/privacy", "", bearer(t, o, ownerISU), "X-App-Version: 2.3.0-beta.1 (20291); android; github").
		expect(t, "with a version", 200, "")
	if n := p.count(t, `SELECT count(*) FROM push_devices WHERE user_id = $1 AND app_version = '2.3.0-beta.1' AND app_build = 20291
		AND app_platform = 'ANDROID' AND app_distribution = 'github'`, owner); n != 1 {
		t.Fatal("the app version is not recorded")
	}
	if n := p.count(t, `SELECT count(*) FROM stats_user_active_weeks WHERE user_id = $1`, owner); n != 1 {
		t.Fatal("the active week is not recorded")
	}

	// A web connection: the cookie authenticates the users routes and the client routes.
	web, webHash := connectionToken("w")
	exec(t, p.d, `INSERT INTO connections (id, user_id, client, name, scopes, token_hash, created_at, approved_at)
		VALUES ($1, $2, 'WEB', 'Synthetic browser', 'user', $3, now(), now())`, uuid.New(), owner, webHash)
	webCookie := "Cookie: iw_client=" + web
	h.do("GET", "/api/users/me/data", "", webCookie).expect(t, "data by cookie", 200, "")
	if got := h.do("GET", "/api/client/me", "", webCookie).expect(t, "client me", 200, ""); !strings.Contains(got.body, fmt.Sprint(ownerISU)) {
		t.Fatalf("client me %s", got.body)
	}
	// The consent route of the connections security test: the app alone gives consent.
	h.do("PUT", "/api/users/me/consent", `{"version":2}`, bearer(t, o, ownerISU)).expect(t, "consent 2", 200, "")
	h.do("PUT", "/api/users/me/consent", `{"version":0}`, bearer(t, o, ownerISU)).expect(t, "consent 0", 400, "")
	h.do("PUT", "/api/users/me/consent", `{"version":2}`, webCookie, "X-Web-Request: 1").expect(t, "consent by web", 403, "")
	h.do("PUT", "/api/users/me/consent", `{"version":2}`).expect(t, "consent anonymous", 401, "unauthorized")

	// A stale web cookie on the moderation routes asks to confirm the browser again; a fresh one of a moderator passes.
	exec(t, p.d, `INSERT INTO user_roles (user_id, role, granted_at) VALUES ($1, 'ADMIN', now())`, moderator)
	stale, staleHash := connectionToken("s")
	fresh, freshHash := connectionToken("f")
	exec(t, p.d, `INSERT INTO connections (id, user_id, client, name, scopes, token_hash, created_at, approved_at, last_used_at)
		VALUES ($1, $3, 'WEB', 'Old browser', 'user', $2, now() - interval '40 days', now() - interval '40 days', now())`, uuid.New(), staleHash, moderator)
	exec(t, p.d, `INSERT INTO connections (id, user_id, client, name, scopes, token_hash, created_at, approved_at)
		VALUES ($1, $3, 'WEB', 'New browser', 'user', $2, now(), now())`, uuid.New(), freshHash, moderator)
	h.do("GET", "/api/moderation/cases", "", "Cookie: iw_client="+stale).expect(t, "stale cookie", 401, "reauth_required")
	h.do("GET", "/api/moderation/cases", "", "Cookie: iw_client="+fresh).expect(t, "fresh cookie", 200, "")

	p.friendshipRoundTrip(t, owner, friend, webCookie)

	// Moderation: a report on a published link and one on a published review open cases (threshold 1); the
	// moderator's HIDE reaches back each target through the target registry.
	p.moderationRoundTrip(t, owner)

	// The reviews sync copies the Reviews project. The admin audit page names a teacher through reviews' real
	// TeacherNames (wave 2 checked it against a fake only).
	p.runJob(t, "reviews.sync")
	if n := p.count(t, `SELECT count(*) FROM external_teacher_reviews`); n != 0 {
		t.Fatalf("copies %d", n)
	}
	admin := bearer(t, o, moderatorISU)
	exec(t, p.d, `INSERT INTO admin_audit (id, actor_id, action, target, created_at) VALUES ($1, $2, 'AI_SUMMARY_HIDDEN', $3, now())`,
		uuid.New(), moderator, fmt.Sprintf("teacher:%d", syncedTeacher))
	audit := h.do("GET", "/api/admin/audit", "", admin).expect(t, "audit", 200, "")
	if !strings.Contains(audit.body, `"targetName":"`+syncedTeacherFio+`"`) {
		t.Fatalf("audit %s", audit.body)
	}
	for _, path := range []string{"/api/admin/users?query=" + fmt.Sprint(ownerISU), "/api/admin/system/credentials",
		"/api/admin/system/sport", "/api/admin/stats/audience", "/api/admin/stats/features", "/api/admin/dashboard",
		fmt.Sprintf("/api/admin/users/%d", ownerISU), "/api/admin/friends/graph", "/api/admin/moderation/cases"} {
		h.do("GET", path, "", admin).expect(t, path, 200, "")
	}

	// Account deletion through the route: a fresh sign-in, every feature's rows gone.
	leaver := p.userID(t, leaverISU)
	h.do("DELETE", "/api/users/me", "", bearer(t, o, leaverISU)).expect(t, "stale sign-in", 403, "recent_sign_in_required")
	if got := h.do("DELETE", "/api/users/me", "", freshBearer(t, o, leaverISU)).expect(t, "delete", 200, ""); !strings.Contains(got.body, "Account deleted") {
		t.Fatalf("delete %s", got.body)
	}
	if n := p.count(t, `SELECT count(*) FROM users WHERE id = $1`, leaver); n != 0 {
		t.Fatal("the account is still there")
	}
	if n := p.count(t, `SELECT count(*) FROM users WHERE name = $1`, users.PlaceholderName); n > 1 {
		t.Fatalf("placeholders %d", n)
	}

	// Every job runs a tick without an error, against the fakes.
	for _, j := range p.Jobs() {
		p.runJob(t, j.Name)
	}
	if n := o.isuCalls.Load(); n != 0 {
		t.Fatalf("ISU was called %d times without a cookie", n)
	}
	if n := o.geminiCalls.Load(); n != 0 {
		t.Fatalf("Gemini was called %d times without a review", n)
	}

	// Shutdown: the counts are flushed, the lease is released, nothing went wrong on the way.
	if err := p.stop(t); err != nil {
		t.Fatal(err)
	}
	if n := p.count(t, `SELECT count(*) FROM stats_daily WHERE metric = 'http'`); n == 0 {
		t.Fatal("no HTTP counts flushed")
	}
	if errs := o.logs.lines("ERROR"); len(errs) != 0 {
		t.Fatalf("errors logged:\n%s", strings.Join(errs, "\n"))
	}
	if lost := o.logs.lines("WARN leader lease lost"); len(lost) != 0 {
		t.Fatalf("%q", lost)
	}

	// A restart on the same database keeps the history, the rotated tokens and the users; no new refresh.
	history := p.historyStamp(t)
	o2 := newOutside(t)
	p2 := startProcess(t, o2, url, nil)
	if got := p2.historyStamp(t); got != history {
		t.Fatalf("history %s, was %s", got, history)
	}
	if got := p2.userID(t, ownerISU); got != owner {
		t.Fatal("the owner changed")
	}
	p2.runJob(t, "sport.lessons")
	if got := o2.refreshed(); len(got) != 0 {
		t.Fatalf("refreshes after the restart %q", got)
	}
	if n := p2.count(t, `SELECT count(*) FROM sport_update_logs WHERE outcome = 'SUCCESS'`); n < 2 {
		t.Fatalf("logs %d", n)
	}
}

func (p *process) userID(t *testing.T, isu int) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	if err := p.d.Pool().QueryRow(context.Background(), `SELECT id FROM users WHERE isu = $1`, isu).Scan(&id); err != nil {
		t.Fatalf("user %d: %v", isu, err)
	}
	return id
}

func (p *process) historyStamp(t *testing.T) string {
	t.Helper()
	var s string
	if err := p.d.Pool().QueryRow(context.Background(), `SELECT string_agg(version || ':' || checksum || ':' || installed_rank
		|| ':' || installed_on, ',' ORDER BY installed_rank) FROM flyway_schema_history`).Scan(&s); err != nil {
		t.Fatal(err)
	}
	return s
}

func (p *process) moderationRoundTrip(t *testing.T, owner uuid.UUID) {
	t.Helper()
	h, o := p.http, p.o
	exec(t, p.d, `INSERT INTO moderation_settings (key, value, updated_at, updated_by) VALUES
		('SUBJECT_RESOURCE.report_threshold', '1', now(), $1), ('TEACHER_REVIEW.report_threshold', '1', now(), $1)`, owner)
	link, review := uuid.New(), uuid.New()
	exec(t, p.d, `INSERT INTO subject_links (id, owner_id, subject_id, subject_name, period_key, category, url, normalized_url,
			title, visibility, score, created_at, updated_at)
		VALUES ($1, $2, 501, 'Физика', '2026-1', 'MATERIALS', 'https://example.org/a', 'https://example.org/a', 'Конспекты',
			'ALL', 0, now(), now())`, link, owner)
	exec(t, p.d, `INSERT INTO subject_link_revisions (id, link_id, number, category, url, normalized_url, title, visibility,
			status, submitted_at, decided_at)
		VALUES ($1, $2, 1, 'MATERIALS', 'https://example.org/a', 'https://example.org/a', 'Конспекты', 'ALL', 'APPROVED', now(), now())`,
		uuid.New(), link)
	exec(t, p.d, `INSERT INTO teacher_reviews (id, author_id, teacher_isu, subject_title, text, anonymous, score, verification,
			created_at, updated_at)
		VALUES ($1, $2, $3, 'Физика', 'Синтетический отзыв о преподавателе и его курсе', false, 0, 'UNVERIFIED', now(), now())`, review, owner, syncedTeacher)
	exec(t, p.d, `INSERT INTO teacher_review_revisions (id, review_id, number, subject_title, text, status, submitted_at, decided_at)
		VALUES ($1, $2, 1, 'Физика', 'Синтетический отзыв о преподавателе и его курсе', 'APPROVED', now(), now())`, uuid.New(), review)

	report := `{"reason":"OTHER","comment":"Синтетическая жалоба"}`
	h.do("POST", "/api/links/"+link.String()+"/report", report, bearer(t, o, friendISU)).expect(t, "report link", 200, "")
	h.do("POST", "/api/reviews/"+review.String()+"/report", report, bearer(t, o, friendISU)).expect(t, "report review", 200, "")

	// A case names the revision on display; the decision acts on its link or review.
	for target, table := range map[uuid.UUID]string{link: "subject_links", review: "teacher_reviews"} {
		targetType := map[string]string{"subject_links": "SUBJECT_RESOURCE", "teacher_reviews": "TEACHER_REVIEW"}[table]
		var caseID uuid.UUID
		if err := p.d.Pool().QueryRow(context.Background(), `SELECT id FROM moderation_cases WHERE target_type = $1 AND status = 'OPEN'`,
			targetType).Scan(&caseID); err != nil {
			t.Fatalf("no open case of %s: %v", table, err)
		}
		cases := h.do("GET", "/api/moderation/cases", "", bearer(t, o, moderatorISU)).expect(t, "cases", 200, "")
		if !strings.Contains(cases.body, caseID.String()) {
			t.Fatalf("cases %s", cases.body)
		}
		h.do("POST", "/api/moderation/cases/"+caseID.String()+"/decisions", `{"action":"HIDE","note":"Синтетическое решение"}`,
			bearer(t, o, moderatorISU)).expect(t, "decide "+table, 200, "")
		if n := p.count(t, `SELECT count(*) FROM `+table+` WHERE id = $1 AND hidden_at IS NOT NULL`, target); n != 1 {
			t.Fatalf("%s not hidden", table)
		}
	}
	// The owner's notices of both decisions are queued; they are due once the decisions can no longer be reverted.
	if n := p.count(t, `SELECT count(*) FROM moderation_notices WHERE recipient_id = $1`, owner); n != 2 {
		t.Fatalf("notices %d", n)
	}
	h.do("GET", "/api/users/me/moderation-notices", "", bearer(t, o, ownerISU)).expect(t, "notices", 200, "")
}

func (p *process) friendshipRoundTrip(t *testing.T, owner, friend uuid.UUID, webCookie string) {
	t.Helper()
	h, o := p.http, p.o
	// Both recipients have a live agent with friends:read. Neither the request nor its acceptance
	// should add an agent event. Drain the actual after-commit deliveries before checking absence.
	agentFor := func(user uuid.UUID, fill string) string {
		token, hash := connectionToken(fill)
		exec(t, p.d, `INSERT INTO connections (id, user_id, client, name, scopes, token_hash, created_at, approved_at)
			VALUES ($1, $2, 'AGENT', 'Synthetic agent', 'friends:read', $3, now(), now())`, uuid.New(), user, hash)
		auth := "Authorization: Bearer " + token
		h.do("GET", "/api/client/events?after=0&wait=0", "", auth).expect(t, "first poll", 200, "")
		return auth
	}
	friendAgent, ownerAgent := agentFor(friend, "a"), agentFor(owner, "b")
	h.do("POST", fmt.Sprintf("/api/friends/%d/request", friendISU), "", bearer(t, o, ownerISU)).expect(t, "friend request", 200, "")
	p.waitNotices(t.Context())
	h.do("POST", fmt.Sprintf("/api/friends/%d/accept", ownerISU), "", bearer(t, o, friendISU)).expect(t, "friend acceptance", 200, "")
	p.waitNotices(t.Context())
	for token, event := range map[string]string{"synthetic-friend-token": "REQUEST_RECEIVED", "synthetic-owner-token": "REQUEST_ACCEPTED"} {
		sent := 0
		for _, m := range o.pushed() {
			if m.Token == token && strings.Contains(m.Data["data"], "FRIENDSHIP_EVENT_PAYLOAD") && strings.Contains(m.Data["data"], event) {
				sent++
			}
		}
		if sent != 1 {
			t.Fatalf("%s: sent %d phone pushes", event, sent)
		}
	}
	if n := p.count(t, `SELECT count(*) FROM connection_events WHERE user_id IN ($1,$2) AND type='FRIENDSHIP_EVENT_PAYLOAD'`, owner, friend); n != 0 {
		t.Fatalf("friendship notifications created %d agent events", n)
	}
	// Reading the list remains independent of agent event delivery.
	mcp, mcpHash := connectionToken("m")
	exec(t, p.d, `INSERT INTO connections (id, user_id, client, name, scopes, token_hash, created_at, approved_at)
		VALUES ($1, $2, 'MCP', 'Synthetic reader', 'friends:read', $3, now(), now())`, uuid.New(), owner, mcpHash)
	for _, auth := range []string{webCookie, "Authorization: Bearer " + mcp, ownerAgent, bearer(t, o, ownerISU)} {
		friends := h.do("GET", "/api/friends", "", auth).expect(t, "authorised friends read", 200, "")
		if !strings.Contains(friends.body, fmt.Sprint(friendISU)) {
			t.Fatal("missing accepted friend")
		}
	}
	for _, auth := range []string{friendAgent, ownerAgent} {
		page := h.do("GET", "/api/client/events?after=0&wait=0", "", auth).expect(t, "poll after friendship", 200, "")
		if !strings.Contains(page.body, `"events":[]`) || !strings.Contains(page.body, `"nextCursor":0`) {
			t.Fatal("friendship moved an agent cursor")
		}
	}
}
