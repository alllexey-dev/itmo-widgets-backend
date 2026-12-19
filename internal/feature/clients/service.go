package clients

import (
	"context"
	"crypto/md5"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

const (
	// Refresh is how often an unchanged client reaches the database: last seen has hour precision.
	Refresh = time.Hour
	// Retention is how long an instance stays after its last request.
	Retention = 180 * 24 * time.Hour
	// maxTracked bounds the write throttle's memory; dropping it costs one write per active client.
	maxTracked = 20_000
	// NightlyCron writes yesterday's totals and drops old instances (Europe/Moscow).
	NightlyCron = "0 20 0 * * *"
)

// Service is the clients of signed-in users as their X-Client headers name them (ITMO.Widgets ADR 0034): one row per
// app install or connection, a nightly anonymous total per build group and a 180-day retention.
type Service struct {
	db    *db.DB
	store *store
	clock clock.Clock

	mu     sync.Mutex
	recent map[instanceKey]reported
}

type instanceKey struct {
	kind client.ClientKind
	id   uuid.UUID
}

// reported is the last header written for an instance.
type reported struct {
	userID uuid.UUID
	header headerValue
	at     time.Time
}

// headerValue is a ClientHeader by value, so two headers compare with ==.
type headerValue struct {
	kind                                              client.ClientKind
	version                                           string
	build, channel, source, commit, base, os, browser opt
	install                                           uuid.UUID
	hasInstall                                        bool
}

type opt struct {
	set   bool
	value string
}

func optOf(s *string) opt {
	if s == nil {
		return opt{}
	}
	return opt{true, *s}
}

func valueOf(h client.ClientHeader) headerValue {
	v := headerValue{
		kind: h.Kind, version: h.Version, build: optOf(h.Build), channel: optOf(h.Channel), source: optOf(h.Source),
		commit: optOf(h.Commit), base: optOf(h.Base), os: optOf(h.OS), browser: optOf(h.Browser),
	}
	if h.Install != nil {
		v.install, v.hasInstall = *h.Install, true
	}
	return v
}

// NewService is the service over d.
func NewService(d *db.DB, c clock.Clock) *Service {
	return &Service{db: d, store: &store{db: d}, clock: c, recent: map[instanceKey]reported{}}
}

var (
	_ ports.ClientInstalls      = (*Service)(nil)
	_ ports.PushSignOutClearer  = (*Service)(nil)
	_ ports.ItmoSessionRecorder = (*Service)(nil)
	_ ports.ClientLastSeen      = (*Service)(nil)
	_ ports.ClientsAdmin        = (*Service)(nil)
)

// Report records what the header of an instance said now. An unchanged header of the same user reaches the database
// at most once per Refresh; most calls end at the in-memory check without a connection.
func (s *Service) Report(ctx context.Context, userID uuid.UUID, kind client.ClientKind, instanceID uuid.UUID, h client.ClientHeader) error {
	now := s.clock.Now()
	key := instanceKey{kind, instanceID}
	value := valueOf(h)
	s.mu.Lock()
	last, ok := s.recent[key]
	s.mu.Unlock()
	if ok && last.userID == userID && last.header == value && last.at.After(now.Add(-Refresh)) {
		return nil
	}
	if _, err := s.store.upsert(ctx, userID, kind, instanceID, h, now); err != nil {
		return err
	}
	// Only after the write, so a failed one is retried.
	s.mu.Lock()
	if len(s.recent) >= maxTracked {
		clear(s.recent)
	}
	s.recent[key] = reported{userID: userID, header: value, at: now}
	s.mu.Unlock()
	return nil
}

// Installs are the user's app installs, most recently seen first.
func (s *Service) Installs(ctx context.Context, userID uuid.UUID) ([]ports.ClientInstall, error) {
	var out []ports.ClientInstall
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		all, err := s.store.byUser(ctx, userID)
		for _, c := range all {
			if c.Kind.IsApp() {
				out = append(out, c)
			}
		}
		return err
	})
	return out, err
}

