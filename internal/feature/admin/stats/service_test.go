package adminstats

import (
	"context"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	fake "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// newService is the service over the figures with one admin; the clock stands at at.
func newService(f *figures, at time.Time) (*service, uuid.UUID) {
	admin := uuid.New()
	roles := &fakeRoles{admins: map[uuid.UUID]bool{admin: true}}
	return &service{deps: f.deps(roles, fake.At(at))}, admin
}

func wantDenied(t *testing.T, err error) {
	t.Helper()
	var api *apierr.Error
	if !errors.As(err, &api) || api.Code != apierr.PermissionDenied || api.Message != "Admin role required" {
		t.Fatalf("error = %v, want 403 permission_denied", err)
	}
}

func everyValue[E ~string](values []string, count func(i int) int64) map[E]int64 {
	out := map[E]int64{}
	for i, v := range values {
		out[E(v)] = count(i)
	}
	return out
}

// AdminServerStatsServiceTest: every day of the period gets a row, a day without counters zeros and no times.
func TestServerZeroFillsEveryDay(t *testing.T) {
	first, second, third := day("2032-03-01"), day("2032-03-02"), day("2032-03-03")
	failures := func(network int64) map[wire.MyItmoFailureKind]int64 {
		return everyValue[wire.MyItmoFailureKind](wire.MyItmoFailureKind("").EnumValues(), func(i int) int64 {
			if wire.MyItmoFailureKind("").EnumValues()[i] == "NETWORK" {
				return network
			}
			return 0
		})
	}
	f := &figures{
		// Collection started on the second day.
		firstDay: &second,
		http: metrics.HTTPStats{
			Requests:  []stats.DayCount{{Day: second, Count: 10}, {Day: third, Count: 4}},
			Errors5xx: []stats.DayCount{{Day: third, Count: 1}},
			Latency:   []metrics.DayLatency{{Day: second, P50Millis: ptr(20), P95Millis: ptr(90)}},
			Routes:    []metrics.RouteStats{{Group: "sport", Requests: 14, Errors4xx: 2, Errors5xx: 1, P50Millis: ptr(20), P95Millis: ptr(90)}},
		},
		myItmo: ports.MyItmoStats{
			Calls:      []stats.DayCount{{Day: second, Count: 6}},
			Failures:   []stats.DayCount{{Day: second, Count: 1}},
			Operations: []ports.MyItmoOperationStats{{Operation: "sportSchedule", Calls: 6, Failures: failures(1)}},
		},
		push: ports.PushStats{
			Sent:      []stats.DayCount{{Day: third, Count: 3}},
			Failed:    []stats.DayCount{{Day: second, Count: 1}},
			TokenGone: []stats.DayCount{{Day: third, Count: 2}},
			Types: []ports.PushTypeStats{{Type: "FRIEND_REQUEST", Outcomes: map[ports.PushOutcome]int64{
				ports.PushOutcomeSent: 1, ports.PushOutcomeFailed: 2, ports.PushOutcomeTokenGone: 3, ports.PushOutcomeNoDevice: 4}}},
		},
	}
	s, admin := newService(f, time.Date(2032, 3, 3, 9, 0, 0, 0, time.UTC))
	got, err := s.server(context.Background(), admin, &first, &third)
	if err != nil {
		t.Fatal(err)
	}
	want := wire.AdminServerStats{
		From: first, To: third, CollectedSince: &second,
		Days: []wire.AdminServerDay{
			{Date: first},
			{Date: second, Requests: 10, P50Millis: ptr(20), P95Millis: ptr(90), MyItmoCalls: 6, MyItmoFailures: 1, PushFailed: 1},
			{Date: third, Requests: 4, Errors5xx: 1, PushSent: 3, PushTokenGone: 2},
		},
		Routes: []wire.AdminRouteStats{{Group: "sport", Requests: 14, Errors4xx: 2, Errors5xx: 1, P50Millis: ptr(20), P95Millis: ptr(90)}},
		MyItmo: []wire.AdminUpstreamStats{{Operation: "sportSchedule", Calls: 6, Failures: failures(1)}},
		Push:   []wire.AdminPushStats{{Type: "FRIEND_REQUEST", Sent: 1, Failed: 2, TokenGone: 3, NoDevice: 4}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("server =\n%+v\nwant\n%+v", got, want)
	}
}

// AdminServerStatsServiceTest: before any counter every day is zeros and collectedSince is null.
func TestServerBeforeAnyCounter(t *testing.T) {
	f := &figures{}
	s, admin := newService(f, time.Date(2032, 3, 3, 9, 0, 0, 0, time.UTC))
	first, third := day("2032-03-01"), day("2032-03-03")
	got, err := s.server(context.Background(), admin, &first, &third)
	if err != nil {
		t.Fatal(err)
	}
	if got.CollectedSince != nil || len(got.Days) != 3 || got.Days[1] != (wire.AdminServerDay{Date: day("2032-03-02")}) {
		t.Fatalf("server = %+v", got)
	}
	if got.Routes == nil || got.MyItmo == nil || got.Push == nil || len(got.Routes)+len(got.MyItmo)+len(got.Push) != 0 {
		t.Fatalf("lists = %v %v %v, want empty and not null", got.Routes, got.MyItmo, got.Push)
	}
}

// A series of a provider with a day outside the period is a provider bug, not an answer.
func TestServerRefusesADayOutsideThePeriod(t *testing.T) {
	f := &figures{http: metrics.HTTPStats{Requests: []stats.DayCount{{Day: day("2032-02-01"), Count: 1}}}}
	s, admin := newService(f, time.Date(2032, 3, 3, 9, 0, 0, 0, time.UTC))
	first := day("2032-03-01")
	if _, err := s.server(context.Background(), admin, &first, nil); err == nil {
		t.Fatal("a day outside the period was accepted")
	}
}

// Every tab: a non-admin is refused before any figure is read, and the default period is the 30 Moscow days ending
// today.
func TestTabsRefuseANonAdminBeforeAnyFigure(t *testing.T) {
	r := &reads{}
	f := &figures{reads: r, fillDays: true, sources: []stats.UsageSource{source{feature: "FRIENDS", own: true}}}
	// 23:30 UTC on March 14 is already March 15 in Moscow.
	s, admin := newService(f, time.Date(2031, 3, 14, 23, 30, 0, 0, time.UTC))
	ctx := context.Background()
	tabs := map[string]func(uuid.UUID) error{
		"sport":      func(id uuid.UUID) error { _, err := s.sport(ctx, id, nil, nil); return err },
		"moderation": func(id uuid.UUID) error { _, err := s.moderation(ctx, id, nil, nil); return err },
		"features":   func(id uuid.UUID) error { _, err := s.features(ctx, id, nil, nil); return err },
		"audience":   func(id uuid.UUID) error { _, err := s.audience(ctx, id, nil, nil); return err },
		"server":     func(id uuid.UUID) error { _, err := s.server(ctx, id, nil, nil); return err },
		"dashboard":  func(id uuid.UUID) error { _, err := s.dashboard(ctx, id); return err },
	}
	for name, tab := range tabs {
		wantDenied(t, tab(uuid.New()))
		if got := r.list(); len(got) != 0 {
			t.Fatalf("%s read %v for a non-admin", name, got)
		}
		f.periods = nil
		if err := tab(admin); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		r.reset()
		for _, p := range f.periods {
			if name == "dashboard" {
				continue
			}
			if p.From() != day("2031-02-14") || p.To() != day("2031-03-15") {
				t.Fatalf("%s asked for %s..%s, want 2031-02-14..2031-03-15", name, p.From(), p.To())
			}
		}
	}
}

// AdminFeatureStatsServiceTest: rows come by feature name and only rows of the users' own actions make social users.
func TestFeatureRowsComeByNameAndOnlyOwnActionsMakeSocialUsers(t *testing.T) {
	first, second, third, fourth := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	from, to := day("2032-03-01"), day("2032-03-02")
	clients := func(n int64) map[wire.ClientType]int64 {
		return everyValue[wire.ClientType](wire.ClientType("").EnumValues(), func(int) int64 { return n })
	}
	visibility := func(n int64) map[wire.SharingVisibility]int64 {
		return everyValue[wire.SharingVisibility](wire.SharingVisibility("").EnumValues(), func(int) int64 { return n })
	}
	var asked []stats.Period
	f := &figures{
		sources: []stats.UsageSource{
			source{feature: "SPORT_AUTO_SIGN", used: stats.FeatureUsage{Events: ptr[int64](3), Users: ids(first, second)}, own: true, asked: &asked},
			source{feature: "SCHEDULE", used: stats.FeatureUsage{Users: ids(first, fourth)}, own: false, asked: &asked},
			source{feature: "FRIENDS", used: stats.FeatureUsage{Events: ptr[int64](1), Users: ids(second, third)}, own: true, asked: &asked},
		},
		social: ports.SocialStats{UsersWithFriends: 7, Days: []ports.FriendshipStatsDay{
			{Day: from, Requests: 1, Accepts: 0}, {Day: to, Requests: 2, Accepts: 1},
		}},
		connections: ports.ConnectionStats{Days: []ports.ConnectionStatsDay{
			{Day: from, Created: clients(1), Revoked: clients(0)}, {Day: to, Created: clients(1), Revoked: clients(0)},
		}},
		userStats: ports.UserStats{Accounts: 40, Privacy: ports.PrivacyCounts{Schedule: visibility(1), Sport: visibility(2), Friends: visibility(3)}},
	}
	steps := []ports.PairingStep{ports.PairingStepCreated, ports.PairingStepOpened, ports.PairingStepApproved, ports.PairingStepClaimed, ports.PairingStepExpired}
	for c, client := range wire.ClientType("").EnumValues() {
		funnel := ports.PairingFunnel{Client: wire.ClientType(client), Steps: map[ports.PairingStep]int64{}}
		for i, step := range steps {
			funnel.Steps[step] = int64(i + c*10)
		}
		f.pairing = append(f.pairing, funnel)
	}
	var among map[uuid.UUID]struct{}
	f.accountsAmong = func(in map[uuid.UUID]struct{}) map[uuid.UUID]struct{} { among = in; return in }
	s, admin := newService(f, time.Date(2032, 3, 2, 9, 0, 0, 0, time.UTC))

	got, err := s.features(context.Background(), admin, &from, &to)
	if err != nil {
		t.Fatal(err)
	}
	if want := []wire.AdminFeatureUsage{
		{Feature: "FRIENDS", Events: ptr[int64](1), Users: 2},
		{Feature: "SCHEDULE", Users: 2},
		{Feature: "SPORT_AUTO_SIGN", Events: ptr[int64](3), Users: 2},
	}; !reflect.DeepEqual(got.Features, want) {
		t.Fatalf("features = %+v, want %+v", got.Features, want)
	}
	if !reflect.DeepEqual(among, ids(first, second, third, fourth)) {
		t.Fatalf("accounts asked among %v", among)
	}
	// The fourth user only has a schedule.
	if got.SocialUsers != 3 || got.Users != 40 || got.UsersWithFriends != 7 {
		t.Fatalf("socialUsers, users, usersWithFriends = %d, %d, %d", got.SocialUsers, got.Users, got.UsersWithFriends)
	}
	if want := []wire.AdminFeatureStatsDay{
		{Date: from, FriendRequests: 1, FriendAccepts: 0, ConnectionsCreated: clients(1), ConnectionsRevoked: clients(0)},
		{Date: to, FriendRequests: 2, FriendAccepts: 1, ConnectionsCreated: clients(1), ConnectionsRevoked: clients(0)},
	}; !reflect.DeepEqual(got.Days, want) {
		t.Fatalf("days = %+v", got.Days)
	}
	if want := (wire.AdminPrivacyStats{Schedule: visibility(1), Sport: visibility(2), Friends: visibility(3)}); !reflect.DeepEqual(got.Privacy, want) {
		t.Fatalf("privacy = %+v", got.Privacy)
	}
	if want := []wire.AdminPairingFunnel{
		{Client: "agent", Created: 0, Opened: 1, Approved: 2, Claimed: 3, Expired: 4},
		{Client: "mcp", Created: 10, Opened: 11, Approved: 12, Claimed: 13, Expired: 14},
		{Client: "web", Created: 20, Opened: 21, Approved: 22, Claimed: 23, Expired: 24},
		{Client: "app", Created: 30, Opened: 31, Approved: 32, Claimed: 33, Expired: 34},
	}; !reflect.DeepEqual(got.Pairing, want) {
		t.Fatalf("pairing = %+v", got.Pairing)
	}
	if len(asked) != 3 || asked[0].From() != from || asked[0].To() != to {
		t.Fatalf("sources asked for %v", asked)
	}
}

// AdminFeatureStatsServiceTest: ids that are no account, such as a deleted account's placeholder, use no feature;
// what the placeholder keeps still counts in the events.
func TestFeatureIDsThatAreNoAccountUseNoFeature(t *testing.T) {
	first, second, placeholder := uuid.New(), uuid.New(), uuid.New()
	from, to := day("2032-03-01"), day("2032-03-02")
	f := &figures{
		sources: []stats.UsageSource{
			source{feature: "LINKS", used: stats.FeatureUsage{Events: ptr[int64](2), Users: ids(first, placeholder)}, own: true},
			source{feature: "REPORTS", used: stats.FeatureUsage{Events: ptr[int64](1), Users: ids(placeholder)}, own: true},
			source{feature: "SCHEDULE", used: stats.FeatureUsage{Users: ids(second)}, own: false},
		},
		accountsAmong: func(map[uuid.UUID]struct{}) map[uuid.UUID]struct{} { return ids(first, second) },
	}
	s, admin := newService(f, time.Date(2032, 3, 2, 9, 0, 0, 0, time.UTC))
	got, err := s.features(context.Background(), admin, &from, &to)
	if err != nil {
		t.Fatal(err)
	}
	if want := []wire.AdminFeatureUsage{
		{Feature: "LINKS", Events: ptr[int64](2), Users: 1},
		{Feature: "REPORTS", Events: ptr[int64](1), Users: 0},
		{Feature: "SCHEDULE", Users: 1},
	}; !reflect.DeepEqual(got.Features, want) {
		t.Fatalf("features = %+v", got.Features)
	}
	if got.SocialUsers != 1 {
		t.Fatalf("socialUsers = %d, want 1", got.SocialUsers)
	}
}

// AdminFeatureStatsServiceTest: two sources of one feature are a wiring error.
func TestTwoSourcesOfOneFeatureAreAWiringError(t *testing.T) {
	err := ValidateUsage([]stats.UsageSource{source{feature: "LINKS"}, source{feature: "FRIENDS"}, source{feature: "LINKS"}})
	if err == nil || err.Error() != "Usage sources repeat the features [LINKS]" {
		t.Fatalf("error = %v", err)
	}
	if err := ValidateUsage([]stats.UsageSource{source{feature: "LINKS"}, source{feature: "LINK_VOTES"}}); err != nil {
		t.Fatal(err)
	}
	f := &figures{sources: []stats.UsageSource{source{feature: "LINKS"}, source{feature: "LINKS"}}}
	s, admin := newService(f, time.Date(2032, 3, 2, 9, 0, 0, 0, time.UTC))
	if _, err := s.features(context.Background(), admin, nil, nil); err == nil {
		t.Fatal("a repeated feature was answered")
	}
}

// AdminAudienceStatsServiceTest: growth is zero-filled, and the accounts active in 30 days are grouped by the users
// feature.
func TestAudienceZeroFillsGrowthAndGroupsTheActiveAccounts(t *testing.T) {
	active := ids(uuid.New(), uuid.New())
	from, to := day("2032-03-01"), day("2032-03-03")
	f := &figures{
		growth: ports.UserGrowth{Before: 40, Created: []stats.DayCount{{Day: day("2032-03-02"), Count: 3}}},
		people: ports.PeopleStats{
			Active:           ports.ActivePeople{Active1d: 1, Active7d: 2, Active30d: 5},
			History:          []ports.PeopleDay{{Day: day("2032-03-02"), Active: ports.ActivePeople{Active1d: 1, Active7d: 3, Active30d: 4}}},
			Retention:        []ports.RetentionCohort{{WeekStart: from, Size: 3}},
			ClassicRetention: []ports.ClassicCohort{{WeekStart: from, Size: 3}},
			ActiveIn30Days:   active,
		},
		groups: ports.AccountGroups{
			Faculties: []ports.FacultyAccounts{{ShortName: ptr("SF"), Name: ptr("Synthetic faculty"), Accounts: 30, Selected: 2}, {Accounts: 13}},
			Courses:   []ports.CourseAccounts{{Course: ptr(2), Accounts: 30, Selected: 2}, {Accounts: 13}},
		},
	}
	s, admin := newService(f, time.Date(2032, 3, 3, 9, 0, 0, 0, time.UTC))
	got, err := s.audience(context.Background(), admin, &from, &to)
	if err != nil {
		t.Fatal(err)
	}
	want := wire.AdminAudienceStats{
		From: from, To: to, UsersBefore: 40,
		Days:             []wire.AdminAudienceDay{{Date: from}, {Date: day("2032-03-02"), NewUsers: 3}, {Date: to}},
		ActivePeople:     wire.AdminActivePeople{Active1d: 1, Active7d: 2, Active30d: 5},
		PeopleHistory:    []wire.AdminPeopleDay{{Day: day("2032-03-02"), Active1d: 1, Active7d: 3, Active30d: 4}},
		Retention:        []wire.AdminRetentionCohort{{WeekStart: from, Size: 3, Retained: []int64{}}},
		RetentionClassic: []wire.AdminClassicCohort{{WeekStart: from, Size: 3, Active: []*int64{}}},
		Faculties:        []wire.AdminFacultyCount{{FacultyShortName: ptr("SF"), FacultyName: ptr("Synthetic faculty"), Users: 30, Active30d: 2}, {Users: 13}},
		Courses:          []wire.AdminCourseCount{{Course: ptr(2), Users: 30, Active30d: 2}, {Users: 13}},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("audience =\n%+v\nwant\n%+v", got, want)
	}
	if !reflect.DeepEqual(f.selected, active) {
		t.Fatalf("groups asked about %v, want the accounts active in 30 days", f.selected)
	}
}

// The moderation tab joins the three daily series by index; a provider short of a day is a bug (500).
func TestModerationNeedsEverySeriesForEveryDay(t *testing.T) {
	from, to := day("2032-03-01"), day("2032-03-02")
	f := &figures{fillDays: true, linkVotes: []stats.DayCount{{Day: from}}}
	s, admin := newService(f, time.Date(2032, 3, 2, 9, 0, 0, 0, time.UTC))
	if _, err := s.moderation(context.Background(), admin, &from, &to); !errors.Is(err, errSeries) {
		t.Fatalf("error = %v, want errSeries", err)
	}
}

// The dashboard's windows end now, its 30 days end today in Moscow, and every enum key is present.
func TestDashboardWindowsAndDays(t *testing.T) {
	// 22:00 UTC on March 14 is 01:00 on March 15 in Moscow.
	now := time.Date(2031, 3, 14, 22, 0, 0, 0, time.UTC)
	f := &figures{
		platforms:     []ports.LabelCount{{Label: "ANDROID", Total: 3}},
		linkStatuses:  []ports.LabelCount{{Label: "PENDING", Total: 2}},
		growth:        ports.UserGrowth{Created: []stats.DayCount{{Day: day("2031-02-14"), Count: 1}, {Day: day("2031-03-15"), Count: 2}}},
		lastLoginDays: []ports.LabelCount{{Label: "2031-03-14", Total: 4}},
		createdLinks:  []ports.LabelCount{{Label: "2031-03-15", Total: 5}},
	}
	s, admin := newService(f, now)
	got, err := s.dashboard(context.Background(), admin)
	if err != nil {
		t.Fatal(err)
	}
	if want := map[wire.AppPlatform]int64{"ANDROID": 3, "IOS": 0}; !reflect.DeepEqual(got.Totals.DevicesByPlatform, want) {
		t.Fatalf("devicesByPlatform = %v", got.Totals.DevicesByPlatform)
	}
	if want := map[wire.SubjectLinkStatus]int64{"PRIVATE": 0, "PENDING": 2, "PUBLISHED": 0, "REJECTED": 0, "HIDDEN": 0}; !reflect.DeepEqual(got.Totals.Links, want) {
		t.Fatalf("links = %v", got.Totals.Links)
	}
	if len(got.Days) != 30 || got.Days[0].Date != day("2031-02-14") || got.Days[29].Date != day("2031-03-15") {
		t.Fatalf("days = %+v", got.Days)
	}
	if got.Days[0].NewUsers != 1 || got.Days[29].NewUsers != 2 || got.Days[28].ActiveDevices != 4 || got.Days[29].CreatedLinks != 5 {
		t.Fatalf("days = %+v", got.Days)
	}
	if len(f.periods) != 1 || f.periods[0].From() != day("2031-02-14") || f.periods[0].To() != day("2031-03-15") {
		t.Fatalf("growth asked for %v", f.periods)
	}
	midnight := time.Date(2031, 2, 14, 0, 0, 0, 0, stats.Zone)
	wantSince := []time.Time{now.Add(-7 * 24 * time.Hour), now.Add(-7 * 24 * time.Hour), now.Add(-30 * 24 * time.Hour),
		now.Add(-7 * 24 * time.Hour), midnight, midnight}
	if len(f.since) != len(wantSince) {
		t.Fatalf("since = %v", f.since)
	}
	for i := range wantSince {
		if !f.since[i].Equal(wantSince[i]) {
			t.Fatalf("since[%d] = %v, want %v", i, f.since[i], wantSince[i])
		}
	}
	if !reflect.DeepEqual(f.zones, []string{"Europe/Moscow", "Europe/Moscow"}) {
		t.Fatalf("zones = %v", f.zones)
	}
}

// The sport tab writes java's weekday numbers and HH:mm times.
func TestSportWeekdaysAndTimes(t *testing.T) {
	f := &figures{sport: ports.SportStats{Slots: []ports.SportSlotStats{
		{Weekday: time.Sunday, TimeStart: mustTime("08:05:30")},
		{Weekday: time.Saturday, TimeStart: mustTime("23:59")},
	}}}
	s, admin := newService(f, time.Date(2032, 3, 2, 9, 0, 0, 0, time.UTC))
	got, err := s.sport(context.Background(), admin, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got.Slots[0].Weekday != 7 || got.Slots[0].TimeStart != "08:05" || got.Slots[1].Weekday != 6 || got.Slots[1].TimeStart != "23:59" {
		t.Fatalf("slots = %+v", got.Slots)
	}
	if got.Days == nil || got.Sections == nil {
		t.Fatalf("lists must not be null: %+v", got)
	}
}
