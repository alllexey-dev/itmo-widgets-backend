// Package app is the composition root of Backend: it builds every module from the configuration, registers the ones
// that are switched on, composes the HTTP chain around their routes, and runs the process: the HTTP server, the
// leader lease, the migrations and the scheduler, and the shutdown in a fixed order (docs/go-rewrite/README.md,
// "Modules" and "Multi-node requirements"; docs/go-rewrite/multi-node.md).
//
// The chain, outermost first:
//
//	body read deadline -> node and health -> schema gate -> HTTP counter -> 2 MiB body limit -> security headers ->
//	connection auth -> ITMO.ID auth -> authorization -> recording hooks -> router
//
// Roles. Every instance serves HTTP from the start; /api/ready answers as soon as its database pings.
//
// The schema gate. Until the first lease step of this process succeeds, every request but the probes (/api/health,
// /api/ready) answers 503 internal_server_error "The service is starting, try again shortly" in the envelope, with
// Retry-After and the security headers, and reaches neither the counter nor a module. That step succeeds once the
// job_leader table exists (V44 or later: the schema is one this binary may serve, before or after its own pending
// migrations, as a rolling deploy needs) or the database is a replica (a standby never migrates, so there is nothing
// to wait for). So a schema older than V44, an empty database included, is never queried by a request while the
// bootstrap migration brings it to V44; and an instance whose database does not answer at start says so instead of
// failing with 500. Once open, the gate never closes again. An instance is
// active when it holds the leader lease next to a primary database AND has run the migrations in this term of the
// lease. Only the active instance answers 200 on /api/health and fires Leader jobs; Local jobs (the counter flush,
// the hourly azp log) run everywhere.
//
// Migrations run only in the lease holder, on a primary: on taking the lease the instance migrates before it
// reports active. One exception bootstraps a schema older than V44 (no job_leader table, an empty database
// included): a primary migrates first, under the runner's own advisory lock, and then takes the lease. A standby
// never migrates. A history that does not match the scripts (migrate.ErrValidation) is fatal: Run releases the
// lease and returns the error.
//
// Shutdown, when the context of Run is done: /api/health turns 503 at once; the scheduler stops (bounded); the lease
// loop stops and the lease is released; the HTTP server drains for up to 20 s; the daily counters are flushed one
// last time with a context the signal has not cancelled; the pool closes.
package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"reflect"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/push"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/health"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/leader"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/migrate"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/ratelimit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
)

// Timings of the process. Options may shorten them for tests.
const (
	// personRequestsPerMinute bounds one person's app and browsers together. The busiest real client of a week in
	// December 2026 sent 368 requests in a minute; a script that walked every subject sent 27000.
	personRequestsPerMinute = 600
	// DrainTimeout is how long the HTTP server finishes the requests in flight on shutdown.
	DrainTimeout = 20 * time.Second
	// JobsStopTimeout bounds the wait for the running jobs on shutdown.
	JobsStopTimeout = 10 * time.Second
	// FinalFlushTimeout bounds the last counter flush.
	FinalFlushTimeout = 5 * time.Second
	// ReadHeaderTimeout bounds the request line and headers of a request.
	ReadHeaderTimeout = 10 * time.Second
	// BodyReadTimeout bounds reading a request body; the deadline is lifted once the body is read, so it never
	// limits a handler that runs or answers for long (the long-poll GET /api/client/events).
	BodyReadTimeout = 60 * time.Second
	// IdleTimeout closes keep-alive connections that send nothing.
	IdleTimeout = 2 * time.Minute
	// MaxHeaderBytes caps the request headers.
	MaxHeaderBytes = 64 << 10
)

// Ports are the security ports the middlewares consume, provided by users (UserIdentity) and connections
// (ConnectionResolver, ClientSessions). With connections off, connection tokens authenticate nobody.
type Ports struct {
	Users       auth.UserIdentity
	Connections auth.ConnectionResolver
	Sessions    auth.ClientSessions
}

