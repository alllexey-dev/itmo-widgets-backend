package connections

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// connectedPushLifetime is how long the new-connection push stays actionable.
const connectedPushLifetime = 12 * time.Hour

// notifier pushes "a new device is connected" to every device of the owner after a claim commits: a check against
// forwarded links. A failure is logged by its type only.
type notifier struct {
	push  ports.PushSender
	clock clock.Clock
	log   *slog.Logger
}

func (n *notifier) connected(ctx context.Context, userID, connectionID uuid.UUID, client wire.ClientType, name string) {
	if n.push == nil {
		return
	}
	now := n.clock.Now()
	payload := wire.DeviceConnectedPayload{ConnectionID: connectionID, Client: string(client), Name: name, ConnectedAt: jsonx.NewInstant(now)}
	alert := wire.PushAlert{
		TitleLocKey: wire.PushLocKeysDeviceConnectedTitle, LocKey: wire.PushLocKeysDeviceConnectedAgent, LocArgs: []string{name},
		CollapseID: "connection-" + connectionID.String(), ThreadID: "connections",
		InterruptionLevel: wire.PushAlertInterruptionLevelActive,
	}
	if client == wire.ClientTypeWeb {
		alert.LocKey, alert.LocArgs = wire.PushLocKeysDeviceConnectedWeb, []string{}
	}
	if err := n.push.SendTyped(db.NoTx(ctx), userID, wire.DeviceConnectedPayloadType, payload, now.Add(connectedPushLifetime), alert); err != nil {
		n.log.Warn("connection notification failed", "error", fmt.Sprintf("%T", err))
	}
}
