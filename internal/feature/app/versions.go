package app

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Keys are the app_settings keys of one platform's version metadata.
type Keys struct {
	Latest  string
	Minimum string
	Note    string
}

func (k Keys) all() []string { return []string{k.Latest, k.Minimum, k.Note} }

var (
	AndroidKeys = Keys{Latest: "app.latest", Minimum: "app.minimum", Note: "app.note"}
	IOSKeys     = Keys{Latest: "app.ios.latest", Minimum: "app.ios.minimum", Note: "app.ios.note"}
)

// KeysOf are the keys of platform.
func KeysOf(platform client.AppPlatform) Keys {
	if platform == client.AppPlatformIOS {
		return IOSKeys
	}
	return AndroidKeys
}

// Versions is the version metadata per platform: stored app_settings keys win key by key, absent keys fall back to
// the environment.
type Versions struct {
	rows     rowSource
	fallback config.App
}

// rowSource is where the rows live: the store, or an in-memory one in handler tests.
type rowSource interface {
	findAll(ctx context.Context, keys []string) ([]ports.AppSetting, error)
	storeAll(ctx context.Context, settings []ports.AppSetting) error
}

var _ ports.AppVersionAdmin = (*Versions)(nil)

// NewVersions reads store with the environment fallback.
func NewVersions(store *Store, fallback config.App) *Versions {
	return &Versions{rows: store, fallback: fallback}
}

// Current is the stored or default version of platform.
func (v *Versions) Current(ctx context.Context, platform client.AppPlatform) (ports.AppVersion, error) {
	view, err := v.View(ctx, platform)
	if err != nil {
		return ports.AppVersion{}, err
	}
	return ports.AppVersion{Latest: view.Latest, Minimum: view.Minimum, Note: view.Note}, nil
}

// View is the admin view of platform: the values, whether any key is stored and when the newest one was.
func (v *Versions) View(ctx context.Context, platform client.AppPlatform) (wire.AdminAppVersion, error) {
	keys := KeysOf(platform)
	rows, err := v.rows.findAll(ctx, keys.all())
	if err != nil {
		return wire.AdminAppVersion{}, err
	}
	stored := map[string]ports.AppSetting{}
	var updatedAt *time.Time
	for _, r := range rows {
		stored[r.Key] = r
		if updatedAt == nil || r.UpdatedAt.After(*updatedAt) {
			at := r.UpdatedAt
			updatedAt = &at
		}
	}
	fallback := v.fallbackOf(platform)
	value := func(key, def string) string {
		if r, ok := stored[key]; ok {
			return r.Value
		}
		return def
	}
	return wire.AdminAppVersion{
		Latest:     value(keys.Latest, fallback.Version),
		Minimum:    value(keys.Minimum, fallback.MinVersion),
		Note:       value(keys.Note, fallback.Note),
		Overridden: len(stored) > 0,
		UpdatedAt:  jsonx.InstantPtr(updatedAt),
	}, nil
}

// Store writes all three keys of platform; the caller validates, authorizes and audits.
func (v *Versions) Store(ctx context.Context, platform client.AppPlatform, version ports.AppVersion, actorID uuid.UUID, at time.Time) error {
	keys := KeysOf(platform)
	actor := actorID
	return v.rows.storeAll(ctx, []ports.AppSetting{
		{Key: keys.Latest, Value: version.Latest, UpdatedAt: at, UpdatedBy: &actor},
		{Key: keys.Minimum, Value: version.Minimum, UpdatedAt: at, UpdatedBy: &actor},
		{Key: keys.Note, Value: version.Note, UpdatedAt: at, UpdatedBy: &actor},
	})
}

func (v *Versions) fallbackOf(platform client.AppPlatform) config.AppPlatformVersion {
	if platform == client.AppPlatformIOS {
		return v.fallback.IOS
	}
	return v.fallback.Android
}
