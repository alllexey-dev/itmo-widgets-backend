package connections

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The handler tests (golden and security) serve the real handlers and the real route policy over a fake backend, as
// the Kotlin web tests served the controllers over mocked services.

// fakeBackend records each call as one line and answers what a test set; err, when set, answers every call.
type fakeBackend struct {
	mu    sync.Mutex
	calls []string
	err   error

	created  wire.CreatedChallenge
	claimed  claim
	keys     wire.Jwks
	preview  func(ctx context.Context) wire.PairingPreview
	approved uuid.UUID
	devs     wire.UserDevices
	info     wire.ConnectionInfo
	slice    eventsSlice
	watched  []wire.WatchedSheet
	isu      int
	sso      string
}

func (f *fakeBackend) record(name string, args ...any) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	line := name
	for _, a := range args {
		switch v := a.(type) {
		case *uuid.UUID:
			if v == nil {
				line += " <nil>"
			} else {
				line += " " + v.String()
			}
		case *string:
			if v == nil {
				line += " <nil>"
			} else {
				line += " " + *v
			}
		case *int:
			if v == nil {
				line += " <nil>"
			} else {
				line += fmt.Sprint(" ", *v)
			}
		default:
			line += fmt.Sprintf(" %v", v)
		}
	}
	f.calls = append(f.calls, line)
	return f.err
}

func (f *fakeBackend) taken() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.calls
	f.calls = nil
	return out
}

func (f *fakeBackend) create(_ context.Context, req wire.CreateChallengeRequest, ip string) (wire.CreatedChallenge, error) {
	return f.created, f.record("create", req.ClientAssertion, ip)
}

func (f *fakeBackend) claim(_ context.Context, id uuid.UUID, secret string, assertion *string) (claim, error) {
	return f.claimed, f.record("claim", id, secret, assertion)
}

func (f *fakeBackend) jwks() wire.Jwks { _ = f.record("jwks"); return f.keys }

func (f *fakeBackend) open(ctx context.Context, userID uuid.UUID, code string, protocol *int) (wire.PairingPreview, error) {
	var p wire.PairingPreview
	if f.preview != nil {
		p = f.preview(ctx)
	}
	return p, f.record("open", userID, code, protocol)
}

func (f *fakeBackend) approve(_ context.Context, userID, id uuid.UUID, req wire.ApprovePairingRequest) (uuid.UUID, error) {
	return f.approved, f.record("approve", userID, id, req.SealedBundle)
}

func (f *fakeBackend) renew(_ context.Context, id uuid.UUID, req wire.RenewChallengeRequest, ip string) (wire.CreatedChallenge, error) {
	return f.created, f.record("renew", id, req.KeyCommitment, req.ClientAssertion, ip)
}

func (f *fakeBackend) devices(_ context.Context, userID uuid.UUID, install *uuid.UUID) (wire.UserDevices, error) {
	return f.devs, f.record("devices", userID, install)
}

func (f *fakeBackend) get(_ context.Context, id uuid.UUID) (wire.ConnectionInfo, error) {
	return f.info, f.record("get", id)
}

func (f *fakeBackend) updateScopes(_ context.Context, userID, id uuid.UUID, scopes []wire.ConnectionScope, mayWiden bool) (wire.ConnectionInfo, error) {
	return f.info, f.record("updateScopes", userID, id, scopes, mayWiden)
}

func (f *fakeBackend) revoke(_ context.Context, userID, id uuid.UUID) error {
	return f.record("revoke", userID, id)
}

func (f *fakeBackend) itmoEnded(_ context.Context, userID, id uuid.UUID) error {
	return f.record("itmoEnded", userID, id)
}

func (f *fakeBackend) itmoClosed(_ context.Context, userID, id uuid.UUID) error {
	return f.record("itmoClosed", userID, id)
}

func (f *fakeBackend) reportStatus(_ context.Context, id uuid.UUID, itmo wire.ItmoStatus, version *string) error {
	return f.record("reportStatus", id, itmo, version)
}

func (f *fakeBackend) signOutInstall(_ context.Context, userID, id uuid.UUID, install *uuid.UUID) error {
	return f.record("signOutInstall", userID, id, install)
}