// Options are what tests change; the zero value is production.
type Options struct {
	// Log is the logger; nil means slog.Default().
	Log *slog.Logger
	// Clock is the source of time for modules, the scheduler and the counters; nil means clock.System.
	Clock clock.Clock
	// Lease are the lease timings; zero fields mean the production ones.
	Lease leader.Options
	// Migrations is the runner; nil means the scripts built into the binary.
	Migrations *migrate.Runner
	// JWKSClient fetches the ITMO.ID key set; nil means a plain client with a 10 s timeout.
	JWKSClient auth.Doer
	// Ports, when set, replace what the wire files bind (tests inject fakes here).
	Ports Ports
	// Modules are built after the real ones (tests add a module of their own).
	Modules []module.Module
	// Listener is where Run serves; nil means TCP on cfg.HTTP.Port.
	Listener net.Listener
	// Upstreams replace the outside endpoints the configuration has no variable for (tests point them at fakes).
	Upstreams Upstreams
	// DrainTimeout, JobsStopTimeout: zero means the constants of the same name.
	DrainTimeout    time.Duration
	JobsStopTimeout time.Duration
}

// Upstreams are endpoints of outside services that only tests change; the zero value is production.
type Upstreams struct {
	// MyItmoBaseURL and ItmoIDIssuer are My ITMO and the ITMO.ID realm of the technical account's token refresh.
	MyItmoBaseURL string
	ItmoIDIssuer  string
	// Push delivers FCM messages instead of the Firebase client of FIREBASE_KEY_PATH.
	Push push.Sender
}

// ModuleState is one module and whether it is registered.
type ModuleState struct {
	Name    string
	Enabled bool
	// Switch is the variable that turns it off: FEATURE_<NAME>_ENABLED, or the module's own (module.OwnSwitch).
	Switch string
}

// App is one Backend process.
type App struct {
	cfg        *config.Config
	opt        Options
	log        *slog.Logger
	clock      clock.Clock
	db         *db.DB
	lease      *leader.Lease
	sched      *sched.Scheduler
	router     *httpx.Router
	handler    http.Handler
	counters   *metrics.DailyCounters
	flusher    *metrics.DailyCounterFlusher
	policy     *auth.ClientPolicy
	verifier   *auth.Verifier
	migrations *migrate.Runner

	// ports are bound by the wire files, then replaced by Options.Ports where set.
	ports Ports
	// provided are the port implementations the wire files publish for each other (provide.go); pending are those of
	// the module being built (building), published when its switch is known.
	provided map[reflect.Type]any
	pending  []pendingPort
	building bool
	// lateBinds hand a module the ports of modules built after it (bindLate).
	lateBinds []func()
	// usage are the feature-use rows the wire files register for the admin statistics (provide.go).
	usage   []stats.UsageSource
	modules []ModuleState
	hooks   []httpx.Hook

	// schemaReady opens the schema gate: the first lease step succeeded (see the package doc).
	schemaReady atomic.Bool
	// activeToken is the fencing token of the lease term in which this process finished its migrations; 0 none.
	activeToken atomic.Int64
	shutting    atomic.Bool
	// interrupts end the parked long-polls on shutdown and on losing the lease.
	interrupts *interrupts
	// noticeWaits wait for the deliveries handed off by requests (the friendship pushes); the shutdown waits for
	// them within the drain.
	noticeWaits []func()
	acquired    chan struct{}

	closeOnce sync.Once
	runOnce   atomic.Bool
}

