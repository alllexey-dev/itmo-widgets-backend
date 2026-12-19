package clients

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

var now = time.Date(2026, 9, 24, 9, 0, 0, 0, time.UTC)

var (
	appHeader  = client.ClientHeader{Kind: client.ClientKindAndroid, Version: "2.3.0", Build: ptr("20300"), Channel: ptr("play"), OS: ptr("36")}
	forkHeader = client.ClientHeader{Kind: client.ClientKindAndroid, Version: "2.3.0-mine", Build: ptr("1"), Channel: ptr("custom"),
		Source: ptr("someone/ITMO.Widgets"), Base: ptr("2.3.0")}
)

func insertUser(t *testing.T, d *db.DB, isu int) uuid.UUID {
	t.Helper()
	id := uuid.New()
	ctx := context.Background()
	if _, err := d.Q(ctx).Exec(ctx, `INSERT INTO users (id, isu, name, created_at) VALUES ($1, $2, 'Test User', $3)`, id, isu, now); err != nil {
		t.Fatal(err)
	}
	return id
}

type fixture struct {
	d     *db.DB
	s     *Service
	clock *testclock.Fake
	user  uuid.UUID
	other uuid.UUID
}

func setup(t *testing.T) *fixture {
	d := pgtest.New(t)
	c := testclock.At(now)
	return &fixture{d: d, s: NewService(d, c), clock: c, user: insertUser(t, d, 966001), other: insertUser(t, d, 966002)}
}

func (f *fixture) report(t *testing.T, user uuid.UUID, kind client.ClientKind, instance uuid.UUID, h client.ClientHeader) {
	t.Helper()
	if err := f.s.Report(context.Background(), user, kind, instance, h); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) single(t *testing.T) ports.ClientInstall {
	t.Helper()
	all, err := f.s.store.all(context.Background())
	if err != nil || len(all) != 1 {
		t.Fatalf("%+v %v", all, err)
	}
	return all[0]
}

func TestWrittenOncePerHourUnlessTheHeaderChanges(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	install := uuid.New()
	f.report(t, f.user, client.ClientKindAndroid, install, appHeader)
	f.clock.Advance(59 * time.Minute)
	f.report(t, f.user, client.ClientKindAndroid, install, appHeader)
	if row := f.single(t); !row.LastSeenAt.Equal(now) {
		t.Fatalf("%v", row.LastSeenAt)
	}

	updated := appHeader
	updated.Version, updated.Build = "2.3.1", ptr("20301")
	f.report(t, f.user, client.ClientKindAndroid, install, updated)
	row := f.single(t)
	if row.Version != "2.3.1" || *row.Build != "20301" || !row.FirstSeenAt.Equal(now) || !row.LastSeenAt.Equal(f.clock.Now()) || row.UserID != f.user {
		t.Fatalf("%+v", row)
	}

	f.clock.Advance(Refresh)
	f.report(t, f.user, client.ClientKindAndroid, install, updated)
	if row := f.single(t); !row.LastSeenAt.Equal(f.clock.Now()) {
		t.Fatalf("%v", row.LastSeenAt)
	}
	at, ok, err := f.s.LastSeen(ctx, f.user)
	if err != nil || !ok || !at.Equal(f.clock.Now()) {
		t.Fatal(at, ok, err)
	}
	if _, ok, err := f.s.LastSeen(ctx, f.other); ok || err != nil {
		t.Fatal(ok, err)
	}
	byUser, err := f.s.LastSeenByUser(ctx)
	if err != nil || len(byUser) != 1 || !byUser[f.user].Equal(f.clock.Now()) {
		t.Fatal(byUser, err)
	}
}

func TestAnotherUserCannotTakeOverAnInstance(t *testing.T) {
	f := setup(t)
	install := uuid.New()
	ios := appHeader
	ios.Kind = client.ClientKindIos
	f.report(t, f.user, client.ClientKindIos, install, ios)
	ios.Version = "9.9.9"
	f.report(t, f.other, client.ClientKindIos, install, ios)
	if row := f.single(t); row.UserID != f.user || row.Version != "2.3.0" {
		t.Fatalf("%+v", row)
	}
}