// InstancesOf is every instance of the user, all kinds, most recently seen first.
func (s *Service) InstancesOf(ctx context.Context, userID uuid.UUID) ([]ports.ClientInstall, error) {
	return s.store.byUser(ctx, userID)
}

// RecordItmoSession stores the ITMO.ID session id of an app install that names itself in X-Client
// (`PUT /api/users/me/id-token`); nothing happens unless the header names an app install.
func (s *Service) RecordItmoSession(ctx context.Context, userID uuid.UUID, h *client.ClientHeader, sid string) error {
	if h == nil || !h.Kind.IsApp() || h.Install == nil {
		return nil
	}
	_, err := s.store.recordItmoSession(ctx, userID, h.Kind, *h.Install, sid)
	return err
}

// HasInstallSession reports only whether the id is already in use by an app install.
func (s *Service) HasInstallSession(ctx context.Context, sid string) (bool, error) {
	return s.store.hasInstallSession(ctx, sid)
}

// MarkPushSignedOut records that another device dropped the push registration of the user's app install.
func (s *Service) MarkPushSignedOut(ctx context.Context, userID, instanceID uuid.UUID) error {
	_, err := s.store.markPushSignedOut(ctx, userID, instanceID, s.clock.Now())
	return err
}

// ClearPushSignedOut clears the mark once the install registered a push token again.
func (s *Service) ClearPushSignedOut(ctx context.Context, userID, instanceID uuid.UUID) error {
	_, err := s.store.clearPushSignedOut(ctx, userID, instanceID)
	return err
}

// LastSeen is the latest request of any client of the user, with the hour precision of Refresh.
func (s *Service) LastSeen(ctx context.Context, userID uuid.UUID) (time.Time, bool, error) {
	return s.store.lastSeen(ctx, userID)
}

// LastSeenByUser is LastSeen of every user with a client, in one query.
func (s *Service) LastSeenByUser(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	return s.store.lastSeenByUser(ctx)
}

func (s *Service) CountActiveByKind(ctx context.Context, day, week, month time.Time) ([]ports.ClientKindCount, error) {
	return s.store.countActiveByKind(ctx, day, week, month)
}

func (s *Service) CountActiveByBuildGroup(ctx context.Context, week, month time.Time) ([]ports.ClientBuildGroupCount, error) {
	return s.store.countActiveByBuildGroup(ctx, week, month)
}

func (s *Service) CountActiveByPlatform(ctx context.Context, month time.Time) ([]ports.ClientPlatformCount, error) {
	return s.store.countActiveByPlatform(ctx, month)
}

func (s *Service) Daily(ctx context.Context, from jsonx.LocalDate) ([]ports.ClientDayCount, error) {
	return s.store.daily(ctx, from)
}

// Nightly writes yesterday's totals (Moscow) as of now, then drops the instances unseen for Retention. The two
// writes commit apart, as in Kotlin.
func (s *Service) Nightly(ctx context.Context) error {
	now := s.clock.Now()
	day := jsonx.DateOf(now.In(clock.Moscow)).AddDays(-1)
	if _, err := s.store.writeDaily(ctx, day, now.Add(-24*time.Hour), now.Add(-7*24*time.Hour), now.Add(-30*24*time.Hour)); err != nil {
		return err
	}
	_, err := s.store.deleteSeenBefore(ctx, now.Add(-Retention))
	return err
}

// LegacyInstance is the one instance an app from before `install` stands for, one per user and platform: Java's
// UUID.nameUUIDFromBytes of "legacy:<userId>:<KIND>", so the rows Kotlin wrote keep their ids.
func LegacyInstance(userID uuid.UUID, kind client.ClientKind) uuid.UUID {
	sum := md5.Sum([]byte("legacy:" + userID.String() + ":" + string(kind)))
	sum[6] = sum[6]&0x0f | 0x30
	sum[8] = sum[8]&0x3f | 0x80
	return uuid.UUID(sum)
}