// New builds the process: the pool (it connects lazily, so New does not wait for the database), the lease, the
// scheduler, every module and the HTTP chain. Nothing runs until Run.
func New(ctx context.Context, cfg *config.Config, opt Options) (*App, error) {
	a := &App{cfg: cfg, opt: opt, log: opt.Log, clock: opt.Clock, migrations: opt.Migrations, acquired: make(chan struct{}, 1),
		interrupts: newInterrupts()}
	if a.log == nil {
		a.log = slog.Default()
	}
	if a.clock == nil {
		a.clock = clock.System{}
	}
	if a.migrations == nil {
		a.migrations = migrate.Embedded()
	}
	if a.opt.DrainTimeout <= 0 {
		a.opt.DrainTimeout = DrainTimeout
	}
	if a.opt.JobsStopTimeout <= 0 {
		a.opt.JobsStopTimeout = JobsStopTimeout
	}

	url, err := cfg.DB.PostgresURL()
	if err != nil {
		return nil, err
	}
	if a.db, err = db.Open(ctx, url, cfg.DB.MaxConns); err != nil {
		return nil, err
	}
	ok := false
	defer func() {
		if !ok {
			a.db.Close()
		}
	}()

	a.lease = leader.New(a.db, cfg.Node.Name, opt.Lease, a.log)
	a.sched = sched.New(a.clock, activeGate{a}, a.log)
	a.counters = metrics.NewDailyCounters(a.clock)
	recorder := metrics.NewHTTPRecorder(a.counters)
	a.flusher = metrics.NewDailyCounterFlusher(a.counters, metrics.NewDailyCounterStore(a.db))

	mode := "log"
	if cfg.ItmoID.Enforce {
		mode = "enforce"
	}
	if a.policy, err = auth.NewClientPolicy(cfg.ItmoID.AllowedClients, mode); err != nil {
		return nil, err
	}
	a.verifier = auth.NewVerifier(auth.NewKeySet(cfg.ItmoID.JWKSURL, opt.JWKSClient), cfg.ItmoID.Issuer, a.policy)
	a.router = httpx.NewRouter(a.log)

	if err := a.addModules(); err != nil {
		return nil, err
	}
	a.bindLate()
	a.ports = Ports{
		Users:       provided[auth.UserIdentity](a),
		Connections: provided[auth.ConnectionResolver](a),
		Sessions:    provided[auth.ClientSessions](a),
	}
	if opt.Ports.Users != nil {
		a.ports.Users = opt.Ports.Users
	}
	if opt.Ports.Connections != nil {
		a.ports.Connections = opt.Ports.Connections
	}
	if opt.Ports.Sessions != nil {
		a.ports.Sessions = opt.Ports.Sessions
	}
	if err := a.addOwnJobs(); err != nil {
		return nil, err
	}

	a.lease.OnAcquire(func() {
		select {
		case a.acquired <- struct{}{}:
		default:
		}
	})
	a.lease.OnLose(func() {
		a.interrupts.fire()
		a.sched.StopLeaderJobs()
		a.log.Info("instance is standby", "node", cfg.Node.Name)
	})

	hooks := a.hooks
	a.handler = httpx.Chain(a.router,
		bodyDeadline(BodyReadTimeout),
		health.Middleware(health.Options{Node: cfg.Node.Name, Active: a.Active, Ping: a.db.Ping}),
		schemaGate(a.schemaReady.Load),
		httpx.Count(recorder, a.router.Match, a.log),
		httpx.BodyLimit(),
		httpx.SecurityHeaders(),
		auth.CanonicalPath(),
		auth.ConnectionAuth(a.ports.Connections, a.log),
		auth.JWTAuth(a.verifier, a.ports.Users, a.ports.Sessions, a.log),
		auth.Authorize(),
		auth.LimitPeople(ratelimit.NewWindow(personRequestsPerMinute, time.Minute, a.clock).Allow),
		httpx.Hooks(func() []httpx.Hook { return hooks }, a.log),
	)
	ok = true
	return a, nil
}

// addModules builds every module, checks the names and registers the enabled ones. Every module is built whatever
// its switch, so the ports of a module that is off still answer (provide.go); what it provided is published as soon
// as its build ends, before the next module is built.
func (a *App) addModules() error {
	features := a.cfg.Features()
	seen := map[string]bool{}
	add := func(m module.Module) error {
		name := m.Name()
		if !module.ValidName(name) {
			return fmt.Errorf("app: module name %q is not lower snake case", name)
		}
		if seen[name] {
			return fmt.Errorf("app: two modules are named %s", name)
		}
		seen[name] = true
		state, why := a.stateOf(m, features)
		a.modules = append(a.modules, state)
		a.publishPending(name, state.Enabled)
		if !state.Enabled {
			a.log.Info("module off", "module", name, "switch", state.Switch, "reason", why)
			return nil
		}
		m.Routes(a.router.For(name))
		for _, j := range m.Jobs() {
			if err := a.sched.Add(j); err != nil {
				return fmt.Errorf("app: module %s: %w", name, err)
			}
		}
		if hp, ok := m.(module.HookProvider); ok {
			a.hooks = append(a.hooks, hp.Hooks()...)
		}
		if why != "" {
			// Registered, but its jobs do nothing: a module with its own switch that is off or lacks what it needs.
			a.log.Info("module off", "module", name, "switch", state.Switch, "reason", why)
			return nil
		}
		a.log.Info("module on", "module", name, "switch", state.Switch)
		return nil
	}
	for _, w := range wirings {
		a.building = true
		m := w.build(a)
		a.building = false
		if m.Name() != w.name {
			return fmt.Errorf("app: the wiring of %s built module %s", w.name, m.Name())
		}
		if err := add(m); err != nil {
			return err
		}
	}
	for _, m := range a.opt.Modules {
		if err := add(m); err != nil {
			return err
		}
	}
	unknown := slices.Sorted(maps.Keys(features))
	for _, name := range unknown {
		if !seen[name] {
			a.log.Warn("feature switch matches no module", "variable", config.FeatureEnv(name))
		}
	}
	return nil
}

