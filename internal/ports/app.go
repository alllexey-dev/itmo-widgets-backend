package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: app (internal/feature/app).

// AppSetting is one `app_settings` row (Kotlin AppSettingEntity).
type AppSetting struct {
	Key       string
	Value     string
	UpdatedAt time.Time
	UpdatedBy *uuid.UUID
}

// AppSettingStore reads and writes single `app_settings` rows for other features. The feature that owns a key
// parses, validates, authorizes and audits it; the store only reads and writes the row.
//
// Consumer: sportqueue (SportAutoSignSettings, the auto-sign limit). Mirrors AppSettingStore.
type AppSettingStore interface {
	// Find is the row of key, nil when there is none. Joins the caller's tx (read). Mirrors AppSettingStore.find.
	Find(ctx context.Context, key string) (*AppSetting, error)

	// Store writes the row of key. Joins the caller's tx. Mirrors AppSettingStore.store.
	Store(ctx context.Context, key, value string, actorID uuid.UUID, at time.Time) error
}

// AppVersion is the release metadata of one platform as admin stores it (Kotlin AppVersionSettings.AppVersion).
type AppVersion struct {
	Latest  string
	Minimum string
	Note    string
}

// AppVersionAdmin is the admin side of the app version settings.
//
// Consumer: admin (AdminSystemService). Mirrors AppVersionSettings.
type AppVersionAdmin interface {
	// Current is the stored or default version of platform. Joins the caller's tx (read).
	Current(ctx context.Context, platform client.AppPlatform) (AppVersion, error)

	// View is the admin view of platform, with whether it is stored and when. Joins the caller's tx (read).
	View(ctx context.Context, platform client.AppPlatform) (wire.AdminAppVersion, error)

	// Store writes the three keys of platform; the caller validates, authorizes and audits. Joins the caller's tx.
	Store(ctx context.Context, platform client.AppPlatform, version AppVersion, actorID uuid.UUID, at time.Time) error
}
