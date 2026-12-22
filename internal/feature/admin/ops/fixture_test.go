package ops

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/moderation"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/services"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/users"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// start is the instant the scenarios begin: 10:00 in Moscow.
var start = time.Date(2026, 9, 24, 7, 0, 0, 0, time.UTC)

// world is the half over a database with the real users and moderation modules (roles, user rows, restrictions,
// moderation admin) and in-memory fakes of every other port. The fakes record their calls in touched, so the security
// tests can see that a denied caller reached no data.
type world struct {
	d     *db.DB
	clock *testclock.Fake
	users *users.Module
	mod   *moderation.Module
	deps  Deps
	srv   *apitest.Server

	mu      sync.Mutex
	touched []string

	lastSeen    map[uuid.UUID]time.Time
	friends     map[uuid.UUID]int64
	graph       []ports.GraphLinkRow
	devices     map[uuid.UUID][]wire.AdminDevice
	links       map[uuid.UUID]int64
	installs    map[uuid.UUID][]ports.ClientInstall
	names       map[uuid.UUID]string
	agents      map[uuid.UUID]bool
	clients     map[string]ports.ConnectionClient
	revokedOnce int
	versions    map[client.AppPlatform]ports.AppVersion
	limit       ports.AutoSignLimit
	creds       map[wire.ServiceCredential]ports.ServiceCredentialState
	replaced    map[wire.ServiceCredential]string
	verify      map[wire.ReviewVerification]int64
	syncState   ports.ReviewSyncState
	syncStarts  int
	sumState    ports.SummaryRunState
	provider    *ports.SummaryProvider
	summaries   map[int]ports.TeacherSummaryRow
	requested   []int
	sumStarts   int
	teachers    map[int]string

	buildsSince   func(since time.Time) []ports.ClientBuildCount
	kindRows      []ports.ClientKindCount
	groupRows     []ports.ClientBuildGroupCount
	platformRows  []ports.ClientPlatformCount
	dailyRows     []ports.ClientDayCount
	dailyFrom     jsonx.LocalDate
	outcomeRows   []ports.SportOutcomeRow
	errorRows     []ports.SportErrorRow
	sportLatest   []ports.SportUpdateLog
	sportLastSent *time.Time
}

func (w *world) touch(name string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.touched = append(w.touched, name)
}

func (w *world) touches() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return slices.Clone(w.touched)
}