// stateOf is whether m is registered and, when it is off or does nothing, why. A module with its own switch
// (module.OwnSwitch) is always registered; it is off when its switch says so or, for a module.Availability, when it
// lacks what it needs on this node.
func (a *App) stateOf(m module.Module, features map[string]bool) (ModuleState, string) {
	name := m.Name()
	state := ModuleState{Name: name, Enabled: a.cfg.FeatureEnabled(name), Switch: config.FeatureEnv(name)}
	own, ok := m.(module.OwnSwitch)
	if !ok {
		if !state.Enabled {
			return state, state.Switch + "=false"
		}
		return state, ""
	}
	if _, set := features[name]; set {
		a.log.Warn("feature switch ignored: this module has its own", "variable", config.FeatureEnv(name), "use", own.Switch())
	}
	state.Enabled, state.Switch = true, own.Switch()
	if idler, ok := m.(module.Idler); ok {
		return state, idler.Idle()
	}
	return state, ""
}

// addOwnJobs registers the jobs of the platform itself. Both are Local: each process flushes its own counts and
// logs its own azp counts.
func (a *App) addOwnJobs() error {
	jobs := []sched.Job{
		{
			Name: "metrics.flush", Every: metrics.FlushPeriod, InitialDelay: metrics.FlushPeriod, Scope: sched.Local,
			Run: a.flusher.Flush,
		},
		{
			Name: "auth.azp-counts", Cron: auth.LogCountsCron, Scope: sched.Local,
			Run: func(context.Context) error { a.policy.LogCounts(a.log); return nil },
		},
	}
	for _, j := range jobs {
		if err := a.sched.Add(j); err != nil {
			return fmt.Errorf("app: %w", err)
		}
	}
	return nil
}

// Handler is the composed HTTP chain.
func (a *App) Handler() http.Handler { return a.handler }

// Routes are the routes the enabled modules registered.
func (a *App) Routes() []httpx.Route { return a.router.Routes() }

// Modules are every module and whether it is registered, in build order.
func (a *App) Modules() []ModuleState { return append([]ModuleState(nil), a.modules...) }

// Jobs is the state of every registered job.
func (a *App) Jobs() []sched.Info { return a.sched.Jobs() }

// Lease is this process's side of the leader lease.
func (a *App) Lease() *leader.Lease { return a.lease }

// DB is the pool.
func (a *App) DB() *db.DB { return a.db }

// Active reports whether this instance is the active one: not shutting down, holding the lease next to a primary,
// and migrated in this term. It reads memory only.
func (a *App) Active() bool {
	if a.shutting.Load() {
		return false
	}
	st := a.lease.State()
	return st.Held && !st.InRecovery && st.Token != 0 && st.Token == a.activeToken.Load()
}

type activeGate struct{ a *App }

// Held is the scheduler's gate: Leader jobs fire only in the active instance.
func (g activeGate) Held() bool { return g.a.Active() }

// Close closes the pool of an App that was built but never run. Run closes it itself.
func (a *App) Close() { a.closeOnce.Do(a.db.Close) }

