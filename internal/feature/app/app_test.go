package app

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// memoryRows is app_settings in memory.
type memoryRows struct {
	mu   sync.Mutex
	rows map[string]ports.AppSetting
}

func (m *memoryRows) findAll(_ context.Context, keys []string) ([]ports.AppSetting, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []ports.AppSetting
	for _, k := range keys {
		if r, ok := m.rows[k]; ok {
			out = append(out, r)
		}
	}
	return out, nil
}

func (m *memoryRows) storeAll(_ context.Context, settings []ports.AppSetting) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range settings {
		m.rows[r.Key] = r
	}
	return nil
}

func (m *memoryRows) put(key, value string) {
	_ = m.storeAll(context.Background(), []ports.AppSetting{{Key: key, Value: value, UpdatedAt: time.Date(2026, 9, 24, 9, 0, 0, 0, time.UTC)}})
}

// testConfig is the environment of AppControllerSecurityTest.
var testConfig = config.App{
	Android: config.AppPlatformVersion{Version: "2.3", MinVersion: "2.1", Note: "Обновление <без HTML> & без Markdown"},
	IOS:     config.AppPlatformVersion{Version: "2.4", MinVersion: "2.3", Note: ""},
}

func newTestModule(fallback config.App) (*Module, *memoryRows) {
	rows := &memoryRows{rows: map[string]ports.AppSetting{}}
	return &Module{versions: &Versions{rows: rows, fallback: fallback}}, rows
}

