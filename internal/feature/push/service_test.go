package push

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"firebase.google.com/go/v4/messaging"
	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

var now = time.Date(2026, 10, 9, 9, 0, 0, 0, time.UTC)

// Compile-time checks: Service is every push port.
var (
	_ ports.PushSender      = (*Service)(nil)
	_ ports.Deliverability  = (*Service)(nil)
	_ ports.InstallDevices  = (*Service)(nil)
	_ ports.DeviceLastLogin = (*Service)(nil)
	_ ports.PushAdmin       = (*Service)(nil)
)

// dbUsers reads ISUs from the users table and records enrollments.
type dbUsers struct {
	d        *db.DB
	mu       sync.Mutex
	enrolled []uuid.UUID
	// isu replaces every ISU read when set.
	isu *int
}

func (u *dbUsers) FindISUByID(ctx context.Context, id uuid.UUID) (int, bool, error) {
	if u.isu != nil {
		return *u.isu, true, nil
	}
	var isu int
	err := u.d.Q(ctx).QueryRow(ctx, `SELECT isu FROM users WHERE id = $1`, id).Scan(&isu)
	if err != nil {
		return 0, false, nil
	}
	return isu, true, nil
}

func (u *dbUsers) ISUOf(ctx context.Context, id uuid.UUID) (int, error) {
	isu, ok, err := u.FindISUByID(ctx, id)
	if err == nil && !ok {
		err = apierr.NotFoundf("User not found")
	}
	return isu, err
}

func (u *dbUsers) Enroll(_ context.Context, userID uuid.UUID, consentVersion *int) error {
	u.mu.Lock()
	defer u.mu.Unlock()
	if consentVersion != nil {
		return errors.New("registration passes no consent version")
	}
	u.enrolled = append(u.enrolled, userID)
	return nil
}

type signOutCall struct{ user, install uuid.UUID }

type fakeSignOut struct{ calls []signOutCall }

func (f *fakeSignOut) ClearPushSignedOut(_ context.Context, userID, instanceID uuid.UUID) error {
	f.calls = append(f.calls, signOutCall{userID, instanceID})
	return nil
}

// fakeSender records the messages; fail answers by token.
type fakeSender struct {
	sent []*messaging.Message
	fail map[string]error
	// before runs before a send is answered.
	before func(m *messaging.Message)
}

func (f *fakeSender) Send(_ context.Context, m *messaging.Message) error {
	if f.before != nil {
		f.before(m)
	}
	f.sent = append(f.sent, m)
	return f.fail[m.Token]
}

type fixture struct {
	d        *db.DB
	s        *Service
	users    *dbUsers
	signOut  *fakeSignOut
	sender   *fakeSender
	counters *metrics.DailyCounters
	logs     *bytes.Buffer
	clock    *testclock.Fake
	user     uuid.UUID
	other    uuid.UUID
}

func insertUser(t *testing.T, d *db.DB, isu int) uuid.UUID {
	t.Helper()
	id := uuid.New()
	ctx := context.Background()
	if _, err := d.Q(ctx).Exec(ctx, `INSERT INTO users (id, isu, name, created_at) VALUES ($1, $2, 'Test User', $3)`, id, isu, now); err != nil {
		t.Fatal(err)
	}
	return id
}

func setup(t *testing.T) *fixture {
	d := pgtest.New(t)
	c := testclock.At(now)
	f := &fixture{d: d, users: &dbUsers{d: d}, signOut: &fakeSignOut{}, sender: &fakeSender{}, logs: &bytes.Buffer{}, clock: c}
	f.user, f.other = insertUser(t, d, 962001), insertUser(t, d, 962002)
	f.s = f.build(f.sender)
	return f
}

func (f *fixture) build(sender Sender) *Service {
	f.counters = metrics.NewDailyCounters(f.clock)
	return New(Deps{DB: f.d, Clock: f.clock, Counters: f.counters, Log: slog.New(slog.NewJSONHandler(f.logs, nil)),
		Users: f.users, SignOut: f.signOut, Sender: sender, VersionRefresh: refresh}).Service()
}

