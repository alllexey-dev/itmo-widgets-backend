package push

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
)

var (
	beta = client.ClientVersion{Version: "2.3.0-beta.1", Build: 20291, Platform: client.AppPlatformAndroid, Distribution: "github"}
	ios  = client.ClientVersion{Version: "2.3.0", Build: 877, Platform: client.AppPlatformIOS, Distribution: "sideload"}
)

const refresh = time.Hour

type versionCall struct {
	op                  string
	user                uuid.UUID
	version             client.ClientVersion
	seenAt, staleBefore time.Time
}

// fakeVersions records the writes; record answers stored rows.
type fakeVersions struct {
	calls  []versionCall
	stored int64
}

func (f *fakeVersions) recordClientVersion(_ context.Context, userID uuid.UUID, v client.ClientVersion, seenAt, staleBefore time.Time) (int64, error) {
	f.calls = append(f.calls, versionCall{"record", userID, v, seenAt, staleBefore})
	return f.stored, nil
}

func (f *fakeVersions) insertIosWithoutPush(_ context.Context, _, userID uuid.UUID, v client.ClientVersion, seenAt time.Time) (int64, error) {
	f.calls = append(f.calls, versionCall{"insertIos", userID, v, seenAt, time.Time{}})
	return 1, nil
}

func newVersions() (*ClientVersions, *fakeVersions, *testclock.Fake) {
	store := &fakeVersions{}
	c := testclock.At(time.Date(2026, 10, 9, 9, 0, 0, 0, time.UTC))
	return newClientVersions(store, c, refresh), store, c
}

func report(t *testing.T, v *ClientVersions, user uuid.UUID, version client.ClientVersion) {
	t.Helper()
	if err := v.Report(context.Background(), user, version); err != nil {
		t.Fatal(err)
	}
}

func TestAnUnchangedBuildReachesTheDatabaseOncePerRefreshInterval(t *testing.T) {
	v, store, c := newVersions()
	user := uuid.New()
	start := c.Now()
	for range 3 {
		report(t, v, user, beta)
	}
	c.Set(start.Add(59 * time.Minute))
	report(t, v, user, beta)
	c.Set(start.Add(refresh))
	report(t, v, user, beta)
	want := []versionCall{
		{"record", user, beta, start, start.Add(-refresh)},
		{"record", user, beta, start.Add(refresh), start},
	}
	if !reflect.DeepEqual(store.calls, want) {
		t.Fatalf("%+v", store.calls)
	}
}

func TestAChangedBuildIsWrittenAtOnce(t *testing.T) {
	v, store, c := newVersions()
	user := uuid.New()
	store.stored = 1
	beta2 := beta
	beta2.Version, beta2.Build = "2.3.0-beta.2", 20292
	ios2 := beta2
	ios2.Platform, ios2.Distribution = client.AppPlatformIOS, "appstore"
	report(t, v, user, beta)
	report(t, v, user, beta2)
	report(t, v, user, ios2)
	now, stale := c.Now(), c.Now().Add(-refresh)
	want := []versionCall{{"record", user, beta, now, stale}, {"record", user, beta2, now, stale}, {"record", user, ios2, now, stale}}
	if !reflect.DeepEqual(store.calls, want) {
		t.Fatalf("%+v", store.calls)
	}
}

func TestAnIOSBuildNoDeviceTookCreatesTheIOSDeviceWithoutPush(t *testing.T) {
	v, store, c := newVersions()
	user := uuid.New()
	report(t, v, user, ios)
	want := []versionCall{{"record", user, ios, c.Now(), c.Now().Add(-refresh)}, {"insertIos", user, ios, c.Now(), time.Time{}}}
	if !reflect.DeepEqual(store.calls, want) {
		t.Fatalf("%+v", store.calls)
	}
}

func TestAnAndroidBuildNoDeviceTookCreatesNothing(t *testing.T) {
	v, store, c := newVersions()
	user := uuid.New()
	report(t, v, user, beta)
	if want := []versionCall{{"record", user, beta, c.Now(), c.Now().Add(-refresh)}}; !reflect.DeepEqual(store.calls, want) {
		t.Fatalf("%+v", store.calls)
	}
}

func TestUsersAreThrottledIndependently(t *testing.T) {
	v, store, _ := newVersions()
	user, other := uuid.New(), uuid.New()
	report(t, v, user, beta)
	report(t, v, other, beta)
	report(t, v, user, beta)
	if len(store.calls) != 2 || store.calls[0].user != user || store.calls[1].user != other {
		t.Fatalf("%+v", store.calls)
	}
}