func TestSignOutFromElsewhereMarksOnlyTheOwnAppInstall(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	install, foreign, connection := uuid.New(), uuid.New(), uuid.New()
	ios := appHeader
	ios.Kind = client.ClientKindIos
	f.report(t, f.user, client.ClientKindIos, install, ios)
	f.report(t, f.other, client.ClientKindAndroid, foreign, appHeader)
	f.report(t, f.user, client.ClientKindWeb, connection, client.ClientHeader{Kind: client.ClientKindWeb, Version: "abc123", Channel: ptr("web")})
	f.clock.Advance(5 * time.Minute)
	marked := f.clock.Now()

	for _, id := range []uuid.UUID{install, foreign, connection} {
		if err := f.s.MarkPushSignedOut(ctx, f.user, id); err != nil {
			t.Fatal(err)
		}
	}
	signedOut := func() map[uuid.UUID]*time.Time {
		all, _ := f.s.store.all(ctx)
		out := map[uuid.UUID]*time.Time{}
		for _, c := range all {
			out[c.InstanceID] = c.PushSignedOutAt
		}
		return out
	}
	got := signedOut()
	if got[install] == nil || !got[install].Equal(marked) || got[foreign] != nil || got[connection] != nil {
		t.Fatalf("%v", got)
	}

	// A later header write of the same install keeps the mark: only a registration clears it.
	f.clock.Advance(Refresh)
	ios.Version = "2.3.1"
	f.report(t, f.user, client.ClientKindIos, install, ios)
	if got := signedOut()[install]; got == nil || !got.Equal(marked) {
		t.Fatal(got)
	}

	if err := f.s.ClearPushSignedOut(ctx, f.other, install); err != nil {
		t.Fatal(err)
	}
	if got := signedOut()[install]; got == nil {
		t.Fatal("another user cleared the mark")
	}
	if err := f.s.ClearPushSignedOut(ctx, f.user, install); err != nil {
		t.Fatal(err)
	}
	if got := signedOut()[install]; got != nil {
		t.Fatal(got)
	}
	if n, err := f.s.store.clearPushSignedOut(ctx, f.user, install); n != 0 || err != nil {
		t.Fatal("nothing left to clear", n, err)
	}

	installs, err := f.s.Installs(ctx, f.user)
	if err != nil || len(installs) != 1 || installs[0].InstanceID != install {
		t.Fatalf("%+v %v", installs, err)
	}
	all, err := f.s.InstancesOf(ctx, f.user)
	if err != nil || len(all) != 2 || all[0].InstanceID != install {
		t.Fatalf("%+v %v", all, err)
	}
}

func TestItmoSessionOfTheOwnAppInstall(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	install := uuid.New()
	f.report(t, f.user, client.ClientKindAndroid, install, appHeader)
	header := appHeader
	header.Install = &install

	web := client.ClientHeader{Kind: client.ClientKindWeb, Version: "1", Install: &install}
	for _, h := range []*client.ClientHeader{nil, &web, &appHeader} {
		if err := f.s.RecordItmoSession(ctx, f.user, h, "sid-ignored"); err != nil {
			t.Fatal(err)
		}
	}
	if err := f.s.RecordItmoSession(ctx, f.other, &header, "sid-foreign"); err != nil {
		t.Fatal(err)
	}
	if row := f.single(t); row.ItmoSid != nil {
		t.Fatal(*row.ItmoSid)
	}
	if err := f.s.RecordItmoSession(ctx, f.user, &header, "sid-1"); err != nil {
		t.Fatal(err)
	}
	for sid, want := range map[string]bool{"sid-1": true, "sid-foreign": false, "sid-ignored": false} {
		if got, err := f.s.HasInstallSession(ctx, sid); err != nil || got != want {
			t.Fatal("wrong session reservation", err)
		}
	}
	if row := f.single(t); row.ItmoSid == nil || *row.ItmoSid != "sid-1" {
		t.Fatal(row.ItmoSid)
	}
}

