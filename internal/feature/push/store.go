package push

import (
	"context"
	"errors"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// device is one row of push_devices: the push registration of one app on one phone.
type device struct {
	ID       uuid.UUID
	UserID   uuid.UUID
	FCMToken *string // nil for a device created from an X-App-Version report of a build without push
	Name     string
	// LastLogin is the latest registration.
	LastLogin     time.Time
	Platform      client.AppPlatform
	AlertsAllowed bool
	// The last X-App-Version the device sent; all five are nil until the first report, but a registration body may
	// set AppVersion alone.
	AppVersion       *string
	AppBuild         *int
	AppPlatform      *client.AppPlatform
	AppDistribution  *string
	AppVersionSeenAt *time.Time
	Provider         ports.PushProvider
	// InstallID is the app install that registered the device (X-Client `install`).
	InstallID *uuid.UUID
}

func (d *device) usePushToken(token string) {
	d.FCMToken = &token
	d.Provider = ports.PushProviderFCM
}

func (d *device) reportClientVersion(v client.ClientVersion, seenAt time.Time) {
	version, build, platform, distribution := v.Version, v.Build, v.Platform, v.Distribution
	d.AppVersion, d.AppBuild, d.AppPlatform, d.AppDistribution = &version, &build, &platform, &distribution
	d.AppVersionSeenAt = &seenAt
}

// target is one device a push goes to. Its token never goes into a log line.
type target struct {
	deviceID uuid.UUID
	token    string
	platform client.AppPlatform
}

// store is the SQL of push_devices. Every method runs in the transaction of ctx or, without one, as its own
// statement.
type store struct {
	db *db.DB
}

// deliverable is the SQL condition of a device a push reaches: every one with a token but an iOS device whose user
// turned alerts off.
const deliverable = `fcm_token IS NOT NULL AND (alerts_allowed OR platform <> 'IOS')`

// ofReportedPlatform is the device a report of $platform names: the platform it last reported, or else the one it
// registered with.
const ofReportedPlatform = `COALESCE(app_platform, platform) = $4`

const deviceColumns = `id, user_id, fcm_token, device_name, last_login, platform, alerts_allowed, app_version, app_build,
	app_platform, app_distribution, app_version_seen_at, push_provider, install_id`

func scanDevice(row pgx.CollectableRow) (device, error) {
	var d device
	var platform, provider string
	var appPlatform *string
	err := row.Scan(&d.ID, &d.UserID, &d.FCMToken, &d.Name, &d.LastLogin, &platform, &d.AlertsAllowed, &d.AppVersion,
		&d.AppBuild, &appPlatform, &d.AppDistribution, &d.AppVersionSeenAt, &provider, &d.InstallID)
	d.Platform, d.Provider = client.AppPlatform(platform), ports.PushProvider(provider)
	if appPlatform != nil {
		p := client.AppPlatform(*appPlatform)
		d.AppPlatform = &p
	}
	d.LastLogin = d.LastLogin.UTC()
	if d.AppVersionSeenAt != nil {
		at := d.AppVersionSeenAt.UTC()
		d.AppVersionSeenAt = &at
	}
	return d, err
}

func (s *store) devices(ctx context.Context, where string, args ...any) ([]device, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+deviceColumns+` FROM push_devices WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanDevice)
}

func (s *store) one(ctx context.Context, where string, args ...any) (*device, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT `+deviceColumns+` FROM push_devices WHERE `+where+` LIMIT 1`, args...)
	if err != nil {
		return nil, err
	}
	d, err := pgx.CollectOneRow(rows, scanDevice)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func (s *store) byToken(ctx context.Context, token string) (*device, error) {
	return s.one(ctx, `fcm_token = $1`, token)
}

// ofInstall is a device the install registered; the latest one if there are several.
func (s *store) ofInstall(ctx context.Context, userID, installID uuid.UUID) (*device, error) {
	return s.one(ctx, `user_id = $1 AND install_id = $2 ORDER BY last_login DESC, id`, userID, installID)
}

// withoutToken is the user's device of platform that has no push token yet; at most one
// (uq_devices_user_platform_without_push).
func (s *store) withoutToken(ctx context.Context, userID uuid.UUID, platform client.AppPlatform) (*device, error) {
	return s.one(ctx, `user_id = $1 AND platform = $2 AND fcm_token IS NULL`, userID, string(platform))
}

func (s *store) withInstall(ctx context.Context, userID uuid.UUID) ([]device, error) {
	return s.devices(ctx, `user_id = $1 AND install_id IS NOT NULL`, userID)
}

func (s *store) all(ctx context.Context) ([]device, error) {
	return s.devices(ctx, `true ORDER BY last_login, id`)
}

func appPlatformArg(p *client.AppPlatform) *string {
	if p == nil {
		return nil
	}
	v := string(*p)
	return &v
}

func (s *store) insert(ctx context.Context, d *device, createdAt time.Time) error {
	_, err := s.db.Q(ctx).Exec(ctx, `
		INSERT INTO push_devices (id, user_id, fcm_token, device_name, last_login, platform, alerts_allowed, app_version,
			app_build, app_platform, app_distribution, app_version_seen_at, push_provider, install_id, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15)`,
		d.ID, d.UserID, d.FCMToken, d.Name, d.LastLogin, string(d.Platform), d.AlertsAllowed, d.AppVersion, d.AppBuild,
		appPlatformArg(d.AppPlatform), d.AppDistribution, d.AppVersionSeenAt, string(d.Provider), d.InstallID, createdAt)
	return err
}

func (s *store) update(ctx context.Context, d *device) error {
	_, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE push_devices SET user_id = $2, fcm_token = $3, device_name = $4, last_login = $5, platform = $6,
			alerts_allowed = $7, app_version = $8, app_build = $9, app_platform = $10, app_distribution = $11,
			app_version_seen_at = $12, push_provider = $13, install_id = $14
		WHERE id = $1`,
		d.ID, d.UserID, d.FCMToken, d.Name, d.LastLogin, string(d.Platform), d.AlertsAllowed, d.AppVersion, d.AppBuild,
		appPlatformArg(d.AppPlatform), d.AppDistribution, d.AppVersionSeenAt, string(d.Provider), d.InstallID)
	return err
}

// deleteOwned removes the device of token only when userID owns it.
func (s *store) deleteOwned(ctx context.Context, userID uuid.UUID, token string) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM push_devices WHERE fcm_token = $1 AND user_id = $2`, token, userID)
	return tag.RowsAffected(), err
}