// newWorld builds the world; change w.deps before calling serve to change a switch.
func newWorld(t *testing.T) *world {
	t.Helper()
	d := pgtest.New(t)
	w := &world{
		d: d, clock: testclock.At(start),
		lastSeen: map[uuid.UUID]time.Time{}, friends: map[uuid.UUID]int64{}, devices: map[uuid.UUID][]wire.AdminDevice{},
		links: map[uuid.UUID]int64{}, installs: map[uuid.UUID][]ports.ClientInstall{}, names: map[uuid.UUID]string{},
		agents: map[uuid.UUID]bool{}, clients: map[string]ports.ConnectionClient{},
		versions: map[client.AppPlatform]ports.AppVersion{
			client.AppPlatformAndroid: {Latest: "2.2", Minimum: "2.1", Note: "Синтетическая заметка"},
			client.AppPlatformIOS:     {Latest: "2.2", Minimum: "2.2"},
		},
		limit:     ports.AutoSignLimit{Limit: 10},
		creds:     map[wire.ServiceCredential]ports.ServiceCredentialState{},
		replaced:  map[wire.ServiceCredential]string{},
		verify:    map[wire.ReviewVerification]int64{},
		summaries: map[int]ports.TeacherSummaryRow{},
		teachers:  map[int]string{},
	}
	for _, c := range []struct {
		key         wire.ServiceCredential
		kind        wire.ServiceCredentialKind
		replaceable bool
		window      time.Duration
	}{
		{wire.ServiceCredentialMyItmoRefreshToken, wire.ServiceCredentialKindRefreshToken, true, 24 * time.Hour},
		{wire.ServiceCredentialMyItmoAccessToken, wire.ServiceCredentialKindAccessToken, false, 0},
		{wire.ServiceCredentialMyItmoIdToken, wire.ServiceCredentialKindIdToken, false, 0},
		{wire.ServiceCredentialIsuKeycloakIdentity, wire.ServiceCredentialKindCookie, true, 14 * 24 * time.Hour},
		{wire.ServiceCredentialGeminiApiKey, wire.ServiceCredentialKindApiKey, true, 0},
	} {
		w.creds[c.key] = ports.ServiceCredentialState{Credential: c.key, Kind: c.kind, Replaceable: c.replaceable,
			ExpiresSoonWithin: c.window, Status: wire.ServiceCredentialStatusMissing, UpdatedAt: start.Add(-time.Hour)}
	}
	log := slog.New(slog.DiscardHandler)
	w.users = users.New(users.Deps{DB: d, Clock: w.clock, Log: log})
	us, st := w.users.Service(), w.users.Statistics()
	w.mod = moderation.New(moderation.Deps{DB: d, Clock: w.clock, Log: log, RevertWindow: time.Hour, Users: us, Locker: us,
		Roles: us, UserAdmin: st, Push: noPush{}})
	w.deps = Deps{
		DB: d, Clock: w.clock, Log: log, ReviewsSyncEnabled: true,
		AISummary: AISummaryConfig{Enabled: true, DailyBudget: 100, BudgetZone: "Europe/Moscow"},
		Roles:     us, Users: st, ModerationReads: w.mod.Reads(), Moderation: w.mod.Admin(),
		LastSeen: fakeLastSeen{w}, Social: fakeSocial{w: w}, Push: fakePush{w: w}, Links: fakeLinks{w: w},
		Clients: fakeClients{w: w}, Connections: fakeConnections{w: w}, AppVersions: fakeVersions{w},
		SportCatalog: fakeCatalog{w: w}, SportQueue: fakeQueue{w: w}, SheetRules: fakeSheets{w},
		Credentials: fakeCredentials{w: w}, Reviews: fakeReviews{w: w}, ReviewsSync: fakeSync{w}, Summaries: fakeSummaries{w},
		TeacherNames: fakeNames{w}, Services: servicesProbe{services.New(services.Deps{DB: d, Clock: w.clock, Log: log, Locker: us}).Admin(), w},
	}
	return w
}

// serve builds the half from w.deps and serves it under the chain, the users module answering who is enrolled.
func (w *world) serve(t *testing.T) *world {
	t.Helper()
	w.srv = apitest.NewWith(t, apitest.Options{Users: w.users.Service()}, half{New(w.deps)})
	return w
}

func (w *world) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	ctx := context.Background()
	if _, err := w.d.Q(ctx).Exec(ctx, sql, args...); err != nil {
		t.Fatal(err)
	}
}

// user inserts an enrolled user with a made-up name and roles.
func (w *world) user(t *testing.T, isu int, roles ...wire.UserRole) uuid.UUID {
	t.Helper()
	id := uuid.New()
	w.exec(t, `INSERT INTO users (id, isu, name, created_at, enrolled_at) VALUES ($1, $2, $3, $4, $4)`, id, isu,
		fmt.Sprintf("Synthetic User %d", isu), start.Add(time.Duration(isu%1000)*time.Minute-24*time.Hour))
	w.exec(t, `INSERT INTO user_settings (user_id) VALUES ($1)`, id)
	for _, r := range roles {
		w.exec(t, `INSERT INTO user_roles (user_id, role, granted_at) VALUES ($1, $2, $3)`, id, r, start)
	}
	return id
}

// group gives the user a stored group.
func (w *world) group(t *testing.T, user uuid.UUID, name string, course int) {
	t.Helper()
	w.exec(t, `INSERT INTO qualifications (code, name) VALUES (976000, 'Synthetic') ON CONFLICT DO NOTHING`)
	w.exec(t, `INSERT INTO faculties (id, name, short_name) VALUES (976000, 'Synthetic', 'SYN') ON CONFLICT DO NOTHING`)
	id := uuid.New()
	w.exec(t, `INSERT INTO study_groups (id, name, course, qualification_id, faculty_id) VALUES ($1, $2, $3, 976000, 976000)`,
		id, name, course)
	w.exec(t, `INSERT INTO user_study_groups (user_id, group_id) VALUES ($1, $2)`, user, id)
}

