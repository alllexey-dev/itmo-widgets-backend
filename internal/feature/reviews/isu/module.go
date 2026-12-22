// Package isu is the isu_verification module: the ISU part of the Kotlin feature/reviews (IsuClient, IsuPotokCache,
// IsuVerificationService) and the FLOW-link readers re-homed from links (FlowReaders). See docs/ops/isu-verification.md.
//
// It reads ISU pages with the technical account's KEYCLOAK_IDENTITY cookie (the ISU_KEYCLOAK_IDENTITY row of
// service_credentials, reached through the credentials ports) and caches flow ids, teacher and member ISU
// numbers, and names on the short-lived member lists for sheet matching. Its two jobs share the group "isu", so
// maintenance never runs during a verification run, and a kick during either starts one more run after it.
package isu

import (
	"context"
	"log/slog"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

// Name is the module name and the switch name.
const Name = "isu_verification"

// The jobs of the module (J18 and J19).
const (
	VerificationJob = "isu.verification"
	MaintenanceJob  = "isu.maintenance"
	jobGroup        = "isu"
)

// Deps are what the module is built from.
type Deps struct {
	DB     *db.DB
	Clock  clock.Clock
	Log    *slog.Logger
	Config config.ISU
	// Gate is the in-memory check of the leader lease before every ISU login and request; nil is always held.
	Gate Gate
	// Trigger runs a job of the module now unless it or its group runs (sched.Scheduler.Trigger); the kick.
	Trigger func(name string) (bool, error)
	// Client replaces the HTTP client of ISU (tests); nil is the real one.
	Client Client

	Credentials ports.CredentialStore
	Rotation    ports.CredentialRotation
	Users       ports.UserReader
	// Reviews and Links are built after this module; Bind sets them.
	Reviews ports.ReviewVerificationQueue
	Links   ports.FlowLinkIsuQueue
}

// Module is the isu_verification feature.
type Module struct {
	deps     Deps
	cache    *Cache
	readers  *Readers
	verifier *Verifier
}

// New builds the module.
func New(deps Deps) *Module {
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	log := deps.Log.With("module", Name)
	m := &Module{deps: deps, cache: NewCache(deps.DB)}
	client := deps.Client
	if client == nil {
		c, err := NewHTTPClient(deps.Config, deps.Clock)
		if err != nil {
			panic(err) // the ISU URLs are constants of the configuration
		}
		client = c
	}
	m.readers = newReaders(m.cache, deps.Users, deps.Clock, m.kick)
	m.verifier = &Verifier{
		client: client, creds: deps.Credentials, rotation: deps.Rotation, cache: m.cache,
		reviews: deps.Reviews, links: deps.Links, readers: m.readers, cfg: deps.Config, clock: deps.Clock,
		gate: deps.Gate, log: log, kick: m.kick,
	}
	return m
}

// Bind sets the queues of the modules built after this one (reviews and links). Call it before the jobs start.
func (m *Module) Bind(reviews ports.ReviewVerificationQueue, links ports.FlowLinkIsuQueue) {
	if reviews != nil {
		m.deps.Reviews, m.verifier.reviews = reviews, reviews
	}
	if links != nil {
		m.deps.Links, m.verifier.links = links, links
	}
}

// Name is the switch name: FEATURE_ISU_VERIFICATION_ENABLED.
func (m *Module) Name() string { return Name }

// Routes registers nothing: the admin view of the check is admin's.
func (m *Module) Routes(r *httpx.Router) {}

// Jobs are the verification run every 5 minutes (first after a minute) and the nightly maintenance at 04:40.
func (m *Module) Jobs() []sched.Job {
	return []sched.Job{
		{Name: VerificationJob, Every: 5 * time.Minute, InitialDelay: time.Minute, Group: jobGroup, KeepTrigger: true, Run: m.verifier.Run},
		{Name: MaintenanceJob, Cron: "0 40 4 * * *", Group: jobGroup, Run: m.verifier.Maintain},
	}
}

// kick queues a run; it never blocks. During a run or the maintenance it is kept for one more run after it.
func (m *Module) kick() {
	if m.deps.Trigger == nil {
		return
	}
	if _, err := m.deps.Trigger(VerificationJob); err != nil {
		m.deps.Log.Warn("ISU verification kick failed", "error", err.Error())
	}
}

// Kick is the port links and reviews call after a save commits. The Kotlin run right after the start has no
// counterpart: the schedule (first run a minute after the start) and these kicks cover it (platform.md, "Feature
// differences").
func (m *Module) Kick() ports.IsuVerificationKick { return kicker{m} }

// FlowMembers is the port links reads FLOW-link readers through.
func (m *Module) FlowMembers() ports.IsuFlowMembers { return m.readers }

// FlowTeachers is the port reviews asks whether ISU knows a teacher through.
func (m *Module) FlowTeachers() ports.IsuFlowTeachers { return m.cache }

// CredentialListener is what credentials calls after an admin replaced a credential.
func (m *Module) CredentialListener() ports.CredentialReplacedListener { return m.verifier }

type kicker struct{ m *Module }

func (k kicker) Kick(context.Context) error {
	k.m.kick()
	return nil
}
