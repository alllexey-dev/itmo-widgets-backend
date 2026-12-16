package push

import (
	"context"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
)

// maxTrackedVersions bounds the write throttle's memory; dropping it costs one write per active user.
const maxTrackedVersions = 10_000

// registrationPath records the build on the device it registers (Service.Register), so the hook skips it.
const registrationPath = "/api/device/register-device"

// versionStore is the SQL ClientVersions writes; tests record the calls instead.
type versionStore interface {
	recordClientVersion(ctx context.Context, userID uuid.UUID, v client.ClientVersion, seenAt, staleBefore time.Time) (int64, error)
	insertIosWithoutPush(ctx context.Context, id, userID uuid.UUID, v client.ClientVersion, seenAt time.Time) (int64, error)
}

// ClientVersions keeps the last app build each device reported. Requests carry no device identity, only the user's
// bearer token, so a request's build goes to the user's one device it can belong to; registration names the device
// exactly (Service.Register). An iOS build without push never registers, so its report creates the user's iOS device
// when there is none.
type ClientVersions struct {
	store   versionStore
	clock   clock.Clock
	refresh time.Duration

	mu     sync.Mutex
	recent map[uuid.UUID]reportedVersion
}

// reportedVersion is the last build written for a user.
type reportedVersion struct {
	version client.ClientVersion
	at      time.Time
}

func newClientVersions(store versionStore, c clock.Clock, refresh time.Duration) *ClientVersions {
	return &ClientVersions{store: store, clock: c, refresh: refresh, recent: map[uuid.UUID]reportedVersion{}}
}

// Report stores v unless the same build of the user was written within the refresh interval, so an unchanged build
// reaches the database at most once per interval. No transaction: most calls end at the in-memory check.
func (c *ClientVersions) Report(ctx context.Context, userID uuid.UUID, v client.ClientVersion) error {
	now := c.clock.Now()
	staleBefore := now.Add(-c.refresh)
	c.mu.Lock()
	last, ok := c.recent[userID]
	c.mu.Unlock()
	if ok && last.version == v && last.at.After(staleBefore) {
		return nil
	}
	stored, err := c.store.recordClientVersion(ctx, userID, v, now, staleBefore)
	if err != nil {
		return err
	}
	if stored == 0 && v.Platform == client.AppPlatformIOS {
		if _, err := c.store.insertIosWithoutPush(ctx, uuid.New(), userID, v, now); err != nil {
			return err
		}
	}
	// Only after the write, so a failed one is retried.
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.recent) >= maxTrackedVersions {
		clear(c.recent)
	}
	c.recent[userID] = reportedVersion{version: v, at: now}
	return nil
}

// reportVersionFunc is ClientVersions.Report; hook tests record the calls instead.
type reportVersionFunc func(ctx context.Context, userID uuid.UUID, v client.ClientVersion) error

// versionHook records the X-App-Version of app requests authenticated by an ITMO.ID bearer token. Anonymous and
// connection requests and malformed headers are ignored, and a failure to record never fails the request.
func versionHook(report reportVersionFunc, log *slog.Logger) func(r *http.Request) {
	return func(r *http.Request) {
		p := auth.From(r.Context())
		if !p.IsBearer() || (r.Method == http.MethodPost && r.URL.Path == registrationPath) {
			return
		}
		v := client.ParseClientVersion(r.Header.Get(client.HeaderXAppVersion))
		if v == nil {
			return
		}
		if err := report(r.Context(), p.UserID, *v); err != nil {
			log.Warn("Client version not recorded", "cause", apierr.Describe(err))
		}
	}
}
