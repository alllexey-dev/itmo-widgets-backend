package clients

import (
	"context"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
)

// reportFunc is Service.Report; hook tests record the calls instead.
type reportFunc func(ctx context.Context, userID uuid.UUID, kind client.ClientKind, instanceID uuid.UUID, h client.ClientHeader) error

// activityHook records the client of every authenticated request (ADR 0034). The credential picks the instance: a
// connection its id (kind of its client, from the header; an agent without one from its User-Agent), an app bearer
// token the header's `install`. Apps from before X-Client are recorded from X-App-Version (one instance per user and
// platform). Anonymous requests are not recorded and a failure never fails the request.
func activityHook(report reportFunc, log *slog.Logger) httpx.Hook {
	return func(r *http.Request) {
		p := auth.From(r.Context())
		if p == nil {
			return
		}
		kind, instance, header, ok := targetOf(r, p)
		if !ok {
			return
		}
		if err := report(r.Context(), p.UserID, kind, instance, header); err != nil {
			log.Warn("Client not recorded", "cause", apierr.Describe(err))
		}
	}
}

// targetOf picks the instance of an authenticated request and the header it is recorded with; false when there is
// nothing to record.
func targetOf(r *http.Request, p *auth.Principal) (client.ClientKind, uuid.UUID, client.ClientHeader, bool) {
	header := client.ParseClientHeader(r.Header.Get(client.HeaderXClient))
	if c := p.Connection; c != nil {
		kind, ok := client.ClientKindFromWire(c.Client)
		if !ok {
			return "", uuid.Nil, client.ClientHeader{}, false
		}
		reported := header
		if reported == nil || reported.Kind != kind {
			reported = nil
			if kind == client.ClientKindAgent {
				reported = client.ClientHeaderFromAgentUserAgent(r.Header.Get("User-Agent"))
			}
		}
		if reported == nil {
			return "", uuid.Nil, client.ClientHeader{}, false
		}
		return kind, c.ConnectionID, *reported, true
	}
	app := header
	if app == nil || !app.Kind.IsApp() {
		app = legacyHeader(r.Header.Get(client.HeaderXAppVersion))
	}
	if app == nil {
		return "", uuid.Nil, client.ClientHeader{}, false
	}
	instance := LegacyInstance(p.UserID, app.Kind)
	if app.Install != nil {
		instance = *app.Install
	}
	return app.Kind, instance, *app, true
}

// legacyHeader is the X-Client equivalent of an X-App-Version header: the platform as the kind, the distribution as
// the channel.
func legacyHeader(value string) *client.ClientHeader {
	v := client.ParseClientVersion(value)
	if v == nil {
		return nil
	}
	build := strconv.Itoa(v.Build)
	channel := v.Distribution
	return &client.ClientHeader{Kind: client.ClientKind(v.Platform), Version: v.Version, Build: &build, Channel: &channel}
}
