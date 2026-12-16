// Package credentials is the credentials module. It ports the Kotlin package feature/credentials: the
// service_credentials store and a Go client for the My ITMO calls of the technical account (the ITMO.ID token refresh,
// the four sport calls and the personality call) in place of my-itmo-api 2.5.1.
//
// It has no routes and no jobs: the admin routes over CredentialsAdmin belong to admin.
package credentials

import (
	"context"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/outbound"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// Name is the module name and the switch name.
const Name = "credentials"

// Deps are what the module is built from.
type Deps struct {
	DB       *db.DB
	Clock    clock.Clock
	Counters *metrics.DailyCounters
	// RefreshTokenSeed is MY_ITMO_REFRESH_TOKEN: it fills an empty MY_ITMO_REFRESH_TOKEN row, never replaces one.
	RefreshTokenSeed string
	// Listeners are the CredentialReplacedListener implementations, looked up at each replacement.
	Listeners func() []ports.CredentialReplacedListener

	// HTTP, MyItmoBaseURL and ItmoIDIssuer default to the production client and endpoints; tests point them at
	// httptest servers.
	HTTP          *outbound.Client
	MyItmoBaseURL string
	ItmoIDIssuer  string
}

// Module is the credentials feature.
type Module struct {
	store   *Store
	gateway *Gateway
	admin   *admin
}

// New builds the module. An invalid endpoint is a wiring bug and panics at startup.
func New(deps Deps) *Module {
	if deps.HTTP == nil {
		deps.HTTP = NewHTTPClient()
	}
	if deps.MyItmoBaseURL == "" {
		deps.MyItmoBaseURL = DefaultMyItmoBaseURL
	}
	if deps.ItmoIDIssuer == "" {
		deps.ItmoIDIssuer = DefaultItmoIDIssuer
	}
	if deps.Counters == nil {
		deps.Counters = metrics.NewDailyCounters(deps.Clock)
	}
	store := NewStore(deps.DB, deps.Clock, audit.New(deps.DB, deps.Clock), deps.Listeners)
	identity, err := newItmoID(deps.HTTP, deps.ItmoIDIssuer, deps.Clock)
	if err != nil {
		panic(err)
	}
	base, err := parseBase(deps.MyItmoBaseURL)
	if err != nil {
		panic(err)
	}
	tokens := newTokenManager(store, identity, deps.Clock, deps.RefreshTokenSeed)
	api := &myItmoAPI{http: deps.HTTP, base: base, tokens: tokens}
	return &Module{
		store:   store,
		gateway: newGateway(tokens, api, deps.Counters),
		admin:   &admin{Store: store, statistics: statistics{reader: metrics.NewDailyCounterReader(deps.DB)}},
	}
}

// Name is the switch name: FEATURE_CREDENTIALS_ENABLED.
func (m *Module) Name() string { return Name }

// Routes registers nothing: the credential routes are admin's.
func (m *Module) Routes(r *httpx.Router) {}

// Jobs are none.
func (m *Module) Jobs() []sched.Job { return nil }

// MyItmo is the My ITMO gateway of the technical account.
func (m *Module) MyItmo() ports.MyItmo { return m.gateway }

// AuthFailures records My ITMO rejecting the technical credential.
func (m *Module) AuthFailures() ports.MyItmoAuthFailures { return m.store }

// Store is the service credential store.
func (m *Module) Store() ports.CredentialStore { return m.store }

// Rotation is the guarded use of a credential that its service may rotate (the ISU login).
func (m *Module) Rotation() ports.CredentialRotation { return m.store }

// Admin is the admin side of the service credentials.
func (m *Module) Admin() ports.CredentialsAdmin { return m.admin }

type admin struct {
	*Store
	statistics
}

var _ ports.CredentialsAdmin = (*admin)(nil)

func (a *admin) MyItmoStats(ctx context.Context, period stats.Period) (ports.MyItmoStats, error) {
	return a.stats(ctx, period)
}
