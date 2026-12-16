package clients

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"reflect"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
)

type call struct {
	user     uuid.UUID
	kind     client.ClientKind
	instance uuid.UUID
	header   client.ClientHeader
}

// hookModule serves only the hook, with the calls recorded.
type hookModule struct {
	mu    sync.Mutex
	calls []call
	fail  error
}

func (h *hookModule) Name() string           { return Name }
func (h *hookModule) Routes(r *httpx.Router) {}
func (h *hookModule) Jobs() []sched.Job      { return nil }
func (h *hookModule) Hooks() []httpx.Hook {
	return []httpx.Hook{activityHook(h.report, slog.New(slog.DiscardHandler))}
}

func (h *hookModule) report(_ context.Context, userID uuid.UUID, kind client.ClientKind, instance uuid.UUID, header client.ClientHeader) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.calls = append(h.calls, call{userID, kind, instance, header})
	return h.fail
}

func (h *hookModule) take() []call {
	h.mu.Lock()
	defer h.mu.Unlock()
	calls := h.calls
	h.calls = nil
	return calls
}

func ptr(s string) *string { return &s }

const path = "/api/users/me/privacy"

func TestAppBearerIsKeyedByItsInstall(t *testing.T) {
	h := &hookModule{}
	s := apitest.New(t, h)
	user := s.Enroll(100001)
	install := uuid.New()
	header := "kind=android; version=2.3.0; build=20300; channel=play; os=36; install=" + install.String()
	s.Do(t, http.MethodGet, path, nil, apitest.Bearer(100001), apitest.Header("X-Client", header))
	want := []call{{user, client.ClientKindAndroid, install, *client.ParseClientHeader(header)}}
	if got := h.take(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

func TestLegacyAppIsOneInstancePerUserAndPlatform(t *testing.T) {
	h := &hookModule{}
	s := apitest.New(t, h)
	user := s.Enroll(100001)
	s.Do(t, http.MethodGet, path, nil, apitest.Bearer(100001), apitest.Header("X-App-Version", "2.2.1 (8); ios; appstore"))
	want := []call{{user, client.ClientKindIos, LegacyInstance(user, client.ClientKindIos),
		client.ClientHeader{Kind: client.ClientKindIos, Version: "2.2.1", Build: ptr("8"), Channel: ptr("appstore")}}}
	if got := h.take(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

func TestConnectionIsKeyedByItsIDUnderItsKind(t *testing.T) {
	h := &hookModule{}
	s := apitest.New(t, h)
	s.Connections.Policy = func(*auth.Connection, string, string) auth.Decision { return auth.Allowed }
	user := uuid.New()
	web, agent, mcp := uuid.New(), uuid.New(), uuid.New()
	s.Connections.Add("iwc_web", &auth.Connection{UserID: user, ConnectionID: web, Client: "web"})
	s.Connections.Add("iwc_agent", &auth.Connection{UserID: user, ConnectionID: agent, Client: "agent"})
	s.Connections.Add("iwc_mcp", &auth.Connection{UserID: user, ConnectionID: mcp, Client: "mcp"})

	s.Do(t, http.MethodGet, path, nil, apitest.Authorization("Bearer iwc_web"),
		apitest.Header("X-Client", "kind=web; version=abc123; channel=web; browser=chrome/131"))
	s.Do(t, http.MethodGet, path, nil, apitest.Authorization("Bearer iwc_agent"), apitest.Header("User-Agent", "itmo-widgets-agent/1.2.0"))
	s.Do(t, http.MethodGet, path, nil, apitest.Authorization("Bearer iwc_mcp"),
		apitest.Header("X-Client", "kind=mcp; version=0.4.0; source=alllexey-dev/itmo-mcp"))
	want := []call{
		{user, client.ClientKindWeb, web, client.ClientHeader{Kind: client.ClientKindWeb, Version: "abc123", Channel: ptr("web"), Browser: ptr("chrome/131")}},
		{user, client.ClientKindAgent, agent, client.ClientHeader{Kind: client.ClientKindAgent, Version: "1.2.0"}},
		{user, client.ClientKindMcp, mcp, client.ClientHeader{Kind: client.ClientKindMcp, Version: "0.4.0", Source: ptr("alllexey-dev/itmo-mcp")}},
	}
	if got := h.take(); !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
}

func TestAnonymousAndForeignKindsRecordNothing(t *testing.T) {
	h := &hookModule{}
	s := apitest.New(t, h)
	s.Enroll(100001)
	install := uuid.New()
	android := "kind=android; version=2.3.0; install=" + install.String()
	s.Connections.Add("iwc_web", &auth.Connection{UserID: uuid.New(), ConnectionID: uuid.New(), Client: "web"})
	s.Connections.Add("iwc_app", &auth.Connection{UserID: uuid.New(), ConnectionID: uuid.New(), Client: "app"})
	s.Connections.Policy = func(*auth.Connection, string, string) auth.Decision { return auth.Allowed }

	s.Do(t, http.MethodGet, path, nil, apitest.Header("X-Client", android))
	s.Do(t, http.MethodGet, "/api/app/version", nil, apitest.Header("X-Client", android))
	s.Do(t, http.MethodGet, path, nil, apitest.Authorization("Bearer iwc_web"), apitest.Header("X-Client", android))
	s.Do(t, http.MethodGet, path, nil, apitest.Authorization("Bearer iwc_app"), apitest.Header("X-Client", android))
	s.Do(t, http.MethodGet, path, nil, apitest.Bearer(100001), apitest.Header("X-Client", "kind=web; version=abc123"))
	s.Do(t, http.MethodGet, path, nil, apitest.Bearer(100001))
	if got := h.take(); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
}

func TestFailureNeverFailsTheRequest(t *testing.T) {
	h := &hookModule{fail: errors.New("synthetic")}
	s := apitest.New(t, h)
	s.Router.For("test").Handle("GET /api/test", func(w http.ResponseWriter, _ *http.Request) error { return httpx.OK(w, "ok") })
	s.Enroll(100001)
	res := s.Do(t, http.MethodGet, "/api/test", nil, apitest.Bearer(100001),
		apitest.Header("X-Client", "kind=android; version=2.3.0; install="+uuid.NewString()))
	if res.Status != http.StatusOK || len(h.take()) != 1 {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}

// Java's UUID.nameUUIDFromBytes("legacy:<id>:IOS"), so the legacy rows Kotlin wrote keep their instance ids.
func TestLegacyInstanceIsJavaNameUUID(t *testing.T) {
	got := LegacyInstance(uuid.MustParse("00000000-0000-0000-0000-000000000001"), client.ClientKindIos)
	if got.String() != "8f873e92-3c6a-3e3b-a790-13e5047dff8c" {
		t.Fatal(got)
	}
}