// Run serves until ctx is done, then shuts down in order and returns nil. It returns an error when the listener
// cannot be opened, when the server fails, or when the schema does not match the scripts (migrate.ErrValidation);
// in the last two cases it shuts down first. Run may be called once.
func (a *App) Run(ctx context.Context) error {
	if !a.runOnce.CompareAndSwap(false, true) {
		return errors.New("app: Run called twice")
	}
	ln := a.opt.Listener
	if ln == nil {
		var err error
		if ln, err = net.Listen("tcp", ":"+strconv.Itoa(a.cfg.HTTP.Port)); err != nil {
			a.Close()
			return fmt.Errorf("app: listen on port %d: %w", a.cfg.HTTP.Port, err)
		}
	}
	srv := &http.Server{
		Handler:           a.handler,
		ReadHeaderTimeout: ReadHeaderTimeout,
		IdleTimeout:       IdleTimeout,
		MaxHeaderBytes:    MaxHeaderBytes,
		ErrorLog:          slog.NewLogLogger(a.log.Handler(), slog.LevelWarn),
	}
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()
	a.log.Info("listening", "address", ln.Addr().String(), "node", a.cfg.Node.Name)

	a.sched.Start(context.Background())

	fatal := make(chan error, 1)
	leaseCtx, stopLease := context.WithCancel(context.Background())
	var background sync.WaitGroup
	background.Go(func() {
		if a.bootstrap(leaseCtx, fatal) {
			a.lease.Run(leaseCtx)
		}
	})
	background.Go(func() { a.activate(leaseCtx, fatal) })

	var failure error
	select {
	case <-ctx.Done():
		a.log.Info("shutting down", "node", a.cfg.Node.Name)
	case err := <-served:
		failure = fmt.Errorf("app: the HTTP server stopped: %w", err)
		a.log.Error("HTTP server failed", "error", err)
	case err := <-fatal:
		failure = err
		a.log.Error("stopping: the schema does not match this binary", "error", err)
	}

	// 1. Not active any more: /api/health answers 503, the gate holds no Leader job, parked long-polls answer.
	a.shutting.Store(true)
	a.interrupts.fire()
	// 2. Jobs stop first, so no job acts after another instance has taken the lease.
	jobsCtx, cancelJobs := context.WithTimeout(context.Background(), a.opt.JobsStopTimeout)
	if err := a.sched.Stop(jobsCtx); err != nil {
		a.log.Warn("jobs still running at shutdown", "error", err)
	}
	cancelJobs()
	// 3. The lease loop stops and the lease is released, so the next instance takes it at once.
	stopLease()
	background.Wait()
	if err := a.lease.Release(context.Background()); err != nil {
		a.log.Warn("leader lease not released", "error", err)
	}
	// 4. The requests in flight finish, then the deliveries they handed off (friendship pushes), within the drain.
	drainCtx, cancelDrain := context.WithTimeout(context.Background(), a.opt.DrainTimeout)
	if err := srv.Shutdown(drainCtx); err != nil {
		a.log.Warn("requests still running after the drain", "error", err)
		_ = srv.Close()
	}
	a.waitNotices(drainCtx)
	cancelDrain()
	// 5. The last counts, with a context the signal has not cancelled.
	flushCtx, cancelFlush := context.WithTimeout(context.WithoutCancel(ctx), FinalFlushTimeout)
	if err := a.flusher.Flush(flushCtx); err != nil {
		a.log.Warn("final counter flush failed", "error", err)
	}
	cancelFlush()
	// 6. The pool.
	a.Close()
	a.log.Info("stopped", "node", a.cfg.Node.Name)
	return failure
}

// bindLate runs the bindings the wire files registered with afterBuild, once every module is built and every port
// is published (real or stand-in).
func (a *App) bindLate() {
	for _, bind := range a.lateBinds {
		bind()
	}
	a.lateBinds = nil
}

// waitNotices waits for the deliveries the requests handed off, until ctx ends.
func (a *App) waitNotices(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		for _, wait := range a.noticeWaits {
			wait()
		}
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		a.log.Warn("deliveries still running after the drain")
	}
}