func (f *fixture) register(t *testing.T, req wire.RegisterDeviceRequest, version *client.ClientVersion, install *uuid.UUID) {
	t.Helper()
	if err := f.s.Register(context.Background(), f.user, req, version, install); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) devices(t *testing.T) []device {
	t.Helper()
	all, err := f.s.store.all(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return all
}

func (f *fixture) device(t *testing.T) device {
	t.Helper()
	all := f.devices(t)
	if len(all) != 1 {
		t.Fatalf("%d devices: %+v", len(all), all)
	}
	return all[0]
}

// seed stores a device of user registered a day ago.
func (f *fixture) seed(t *testing.T, user uuid.UUID, token string, mutate ...func(*device)) device {
	t.Helper()
	d := device{ID: uuid.New(), UserID: user, Name: "Android", LastLogin: now.Add(-24 * time.Hour), Platform: client.AppPlatformAndroid,
		AlertsAllowed: true}
	d.usePushToken(token)
	for _, m := range mutate {
		m(&d)
	}
	if err := f.s.store.insert(context.Background(), &d, d.LastLogin); err != nil {
		t.Fatal(err)
	}
	return d
}

func ptr[T any](v T) *T { return &v }

func request(token, name string) wire.RegisterDeviceRequest {
	return wire.RegisterDeviceRequest{FCMToken: token, DeviceName: name}
}

// registration is what a registration sets: platform, alerts, version name, device name, last login.
func registration(d device) []any {
	return []any{d.Platform, d.AlertsAllowed, d.AppVersion, d.Name, d.LastLogin}
}

func reported(d device) []any {
	return []any{d.AppVersion, d.AppBuild, d.AppPlatform, d.AppDistribution, d.AppVersionSeenAt}
}

func same(t *testing.T, got, want []any) {
	t.Helper()
	if fmt.Sprint(deref(got)) != fmt.Sprint(deref(want)) {
		t.Fatalf("got %v, want %v", deref(got), deref(want))
	}
}

// deref shows pointers by their values.
func deref(values []any) []any {
	out := make([]any, len(values))
	for i, v := range values {
		switch p := v.(type) {
		case *string:
			out[i] = nilOr(p)
		case *int:
			out[i] = nilOr(p)
		case *client.AppPlatform:
			out[i] = nilOr(p)
		case *time.Time:
			if p == nil {
				out[i] = nil
			} else {
				out[i] = p.UTC()
			}
		case time.Time:
			out[i] = p.UTC()
		default:
			out[i] = v
		}
	}
	return out
}

func nilOr[T any](p *T) any {
	if p == nil {
		return nil
	}
	return *p
}

func TestRegistrationStoresTheReportedBuildOnTheRegisteredDevice(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "current-token")
	f.register(t, request("current-token", "Pixel"), &beta, nil)
	same(t, reported(f.device(t)), []any{"2.3.0-beta.1", 20291, client.AppPlatformAndroid, "github", now})
}

func TestARegistrationThatNamesItsInstallClearsItsSignOutOneWithoutLeavesInstallsAlone(t *testing.T) {
	f := setup(t)
	install := uuid.New()
	f.register(t, request("legacy-token", "Pixel"), nil, nil)
	if len(f.signOut.calls) != 0 {
		t.Fatalf("%+v", f.signOut.calls)
	}
	f.register(t, request("new-token", "Pixel"), nil, &install)
	if !reflect.DeepEqual(f.signOut.calls, []signOutCall{{f.user, install}}) {
		t.Fatalf("%+v", f.signOut.calls)
	}
	d, _ := f.s.store.byToken(context.Background(), "new-token")
	if d == nil || d.InstallID == nil || *d.InstallID != install {
		t.Fatalf("%+v", d)
	}
}

func TestANewTokenOfTheSameInstallTakesItsRowOver(t *testing.T) {
	f := setup(t)
	install := uuid.New()
	f.register(t, request("old-token", "Pixel"), nil, &install)
	f.register(t, request("rotated-token", "Pixel"), nil, &install)
	d := f.device(t)
	if *d.FCMToken != "rotated-token" || *d.InstallID != install {
		t.Fatalf("%+v", d)
	}
}

func TestRegistrationWithoutAHeaderKeepsTheBuildTheDeviceReportedBefore(t *testing.T) {
	f := setup(t)
	play := client.ClientVersion{Version: "2.3.0", Build: 20300, Platform: client.AppPlatformAndroid, Distribution: "play"}
	f.seed(t, f.user, "current-token", func(d *device) { d.reportClientVersion(play, now) })
	f.register(t, request("current-token", "Pixel"), nil, nil)
	same(t, reported(f.device(t)), []any{"2.3.0", 20300, client.AppPlatformAndroid, "play", now})
}

