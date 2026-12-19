package push

import (
	"cmp"
	"context"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// The client-version SQL: which device a request's build lands on, when it is not rewritten, and the iOS device a
// build without push gets.

var iosBeta = client.ClientVersion{Version: "2.3.0-beta.1", Build: 20291, Platform: client.AppPlatformIOS, Distribution: "appstore"}

func (f *fixture) record(t *testing.T, user uuid.UUID, v client.ClientVersion, at time.Time) int64 {
	t.Helper()
	n, err := f.s.store.recordClientVersion(context.Background(), user, v, at, at.Add(-refresh))
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *fixture) createIos(t *testing.T, user uuid.UUID) int64 {
	t.Helper()
	n, err := f.s.store.insertIosWithoutPush(context.Background(), uuid.New(), user, ios, now)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

func (f *fixture) byID(t *testing.T, id uuid.UUID) device {
	t.Helper()
	for _, d := range f.devices(t) {
		if d.ID == id {
			return d
		}
	}
	t.Fatalf("no device %s", id)
	return device{}
}

var unreported = []any{nil, nil, nil, nil, nil}

func TestTheOnlyDeviceOfAUserTakesTheBuild(t *testing.T) {
	f := setup(t)
	phone := f.seed(t, f.user, "synthetic-token-a")
	if n := f.record(t, f.user, beta, now); n != 1 {
		t.Fatal(n)
	}
	same(t, reported(f.byID(t, phone.ID)), []any{"2.3.0-beta.1", 20291, client.AppPlatformAndroid, "github", now})
}

func TestTwoDevicesThatCouldHaveSentTheBuildAreLeftAlone(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "synthetic-token-a")
	f.seed(t, f.user, "synthetic-token-b")
	if n := f.record(t, f.user, beta, now); n != 0 {
		t.Fatal(n)
	}
	for _, d := range f.devices(t) {
		same(t, reported(d), unreported)
	}
}

func TestAnIOSBuildNeverLandsOnADeviceThatHasNotReported(t *testing.T) {
	f := setup(t)
	android := f.seed(t, f.user, "synthetic-token-a")
	if n := f.record(t, f.user, iosBeta, now); n != 0 {
		t.Fatal(n)
	}
	same(t, reported(f.byID(t, android.ID)), unreported)
}

func TestEachPlatformsBuildFindsTheDeviceOfThatPlatform(t *testing.T) {
	f := setup(t)
	android := f.seed(t, f.user, "synthetic-token-a")
	iphone := f.seed(t, f.user, "synthetic-token-i", func(d *device) { d.reportClientVersion(iosBeta, now.Add(-48*time.Hour)) })
	ios2 := iosBeta
	ios2.Version, ios2.Build = "2.3.0-beta.2", 20292
	if f.record(t, f.user, beta, now) != 1 || f.record(t, f.user, ios2, now) != 1 {
		t.Fatal("not recorded")
	}
	same(t, reported(f.byID(t, android.ID)), []any{"2.3.0-beta.1", 20291, client.AppPlatformAndroid, "github", now})
	same(t, reported(f.byID(t, iphone.ID)), []any{"2.3.0-beta.2", 20292, client.AppPlatformIOS, "appstore", now})
}

func TestAnIOSBuildLandsOnADeviceRegisteredAsIOSThatHasNotReported(t *testing.T) {
	f := setup(t)
	iphone := f.seed(t, f.user, "synthetic-token-i", func(d *device) { d.Platform = client.AppPlatformIOS })
	if n := f.record(t, f.user, iosBeta, now); n != 1 {
		t.Fatal(n)
	}
	same(t, reported(f.byID(t, iphone.ID)), []any{"2.3.0-beta.1", 20291, client.AppPlatformIOS, "appstore", now})
}

func TestAnIOSBuildWithoutADeviceCreatesOneWithoutPushOnceAndLaterBuildsLandOnIt(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	android := f.seed(t, f.user, "synthetic-token-a")
	if f.createIos(t, f.user) != 1 || f.createIos(t, f.user) != 0 {
		t.Fatal("not created once")
	}
	iphone, err := f.s.store.withoutToken(ctx, f.user, client.AppPlatformIOS)
	if err != nil || iphone == nil {
		t.Fatal(iphone, err)
	}
	if iphone.FCMToken != nil || iphone.Provider != ports.PushProviderNone || iphone.AlertsAllowed || iphone.Name != "iOS, no push token" {
		t.Fatalf("%+v", iphone)
	}
	same(t, reported(*iphone), []any{"2.3.0", 877, client.AppPlatformIOS, "sideload", now})
	later := client.ClientVersion{Version: "2.3.1", Build: 900, Platform: client.AppPlatformIOS, Distribution: "sideload"}
	if n := f.record(t, f.user, later, now); n != 1 {
		t.Fatal(n)
	}
	same(t, reported(f.byID(t, iphone.ID)), []any{"2.3.1", 900, client.AppPlatformIOS, "sideload", now})
	same(t, reported(f.byID(t, android.ID)), unreported)
}

func TestNoDeviceWithoutPushIsCreatedNextToAnIOSDevice(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "synthetic-token-i", func(d *device) { d.Platform = client.AppPlatformIOS })
	if n := f.createIos(t, f.user); n != 0 {
		t.Fatal(n)
	}
	f.device(t)
}