func TestLegacyVersionIsAString(t *testing.T) {
	m, _ := newTestModule(testConfig)
	s := apitest.New(t, m)
	res := s.Do(t, http.MethodGet, "/api/app/version", nil)
	if res.Status != http.StatusOK || string(res.Body) != `{"success":true,"data":"2.3","error":null}` {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}

func TestVersionInfoKeepsThePlainTextNote(t *testing.T) {
	m, _ := newTestModule(testConfig)
	s := apitest.New(t, m)
	res := s.Do(t, http.MethodGet, "/api/app/version-info", nil)
	want := `{"success":true,"data":{"minVersion":"2.1","latestVersion":"2.3","note":"Обновление <без HTML> & без Markdown"},"error":null}`
	if res.Status != http.StatusOK || string(res.Body) != want {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}

func TestStoredSettingsReplaceTheEnvironmentKeyByKey(t *testing.T) {
	m, rows := newTestModule(testConfig)
	rows.put(AndroidKeys.Latest, "2.4")
	rows.put(AndroidKeys.Note, "Новая версия")
	s := apitest.New(t, m)
	if res := s.Do(t, http.MethodGet, "/api/app/version", nil); string(res.Body) != `{"success":true,"data":"2.4","error":null}` {
		t.Fatalf("%s", res.Body)
	}
	res := s.Do(t, http.MethodGet, "/api/app/version-info", nil)
	if err := contract.Equal([]byte(`{"success":true,"data":{"minVersion":"2.1","latestVersion":"2.4","note":"Новая версия"},"error":null}`), res.Body); err != nil {
		t.Fatal(err)
	}
}

func TestAndroidIsTheDefaultPlatform(t *testing.T) {
	m, _ := newTestModule(testConfig)
	s := apitest.New(t, m)
	for _, query := range []string{"", "?platform=ANDROID", "?platform="} {
		res := s.Do(t, http.MethodGet, "/api/app/version-info"+query, nil)
		var v wire.AppVersionInfo
		res.Data(t, &v)
		if res.Status != http.StatusOK || v.LatestVersion != "2.3" || v.MinVersion != "2.1" || v.Note != testConfig.Android.Note {
			t.Errorf("%q: %d %s", query, res.Status, res.Body)
		}
	}
}

func TestIOSReadsItsOwnKeys(t *testing.T) {
	m, rows := newTestModule(testConfig)
	s := apitest.New(t, m)
	res := s.Do(t, http.MethodGet, "/api/app/version-info?platform=IOS", nil)
	if err := contract.Equal([]byte(`{"success":true,"data":{"minVersion":"2.3","latestVersion":"2.4","note":""},"error":null}`), res.Body); err != nil {
		t.Fatal(err)
	}
	rows.put(IOSKeys.Minimum, "2.4")
	res = s.Do(t, http.MethodGet, "/api/app/version-info?platform=IOS", nil)
	if err := contract.Equal([]byte(`{"success":true,"data":{"minVersion":"2.4","latestVersion":"2.4","note":""},"error":null}`), res.Body); err != nil {
		t.Fatal(err)
	}
	res = s.Do(t, http.MethodGet, "/api/app/version-info", nil)
	var v wire.AppVersionInfo
	res.Data(t, &v)
	if v.MinVersion != "2.1" {
		t.Errorf("android minimum %s", v.MinVersion)
	}
	if res := s.Do(t, http.MethodGet, "/api/app/version", nil); string(res.Body) != `{"success":true,"data":"2.3","error":null}` {
		t.Errorf("%s", res.Body)
	}
}

// Web detects per-platform support by this 400; Backends before 1.8.0 answer 200.
func TestUnknownPlatformIsInvalidRequest(t *testing.T) {
	m, _ := newTestModule(testConfig)
	s := apitest.New(t, m)
	for _, platform := range []string{"WINDOWS", "ios", "Android"} {
		res := s.Do(t, http.MethodGet, "/api/app/version-info?platform="+platform, nil)
		if res.Status != http.StatusBadRequest || res.ErrorCode(t) != "invalid_request" {
			t.Errorf("%s: %d %s", platform, res.Status, res.Body)
		}
	}
}

// The security table of AppControllerSecurityTest and the platform rules for /api/app/**: anonymous, any credential,
// even an invalid one, is served; a not-enrolled bearer is anonymous here.
func TestSecurity(t *testing.T) {
	m, _ := newTestModule(testConfig)
	s := apitest.New(t, m)
	s.Enroll(100001)
	s.Connections.Add("iwc_web", &auth.Connection{UserID: uuid.New(), Client: "web", Scopes: []string{"user"}})
	cases := []struct {
		name   string
		method string
		path   string
		with   []apitest.With
		status int
		code   string
	}{
		{"anonymous version", http.MethodGet, "/api/app/version", nil, 200, ""},
		{"anonymous version info", http.MethodGet, "/api/app/version-info", nil, 200, ""},
		{"enrolled bearer", http.MethodGet, "/api/app/version-info", []apitest.With{apitest.Bearer(100001)}, 200, ""},
		{"not enrolled bearer is anonymous here", http.MethodGet, "/api/app/version", []apitest.With{apitest.Bearer(100002)}, 200, ""},
		{"broken bearer is anonymous here", http.MethodGet, "/api/app/version", []apitest.With{apitest.Authorization("Bearer broken")}, 200, ""},
		{"web connection", http.MethodGet, "/api/app/version-info", []apitest.With{apitest.Authorization("Bearer iwc_web")}, 200, ""},
		{"an unknown app route is 404 anonymously", http.MethodGet, "/api/app/nope", nil, 404, "not_found"},
		{"another method is 405", http.MethodPost, "/api/app/version-info", nil, 405, "invalid_request"},
		{"the app routes open nothing else", http.MethodGet, "/api/users/me/privacy", nil, 401, "unauthorized"},
	}
	for _, c := range cases {
		res := s.Do(t, c.method, c.path, nil, c.with...)
		if res.Status != c.status || res.ErrorCode(t) != c.code {
			t.Errorf("%s: %d %s", c.name, res.Status, res.Body)
		}
	}
}

type clockFunc func() time.Time

func (f clockFunc) Now() time.Time { return f() }

func TestStatsCountOncePerTTL(t *testing.T) {
	now := time.Date(2026, 12, 30, 12, 0, 0, 0, time.UTC)
	counts, users := 0, int64(1173)
	var failure error
	audience := &Audience{clock: clockFunc(func() time.Time { return now }), count: func(context.Context) (int64, error) {
		counts++
		return users, failure
	}}
	s := apitest.New(t, &Module{audience: audience})
	get := func() wire.AppStats {
		t.Helper()
		res := s.Do(t, http.MethodGet, "/api/app/stats", nil)
		if res.Status != http.StatusOK {
			t.Fatalf("%d %s", res.Status, res.Body)
		}
		var v wire.AppStats
		res.Data(t, &v)
		return v
	}
	if got := get(); got.Users != 1173 {
		t.Fatalf("%+v", got)
	}
	users = 1200
	if got := get(); got.Users != 1173 || counts != 1 {
		t.Fatalf("within the TTL: %+v, %d counts", got, counts)
	}
	now = now.Add(audienceTTL)
	if got := get(); got.Users != 1200 || counts != 2 {
		t.Fatalf("after the TTL: %+v, %d counts", got, counts)
	}

	now, failure = now.Add(audienceTTL), errors.New("synthetic")
	if res := s.Do(t, http.MethodGet, "/api/app/stats", nil); res.Status != http.StatusInternalServerError {
		t.Fatalf("a failed count: %d %s", res.Status, res.Body)
	}
	failure = nil
	if got := get(); got.Users != 1200 || counts != 4 {
		t.Fatalf("after a failure: %+v, %d counts", got, counts)
	}
}

// The golden fixtures of http/app with the sample values of ContractSamples (HttpContractTest).
func TestGolden(t *testing.T) {
	m, _ := newTestModule(config.App{
		Android: config.AppPlatformVersion{Version: "2.2", MinVersion: "2.1", Note: "Синтетическая заметка о версии"},
		IOS:     config.AppPlatformVersion{Version: "2.3.1", MinVersion: "2.3", Note: ""},
	})
	m.audience = &Audience{clock: clock.System{}, count: func(context.Context) (int64, error) { return 1173, nil }}
	s := apitest.New(t, m)
	for file, path := range map[string]string{
		"http/app/appStats.json":          "/api/app/stats",
		"http/app/latestAppVersion.json":  "/api/app/version",
		"http/app/appVersionInfo.json":    "/api/app/version-info",
		"http/app/appVersionInfoIos.json": "/api/app/version-info?platform=IOS",
	} {
		res := s.Do(t, http.MethodGet, path, nil)
		if res.Status != http.StatusOK {
			t.Errorf("%s: %d", file, res.Status)
		}
		if err := contract.Equal(contract.Read(t, file), res.Body); err != nil {
			t.Errorf("%s: %v", file, err)
		}
	}
}

func TestViewAndStore(t *testing.T) {
	m, _ := newTestModule(testConfig)
	ctx := context.Background()
	view, err := m.versions.View(ctx, client.AppPlatformIOS)
	if err != nil || view.Overridden || view.UpdatedAt != nil || view.Latest != "2.4" {
		t.Fatalf("%+v %v", view, err)
	}
	actor := uuid.New()
	at := time.Date(2026, 10, 4, 9, 0, 0, 0, time.UTC)
	if err := m.versions.Store(ctx, client.AppPlatformIOS, ports.AppVersion{Latest: "2.5", Minimum: "2.4", Note: "n"}, actor, at); err != nil {
		t.Fatal(err)
	}
	view, _ = m.versions.View(ctx, client.AppPlatformIOS)
	if !view.Overridden || view.UpdatedAt == nil || !view.UpdatedAt.Equal(at) || view.Latest != "2.5" || view.Minimum != "2.4" || view.Note != "n" {
		t.Fatalf("%+v", view)
	}
	android, _ := m.versions.View(ctx, client.AppPlatformAndroid)
	if android.Overridden || android.Latest != "2.3" {
		t.Fatalf("%+v", android)
	}
	if !slices.Equal(IOSKeys.all(), []string{"app.ios.latest", "app.ios.minimum", "app.ios.note"}) {
		t.Fatal(IOSKeys)
	}
}