// versionHookModule serves only the hook, with the reports recorded.
type versionHookModule struct {
	mu    sync.Mutex
	calls []versionCall
	fail  error
	log   *slog.Logger
}

func (h *versionHookModule) Name() string           { return Name }
func (h *versionHookModule) Routes(r *httpx.Router) {}
func (h *versionHookModule) Jobs() []sched.Job      { return nil }
func (h *versionHookModule) Hooks() []httpx.Hook {
	log := h.log
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return []httpx.Hook{versionHook(h.report, log)}
}

func (h *versionHookModule) report(_ context.Context, userID uuid.UUID, v client.ClientVersion) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, versionCall{op: "report", user: userID, version: v})
	return h.fail
}

func (h *versionHookModule) take() []versionCall {
	h.mu.Lock()
	defer h.mu.Unlock()
	calls := h.calls
	h.calls = nil
	return calls
}

const (
	versionHeader = "2.3.0-beta.1 (20291); android; github"
	privacyPath   = "/api/users/me/privacy"
)

func TestABearerRequestReportsItsBuild(t *testing.T) {
	h := &versionHookModule{}
	s := apitest.New(t, h)
	user := s.Enroll(100001)
	s.Do(t, http.MethodGet, privacyPath, nil, apitest.Bearer(100001), apitest.Header(client.HeaderXAppVersion, versionHeader))
	if got := h.take(); !reflect.DeepEqual(got, []versionCall{{op: "report", user: user, version: beta}}) {
		t.Fatalf("%+v", got)
	}
}

func TestAnonymousConnectionMalformedAndHeaderlessRequestsReportNothing(t *testing.T) {
	h := &versionHookModule{}
	s := apitest.New(t, h)
	s.Enroll(100001)
	s.Connections.Policy = func(*auth.Connection, string, string) auth.Decision { return auth.Allowed }
	s.Connections.Add("iwc_web", &auth.Connection{UserID: uuid.New(), ConnectionID: uuid.New(), Client: "web"})

	s.Do(t, http.MethodGet, privacyPath, nil, apitest.Header(client.HeaderXAppVersion, versionHeader))
	s.Do(t, http.MethodGet, privacyPath, nil, apitest.Authorization("Bearer iwc_web"), apitest.Header(client.HeaderXAppVersion, versionHeader))
	s.Do(t, http.MethodGet, privacyPath, nil, apitest.Bearer(100001), apitest.Header(client.HeaderXAppVersion, "2.3.0-beta.1; android; github"))
	s.Do(t, http.MethodGet, privacyPath, nil, apitest.Bearer(100001),
		apitest.Header(client.HeaderXAppVersion, versionHeader+strings.Repeat("x", client.MaxClientVersionHeaderLength+1-len(versionHeader))))
	s.Do(t, http.MethodGet, privacyPath, nil, apitest.Bearer(100001))
	if got := h.take(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestRegistrationIsLeftToTheDeviceServiceWhichKnowsTheDevice(t *testing.T) {
	h := &versionHookModule{}
	s := apitest.New(t, h)
	user := s.Enroll(100001)
	s.Do(t, http.MethodPost, registrationPath, `{}`, apitest.Bearer(100001), apitest.Header(client.HeaderXAppVersion, versionHeader))
	if got := h.take(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	s.Do(t, http.MethodDelete, "/api/device/current", `{}`, apitest.Bearer(100001), apitest.Header(client.HeaderXAppVersion, versionHeader))
	if got := h.take(); !reflect.DeepEqual(got, []versionCall{{op: "report", user: user, version: beta}}) {
		t.Fatalf("%+v", got)
	}
}

func TestAFailureToRecordNeverFailsTheRequestAndLogsNoUserData(t *testing.T) {
	var logs bytes.Buffer
	user := uuid.Nil
	h := &versionHookModule{log: slog.New(slog.NewTextHandler(&logs, nil))}
	s := apitest.New(t, h)
	s.Router.For("test").Handle("GET /api/test", func(w http.ResponseWriter, _ *http.Request) error { return httpx.OK(w, "ok") })
	user = s.Enroll(100001)
	h.fail = errors.New("synthetic-database-detail " + user.String())
	res := s.Do(t, http.MethodGet, "/api/test", nil, apitest.Bearer(100001), apitest.Header(client.HeaderXAppVersion, versionHeader))
	if res.Status != http.StatusOK || len(h.take()) != 1 {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	text := logs.String()
	if strings.Count(text, "\n") != 1 || strings.Contains(text, user.String()) || strings.Contains(text, "synthetic-database-detail") {
		t.Fatalf("%s", text)
	}
}