func (s *store) deleteByInstall(ctx context.Context, userID, installID uuid.UUID) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM push_devices WHERE user_id = $1 AND install_id = $2`, userID, installID)
	return tag.RowsAffected(), err
}

func (s *store) deliverable(ctx context.Context, userID uuid.UUID) ([]target, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT id, fcm_token, platform FROM push_devices WHERE user_id = $1 AND `+deliverable,
		userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (target, error) {
		var t target
		var platform string
		err := row.Scan(&t.deviceID, &t.token, &platform)
		t.platform = client.AppPlatform(platform)
		return t, err
	})
}

func (s *store) existsDeliverable(ctx context.Context, userID uuid.UUID) (bool, error) {
	var exists bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM push_devices WHERE user_id = $1 AND `+deliverable+`)`,
		userID).Scan(&exists)
	return exists, err
}

func (s *store) existsAlertingIOS(ctx context.Context, userID uuid.UUID) (bool, error) {
	var exists bool
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM push_devices
		WHERE user_id = $1 AND platform = 'IOS' AND `+deliverable+`)`, userID).Scan(&exists)
	return exists, err
}

// deleteIfTokenMatches removes a device only while it still holds token: a registration that took the row over in
// the meantime keeps it.
func (s *store) deleteIfTokenMatches(ctx context.Context, deviceID uuid.UUID, token string) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `DELETE FROM push_devices WHERE id = $1 AND fcm_token = $2`, deviceID, token)
	return tag.RowsAffected(), err
}

func (s *store) countByPlatform(ctx context.Context) ([]ports.LabelCount, error) {
	return s.labelCounts(ctx, `SELECT platform, COUNT(*) FROM push_devices GROUP BY platform`)
}

// countLastLoginPerDay is the devices by the calendar day in zone of their latest login, since from.
func (s *store) countLastLoginPerDay(ctx context.Context, from time.Time, zone string) ([]ports.LabelCount, error) {
	return s.labelCounts(ctx, `
		SELECT to_char(CAST(last_login AT TIME ZONE $2 AS date), 'YYYY-MM-DD'), COUNT(*)
		FROM push_devices WHERE last_login >= $1 GROUP BY 1`, from, zone)
}

func (s *store) labelCounts(ctx context.Context, sql string, args ...any) ([]ports.LabelCount, error) {
	rows, err := s.db.Q(ctx).Query(ctx, sql, args...)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.LabelCount, error) {
		var c ports.LabelCount
		err := row.Scan(&c.Label, &c.Total)
		return c, err
	})
}