func (f *fakeBackend) signal(_ context.Context, agent *auth.Connection, kinds []wire.CheckKind) error {
	return f.record("signal", agent.ConnectionID, kinds)
}

func (f *fakeBackend) watchSheets(_ context.Context, agent *auth.Connection) ([]wire.WatchedSheet, error) {
	return f.watched, f.record("watchSheets", agent.ConnectionID)
}

func (f *fakeBackend) poll(_ context.Context, agent *auth.Connection, after int64, wait int, itmo string) (eventsSlice, error) {
	return f.slice, f.record("poll", agent.ConnectionID, after, wait, itmo)
}

func (f *fakeBackend) isuOf(_ context.Context, userID uuid.UUID) (int, error) {
	return f.isu, f.record("isuOf", userID)
}

func (f *fakeBackend) ensureSSO(_ context.Context, id uuid.UUID, presented string) (string, error) {
	return f.sso, f.record("ensureSSO", id, presented)
}

func (f *fakeBackend) connected(_ context.Context, userID, id uuid.UUID, client wire.ClientType, name string) {
	_ = f.record("connected", userID, id, client, name)
}

// tokenResolver resolves fixed tokens; deciding is the real resolver's route policy and rate limits.
type tokenResolver struct {
	*resolver
	tokens map[string]*auth.Connection
}

func (r *tokenResolver) Resolve(_ context.Context, token string) (*auth.Connection, error) {
	return r.tokens[token], nil
}

func (r *tokenResolver) IsClientSession(context.Context, string, int) (bool, error) {
	return false, nil
}

type handlerModule struct{ h *handlers }

func (handlerModule) Name() string             { return Name }
func (m handlerModule) Routes(r *httpx.Router) { m.h.routes(r) }
func (handlerModule) Jobs() []sched.Job        { return nil }

const (
	agentToken = "iwc_AGENTAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	webToken   = "iwc_WEBAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	mcpToken   = "iwc_MCPAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	viewerISU  = 100001
)

var webNow = time.Date(2026, 10, 5, 9, 0, 0, 0, time.UTC)

type webHarness struct {
	s      *apitest.Server
	b      *fakeBackend
	viewer uuid.UUID
}

// newWebHarness serves the handlers; agent, web and mcp are connections of the viewer with connection id.
func newWebHarness(t *testing.T, connection uuid.UUID, agentScopes ...string) *webHarness {
	c := clock.At(webNow)
	b := &fakeBackend{}
	res := &tokenResolver{resolver: newResolver(nil, nil, testConfig(), c, slog.New(slog.DiscardHandler)),
		tokens: map[string]*auth.Connection{}}
	s := apitest.NewWith(t, apitest.Options{Resolver: res, Sessions: res},
		handlerModule{&handlers{b: b, clock: c}})
	viewer := s.Enroll(viewerISU)
	res.tokens[agentToken] = &auth.Connection{UserID: viewer, ConnectionID: connection, Client: "agent", Name: "nas",
		Scopes: agentScopes, ApprovedAt: webNow}
	res.tokens[webToken] = &auth.Connection{UserID: viewer, ConnectionID: connection, Client: "web", Name: "Chrome, macOS",
		Scopes: []string{"user"}, ApprovedAt: webNow, FreshForAdmin: true}
	res.tokens[mcpToken] = &auth.Connection{UserID: viewer, ConnectionID: connection, Client: "mcp", Name: "MacBook Air",
		Scopes: []string{"links:read"}, ApprovedAt: webNow}
	return &webHarness{s: s, b: b, viewer: viewer}
}

func asAgent() apitest.With { return apitest.Authorization("Bearer " + agentToken) }

func asMcp() apitest.With { return apitest.Authorization("Bearer " + mcpToken) }

func asWeb() apitest.With {
	return func(t testing.TB, s *apitest.Server, r *http.Request) {
		r.AddCookie(&http.Cookie{Name: auth.CookieName, Value: webToken})
		r.Header.Set(auth.WebRequestHeader, "1")
	}
}

func phone() apitest.With { return apitest.Bearer(viewerISU) }
