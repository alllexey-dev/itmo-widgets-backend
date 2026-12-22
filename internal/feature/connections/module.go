// Package connections is the connections module. It ports the Kotlin package feature/connections: pairing of agents,
// MCP servers, the web and registered client apps, connection tokens and their route policy, the devices page, the
// agents' event long-poll and the client registry (docs/contracts/connections.md).
package connections

import (
	"context"
	"log/slog"
	"net/netip"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/ratelimit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Name is the module name and the switch name.
const Name = "connections"

// Deps are what the module is built from.
type Deps struct {
	DB     *db.DB
	Clock  clock.Clock
	Log    *slog.Logger
	Config config.Connections
	// TrustedProxies are the peers whose X-Real-IP names the client (the per-address pairing limit).
	TrustedProxies []netip.Prefix
	// Counters count the pairing steps; Counts read them back for the statistics. Either may be nil in tests.
	Counters *metrics.DailyCounters
	Counts   *metrics.DailyCounterReader
	// Lease guards the Leader jobs: checked before they act and fenced in the transaction that acts. Nil runs them
	// unguarded (tests).
	Lease Lease
	// Interrupts, when set, gives a channel that closes when this process stops serving long-polls: it is shutting
	// down or lost the lease. A parked GET /api/client/events then answers an empty page at once. Nil: a poll ends
	// only by its deadline, an event, its successor or the client going away.
	Interrupts func() <-chan struct{}

	Push     ports.PushSender
	Checks   ports.CheckRequestSender
	Devices  ports.InstallDevices
	Installs ports.ClientInstalls
	Users    ports.UserReader
	Locker   ports.UserLocker
}

// Module is the connections feature.
type Module struct {
	deps     Deps
	store    *store
	registry *registry
	resolver *resolver
	service  *service
	pairing  *pairing
	events   *events
	poller   *poller
	checks   *checkSignals
	watched  ports.SheetWatchSource
	admin    *admin
	jobs     *jobs
	handlers *handlers
}

// BindSheets installs the late dependency before any route can serve requests.
func (m *Module) BindSheets(source ports.SheetWatchSource) {
	m.watched = source
}

// BindServices installs the late dependency before any route can serve requests: services is built after connections.
func (m *Module) BindServices(services ports.ServicePairing) {
	m.pairing.services = services
}

// New builds the module. A malformed identity key is refused by the configuration at start; here it would only
// leave identity unavailable.
func New(deps Deps) *Module {
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	log := deps.Log.With("module", Name)
	cfg := deps.Config
	s := &store{db: deps.DB}
	reg := &registry{store: s, db: deps.DB, clock: deps.Clock, log: log}
	acc := access{cfg: cfg}
	key, err := cfg.IdentityKey()
	if err != nil {
		log.Error("connection identity is off: the key is not usable")
		key = nil
	}
	if key == nil {
		log.Info("connection identity is off: no signing key")
	} else {
		log.Info("connection identity signs", "kid", cfg.IdentityKeyID)
	}
	identities := newIdentityTokens(key, cfg.IdentityKeyID, cfg.Audience, deps.Clock)
	var steps *metrics.DailyCounter
	if deps.Counters != nil {
		steps = deps.Counters.Counter(pairingStepMetric)
	}
	svc := &service{
		db: deps.DB, store: s, registry: reg, access: acc, cfg: cfg, clock: deps.Clock, log: log,
		pushDevices: deps.Devices, installs: deps.Installs, locker: deps.Locker,
	}
	sig := newSignals()
	ev := &events{db: deps.DB, store: s, clock: deps.Clock, signals: sig}
	m := &Module{
		deps: deps, store: s, registry: reg, service: svc, events: ev,
		resolver: newResolver(deps.DB, s, cfg, deps.Clock, log),
		pairing: &pairing{
			db: deps.DB, store: s, registry: reg, service: svc, access: acc, cfg: cfg, clock: deps.Clock, log: log,
			assertions: &clientAssertions{use: s.useAssertion, audience: cfg.Audience, clock: deps.Clock, log: log},
			identities: identities, users: deps.Users, locker: deps.Locker, steps: steps,
			renewLimiter:    ratelimit.NewWindow(renewalsPerHour, time.Hour, deps.Clock),
			claimLimiter:    ratelimit.NewWindow(1, time.Second, deps.Clock),
			openLimiter:     ratelimit.NewWindow(opensPerWindow, 10*time.Minute, deps.Clock),
			decisionLimiter: ratelimit.NewWindow(decisionsPerHour, time.Hour, deps.Clock),
		},
		checks: &checkSignals{store: s, clock: deps.Clock, sender: deps.Checks},
		poller: &poller{db: deps.DB, store: s, events: ev, signals: sig, clock: deps.Clock, interrupts: deps.Interrupts},
		admin:  &admin{db: deps.DB, store: s, registry: reg, service: svc, counters: deps.Counts, clock: deps.Clock},
		jobs: &jobs{db: deps.DB, store: s, registry: reg, cfg: cfg, clock: deps.Clock, log: log, lease: deps.Lease,
			steps: steps},
	}
	m.handlers = &handlers{
		b:       &facade{m: m, notifier: &notifier{push: deps.Push, clock: deps.Clock, log: log}},
		clock:   deps.Clock,
		trusted: deps.TrustedProxies,
	}
	return m
}

// Name is the switch name: FEATURE_CONNECTIONS_ENABLED.
func (m *Module) Name() string { return Name }

// Routes registers pairing, the devices page and the client routes.
func (m *Module) Routes(r *httpx.Router) {
	m.handlers.routes(r)
	m.deliveryRoutes(r)
}

// Jobs are the pairing expiry (J8) and the retention (J9), both Leader, and the registry reload (J10), Local.
func (m *Module) Jobs() []sched.Job { return m.jobs.list() }

// Resolver resolves connection tokens for the HTTP chain.
func (m *Module) Resolver() auth.ConnectionResolver { return m.resolver }

// Sessions tells the ITMO.ID filter which sessions belong to connected clients.
func (m *Module) Sessions() auth.ClientSessions { return m.resolver }

// BrowserSessions resolves the iw_sso cookie.
func (m *Module) BrowserSessions() ports.BrowserSessions { return m.resolver }

// ClientConnections ends connections of a client whose service took the role away.
func (m *Module) ClientConnections() ports.ClientConnections { return m.service }

// Events is the agents' event log.
func (m *Module) Events() ports.AgentEvents { return m.events }

// Reachability tells whether a user has a live agent holding a scope.
func (m *Module) Reachability() ports.AgentReachability { return m.admin }

// LastUsed is the connection part of a user's last activity.
func (m *Module) LastUsed() ports.ConnectionLastUsed { return m.admin }

// Admin is what admin reads and changes on connections.
func (m *Module) Admin() ports.ConnectionsAdmin { return m.admin }

// Usage is the CONNECTIONS row of the feature-use statistics.
func (m *Module) Usage() stats.UsageSource { return usage{db: m.deps.DB} }

// facade is the backend of the handlers over the real services.
type facade struct {
	m        *Module
	notifier *notifier
}

func (f *facade) create(ctx context.Context, req wire.CreateChallengeRequest, ip string) (wire.CreatedChallenge, error) {
	return f.m.pairing.create(ctx, req, ip)
}

func (f *facade) claim(ctx context.Context, id uuid.UUID, secret string, assertion *string) (claim, error) {
	return f.m.pairing.claim(ctx, id, secret, assertion)
}

func (f *facade) jwks() wire.Jwks { return f.m.pairing.identities.jwks }

func (f *facade) open(ctx context.Context, userID uuid.UUID, code string, protocol *int) (wire.PairingPreview, error) {
	return f.m.pairing.open(ctx, userID, code, protocol)
}

func (f *facade) approve(ctx context.Context, userID, id uuid.UUID, req wire.ApprovePairingRequest) (uuid.UUID, error) {
	return f.m.pairing.approve(ctx, userID, id, req)
}

func (f *facade) renew(ctx context.Context, id uuid.UUID, req wire.RenewChallengeRequest, ip string) (wire.CreatedChallenge, error) {
	return f.m.pairing.renew(ctx, id, req, ip)
}

func (f *facade) devices(ctx context.Context, userID uuid.UUID, install *uuid.UUID) (wire.UserDevices, error) {
	return f.m.service.devices(ctx, userID, install)
}

func (f *facade) get(ctx context.Context, id uuid.UUID) (wire.ConnectionInfo, error) {
	return f.m.service.get(ctx, id)
}

func (f *facade) updateScopes(ctx context.Context, userID, id uuid.UUID, scopes []wire.ConnectionScope, mayWiden bool) (wire.ConnectionInfo, error) {
	return f.m.service.updateScopes(ctx, userID, id, scopes, mayWiden)
}

func (f *facade) revoke(ctx context.Context, userID, id uuid.UUID) error {
	return f.m.service.revoke(ctx, userID, id)
}

func (f *facade) itmoEnded(ctx context.Context, userID, id uuid.UUID) error {
	return f.m.service.itmoEnded(ctx, userID, id)
}

func (f *facade) itmoClosed(ctx context.Context, userID, id uuid.UUID) error {
	return f.m.service.itmoClosed(ctx, userID, id)
}

func (f *facade) reportStatus(ctx context.Context, id uuid.UUID, itmo wire.ItmoStatus, version *string) error {
	return f.m.service.reportStatus(ctx, id, itmo, version)
}

func (f *facade) signOutInstall(ctx context.Context, userID, id uuid.UUID, install *uuid.UUID) error {
	return f.m.service.signOutInstall(ctx, userID, id, install)
}

func (f *facade) signal(ctx context.Context, agent *auth.Connection, kinds []wire.CheckKind) error {
	return f.m.checks.submit(ctx, agent, kinds)
}

func (f *facade) poll(ctx context.Context, agent *auth.Connection, after int64, wait int, itmo string) (eventsSlice, error) {
	return f.m.poller.poll(ctx, agent, after, wait, itmo)
}

func (f *facade) isuOf(ctx context.Context, userID uuid.UUID) (int, error) {
	return f.m.deps.Users.ISUOf(ctx, userID)
}

func (f *facade) ensureSSO(ctx context.Context, connectionID uuid.UUID, presented string) (string, error) {
	return f.m.service.ensureSSO(ctx, connectionID, presented)
}

func (f *facade) connected(ctx context.Context, userID, connectionID uuid.UUID, client wire.ClientType, name string) {
	f.notifier.connected(ctx, userID, connectionID, client, name)
}
