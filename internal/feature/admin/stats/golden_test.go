package adminstats

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	fake "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// viewerISU is the admin of the contract samples (Kotlin ContractSamples.VIEWER_ISU).
const viewerISU = 100001

// testModule serves the half as the admin module does.
type testModule struct{ h *Handlers }

func (m testModule) Name() string           { return "admin" }
func (m testModule) Routes(r *httpx.Router) { m.h.Routes(r) }
func (m testModule) Jobs() []sched.Job      { return nil }

// fakeAPI answers with fixed values and records the calls, as the Kotlin contract test mocked the services.
type fakeAPI struct {
	calls []string

	auditPage  wire.AdminPage[wire.AdminAuditEntry]
	dash       wire.AdminDashboard
	sportTab   wire.AdminSportStats
	modTab     wire.AdminModerationStats
	featureTab wire.AdminFeatureStats
	audTab     wire.AdminAudienceStats
	serverTab  wire.AdminServerStats
}

func (f *fakeAPI) call(format string, a ...any) { f.calls = append(f.calls, fmt.Sprintf(format, a...)) }

func dayText(d *jsonx.LocalDate) string {
	if d == nil {
		return "nil"
	}
	return d.String()
}

func (f *fakeAPI) audit(_ context.Context, id uuid.UUID, filter auditFilter, page, size int) (wire.AdminPage[wire.AdminAuditEntry], error) {
	actor, action, targetType, target := "nil", "nil", "nil", "nil"
	if filter.actorISU != nil {
		actor = fmt.Sprint(*filter.actorISU)
	}
	if filter.action != nil {
		action = string(*filter.action)
	}
	if filter.targetType != nil {
		targetType = *filter.targetType
	}
	if filter.target != nil {
		target = *filter.target
	}
	f.call("audit %s %s %s %s %s %s %s %d %d", id, actor, action, targetType, target, dayText(filter.from), dayText(filter.to), page, size)
	return f.auditPage, nil
}

func (f *fakeAPI) dashboard(_ context.Context, id uuid.UUID) (wire.AdminDashboard, error) {
	f.call("dashboard %s", id)
	return f.dash, nil
}

func (f *fakeAPI) sport(_ context.Context, id uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminSportStats, error) {
	f.call("sport %s %s %s", id, dayText(from), dayText(to))
	return f.sportTab, nil
}

func (f *fakeAPI) moderation(_ context.Context, id uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminModerationStats, error) {
	f.call("moderation %s %s %s", id, dayText(from), dayText(to))
	return f.modTab, nil
}

func (f *fakeAPI) features(_ context.Context, id uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminFeatureStats, error) {
	f.call("features %s %s %s", id, dayText(from), dayText(to))
	return f.featureTab, nil
}

func (f *fakeAPI) audience(_ context.Context, id uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminAudienceStats, error) {
	f.call("audience %s %s %s", id, dayText(from), dayText(to))
	return f.audTab, nil
}

func (f *fakeAPI) server(_ context.Context, id uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminServerStats, error) {
	f.call("server %s %s %s", id, dayText(from), dayText(to))
	return f.serverTab, nil
}

func wantFixture(t *testing.T, res *apitest.Result, file string) {
	t.Helper()
	if res.Status != http.StatusOK {
		t.Fatalf("%s: status %d: %s", file, res.Status, res.Body)
	}
	if err := contract.Equal(contract.Read(t, file), res.Body); err != nil {
		t.Fatalf("%s: %v\n%s", file, err, res.Body)
	}
}