func TestNightlyTotalsAndRetention(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.report(t, f.user, client.ClientKindAndroid, uuid.New(), appHeader)
	f.report(t, f.other, client.ClientKindAndroid, uuid.New(), appHeader)
	f.report(t, f.user, client.ClientKindAndroid, uuid.New(), forkHeader)
	f.clock.Set(now.Add(-10 * 24 * time.Hour))
	f.report(t, f.user, client.ClientKindWeb, uuid.New(), client.ClientHeader{Kind: client.ClientKindWeb, Version: "abc123", Channel: ptr("web")})
	f.clock.Set(now.Add(-Retention - time.Second))
	f.report(t, f.other, client.ClientKindAgent, uuid.New(), client.ClientHeader{Kind: client.ClientKindAgent, Version: "1.0.0"})
	f.clock.Set(now.Add(time.Hour))

	if err := f.s.Nightly(ctx); err != nil {
		t.Fatal(err)
	}
	from, _ := jsonx.ParseLocalDate("2026-01-01")
	daily, err := f.s.Daily(ctx, from)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, d := range daily {
		got = append(got, fmt.Sprintf("%s %s %t %s %d %d %d", d.Day, d.Kind, d.Custom, d.Version, d.Active1d, d.Active7d, d.Active30d))
	}
	want := []string{
		"2026-09-23 ANDROID false 2.3.0 2 2 2",
		"2026-09-23 ANDROID true 2.3.0 1 1 1",
		"2026-09-23 WEB false abc123 0 0 1",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%q", got)
	}
	if all, _ := f.s.store.all(ctx); len(all) != 4 {
		t.Fatalf("%d instances", len(all))
	}
	// A second run the same night replaces the totals.
	if err := f.s.Nightly(ctx); err != nil {
		t.Fatal(err)
	}
	if daily, _ := f.s.Daily(ctx, from); len(daily) != 3 {
		t.Fatalf("%+v", daily)
	}
}

func TestAdminCounts(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.report(t, f.user, client.ClientKindAndroid, uuid.New(), appHeader)
	f.report(t, f.user, client.ClientKindAndroid, uuid.New(), forkHeader)
	f.report(t, f.other, client.ClientKindWeb, uuid.New(), client.ClientHeader{Kind: client.ClientKindWeb, Version: "abc", Browser: ptr("chrome/131")})
	f.clock.Set(now.Add(3 * 24 * time.Hour))
	f.report(t, f.other, client.ClientKindAgent, uuid.New(), client.ClientHeader{Kind: client.ClientKindAgent, Version: "1.0.0", OS: ptr("linux")})

	at := f.clock.Now()
	kinds, err := f.s.CountActiveByKind(ctx, at.Add(-24*time.Hour), at.Add(-7*24*time.Hour), at.Add(-30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	byKind := map[string]ports.ClientKindCount{}
	for _, k := range kinds {
		byKind[k.Kind] = k
	}
	if len(byKind) != 3 || byKind["ANDROID"] != (ports.ClientKindCount{Kind: "ANDROID", Active1d: 0, Active7d: 2, Active30d: 2}) ||
		byKind["AGENT"].Active1d != 1 {
		t.Fatalf("%+v", kinds)
	}
	groups, err := f.s.CountActiveByBuildGroup(ctx, at.Add(-7*24*time.Hour), at.Add(-30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, g := range groups {
		if g.Kind == "ANDROID" && g.Custom {
			found = g.Version == "2.3.0" && *g.Channel == "custom" && *g.Source == "someone/ITMO.Widgets" && g.Active30d == 1
		}
	}
	if len(groups) != 4 || !found {
		t.Fatalf("%+v", groups)
	}
	platforms, err := f.s.CountActiveByPlatform(ctx, at.Add(-30*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]int64{}
	for _, p := range platforms {
		name := "<nil>"
		if p.Name != nil {
			name = *p.Name
		}
		names[p.Kind+" "+name] = p.Active30d
	}
	want := map[string]int64{"WEB chrome/131": 1, "AGENT linux": 1, "ANDROID 36": 1, "ANDROID <nil>": 1}
	if !reflect.DeepEqual(names, want) {
		t.Fatalf("%v", names)
	}
}