func TestTheBodyReleasedCoreSendsRegistersAnAndroidDeviceWithAlertsAtTheInjectedTimeAndEnrolls(t *testing.T) {
	f := setup(t)
	f.register(t, contract.Request[wire.RegisterDeviceRequest](t, "requests/RegisterDeviceRequest.json"), nil, nil)
	d := f.device(t)
	same(t, registration(d), []any{client.AppPlatformAndroid, true, nil, "Pixel 8 (synthetic)", now})
	if d.Provider != ports.PushProviderFCM || *d.FCMToken != "synthetic-fcm-token" || d.UserID != f.user {
		t.Fatalf("%+v", d)
	}
	if !reflect.DeepEqual(f.users.enrolled, []uuid.UUID{f.user}) {
		t.Fatalf("%v", f.users.enrolled)
	}
}

func TestTheIOSBodyRegistersAnIOSDeviceWithoutAlerts(t *testing.T) {
	f := setup(t)
	f.register(t, contract.Request[wire.RegisterDeviceRequest](t, "requests/RegisterDeviceRequestIos.json"), nil, nil)
	same(t, registration(f.device(t)), []any{client.AppPlatformIOS, false, "2.3.0", "iPhone 15 (synthetic)", now})
}

func TestRegistrationTrimsTheTokenLikeUnregistration(t *testing.T) {
	f := setup(t)
	f.register(t, request("  new-token  ", "Pixel"), nil, nil)
	if d := f.device(t); *d.FCMToken != "new-token" {
		t.Fatalf("%q", *d.FCMToken)
	}
	f.register(t, request("new-token", "Pixel"), nil, nil)
	f.device(t)
}

func TestReRegisteringAKnownTokenAppliesTheRequestAndHealsAnIOSDeviceStoredAsAndroid(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "ios-token")
	f.register(t, wire.RegisterDeviceRequest{FCMToken: "ios-token", DeviceName: "iPhone", Platform: ptr(client.AppPlatformIOS),
		AlertsAllowed: ptr(false), AppVersion: ptr("2.3.0")}, nil, nil)
	same(t, registration(f.device(t)), []any{client.AppPlatformIOS, false, "2.3.0", "iPhone", now})

	f.register(t, request("ios-token", "iPhone"), nil, nil)
	// Absent fields fall back to their defaults; only the version name is kept.
	same(t, registration(f.device(t)), []any{client.AppPlatformAndroid, true, "2.3.0", "iPhone", now})
}

func TestAKnownTokenMovesToTheUserWhoRegistersIt(t *testing.T) {
	f := setup(t)
	f.seed(t, f.other, "shared-token")
	f.register(t, request("shared-token", "Pixel"), nil, nil)
	if d := f.device(t); d.UserID != f.user {
		t.Fatalf("%+v", d)
	}
}

func TestANewTokenTakesOverTheUsersDeviceOfThatPlatformCreatedWithoutPush(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	if _, err := f.s.store.insertIosWithoutPush(ctx, uuid.New(), f.user, ios, now.Add(-time.Minute)); err != nil {
		t.Fatal(err)
	}
	f.register(t, wire.RegisterDeviceRequest{FCMToken: " apns-token ", DeviceName: "Apple iPhone", Platform: ptr(client.AppPlatformIOS),
		AlertsAllowed: ptr(true), AppVersion: ptr("2.3.0")}, nil, nil)
	d := f.device(t)
	if *d.FCMToken != "apns-token" || d.Provider != ports.PushProviderFCM || *d.AppBuild != 877 {
		t.Fatalf("%+v", d)
	}
	same(t, registration(d), []any{client.AppPlatformIOS, true, "2.3.0", "Apple iPhone", now})
}

func TestTheHeaderBuildWinsOverTheBodyVersionAndAnOversizedOrBlankBodyVersionIsIgnored(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "current-token")
	req := request("current-token", "Pixel")
	req.AppVersion = ptr(strings.Repeat("1", 33))
	f.register(t, req, nil, nil)
	if d := f.device(t); d.AppVersion != nil {
		t.Fatalf("%q", *d.AppVersion)
	}
	req.AppVersion = ptr("   ")
	f.register(t, req, nil, nil)
	if d := f.device(t); d.AppVersion != nil {
		t.Fatalf("%q", *d.AppVersion)
	}
	header := client.ClientVersion{Version: "2.3.1", Build: 20310, Platform: client.AppPlatformAndroid, Distribution: "play"}
	req.AppVersion = ptr("2.3.0")
	f.register(t, req, &header, nil)
	if d := f.device(t); *d.AppVersion != "2.3.1" {
		t.Fatalf("%q", *d.AppVersion)
	}
}