// TestRoutesAnswerTheFixtures is the Kotlin AdminWebContractTest for the seven routes: each route passes its
// parameters to the service and answers its value in the envelope.
func TestRoutesAnswerTheFixtures(t *testing.T) {
	api := &fakeAPI{
		auditPage:  contract.RoundTripHTTP[wire.AdminPage[wire.AdminAuditEntry]](t, "http/admin/adminAudit_audit.json"),
		dash:       contract.RoundTripHTTP[wire.AdminDashboard](t, "http/admin/adminDashboard_dashboard.json"),
		sportTab:   contract.RoundTripHTTP[wire.AdminSportStats](t, "http/admin/adminStats_sport.json"),
		modTab:     contract.RoundTripHTTP[wire.AdminModerationStats](t, "http/admin/adminStats_moderation.json"),
		featureTab: contract.RoundTripHTTP[wire.AdminFeatureStats](t, "http/admin/adminStats_features.json"),
		audTab:     contract.RoundTripHTTP[wire.AdminAudienceStats](t, "http/admin/adminStats_audience.json"),
		serverTab:  contract.RoundTripHTTP[wire.AdminServerStats](t, "http/admin/adminStats_server.json"),
	}
	srv := apitest.New(t, testModule{&Handlers{api: api}})
	viewer := srv.Enroll(viewerISU)
	for _, tc := range []struct{ path, file, call string }{
		{"/api/admin/audit", "http/admin/adminAudit_audit.json", "audit %s nil nil nil nil nil nil 0 20"},
		{"/api/admin/dashboard", "http/admin/adminDashboard_dashboard.json", "dashboard %s"},
		{"/api/admin/stats/sport", "http/admin/adminStats_sport.json", "sport %s nil nil"},
		{"/api/admin/stats/moderation", "http/admin/adminStats_moderation.json", "moderation %s nil nil"},
		{"/api/admin/stats/features", "http/admin/adminStats_features.json", "features %s nil nil"},
		{"/api/admin/stats/audience", "http/admin/adminStats_audience.json", "audience %s nil nil"},
		{"/api/admin/stats/server", "http/admin/adminStats_server.json", "server %s nil nil"},
	} {
		t.Run(tc.path, func(t *testing.T) {
			api.calls = nil
			wantFixture(t, srv.Do(t, http.MethodGet, tc.path, nil, apitest.Bearer(viewerISU)), tc.file)
			if want := fmt.Sprintf(tc.call, viewer); len(api.calls) != 1 || api.calls[0] != want {
				t.Fatalf("calls = %q, want [%q]", api.calls, want)
			}
		})
	}
}

func TestRoutesBindTheirParameters(t *testing.T) {
	api := &fakeAPI{}
	srv := apitest.New(t, testModule{&Handlers{api: api}})
	viewer := srv.Enroll(viewerISU)
	for _, tc := range []struct{ target, call string }{
		{"/api/admin/audit?actorIsu=970100&action=ROLE_GRANTED&targetType=user&target=user:970001&from=2026-09-01&to=2026-09-24&page=2&size=5",
			"audit %s 970100 ROLE_GRANTED user user:970001 2026-09-01 2026-09-24 2 5"},
		// Spring binds an empty value of an Int with a default as the default, of an optional value as null, and of a
		// String as the empty string.
		{"/api/admin/audit?actorIsu=&action=&targetType=&target=&from=&to=&page=&size=", "audit %s nil nil   nil nil 0 20"},
		{"/api/admin/stats/sport?from=2026-09-01&to=2026-09-24", "sport %s 2026-09-01 2026-09-24"},
		{"/api/admin/stats/server?to=2026-09-24", "server %s nil 2026-09-24"},
		{"/api/admin/stats/features?from=&to=", "features %s nil nil"},
	} {
		api.calls = nil
		res := srv.Do(t, http.MethodGet, tc.target, nil, apitest.Bearer(viewerISU))
		if res.Status != http.StatusOK {
			t.Fatalf("%s: status %d: %s", tc.target, res.Status, res.Body)
		}
		if want := fmt.Sprintf(tc.call, viewer); len(api.calls) != 1 || api.calls[0] != want {
			t.Fatalf("%s: calls = %q, want [%q]", tc.target, api.calls, want)
		}
	}
}

// goldenNow is the instant of the contract samples: 2026-10-05 in Moscow.
var goldenNow = time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)