// audits are the audit rows as "ACTION target details", "-" for no details.
func (w *world) audits(t *testing.T) []string {
	t.Helper()
	ctx := context.Background()
	rows, err := w.d.Q(ctx).Query(ctx, `SELECT action, target, COALESCE(details, '-') FROM admin_audit ORDER BY created_at, id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var action, target, details string
		if err := rows.Scan(&action, &target, &details); err != nil {
			t.Fatal(err)
		}
		out = append(out, action+" "+target+" "+details)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// wantAudits compares the audit rows in any order: the fake clock stands still, so rows of one test share a time.
func (w *world) wantAudits(t *testing.T, want ...string) {
	t.Helper()
	want = append([]string{}, want...)
	got := w.audits(t)
	slices.Sort(got)
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("audit %q, want %q", got, want)
	}
}

// do serves one request of isu.
func (w *world) do(t *testing.T, isu int, method, path string, body any) *apitest.Result {
	t.Helper()
	return w.srv.Do(t, method, path, body, apitest.Bearer(isu))
}

// ok serves one request of isu that must succeed and decodes its data into out.
func (w *world) ok(t *testing.T, isu int, method, path string, body, out any) {
	t.Helper()
	res := w.do(t, isu, method, path, body)
	if res.Status != http.StatusOK {
		t.Fatalf("%s %s: status %d: %s", method, path, res.Status, res.Body)
	}
	if out != nil {
		res.Data(t, out)
	}
}

// fails serves one request of isu that must fail with status, code and, unless empty, message.
func (w *world) fails(t *testing.T, isu int, method, path string, body any, status int, code, message string) {
	t.Helper()
	res := w.do(t, isu, method, path, body)
	if res.Status != status || res.ErrorCode(t) != code || (message != "" && !strings.Contains(string(res.Body), `"`+message+`"`)) {
		t.Fatalf("%s %s: status %d, want %d %s %q: %s", method, path, res.Status, status, code, message, res.Body)
	}
}

// web is a `With` that signs the request with a web connection cookie of user.
func (w *world) web(user uuid.UUID, fresh bool) apitest.With {
	token := "iwc_web" + strings.ReplaceAll(user.String(), "-", "")
	w.srv.Connections.Add(token, &auth.Connection{UserID: user, ConnectionID: uuid.New(), Client: "web", Scopes: []string{"user"},
		ApprovedAt: start, FreshForAdmin: fresh})
	return func(_ testing.TB, _ *apitest.Server, r *http.Request) {
		r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: token})
	}
}

// servicesProbe is the real registry of web services; it records that a caller reached it.
type servicesProbe struct {
	ports.ServicesAdmin
	w *world
}

func (p servicesProbe) Services(ctx context.Context) ([]ports.WebServiceEntry, error) {
	p.w.touch("Services")
	return p.ServicesAdmin.Services(ctx)
}

func (p servicesProbe) SaveService(ctx context.Context, s ports.WebService) (ports.SavedWebService, error) {
	p.w.touch("SaveService")
	return p.ServicesAdmin.SaveService(ctx, s)
}

func (p servicesProbe) NewSecret(ctx context.Context, id string) (string, error) {
	p.w.touch("NewSecret")
	return p.ServicesAdmin.NewSecret(ctx, id)
}

func (p servicesProbe) Access(ctx context.Context, id string) ([]ports.ServiceAccess, error) {
	p.w.touch("Access")
	return p.ServicesAdmin.Access(ctx, id)
}

func (p servicesProbe) Grant(ctx context.Context, id string, isu int, role string, by int) (ports.ServiceAccess, *string, error) {
	p.w.touch("Grant")
	return p.ServicesAdmin.Grant(ctx, id, isu, role, by)
}

func (p servicesProbe) Revoke(ctx context.Context, id string, isu int) (*ports.RevokedServiceAccess, error) {
	p.w.touch("Revoke")
	return p.ServicesAdmin.Revoke(ctx, id, isu)
}

type noPush struct{}

func (noPush) SendData(context.Context, uuid.UUID, wire.FcmPayload, time.Time, wire.PushAlert, map[string]string) error {
	return nil
}

func (noPush) SendTyped(context.Context, uuid.UUID, string, any, time.Time, wire.PushAlert) error {
	return nil
}

type fakeLastSeen struct{ w *world }

func (f fakeLastSeen) LastSeen(_ context.Context, id uuid.UUID) (time.Time, bool, error) {
	f.w.touch("LastSeen")
	at, ok := f.w.lastSeen[id]
	return at, ok, nil
}

type fakeSocial struct {
	ports.SocialAdmin
	w *world
}

func (f fakeSocial) CountFriendsOf(_ context.Context, id uuid.UUID) (int64, error) {
	f.w.touch("CountFriendsOf")
	return f.w.friends[id], nil
}

func (f fakeSocial) GraphRows(context.Context) ([]ports.GraphLinkRow, error) {
	f.w.touch("GraphRows")
	return f.w.graph, nil
}

type fakePush struct {
	ports.PushAdmin
	w *world
}

func (f fakePush) AdminDevices(_ context.Context, id uuid.UUID) ([]wire.AdminDevice, error) {
	f.w.touch("AdminDevices")
	return f.w.devices[id], nil
}

func (f fakePush) CountActiveByClientBuild(_ context.Context, since time.Time) ([]ports.ClientBuildCount, error) {
	f.w.touch("CountActiveByClientBuild")
	if f.w.buildsSince == nil {
		return nil, nil
	}
	return f.w.buildsSince(since), nil
}

type fakeLinks struct {
	ports.LinksAdmin
	w *world
}

func (f fakeLinks) CountByOwner(_ context.Context, id uuid.UUID) (int64, error) {
	f.w.touch("CountByOwner")
	return f.w.links[id], nil
}

type fakeClients struct {
	ports.ClientsAdmin
	w *world
}

func (f fakeClients) InstancesOf(_ context.Context, id uuid.UUID) ([]ports.ClientInstall, error) {
	f.w.touch("InstancesOf")
	return f.w.installs[id], nil
}

func (f fakeClients) CountActiveByKind(context.Context, time.Time, time.Time, time.Time) ([]ports.ClientKindCount, error) {
	f.w.touch("CountActiveByKind")
	return f.w.kindRows, nil
}

func (f fakeClients) CountActiveByBuildGroup(context.Context, time.Time, time.Time) ([]ports.ClientBuildGroupCount, error) {
	f.w.touch("CountActiveByBuildGroup")
	return f.w.groupRows, nil
}

func (f fakeClients) CountActiveByPlatform(context.Context, time.Time) ([]ports.ClientPlatformCount, error) {
	f.w.touch("CountActiveByPlatform")
	return f.w.platformRows, nil
}

func (f fakeClients) Daily(_ context.Context, from jsonx.LocalDate) ([]ports.ClientDayCount, error) {
	f.w.touch("Daily")
	f.w.dailyFrom = from
	return f.w.dailyRows, nil
}

type fakeConnections struct {
	ports.ConnectionsAdmin
	w *world
}

func (f fakeConnections) NamesOf(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]string, error) {
	f.w.touch("NamesOf")
	out := map[uuid.UUID]string{}
	for _, id := range ids {
		if n, ok := f.w.names[id]; ok {
			out[id] = n
		}
	}
	return out, nil
}

func (f fakeConnections) IsAgentGranted(_ context.Context, id uuid.UUID) (bool, error) {
	f.w.touch("IsAgentGranted")
	return f.w.agents[id], nil
}

func (f fakeConnections) SetAgentGranted(_ context.Context, id uuid.UUID, granted bool) (bool, error) {
	f.w.touch("SetAgentGranted")
	changed := f.w.agents[id] != granted
	f.w.agents[id] = granted
	return changed, nil
}

func (f fakeConnections) Clients(context.Context) ([]ports.ConnectionClient, error) {
	f.w.touch("Clients")
	out := []ports.ConnectionClient{}
	for _, c := range f.w.clients {
		out = append(out, c)
	}
	slices.SortFunc(out, func(a, b ports.ConnectionClient) int { return strings.Compare(a.ID, b.ID) })
	return out, nil
}

func (f fakeConnections) Client(_ context.Context, id string) (*ports.ConnectionClient, error) {
	f.w.touch("Client")
	if c, ok := f.w.clients[id]; ok {
		return &c, nil
	}
	return nil, nil
}

// SaveClient stamps the times as the registry does and revokes the live connections of a suspended client once.
func (f fakeConnections) SaveClient(_ context.Context, c ports.ConnectionClient) (ports.SavedClient, error) {
	f.w.touch("SaveClient")
	_, existed := f.w.clients[c.ID]
	now := f.w.clock.Now()
	if !existed {
		c.CreatedAt = now
	}
	c.UpdatedAt = now
	f.w.clients[c.ID] = c
	saved := ports.SavedClient{Client: c, Created: !existed}
	if c.Status == wire.ClientStatusSuspended {
		saved.RevokedConnections, f.w.revokedOnce = f.w.revokedOnce, 0
	}
	return saved, nil
}

type fakeVersions struct{ w *world }

func (f fakeVersions) Current(_ context.Context, p client.AppPlatform) (ports.AppVersion, error) {
	f.w.touch("Current")
	return f.w.versions[p], nil
}

func (f fakeVersions) View(_ context.Context, p client.AppPlatform) (wire.AdminAppVersion, error) {
	f.w.touch("View")
	v := f.w.versions[p]
	return wire.AdminAppVersion{Latest: v.Latest, Minimum: v.Minimum, Note: v.Note}, nil
}

func (f fakeVersions) Store(_ context.Context, p client.AppPlatform, v ports.AppVersion, _ uuid.UUID, _ time.Time) error {
	f.w.touch("Store")
	f.w.versions[p] = v
	return nil
}

type fakeCatalog struct {
	ports.SportCatalogAdmin
	w *world
}

func (f fakeCatalog) CountOutcomesSince(context.Context, time.Time) ([]ports.SportOutcomeRow, error) {
	f.w.touch("CountOutcomesSince")
	return f.w.outcomeRows, nil
}

func (f fakeCatalog) CountErrorsSince(context.Context, time.Time) ([]ports.SportErrorRow, error) {
	f.w.touch("CountErrorsSince")
	return f.w.errorRows, nil
}

func (f fakeCatalog) LastAt(context.Context, wire.SportUpdateOutcome) (*time.Time, error) {
	f.w.touch("LastAt")
	return f.w.sportLastSent, nil
}

func (f fakeCatalog) Latest(context.Context) ([]ports.SportUpdateLog, error) {
	f.w.touch("Latest")
	return f.w.sportLatest, nil
}

type fakeQueue struct {
	ports.SportQueueAdmin
	w *world
}

func (f fakeQueue) CountActiveAuto(context.Context) (int64, error) {
	f.w.touch("CountActiveAuto")
	return 0, nil
}

func (f fakeQueue) CountActiveFree(context.Context) (int64, error) {
	f.w.touch("CountActiveFree")
	return 0, nil
}

func (f fakeQueue) AutoSignLimit(context.Context) (ports.AutoSignLimit, error) {
	f.w.touch("AutoSignLimit")
	return f.w.limit, nil
}

func (f fakeQueue) StoreAutoSignLimit(_ context.Context, limit int, _ uuid.UUID, at time.Time) error {
	f.w.touch("StoreAutoSignLimit")
	f.w.limit = ports.AutoSignLimit{Limit: limit, Overridden: true, UpdatedAt: &at}
	return nil
}

type fakeSheets struct{ w *world }

func (f fakeSheets) Stats(context.Context) (ports.SheetRuleStats, error) {
	f.w.touch("SheetRuleStats")
	return ports.SheetRuleStats{}, nil
}

type fakeCredentials struct {
	ports.CredentialsAdmin
	w *world
}

func (f fakeCredentials) States(context.Context) ([]ports.ServiceCredentialState, error) {
	f.w.touch("States")
	out := []ports.ServiceCredentialState{}
	for _, k := range wire.ServiceCredential("").EnumValues() {
		out = append(out, f.w.creds[wire.ServiceCredential(k)])
	}
	return out, nil
}

func (f fakeCredentials) State(_ context.Context, key wire.ServiceCredential) (ports.ServiceCredentialState, error) {
	f.w.touch("State")
	return f.w.creds[key], nil
}

func (f fakeCredentials) Replace(_ context.Context, key wire.ServiceCredential, value string, admin uuid.UUID) error {
	f.w.touch("Replace")
	f.w.replaced[key] = value
	st := f.w.creds[key]
	st.Present, st.Status, st.UpdatedBy, st.UpdatedAt = true, wire.ServiceCredentialStatusOk, &admin, f.w.clock.Now()
	f.w.creds[key] = st
	return nil
}

type fakeReviews struct {
	ports.ReviewsAdmin
	w *world
}

func (f fakeReviews) CountByVerification(_ context.Context, v wire.ReviewVerification) (int64, error) {
	f.w.touch("CountByVerification")
	return f.w.verify[v], nil
}

type fakeSync struct{ w *world }

func (f fakeSync) State(context.Context) (ports.ReviewSyncState, error) {
	f.w.touch("SyncState")
	return f.w.syncState, nil
}

func (f fakeSync) Counts(context.Context) (ports.ReviewCopyCounts, error) {
	f.w.touch("SyncCounts")
	return ports.ReviewCopyCounts{}, nil
}

func (f fakeSync) StartManual(context.Context, uuid.UUID) error {
	f.w.touch("SyncStartManual")
	f.w.syncStarts++
	at := f.w.clock.Now()
	f.w.syncState.RunningSince = &at
	return nil
}

type fakeSummaries struct{ w *world }

func (f fakeSummaries) Provider() ports.SummaryProvider {
	if f.w.provider != nil {
		return *f.w.provider
	}
	return ports.SummaryProvider{Name: "gemini", Model: "synthetic-model", Key: wire.ServiceCredentialGeminiApiKey}
}

func (f fakeSummaries) State(context.Context) (ports.SummaryRunState, error) {
	f.w.touch("SummaryState")
	return f.w.sumState, nil
}

func (f fakeSummaries) CountByStatus(context.Context) ([]ports.LabelCount, error) {
	f.w.touch("SummaryCountByStatus")
	counts := map[string]int64{}
	for _, r := range f.w.summaries {
		counts[string(summaryStatus(r))]++
	}
	out := []ports.LabelCount{}
	for label, n := range counts {
		out = append(out, ports.LabelCount{Label: label, Total: n})
	}
	return out, nil
}

func (f fakeSummaries) Page(_ context.Context, status *string, page, size int) ([]ports.TeacherSummaryRow, int64, error) {
	f.w.touch("SummaryPage")
	var all []ports.TeacherSummaryRow
	for _, r := range f.w.summaries {
		if status == nil || string(summaryStatus(r)) == *status {
			all = append(all, r)
		}
	}
	slices.SortFunc(all, func(a, b ports.TeacherSummaryRow) int { return a.TeacherISU - b.TeacherISU })
	from := min(page*size, len(all))
	return all[from:min(from+size, len(all))], int64(len(all)), nil
}

func (f fakeSummaries) Find(_ context.Context, isu int) (*ports.TeacherSummaryRow, error) {
	f.w.touch("SummaryFind")
	if r, ok := f.w.summaries[isu]; ok {
		return &r, nil
	}
	return nil, nil
}

func (f fakeSummaries) Request(_ context.Context, isu int, _ time.Time) (int, error) {
	f.w.touch("SummaryRequest")
	r := f.w.summaries[isu]
	r.Attempts = 0
	f.w.summaries[isu] = r
	return 1, nil
}

func (f fakeSummaries) SetHidden(_ context.Context, isu int, at *time.Time, by *uuid.UUID, _ time.Time) (int, error) {
	f.w.touch("SummarySetHidden")
	r := f.w.summaries[isu]
	r.HiddenAt, r.HiddenBy = at, by
	f.w.summaries[isu] = r
	return 1, nil
}

func (f fakeSummaries) StartManual(context.Context, uuid.UUID) error {
	f.w.touch("SummaryStartManual")
	f.w.sumStarts++
	return nil
}

func (f fakeSummaries) RequestTeacher(_ context.Context, isu int) error {
	f.w.touch("SummaryRequestTeacher")
	f.w.requested = append(f.w.requested, isu)
	return nil
}

type fakeNames struct{ w *world }

func (f fakeNames) Of(_ context.Context, isus []int) (map[int]string, error) {
	f.w.touch("TeacherNames")
	out := map[int]string{}
	for _, isu := range isus {
		if n, ok := f.w.teachers[isu]; ok {
			out[isu] = n
		}
	}
	return out, nil
}