func TestRegistrationOfAnUnknownUserIsNotFoundAndWritesNothing(t *testing.T) {
	f := setup(t)
	err := f.s.Register(context.Background(), uuid.New(), request("token", "Pixel"), nil, nil)
	if apierr.From(err).Code != apierr.NotFound || len(f.devices(t)) != 0 || len(f.users.enrolled) != 0 {
		t.Fatalf("%v %v", err, f.users.enrolled)
	}
}

func TestUnregistrationRemovesOnlyTheCallersDeviceAndTellsNothing(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	f.seed(t, f.user, "current-token")
	f.seed(t, f.other, "foreign-token")
	for _, token := range []string{"foreign-token", "missing-token", "   ", ""} {
		if err := f.s.Unregister(ctx, f.user, token); err != nil {
			t.Fatal(err)
		}
	}
	if n := len(f.devices(t)); n != 2 {
		t.Fatalf("%d devices", n)
	}
	if err := f.s.Unregister(ctx, f.user, "  current-token  "); err != nil {
		t.Fatal(err)
	}
	if d := f.device(t); *d.FCMToken != "foreign-token" {
		t.Fatalf("%+v", d)
	}
}

var syntheticPayload = wire.FcmTypedWrapper[any]{Type: "synthetic-kind", Payload: "synthetic-private-payload"}

func (f *fixture) send(t *testing.T, alert wire.PushAlert, extra map[string]string) {
	t.Helper()
	err := f.s.send(context.Background(), f.user, syntheticPayload, now.Add(time.Hour), alert, extra)
	if err != nil {
		t.Fatal(err)
	}
}

func outcomeKey(outcome ports.PushOutcome) metrics.DailyCounterKey {
	return metrics.DailyCounterKey{Day: jsonx.LocalDate{Year: 2026, Month: 10, Day: 9}, Metric: Metric, Dim1: "synthetic-kind",
		Dim2: string(outcome)}
}

// logLines are the JSON log records.
func (f *fixture) logLines(t *testing.T) []map[string]any {
	t.Helper()
	var out []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(f.logs.String()), "\n") {
		if line == "" {
			continue
		}
		var rec map[string]any
		if err := json.Unmarshal([]byte(line), &rec); err != nil {
			t.Fatal(err)
		}
		out = append(out, rec)
	}
	return out
}

// assertSafeLogs: no secret is in a log line, but in the error an operator needs, which every failure carries.
func (f *fixture) assertSafeLogs(t *testing.T, secrets ...string) {
	t.Helper()
	secrets = append(secrets, "synthetic-provider-message")
	for _, rec := range f.logLines(t) {
		visible := maps.Clone(rec)
		delete(visible, "error")
		text := fmt.Sprint(visible)
		for _, s := range secrets {
			if strings.Contains(text, s) {
				t.Fatalf("a synthetic secret escaped into the log: %s", text)
			}
		}
		if strings.HasPrefix(rec["msg"].(string), "Failed to") && rec["error"] == nil {
			t.Fatalf("operators need the provider cause: %v", rec)
		}
	}
}

func unregistered() error {
	return fmt.Errorf("%w: %w", ErrUnregistered, errors.New("synthetic-provider-message"))
}

func TestUnregisteredRemovesOnlyTheFailedRegistrationAndKeepsDeliveringToOtherDevices(t *testing.T) {
	f := setup(t)
	failed := f.seed(t, f.user, "synthetic-unregistered-token")
	f.seed(t, f.user, "synthetic-valid-token", func(d *device) { d.LastLogin = now })
	f.sender.fail = map[string]error{"synthetic-unregistered-token": unregistered()}
	f.send(t, testAlert, nil)

	if len(f.sender.sent) != 2 {
		t.Fatalf("%d sent", len(f.sender.sent))
	}
	if d := f.device(t); *d.FCMToken != "synthetic-valid-token" || d.ID == failed.ID {
		t.Fatalf("%+v", d)
	}
	f.assertSafeLogs(t, "synthetic-unregistered-token", "synthetic-valid-token", "synthetic-private-payload")
	if got := f.counters.Drain(); !reflect.DeepEqual(got, map[metrics.DailyCounterKey]int64{
		outcomeKey(ports.PushOutcomeTokenGone): 1, outcomeKey(ports.PushOutcomeSent): 1}) {
		t.Fatalf("%v", got)
	}
}