// TestServiceComposesTheFixtures serves the tabs over fakes of the ports that answer what the Kotlin samples show,
// so the mapping of every port value to the wire is checked against the fixtures.
func TestServiceComposesTheFixtures(t *testing.T) {
	f := &figures{}
	roles := &fakeRoles{admins: map[uuid.UUID]bool{}}
	h := New(f.deps(roles, fake.At(goldenNow)))
	srv := apitest.New(t, testModule{h})
	roles.admins[srv.Enroll(viewerISU)] = true
	first, second := day("2026-10-04"), day("2026-10-05")
	all := func(values []string, each func(string) int64) map[string]int64 {
		out := map[string]int64{}
		for _, v := range values {
			out[v] = each(v)
		}
		return out
	}

	t.Run("sport", func(t *testing.T) {
		outcomes := func(special wire.SportEntryOutcome, n int64) map[wire.SportEntryOutcome]int64 {
			out := map[wire.SportEntryOutcome]int64{}
			for v, c := range all(wire.SportEntryOutcome("").EnumValues(), func(v string) int64 {
				if v == string(special) {
					return n
				}
				return 1
			}) {
				out[wire.SportEntryOutcome(v)] = c
			}
			return out
		}
		f.sport = ports.SportStats{
			Days: []ports.SportStatsDay{
				{Day: first, AutoSign: ports.SportDayEntries{Created: 12, Satisfied: 7}, FreeSign: ports.SportDayEntries{Created: 5, Satisfied: 2}, SignUps: 11},
				{Day: second, FreeSign: ports.SportDayEntries{Created: 3}, SignUps: 4},
			},
			AutoSign: ports.SportEntryStats{Created: 12, Outcomes: outcomes("SATISFIED", 7),
				Waits: ports.SportWaitTimes{Timed: 6, MedianSeconds: ptr[int64](42), P90Seconds: ptr[int64](310)}},
			FreeSign: ports.SportEntryStats{Created: 8, Outcomes: outcomes("WAITING", 3)},
			Subscriptions: ports.SportSubscriptionStats{
				Active:      25,
				Stopped:     map[wire.SportSectionStopReason]int64{"USER": 4, "EXPIRED": 9},
				Created:     6,
				Occurrences: map[wire.SportSectionOccurrenceState]int64{"QUEUED": 18, "LIMIT": 2, "SKIPPED": 1},
			},
			Sections: []ports.SportSectionStats{
				{SectionName: "Плавание", AutoSignEntries: 9, FreeSignEntries: 6, Satisfied: 8, MedianWaitSeconds: ptr[int64](5400)},
				{SectionName: "Настольный теннис", AutoSignEntries: 3, FreeSignEntries: 2},
			},
			Slots: []ports.SportSlotStats{
				{Weekday: time.Monday, TimeStart: jsonx.LocalTime{Hour: 8, Minute: 20}, Entries: 7, Satisfied: 5},
				{Weekday: time.Sunday, TimeStart: jsonx.LocalTime{Hour: 18, Minute: 30}, Entries: 5, Satisfied: 2},
			},
		}
		wantFixture(t, srv.Do(t, http.MethodGet, "/api/admin/stats/sport?from=2026-10-04&to=2026-10-05", nil, apitest.Bearer(viewerISU)),
			"http/admin/adminStats_sport.json")
	})

	t.Run("moderation", func(t *testing.T) {
		f.reviews = ports.ReviewStats{OwnReviews: 214, Days: []ports.ReviewStatsDay{
			{Day: first, NewReviews: 3, ReviewVotes: 12, ExternalReviewVotes: 5}, {Day: second, ReviewVotes: 1},
		}}
		f.linkVotes = []stats.DayCount{{Day: first, Count: 8}, {Day: second, Count: 2}}
		f.moderation = ports.ModerationStats{
			Days: []ports.ModerationStatsDay{
				{Day: first, CasesOpened: 4, CasesResolved: 2, CasesWithdrawn: 1, Backlog: 6, Reports: 2},
				{Day: second, CasesOpened: 1, CasesResolved: 3, Backlog: 4},
			},
			Cases: []ports.ModerationCaseStats{
				{TargetType: "SUBJECT_RESOURCE", Reason: "SUBMISSION", Opened: 3, Resolved: 3, MedianSecondsToDecision: ptr[int64](1800), MaxSecondsToDecision: ptr[int64](7200)},
				{TargetType: "TEACHER_REVIEW", Reason: "REPORTS", Opened: 2, Resolved: 1, Withdrawn: 1, MedianSecondsToDecision: ptr[int64](86400), MaxSecondsToDecision: ptr[int64](86400)},
				{TargetType: "TEACHER_REVIEW", Reason: "SUBMISSION", Opened: 1},
			},
			Decisions: []ports.ModerationDecisionCount{
				{TargetType: "SUBJECT_RESOURCE", Action: "APPROVE", Actor: "POLICY", Count: 2},
				{TargetType: "TEACHER_REVIEW", Action: "HIDE", Actor: "MODERATOR", Count: 1},
			},
			Reports: []ports.ModerationReportStats{{TargetType: "TEACHER_REVIEW", Reason: "OFFENSIVE", Total: 2, Dismissed: 1}},
		}
		wantFixture(t, srv.Do(t, http.MethodGet, "/api/admin/stats/moderation?from=2026-10-04&to=2026-10-05", nil, apitest.Bearer(viewerISU)),
			"http/admin/adminStats_moderation.json")
	})

	t.Run("audience", func(t *testing.T) {
		f.growth = ports.UserGrowth{Before: 1490, Created: []stats.DayCount{{Day: first, Count: 18}, {Day: second, Count: 12}}}
		f.people = ports.PeopleStats{
			Active:  ports.ActivePeople{Active1d: 410, Active7d: 820, Active30d: 1130},
			History: []ports.PeopleDay{{Day: first, Active: ports.ActivePeople{Active1d: 395, Active7d: 812, Active30d: 1121}}},
			Retention: []ports.RetentionCohort{
				{WeekStart: day("2026-09-21"), Size: 64, Retained: []int64{51, 47}},
				{WeekStart: day("2026-09-28"), Size: 40, Retained: []int64{33}},
			},
			ClassicRetention: []ports.ClassicCohort{
				{WeekStart: day("2026-09-21"), Size: 64, Active: []*int64{nil, ptr[int64](44)}},
				{WeekStart: day("2026-09-28"), Size: 40, Active: []*int64{ptr[int64](38)}},
			},
		}
		f.groups = ports.AccountGroups{
			Faculties: []ports.FacultyAccounts{
				{ShortName: ptr("ФПИиКТ"), Name: ptr("Факультет программной инженерии и компьютерной техники"), Accounts: 820, Selected: 640},
				{Accounts: 95, Selected: 20},
			},
			Courses: []ports.CourseAccounts{{Course: ptr(1), Accounts: 400, Selected: 330}, {Accounts: 95, Selected: 20}},
		}
		wantFixture(t, srv.Do(t, http.MethodGet, "/api/admin/stats/audience?from=2026-10-04&to=2026-10-05", nil, apitest.Bearer(viewerISU)),
			"http/admin/adminStats_audience.json")
	})

	t.Run("server", func(t *testing.T) {
		f.firstDay = &second
		f.http = metrics.HTTPStats{
			Requests:  []stats.DayCount{{Day: second, Count: 48200}},
			Errors5xx: []stats.DayCount{{Day: second, Count: 12}},
			Latency:   []metrics.DayLatency{{Day: second, P50Millis: ptr(18), P95Millis: ptr(240)}},
			Routes:    []metrics.RouteStats{{Group: "sport", Requests: 21000, Errors4xx: 140, Errors5xx: 9, P50Millis: ptr(22), P95Millis: ptr(310)}},
		}
		f.myItmo = ports.MyItmoStats{
			Calls:    []stats.DayCount{{Day: second, Count: 3100}},
			Failures: []stats.DayCount{{Day: second, Count: 25}},
			Operations: []ports.MyItmoOperationStats{{Operation: "sportSchedule", Calls: 2400,
				Failures: map[wire.MyItmoFailureKind]int64{"AUTH": 0, "HTTP": 4, "NETWORK": 15, "MAPPING": 0}}},
		}
		f.push = ports.PushStats{
			Sent:      []stats.DayCount{{Day: second, Count: 920}},
			Failed:    []stats.DayCount{{Day: second, Count: 3}},
			TokenGone: []stats.DayCount{{Day: second, Count: 7}},
			Types: []ports.PushTypeStats{{Type: "SPORT_FREE_SIGN_LESSONS", Outcomes: map[ports.PushOutcome]int64{
				ports.PushOutcomeSent: 610, ports.PushOutcomeFailed: 2, ports.PushOutcomeTokenGone: 5, ports.PushOutcomeNoDevice: 40}}},
		}
		wantFixture(t, srv.Do(t, http.MethodGet, "/api/admin/stats/server?from=2026-10-04&to=2026-10-05", nil, apitest.Bearer(viewerISU)),
			"http/admin/adminStats_server.json")
	})

	t.Run("dashboard totals", func(t *testing.T) {
		f.accounts, f.createdSince, f.webSessions, f.friendships, f.openCases, f.activeAuto, f.activeFree = 1200, 35, 12, 2300, 4, 17, 9
		f.lastLogin = func(since time.Time) int64 {
			if goldenNow.Sub(since) == 7*24*time.Hour {
				return 640
			}
			return 910
		}
		f.platforms = []ports.LabelCount{{Label: "ANDROID", Total: 1100}, {Label: "IOS", Total: 60}}
		f.linkStatuses = []ports.LabelCount{{Label: "PRIVATE", Total: 10}, {Label: "PENDING", Total: 20}, {Label: "PUBLISHED", Total: 30},
			{Label: "REJECTED", Total: 40}, {Label: "HIDDEN", Total: 50}}
		f.growth = ports.UserGrowth{Created: []stats.DayCount{{Day: first, Count: 5}, {Day: second, Count: 3}}}
		f.lastLoginDays = []ports.LabelCount{{Label: "2026-10-04", Total: 300}, {Label: "2026-10-05", Total: 280}}
		f.createdLinks = []ports.LabelCount{{Label: "2026-10-04", Total: 2}}
		res := srv.Do(t, http.MethodGet, "/api/admin/dashboard", nil, apitest.Bearer(viewerISU))
		var got wire.AdminDashboard
		res.Data(t, &got)
		want := contract.RoundTripHTTP[wire.AdminDashboard](t, "http/admin/adminDashboard_dashboard.json")
		gotTotals, _ := jsonx.Marshal(got.Totals)
		wantTotals, _ := jsonx.Marshal(want.Totals)
		if err := contract.Equal(wantTotals, gotTotals); err != nil {
			t.Fatalf("totals: %v\n%s", err, gotTotals)
		}
		// The fixture shows two of the 30 days; they are the last two.
		if len(got.Days) != 30 || got.Days[28] != want.Days[0] || got.Days[29] != want.Days[1] {
			t.Fatalf("days = %+v, want 30 ending with %+v", got.Days, want.Days)
		}
	})
}
