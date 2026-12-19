package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: push (internal/feature/push). Push owns the FCM sender integration (firebase messaging behind its own
// interface inside the feature); other features reach it only through PushSender and CheckRequestSender.

// PushSender sends an FCM data message to every registered device of a user: Android gets the data message, iOS the
// alert with the same data. Each device's outcome is counted per type; a token FCM reports UNREGISTERED is removed.
// A user without devices is counted NO_DEVICE and is no error. Without a Firebase key the messages are only logged.
//
// Consumers: social (FriendshipNotificationService), sportqueue (SportNotificationDeliveryService,
// SportAgentBookedNotificationService), moderation (ModerationNoticeService), connections
// (ConnectionNotificationService). No tx: FCM network I/O (Kotlin DeviceService is NOT_SUPPORTED). Mirrors
// DeviceService.sendDataMessageToUser and sendTypedMessageToUser.
type PushSender interface {
	// SendData sends data in the `{type, payload}` envelope with type data.FcmType(). expiresAt is when the message
	// stops being actionable; extraData are top-level data keys next to `recipient_isu`. Mirrors
	// DeviceService.sendDataMessageToUser(userId, FcmPayload, expiresAt, alert, extraData).
	SendData(ctx context.Context, userID uuid.UUID, data wire.FcmPayload, expiresAt time.Time, alert wire.PushAlert,
		extraData map[string]string) error

	// SendTyped sends payload of another feature that is no FcmPayload, with typ in the envelope next to it. Mirrors
	// DeviceService.sendTypedMessageToUser.
	SendTyped(ctx context.Context, userID uuid.UUID, typ string, payload any, expiresAt time.Time,
		alert wire.PushAlert) error
}

// Deliverability tells whether a push can reach a user at all.
//
// Consumer: sportqueue (SportQueueTransitionService picks the attempt executor). Joins the caller's tx (read).
type Deliverability interface {
	// HasDeliverableDevice mirrors DeviceRepository.existsDeliverableByUserId.
	HasDeliverableDevice(ctx context.Context, userID uuid.UUID) (bool, error)
	// HasAlertingIOSDevice covers all iOS targets until passive sport pushes have been verified on a device.
	HasAlertingIOSDevice(ctx context.Context, userID uuid.UUID) (bool, error)
}

// PushProvider is who delivers to a device's token; NONE is a device without a token (Kotlin PushProvider).
type PushProvider string

const (
	PushProviderFCM  PushProvider = "FCM"
	PushProviderNone PushProvider = "NONE"
)

// InstallDevice is the push registration of one app install, as the devices page shows it (the fields of the
// Kotlin Device entity that ConnectionService reads).
type InstallDevice struct {
	DeviceName    string
	PushProvider  PushProvider
	AlertsAllowed bool
	LastLogin     time.Time
}

// InstallDevices are the push registrations by app install.
//
// Consumer: connections (ConnectionService.devices and signOutInstall).
type InstallDevices interface {
	// DevicesByInstall is the user's latest device per install id. Joins the caller's tx (read). Mirrors
	// DeviceService.devicesByInstall.
	DevicesByInstall(ctx context.Context, userID uuid.UUID) (map[uuid.UUID]InstallDevice, error)

	// UnregisterInstall drops the push registration of the user's install; returns the rows removed. Joins the
	// caller's tx. Mirrors DeviceService.unregisterInstall.
	UnregisterInstall(ctx context.Context, userID, installID uuid.UUID) (int, error)
}

// DeviceLastLogin is the device part of a user's last activity.
//
// Consumer: activity (UserLastSeen). Joins the caller's tx (read).
type DeviceLastLogin interface {
	// LastLogin is the latest registration of any of the user's devices; false without a device. Mirrors
	// DeviceService.lastLogin.
	LastLogin(ctx context.Context, userID uuid.UUID) (time.Time, bool, error)

	// LastLoginByUser is LastLogin of every user with a device, in one query. Mirrors DeviceService.lastLoginByUser.
	LastLoginByUser(ctx context.Context) (map[uuid.UUID]time.Time, error)
}

// Admin and statistics (consumed by admin in wave 2).

// PushOutcome is a device's outcome of one push, counted per FCM type (Kotlin PushOutcome).
type PushOutcome string

const (
	PushOutcomeSent      PushOutcome = "SENT"
	PushOutcomeFailed    PushOutcome = "FAILED"
	PushOutcomeTokenGone PushOutcome = "TOKEN_GONE"
	PushOutcomeNoDevice  PushOutcome = "NO_DEVICE"
)

// PushStats is the pushes of a period (Kotlin PushStats): per day sent, failed and token-gone (days with a count
// only), and per FCM type the whole period.
type PushStats struct {
	Sent      []stats.DayCount
	Failed    []stats.DayCount
	TokenGone []stats.DayCount
	Types     []PushTypeStats
}

// PushTypeStats is one FCM type with every PushOutcome a key of Outcomes.
type PushTypeStats struct {
	Type     string
	Outcomes map[PushOutcome]int64
}

// ClientBuildCount is one reported build and its device count; every field but Devices is nil for devices that
// never reported a build (Kotlin push/persistence/ClientBuildCount.kt).
type ClientBuildCount struct {
	Platform     *string
	Distribution *string
	Version      *string
	Build        *int
	Devices      int64
}

// PushAdmin is what admin reads on push devices.
//
// Consumer: admin (AdminServerStatsService, AdminSystemService, AdminDashboardService, AdminUsersService). The
// caller holds a read-only tx. Mirrors PushStatistics.stats and DeviceRepository.
type PushAdmin interface {
	Stats(ctx context.Context, period stats.Period) (PushStats, error)
	CountActiveByClientBuild(ctx context.Context, since time.Time) ([]ClientBuildCount, error)
	CountByLastLoginSince(ctx context.Context, since time.Time) (int64, error)
	CountByPlatform(ctx context.Context) ([]LabelCount, error)
	// CountLastLoginPerDay labels are days of zone (an IANA name) since from.
	CountLastLoginPerDay(ctx context.Context, from time.Time, zone string) ([]LabelCount, error)
	AdminDevices(ctx context.Context, userID uuid.UUID) ([]wire.AdminDevice, error)
}

// PushAccountDeletion is push's part of deleting an account (docs/ops/account-deletion.md).
//
// Consumer: users (account deletion, Kotlin AccountDeletionService). Requires the caller's tx.
type PushAccountDeletion interface {
	// DeleteAccount deletes the account's devices.
	DeleteAccount(ctx context.Context, userID uuid.UUID) error
}

// CheckRequestSender asks the owner's devices to recheck one or more sources. This is the only
// background-only iOS path. No tx: FCM is external I/O. The caller must authorise every kind for
// the connection, rate-limit and coalesce signals before calling, and supply its owner's id.
type CheckRequestSender interface {
	SendCheckRequest(ctx context.Context, userID uuid.UUID, kinds []wire.CheckKind) error
}