func TestATokenTakenOverMeanwhileIsNotRemoved(t *testing.T) {
	f := setup(t)
	d := f.seed(t, f.user, "synthetic-old-token")
	f.sender.fail = map[string]error{"synthetic-old-token": unregistered()}
	f.sender.before = func(*messaging.Message) {
		d.usePushToken("synthetic-new-token")
		if err := f.s.store.update(context.Background(), &d); err != nil {
			t.Error(err)
		}
	}
	f.send(t, testAlert, nil)
	if got := f.device(t); *got.FCMToken != "synthetic-new-token" {
		t.Fatalf("%+v", got)
	}
}

func TestEveryOtherErrorRetainsTheRegistrationAndIsCountedFailed(t *testing.T) {
	f := setup(t)
	d := f.seed(t, f.user, "synthetic-private-token")
	failures := []error{
		errors.New("not found: synthetic-provider-message synthetic-private-token synthetic-private-payload"),
		fmt.Errorf("wrapped: %w", errors.New("synthetic-provider-message")),
		context.DeadlineExceeded,
	}
	for _, failure := range failures {
		f.sender.fail = map[string]error{"synthetic-private-token": failure}
		f.send(t, testAlert, nil)
	}
	f.device(t)
	f.assertSafeLogs(t, "synthetic-private-token", "synthetic-private-payload")
	failed := 0
	for _, rec := range f.logLines(t) {
		if rec["msg"] == "Failed to send notification to device" {
			failed++
			if rec["device"] != d.ID.String() {
				t.Fatalf("%v", rec)
			}
		}
	}
	if failed != len(failures) {
		t.Fatalf("%d failures logged", failed)
	}
	if got := f.counters.Drain(); !reflect.DeepEqual(got, map[metrics.DailyCounterKey]int64{outcomeKey(ports.PushOutcomeFailed): 3}) {
		t.Fatalf("%v", got)
	}
}

func TestSuccessfulDeliveryRemovesNothingAndCountsSent(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "synthetic-private-token")
	f.send(t, testAlert, nil)
	if len(f.sender.sent) != 1 || f.sender.sent[0].Token != "synthetic-private-token" {
		t.Fatalf("%+v", f.sender.sent)
	}
	f.device(t)
	f.assertSafeLogs(t, "synthetic-private-token", "synthetic-private-payload")
	if got := f.counters.Drain(); !reflect.DeepEqual(got, map[metrics.DailyCounterKey]int64{outcomeKey(ports.PushOutcomeSent): 1}) {
		t.Fatalf("%v", got)
	}
}

func TestIOSDevicesGetTheAlertAndAndroidDevicesTheDataMessage(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "synthetic-android-token")
	f.seed(t, f.user, "synthetic-ios-token", func(d *device) { d.Platform = client.AppPlatformIOS })
	f.seed(t, f.user, "synthetic-muted-ios-token", func(d *device) { d.Platform, d.AlertsAllowed = client.AppPlatformIOS, false })
	f.seed(t, f.user, "synthetic-muted-android-token", func(d *device) { d.AlertsAllowed = false })
	if _, err := f.s.store.insertIosWithoutPush(context.Background(), uuid.New(), f.other, ios, now); err != nil {
		t.Fatal(err)
	}
	f.send(t, testAlert, nil)
	byToken := map[string]*messaging.Message{}
	for _, m := range f.sender.sent {
		byToken[m.Token] = m
	}
	if len(byToken) != 3 {
		t.Fatalf("%v", byToken)
	}
	for _, token := range []string{"synthetic-android-token", "synthetic-muted-android-token"} {
		if m := byToken[token]; m.Android == nil || m.APNS != nil {
			t.Fatalf("%s: %+v", token, m)
		}
	}
	if m := byToken["synthetic-ios-token"]; m.APNS == nil || m.Android != nil || m.APNS.Headers["apns-collapse-id"] != "sport-1" {
		t.Fatalf("%+v", m)
	}
}

func TestNoRegisteredDevicesSendNothingAndCountNoDevice(t *testing.T) {
	f := setup(t)
	f.seed(t, f.other, "synthetic-foreign-token")
	f.send(t, testAlert, nil)
	if len(f.sender.sent) != 0 {
		t.Fatalf("%+v", f.sender.sent)
	}
	f.assertSafeLogs(t, "synthetic-private-payload")
	if got := f.counters.Drain(); !reflect.DeepEqual(got, map[metrics.DailyCounterKey]int64{outcomeKey(ports.PushOutcomeNoDevice): 1}) {
		t.Fatalf("%v", got)
	}
}

