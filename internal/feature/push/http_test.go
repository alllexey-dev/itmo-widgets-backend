package push

import (
	"context"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
)

// served is the module behind the security chain, with the fake users' ids in the users table.
type served struct {
	*fixture
	s *apitest.Server
	m *Module
}

func serve(t *testing.T) *served {
	f := setup(t)
	f.counters = metrics.NewDailyCounters(f.clock)
	m := New(Deps{DB: f.d, Clock: f.clock, Counters: f.counters, Users: f.users, SignOut: f.signOut, Sender: f.sender,
		VersionRefresh: refresh})
	f.s = m.Service()
	return &served{fixture: f, s: apitest.New(t, m), m: m}
}

// enroll is an enrolled user known to the chain and to the users table.
func (s *served) enroll(t *testing.T, isu int) uuid.UUID {
	t.Helper()
	return s.inTable(t, s.s.Enroll(isu), isu)
}

func (s *served) inTable(t *testing.T, id uuid.UUID, isu int) uuid.UUID {
	t.Helper()
	ctx := context.Background()
	if _, err := s.d.Q(ctx).Exec(ctx, `INSERT INTO users (id, isu, name, created_at) VALUES ($1, $2, 'Test User', $3)`, id, isu, now); err != nil {
		t.Fatal(err)
	}
	return id
}

func TestGolden(t *testing.T) {
	s := serve(t)
	s.enroll(t, 100001)
	cases := []struct {
		file, method, path, request string
	}{
		{"http/device/registerDevice.json", http.MethodPost, "/api/device/register-device", "requests/RegisterDeviceRequest.json"},
		{"http/device/registerDeviceIos.json", http.MethodPost, "/api/device/register-device", "requests/RegisterDeviceRequestIos.json"},
		{"http/device/unregisterCurrentDevice.json", http.MethodDelete, "/api/device/current", "requests/UnregisterDeviceRequest.json"},
	}
	for _, c := range cases {
		res := s.s.Do(t, c.method, c.path, contract.Read(t, c.request), apitest.Bearer(100001))
		if res.Status != http.StatusOK {
			t.Fatalf("%s: %d %s", c.file, res.Status, res.Body)
		}
		if err := contract.Equal(contract.Read(t, c.file), res.Body); err != nil {
			t.Fatalf("%s: %v", c.file, err)
		}
	}
	// The unregistration fixture names the Android token; the iOS registration stays.
	if d := s.device(t); *d.FCMToken != "synthetic-ios-fcm-token" {
		t.Fatalf("%+v", d)
	}
}

func TestRegistrationPassesTheAppInstallAndTheReportedBuild(t *testing.T) {
	s := serve(t)
	user := s.enroll(t, 100001)
	install := uuid.New()
	s.s.Do(t, http.MethodPost, registrationPath, `{"fcmToken":"synthetic-token","deviceName":"Pixel"}`, apitest.Bearer(100001),
		apitest.Header(client.HeaderXClient, "kind=android; version=2.3.0; install="+install.String()),
		apitest.Header(client.HeaderXAppVersion, versionHeader))
	d := s.device(t)
	if d.UserID != user || d.InstallID == nil || *d.InstallID != install {
		t.Fatalf("%+v", d)
	}
	same(t, reported(d), []any{"2.3.0-beta.1", 20291, client.AppPlatformAndroid, "github", now})
	if len(s.signOut.calls) != 1 {
		t.Fatalf("%+v", s.signOut.calls)
	}
}

func TestOnlyAnAppHeaderNamesTheInstall(t *testing.T) {
	s := serve(t)
	s.enroll(t, 100001)
	s.s.Do(t, http.MethodPost, registrationPath, `{"fcmToken":"synthetic-token","deviceName":"Pixel"}`, apitest.Bearer(100001),
		apitest.Header(client.HeaderXClient, "kind=web; version=abc; install="+uuid.NewString()))
	if d := s.device(t); d.InstallID != nil || len(s.signOut.calls) != 0 {
		t.Fatalf("%+v", d)
	}
}

func TestUnregisteringTheCurrentDeviceRemovesTheCallersToken(t *testing.T) {
	s := serve(t)
	user := s.enroll(t, 100001)
	s.seed(t, user, "current-token")
	res := s.s.Do(t, http.MethodDelete, "/api/device/current", `{"fcmToken":"current-token"}`, apitest.Bearer(100001))
	if res.Status != http.StatusOK || len(s.devices(t)) != 0 {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}

func TestABodyWithoutTheTokenIsInvalid(t *testing.T) {
	s := serve(t)
	s.enroll(t, 100001)
	for _, c := range []struct{ method, path, body string }{
		{http.MethodPost, registrationPath, `{"deviceName":"Pixel"}`},
		{http.MethodPost, registrationPath, `{"fcmToken":"t"}`},
		{http.MethodDelete, "/api/device/current", `{}`},
		{http.MethodDelete, "/api/device/current", ``},
	} {
		res := s.s.Do(t, c.method, c.path, c.body, apitest.Bearer(100001))
		if res.Status != http.StatusBadRequest {
			t.Fatalf("%s %s %s: %d %s", c.method, c.path, c.body, res.Status, res.Body)
		}
	}
	if n := len(s.devices(t)); n != 0 {
		t.Fatalf("%d devices", n)
	}
}

func TestSecurity(t *testing.T) {
	s := serve(t)
	s.enroll(t, 100001)
	s.inTable(t, s.s.Users.Add(100002), 100002)
	s.s.Connections.Add("iwc_web", &auth.Connection{UserID: uuid.New(), ConnectionID: uuid.New(), Client: "web"})
	register := `{"fcmToken":"synthetic-token","deviceName":"Pixel"}`
	unregister := `{"fcmToken":"current-token"}`
	cases := []struct {
		name         string
		method, path string
		body         string
		with         []apitest.With
		status       int
		code         apierr.Code
	}{
		{"anonymous register", http.MethodPost, registrationPath, register, nil, 401, apierr.Unauthorized},
		{"anonymous unregister", http.MethodDelete, "/api/device/current", unregister, nil, 401, apierr.Unauthorized},
		{"broken bearer", http.MethodDelete, "/api/device/current", unregister, []apitest.With{apitest.Authorization("Bearer broken")}, 401, apierr.Unauthorized},
		{"enrolled bearer unregisters", http.MethodDelete, "/api/device/current", unregister, []apitest.With{apitest.Bearer(100001)}, 200, ""},
		{"not enrolled bearer unregisters", http.MethodDelete, "/api/device/current", unregister, []apitest.With{apitest.Bearer(100002)}, 403, apierr.NotEnrolled},
		{"registration enrolls", http.MethodPost, registrationPath, register, []apitest.With{apitest.Bearer(100002)}, 200, ""},
	}
	for _, c := range cases {
		res := s.s.Do(t, c.method, c.path, c.body, c.with...)
		if res.Status != c.status || res.ErrorCode(t) != string(c.code) {
			t.Errorf("%s: %d %s", c.name, res.Status, res.Body)
		}
	}
	if len(s.users.enrolled) != 1 {
		t.Fatalf("%v", s.users.enrolled)
	}
}