// bootstrap does the first lease steps until the job_leader table exists. When it does not (a schema older than
// V44, an empty database), a primary migrates first and then takes the lease; Step looks at the database role
// before it touches the table, so a replica never gets here. It returns false when ctx ends or the schema is fatal.
func (a *App) bootstrap(ctx context.Context, fatal chan<- error) bool {
	wait := a.opt.Lease.CheckEvery
	if wait <= 0 {
		wait = 3 * time.Second
	}
	for {
		err := a.lease.Step(ctx)
		if err == nil {
			if !a.schemaReady.Swap(true) {
				a.log.Info("serving requests: the schema has the leader lease or the database is a replica", "node", a.cfg.Node.Name)
			}
			return true
		}
		if errors.Is(err, leader.ErrNoTable) {
			n, err := a.migrations.Migrate(ctx, a.db.Pool())
			switch {
			case errors.Is(err, migrate.ErrValidation):
				report(fatal, err)
				return false
			case err != nil:
				a.log.Warn("bootstrap migration failed", "error", err)
			default:
				a.log.Info("bootstrap: migrated a schema without the leader lease", "applied", n)
				continue
			}
		} else if ctx.Err() == nil {
			a.log.Warn("leader lease step failed", "error", err)
		}
		select {
		case <-ctx.Done():
			return false
		case <-time.After(wait):
		}
	}
}

// activate runs the migrations at the start of every lease term and only then marks this instance active.
func (a *App) activate(ctx context.Context, fatal chan<- error) {
	retry := a.opt.Lease.RetryEvery
	if retry <= 0 {
		retry = 2 * time.Second
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.acquired:
		}
		for {
			st := a.lease.State()
			if !st.Held || st.Token == a.activeToken.Load() {
				break
			}
			n, err := a.migrations.Migrate(ctx, a.db.Pool())
			if err == nil {
				a.activeToken.Store(st.Token)
				a.interrupts.renew()
				a.log.Info("instance is active", "node", a.cfg.Node.Name, "fencingToken", st.Token, "migrationsApplied", n)
				continue // the term may have changed meanwhile: look again
			}
			if errors.Is(err, migrate.ErrValidation) {
				report(fatal, err)
				return
			}
			if ctx.Err() != nil {
				return
			}
			a.log.Warn("migration failed; retrying while the lease is held", "error", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(retry):
			}
		}
	}
}

// report hands a fatal error to Run without blocking: the first one is enough.
func report(fatal chan<- error, err error) {
	select {
	case fatal <- err:
	default:
	}
}

// SchemaRetryAfter is the Retry-After of the schema gate's 503, in seconds.
const SchemaRetryAfter = "5"

// schemaGate answers 503 to every request that passes the probes until ready says the schema may be served (the
// package doc, "The schema gate").
func schemaGate(ready func() bool) httpx.Middleware {
	starting := httpx.SecurityHeaders()(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Retry-After", SchemaRetryAfter)
		apierr.WriteFilter(w, apierr.New(http.StatusServiceUnavailable, apierr.InternalServerError,
			"The service is starting, try again shortly"))
	}))
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !ready() {
				starting.ServeHTTP(w, r)
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

// bodyDeadline bounds how long a client may take to send a request body. There is no server-wide ReadTimeout or
// WriteTimeout: either would also end long answers such as the long-poll. The deadline is set per request with a
// body and lifted when the body has been read to its end, so the handler itself is never limited. A body that failed
// (the deadline, the 2 MiB cap) keeps the deadline, so the connection is closed instead of drained without one.
func bodyDeadline(limit time.Duration) httpx.Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Body == nil || r.Body == http.NoBody || r.ContentLength == 0 {
				next.ServeHTTP(w, r)
				return
			}
			rc := http.NewResponseController(w)
			if err := rc.SetReadDeadline(time.Now().Add(limit)); err != nil {
				next.ServeHTTP(w, r) // not a real connection (a handler test)
				return
			}
			r.Body = &deadlineBody{ReadCloser: r.Body, lift: func() { _ = rc.SetReadDeadline(time.Time{}) }}
			next.ServeHTTP(w, r)
		})
	}
}

type deadlineBody struct {
	io.ReadCloser
	once sync.Once
	lift func()
}

func (b *deadlineBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.once.Do(b.lift)
	}
	return n, err
}