func TestWithoutFirebaseMessagesAreOnlyLoggedAndCountedSent(t *testing.T) {
	f := setup(t)
	f.s = f.build(nil)
	f.seed(t, f.user, "synthetic-private-token")
	f.send(t, testAlert, nil)
	if !strings.Contains(f.logs.String(), "Firebase is not configured; push message not sent") {
		t.Fatal(f.logs.String())
	}
	if got := f.counters.Drain(); !reflect.DeepEqual(got, map[metrics.DailyCounterKey]int64{outcomeKey(ports.PushOutcomeSent): 1}) {
		t.Fatalf("%v", got)
	}
}

func TestAMissingRecipientNeverProducesAnUnscopedMessage(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "synthetic-fcm-token")
	for _, isu := range []int{0, -1} {
		f.users.isu = &isu
		f.send(t, testAlert, nil)
	}
	if len(f.sender.sent) != 0 {
		t.Fatalf("%+v", f.sender.sent)
	}
	if got := f.counters.Drain(); !reflect.DeepEqual(got, map[metrics.DailyCounterKey]int64{outcomeKey(ports.PushOutcomeFailed): 2}) {
		t.Fatalf("%v", got)
	}
}

func TestABadExtraKeyFailsTheDeviceNotTheCall(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "synthetic-fcm-token")
	f.send(t, testAlert, map[string]string{"recipient_isu": "1"})
	if len(f.sender.sent) != 0 {
		t.Fatalf("%+v", f.sender.sent)
	}
	if got := f.counters.Drain(); !reflect.DeepEqual(got, map[metrics.DailyCounterKey]int64{outcomeKey(ports.PushOutcomeFailed): 1}) {
		t.Fatalf("%v", got)
	}
}

// TestTheFriendshipPushIsTheFCMFixture: the data map of a sent push, its `data` string parsed, is
// fcm/FRIENDSHIP_EVENT_PAYLOAD.json, nulls left out.
func TestTheFriendshipPushIsTheFCMFixture(t *testing.T) {
	f := setup(t)
	recipient := insertUser(t, f.d, 100001)
	f.seed(t, recipient, "synthetic-fcm-token")
	payload := contract.RoundTripFCM[wire.FriendshipEventPayload](t, "fcm/FRIENDSHIP_EVENT_PAYLOAD.json")
	if err := f.s.SendData(context.Background(), recipient, payload, now.Add(time.Hour), testAlert, nil); err != nil {
		t.Fatal(err)
	}
	if len(f.sender.sent) != 1 {
		t.Fatalf("%d sent", len(f.sender.sent))
	}
	data := f.sender.sent[0].Data
	got, err := json.Marshal(map[string]any{"data": json.RawMessage(data["data"]), "recipient_isu": data["recipient_isu"]})
	if err != nil {
		t.Fatal(err)
	}
	if err := contract.Equal(contract.Read(t, "fcm/FRIENDSHIP_EVENT_PAYLOAD.json"), got); err != nil {
		t.Fatal(err)
	}
}

func TestSendTypedPutsTheTypeNextToAForeignPayload(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "synthetic-fcm-token")
	payload := struct {
		Name *string `json:"name"`
		N    int     `json:"n"`
	}{N: 3}
	if err := f.s.SendTyped(context.Background(), f.user, "SYNTHETIC_TYPE", payload, now.Add(time.Hour), testAlert); err != nil {
		t.Fatal(err)
	}
	if got := f.sender.sent[0].Data["data"]; got != `{"type":"SYNTHETIC_TYPE","payload":{"n":3}}` {
		t.Fatalf("%s", got)
	}
}

func TestASendNeverJoinsTheCallersTransaction(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "synthetic-unregistered-token")
	f.sender.fail = map[string]error{"synthetic-unregistered-token": unregistered()}
	err := f.d.InTx(context.Background(), func(ctx context.Context) error {
		if err := f.s.send(ctx, f.user, syntheticPayload, now.Add(time.Hour), testAlert, nil); err != nil {
			return err
		}
		return errors.New("the caller rolls back")
	})
	if err == nil {
		t.Fatal("no rollback")
	}
	if n := len(f.devices(t)); n != 0 {
		t.Fatalf("the removal was rolled back with the caller: %d devices", n)
	}
}
