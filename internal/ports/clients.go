package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// Provider: clients (internal/feature/clients). ClientHeader and ClientKind themselves live in
// internal/platform/client (re-homed from clients/model).

// ClientInstall is one client instance of a user as `client_installs` keeps it (Kotlin ClientInstanceEntity).
type ClientInstall struct {
	ID          uuid.UUID
	UserID      uuid.UUID
	Kind        client.ClientKind
	InstanceID  uuid.UUID
	Version     string
	Build       *string
	Channel     *string
	Source      *string
	Commit      *string
	Base        *string
	OS          *string
	Browser     *string
	Custom      bool
	FirstSeenAt time.Time
	LastSeenAt  time.Time
	// ItmoSid is the ITMO.ID session id of an app install, from its id-token sync.
	ItmoSid *string
	// PushSignedOutAt is when another device of the user signed this install out of pushes.
	PushSignedOutAt *time.Time
}

// ClientInstalls are a user's app installs and their push sign-out marks.
//
// Consumer: connections (ConnectionService.devices and signOutInstall).
type ClientInstalls interface {
	// Installs are the user's app installs (ANDROID, IOS), most recently seen first. Joins the caller's tx (read).
	// Mirrors ClientActivityService.installs.
	Installs(ctx context.Context, userID uuid.UUID) ([]ClientInstall, error)

	// HasInstallSession checks whether any app install uses sid. Joins the caller's transaction.
	// Connections may reserve a different session only; no install or owner details leave this port.
	HasInstallSession(ctx context.Context, sid string) (bool, error)

	// MarkPushSignedOut records that the install's push registration was dropped from another device. Joins the
	// caller's tx. Mirrors ClientActivityService.markPushSignedOut.
	MarkPushSignedOut(ctx context.Context, userID, instanceID uuid.UUID) error
}

// PushSignOutClearer clears the sign-out mark of an install that registered a push token again.
//
// Consumer: push (DeviceService.registerOrUpdateDevice). Joins the caller's tx. Mirrors
// ClientActivityService.clearPushSignedOut.
type PushSignOutClearer interface {
	ClearPushSignedOut(ctx context.Context, userID, instanceID uuid.UUID) error
}

// ItmoSessionRecorder stores the ITMO.ID session id of an app install.
//
// Consumer: users (UserController, `PUT /api/users/me/id-token`). Joins the caller's tx (no annotation in Kotlin: a
// single update). Mirrors ClientActivityService.recordItmoSession: nothing happens unless header names an app
// install.
type ItmoSessionRecorder interface {
	RecordItmoSession(ctx context.Context, userID uuid.UUID, header *client.ClientHeader, sid string) error
}

// ClientLastSeen is the client part of a user's last activity (hour precision).
//
// Consumer: activity (UserLastSeen). Joins the caller's tx (read).
type ClientLastSeen interface {
	// LastSeen is the latest request of any of the user's clients; false without one. Mirrors
	// ClientActivityService.lastSeen.
	LastSeen(ctx context.Context, userID uuid.UUID) (time.Time, bool, error)

	// LastSeenByUser is LastSeen of every user with a client, in one query. Mirrors
	// ClientActivityService.lastSeenByUser.
	LastSeenByUser(ctx context.Context) (map[uuid.UUID]time.Time, error)
}

// Admin (consumed by admin in wave 2). Row types mirror the native projections of ClientInstanceRepository.

// ClientKindCount is the instances of one kind seen in the last day, week and month.
type ClientKindCount struct {
	Kind      string
	Active1d  int64
	Active7d  int64
	Active30d int64
}

// ClientBuildGroupCount is the instances of one build group seen since week and month.
type ClientBuildGroupCount struct {
	Kind      string
	Custom    bool
	Version   string
	Channel   *string
	Source    *string
	Active7d  int64
	Active30d int64
}

// ClientPlatformCount is the instances seen since month per OS version (apps, agents) or browser (web).
type ClientPlatformCount struct {
	Kind      string
	Name      *string
	Active30d int64
}

// ClientDayCount is one row of the nightly `stats_clients_daily` rollup.
type ClientDayCount struct {
	Day       jsonx.LocalDate
	Kind      string
	Custom    bool
	Version   string
	Active1d  int64
	Active7d  int64
	Active30d int64
}

// ClientsAdmin is what admin reads on client installs.
//
// Consumer: admin (AdminSystemService, AdminUsersService). The caller holds a read-only tx. Mirrors
// ClientInstanceRepository.
type ClientsAdmin interface {
	CountActiveByKind(ctx context.Context, day, week, month time.Time) ([]ClientKindCount, error)
	CountActiveByBuildGroup(ctx context.Context, week, month time.Time) ([]ClientBuildGroupCount, error)
	CountActiveByPlatform(ctx context.Context, month time.Time) ([]ClientPlatformCount, error)
	Daily(ctx context.Context, from jsonx.LocalDate) ([]ClientDayCount, error)
	// InstancesOf is every client instance of the user (all kinds), most recently seen first. Mirrors
	// ClientInstanceRepository.findByUserIdOrderByLastSeenAtDesc.
	InstancesOf(ctx context.Context, userID uuid.UUID) ([]ClientInstall, error)
}