func (s *store) countLastLoginSince(ctx context.Context, since time.Time) (int64, error) {
	var n int64
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT COUNT(*) FROM push_devices WHERE last_login >= $1`, since).Scan(&n)
	return n, err
}

func (s *store) adminDevices(ctx context.Context, userID uuid.UUID) ([]wire.AdminDevice, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT device_name, last_login, app_version, app_build, app_platform, app_distribution, app_version_seen_at,
			platform
		FROM push_devices WHERE user_id = $1 ORDER BY last_login DESC`, userID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (wire.AdminDevice, error) {
		var d wire.AdminDevice
		var lastLogin time.Time
		var seenAt *time.Time
		var appPlatform *string
		var platform string
		err := row.Scan(&d.Name, &lastLogin, &d.AppVersion, &d.AppBuild, &appPlatform, &d.AppDistribution, &seenAt,
			&platform)
		d.LastLogin = jsonx.NewInstant(lastLogin)
		d.AppVersionSeenAt = jsonx.InstantPtr(seenAt)
		if appPlatform != nil {
			p := client.AppPlatform(*appPlatform)
			d.AppPlatform = &p
		}
		d.Platform = client.AppPlatform(platform)
		return d, err
	})
}

func (s *store) lastLogin(ctx context.Context, userID uuid.UUID) (*time.Time, error) {
	var at *time.Time
	err := s.db.Q(ctx).QueryRow(ctx, `SELECT MAX(last_login) FROM push_devices WHERE user_id = $1`, userID).Scan(&at)
	if at != nil {
		utc := at.UTC()
		at = &utc
	}
	return at, err
}

func (s *store) lastLoginByUser(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `SELECT user_id, MAX(last_login) FROM push_devices GROUP BY user_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[uuid.UUID]time.Time{}
	for rows.Next() {
		var id uuid.UUID
		var at time.Time
		if err := rows.Scan(&id, &at); err != nil {
			return nil, err
		}
		out[id] = at.UTC()
	}
	return out, rows.Err()
}

// recordClientVersion stores a reported build on the one device of userID it can belong to: a device that last
// reported its platform, or that never reported and registered with it (every device registered before the header
// existed is an Android one). With no such device, or with two, nothing is written. A device that already holds the
// same build seen after staleBefore is not rewritten. Returns the updated rows, 0 or 1.
func (s *store) recordClientVersion(ctx context.Context, userID uuid.UUID, v client.ClientVersion, seenAt, staleBefore time.Time) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `
		UPDATE push_devices d SET app_version = $2, app_build = $3, app_platform = $4, app_distribution = $5,
			app_version_seen_at = $6
		WHERE d.user_id = $1 AND `+ofReportedPlatform+`
		  AND (SELECT COUNT(*) FROM push_devices WHERE user_id = $1 AND `+ofReportedPlatform+`) = 1
		  AND (
		      d.app_version_seen_at IS NULL OR d.app_version_seen_at <= $7
		      OR d.app_version IS DISTINCT FROM $2 OR d.app_build IS DISTINCT FROM $3
		      OR d.app_distribution IS DISTINCT FROM $5
		  )`,
		userID, v.Version, v.Build, string(v.Platform), v.Distribution, seenAt, staleBefore)
	return tag.RowsAffected(), err
}

// iosDeviceName is shown to admins until a registration names the model; a request carries no device name.
const iosDeviceName = "iOS, no push token"

// insertIosWithoutPush creates the iOS device of userID from its first reported build when the user has no iOS
// device: a build without push never registers. The row has no push token and no alerts, so no delivery picks it; a
// later registration with a token takes it over. Returns the inserted rows, 0 or 1.
func (s *store) insertIosWithoutPush(ctx context.Context, id, userID uuid.UUID, v client.ClientVersion, seenAt time.Time) (int64, error) {
	tag, err := s.db.Q(ctx).Exec(ctx, `
		INSERT INTO push_devices (id, user_id, fcm_token, push_provider, device_name, last_login, created_at, platform,
			alerts_allowed, app_version, app_build, app_platform, app_distribution, app_version_seen_at)
		SELECT $1, $2, NULL, 'NONE', $3, $4, $4, 'IOS', false, $5, $6, 'IOS', $7, $4
		WHERE NOT EXISTS (SELECT 1 FROM push_devices WHERE user_id = $2 AND COALESCE(app_platform, platform) = 'IOS')
		ON CONFLICT DO NOTHING`,
		id, userID, iosDeviceName, seenAt, v.Version, v.Build, v.Distribution)
	return tag.RowsAffected(), err
}

// countActiveByClientBuild is the devices active since since, by the build they last reported. A device is active
// when it registered or reported a build since then; devices that never reported form the row whose columns are all
// nil.
func (s *store) countActiveByClientBuild(ctx context.Context, since time.Time) ([]ports.ClientBuildCount, error) {
	rows, err := s.db.Q(ctx).Query(ctx, `
		SELECT app_platform, app_distribution, app_version, app_build, COUNT(*)
		FROM push_devices
		WHERE GREATEST(last_login, app_version_seen_at) >= $1
		GROUP BY app_platform, app_distribution, app_version, app_build`, since)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, func(row pgx.CollectableRow) (ports.ClientBuildCount, error) {
		var c ports.ClientBuildCount
		err := row.Scan(&c.Platform, &c.Distribution, &c.Version, &c.Build, &c.Devices)
		return c, err
	})
}