func TestADeviceWithoutPushIsNeverADeliveryTarget(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.createIos(t, f.user)
	targets, err := f.s.store.deliverable(ctx, f.user)
	if err != nil || len(targets) != 0 {
		t.Fatal(targets, err)
	}
	if ok, err := f.s.HasDeliverableDevice(ctx, f.user); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestAnUnchangedBuildIsNotRewrittenUntilItIsStaleAChangedOneAtOnce(t *testing.T) {
	f := setup(t)
	phone := f.seed(t, f.user, "synthetic-token-a")
	earlier := now.Add(-30 * time.Minute)
	if f.record(t, f.user, beta, earlier) != 1 {
		t.Fatal("not recorded")
	}
	if n := f.record(t, f.user, beta, now); n != 0 {
		t.Fatal(n)
	}
	if at := f.byID(t, phone.ID).AppVersionSeenAt; !at.Equal(earlier) {
		t.Fatal(at)
	}
	play := beta
	play.Distribution = "play"
	if f.record(t, f.user, play, now) != 1 {
		t.Fatal("a changed build is not written")
	}
	same(t, reported(f.byID(t, phone.ID)), []any{"2.3.0-beta.1", 20291, client.AppPlatformAndroid, "play", now})
	later := now.Add(refresh)
	if f.record(t, f.user, play, later) != 1 {
		t.Fatal("a stale build is not rewritten")
	}
	if at := f.byID(t, phone.ID).AppVersionSeenAt; !at.Equal(later) {
		t.Fatal(at)
	}
}

func TestAnotherUsersDevicesAreNeverTouched(t *testing.T) {
	f := setup(t)
	f.seed(t, f.other, "synthetic-token-o")
	if n := f.record(t, f.user, beta, now); n != 0 {
		t.Fatal(n)
	}
	same(t, reported(f.device(t)), unreported)
}

func TestTheReportThrottleWritesThroughTheStore(t *testing.T) {
	f := setup(t)
	v := newClientVersions(f.s.store, f.clock, refresh)
	report(t, v, f.user, ios)
	report(t, v, f.user, ios)
	d := f.device(t)
	if d.Platform != client.AppPlatformIOS || d.FCMToken != nil {
		t.Fatalf("%+v", d)
	}
}

// The ports other features read.

func TestDevicesByInstallIsTheLatestDeviceOfEachInstall(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	a, b := uuid.New(), uuid.New()
	f.seed(t, f.user, "synthetic-a-old", func(d *device) { d.InstallID, d.Name = &a, "old" })
	f.seed(t, f.user, "synthetic-a-new", func(d *device) { d.InstallID, d.Name, d.LastLogin = &a, "new", now })
	f.seed(t, f.user, "synthetic-b", func(d *device) { d.InstallID, d.AlertsAllowed = &b, false })
	f.seed(t, f.user, "synthetic-legacy")
	f.seed(t, f.other, "synthetic-other", func(d *device) { d.InstallID = &b })
	got, err := f.s.DevicesByInstall(ctx, f.user)
	if err != nil {
		t.Fatal(err)
	}
	want := map[uuid.UUID]ports.InstallDevice{
		a: {DeviceName: "new", PushProvider: ports.PushProviderFCM, AlertsAllowed: true, LastLogin: now},
		b: {DeviceName: "Android", PushProvider: ports.PushProviderFCM, AlertsAllowed: false, LastLogin: now.Add(-24 * time.Hour)},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	if n, err := f.s.UnregisterInstall(ctx, f.user, a); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	if n := len(f.devices(t)); n != 3 {
		t.Fatalf("%d devices", n)
	}
}

func TestLastLoginIsTheLatestRegistrationOfAnyDevice(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, ok, err := f.s.LastLogin(ctx, f.user); ok || err != nil {
		t.Fatal(ok, err)
	}
	f.seed(t, f.user, "synthetic-a")
	f.seed(t, f.user, "synthetic-b", func(d *device) { d.LastLogin = now })
	f.seed(t, f.other, "synthetic-c")
	if at, ok, err := f.s.LastLogin(ctx, f.user); !ok || err != nil || !at.Equal(now) {
		t.Fatal(at, ok, err)
	}
	got, err := f.s.LastLoginByUser(ctx)
	if err != nil || !reflect.DeepEqual(got, map[uuid.UUID]time.Time{f.user: now, f.other: now.Add(-24 * time.Hour)}) {
		t.Fatal(got, err)
	}
}

func TestHasDeliverableDeviceSkipsAnIOSDeviceWithoutAlerts(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.seed(t, f.user, "synthetic-muted", func(d *device) { d.Platform, d.AlertsAllowed = client.AppPlatformIOS, false })
	if ok, err := f.s.HasDeliverableDevice(ctx, f.user); ok || err != nil {
		t.Fatal(ok, err)
	}
	f.seed(t, f.user, "synthetic-android", func(d *device) { d.AlertsAllowed = false })
	if ok, err := f.s.HasDeliverableDevice(ctx, f.user); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := f.s.HasAlertingIOSDevice(ctx, f.user); ok || err != nil {
		t.Fatal(ok, err)
	}
	f.seed(t, f.user, "synthetic-alerting", func(d *device) { d.Platform, d.AlertsAllowed = client.AppPlatformIOS, true })
	if ok, err := f.s.HasAlertingIOSDevice(ctx, f.user); !ok || err != nil {
		t.Fatal(ok, err)
	}
	if ok, err := f.s.HasAlertingIOSDevice(ctx, f.other); ok || err != nil {
		t.Fatal(ok, err)
	}
}

func TestAdminReadsTheDevicesTheirBuildsAndLogins(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.seed(t, f.user, "synthetic-old", func(d *device) { d.Name, d.LastLogin = "old", now.Add(-40*24*time.Hour) })
	f.seed(t, f.user, "synthetic-new", func(d *device) { d.Name, d.LastLogin = "new", now; d.reportClientVersion(beta, now) })
	f.seed(t, f.other, "synthetic-ios", func(d *device) {
		d.Platform, d.LastLogin = client.AppPlatformIOS, now.Add(-2*time.Hour)
		d.reportClientVersion(ios, now.Add(-time.Hour))
	})

	devices, err := f.s.AdminDevices(ctx, f.user)
	if err != nil || len(devices) != 2 || devices[0].Name != "new" || devices[1].Name != "old" {
		t.Fatalf("%+v %v", devices, err)
	}
	if d := devices[0]; *d.AppBuild != 20291 || *d.AppPlatform != client.AppPlatformAndroid || !d.AppVersionSeenAt.Equal(now) ||
		!d.LastLogin.Equal(now) || d.Platform != client.AppPlatformAndroid {
		t.Fatalf("%+v", d)
	}
	if d := devices[1]; d.AppVersion != nil || d.AppVersionSeenAt != nil || d.AppPlatform != nil {
		t.Fatalf("%+v", d)
	}

	platforms, err := f.s.CountByPlatform(ctx)
	slices.SortFunc(platforms, func(a, b ports.LabelCount) int { return cmp.Compare(a.Label, b.Label) })
	if err != nil || !reflect.DeepEqual(platforms, []ports.LabelCount{{Label: "ANDROID", Total: 2}, {Label: "IOS", Total: 1}}) {
		t.Fatal(platforms, err)
	}
	if n, err := f.s.CountByLastLoginSince(ctx, now.Add(-3*time.Hour)); n != 2 || err != nil {
		t.Fatal(n, err)
	}
	// 09:00 and 07:00 UTC are the same Moscow day; 40 days ago is before from.
	days, err := f.s.CountLastLoginPerDay(ctx, now.Add(-30*24*time.Hour), "Europe/Moscow")
	if err != nil || !reflect.DeepEqual(days, []ports.LabelCount{{Label: "2026-10-09", Total: 2}}) {
		t.Fatal(days, err)
	}
	builds, err := f.s.CountActiveByClientBuild(ctx, now.Add(-90*time.Minute))
	if err != nil || len(builds) != 2 {
		t.Fatal(builds, err)
	}
	for _, b := range builds {
		if b.Devices != 1 || b.Build == nil || (*b.Build != 20291 && *b.Build != 877) {
			t.Fatalf("%+v", b)
		}
	}
	builds, err = f.s.CountActiveByClientBuild(ctx, now.Add(-50*24*time.Hour))
	if err != nil || len(builds) != 3 {
		t.Fatal(builds, err)
	}
}

// The push figures over synthetic stats_daily rows in 2032, a year no other test counts in.
func TestPushStatsArePerDayAndPerTypeLeavingOutDaysWithoutACountAndUnknownOutcomes(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	day := func(s string) jsonx.LocalDate {
		d, err := jsonx.ParseLocalDate(s)
		if err != nil {
			t.Fatal(err)
		}
		return d
	}
	count := func(d, typ string, outcome ports.PushOutcome) metrics.DailyCounterKey {
		return metrics.DailyCounterKey{Day: day(d), Metric: Metric, Dim1: typ, Dim2: string(outcome)}
	}
	err := metrics.NewDailyCounterStore(f.d).Add(ctx, map[metrics.DailyCounterKey]int64{
		count("2032-02-29", "SPORT_LESSONS", ports.PushOutcomeSent):       100,
		count("2032-03-01", "SPORT_LESSONS", ports.PushOutcomeSent):       5,
		count("2032-03-01", "SPORT_LESSONS", ports.PushOutcomeTokenGone):  1,
		count("2032-03-01", "FRIEND_REQUEST", ports.PushOutcomeSent):      2,
		count("2032-03-01", "FRIEND_REQUEST", ports.PushOutcomeNoDevice):  3,
		count("2032-03-02", "FRIEND_REQUEST", ports.PushOutcomeFailed):    4,
		count("2032-03-02", "FRIEND_REQUEST", ports.PushOutcome("OTHER")): 50,
	})
	if err != nil {
		t.Fatal(err)
	}
	period, err := stats.NewPeriod(day("2032-03-01"), day("2032-03-02"))
	if err != nil {
		t.Fatal(err)
	}
	got, err := f.s.Stats(ctx, period)
	if err != nil {
		t.Fatal(err)
	}
	outcomes := func(sent, failed, gone, none int64) map[ports.PushOutcome]int64 {
		return map[ports.PushOutcome]int64{ports.PushOutcomeSent: sent, ports.PushOutcomeFailed: failed,
			ports.PushOutcomeTokenGone: gone, ports.PushOutcomeNoDevice: none}
	}
	want := ports.PushStats{
		Sent:      []stats.DayCount{{Day: day("2032-03-01"), Count: 7}},
		Failed:    []stats.DayCount{{Day: day("2032-03-02"), Count: 4}},
		TokenGone: []stats.DayCount{{Day: day("2032-03-01"), Count: 1}},
		Types: []ports.PushTypeStats{
			{Type: "FRIEND_REQUEST", Outcomes: outcomes(2, 4, 0, 3)},
			{Type: "SPORT_LESSONS", Outcomes: outcomes(5, 0, 1, 0)},
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}

	empty, err := stats.NewPeriod(day("2032-07-01"), day("2032-07-02"))
	if err != nil {
		t.Fatal(err)
	}
	got, err = f.s.Stats(ctx, empty)
	if err != nil || !reflect.DeepEqual(got, ports.PushStats{Sent: []stats.DayCount{}, Failed: []stats.DayCount{}, TokenGone: []stats.DayCount{},
		Types: []ports.PushTypeStats{}}) {
		t.Fatalf("%+v %v", got, err)
	}
}
