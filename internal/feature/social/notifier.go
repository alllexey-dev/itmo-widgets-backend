package social

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// PushLifetime: a friendship event older than this is no longer news; the app shows the state on its next refresh.
const PushLifetime = 12 * time.Hour

// Notifier delivers friendship notices (ports.FriendshipNotifier): to every device of the recipient and, when the
// recipient has a live agent with friends:read, as an agent event. It holds no transaction around the network.
type Notifier struct {
	db      *db.DB
	users   ports.UserReader
	privacy ports.Privacy
	friends ports.FriendReader
	push    ports.PushSender
	agents  ports.AgentReachability
	events  ports.AgentEvents
}

// Deliver sends the push a notice owes unless the friendship moved on since: a request already answered or a
// friendship already removed is no news. Errors carry no payload.
func (n *Notifier) Deliver(ctx context.Context, notice ports.FriendshipNotice) error {
	payload, err := n.currentPayload(ctx, notice)
	if err != nil || payload == nil {
		return err
	}
	expiresAt := notice.OccurredAt.Add(PushLifetime)
	if err := n.push.SendData(ctx, notice.RecipientID, *payload, expiresAt, alert(*payload), nil); err != nil {
		return err
	}
	live, err := n.agents.IsLive(ctx, notice.RecipientID, wire.ConnectionScopeFriendsRead)
	if err != nil || !live {
		return err
	}
	key := fmt.Sprintf("friend:%s:%d:%d", notice.Event, notice.ActorISU, notice.OccurredAt.Unix())
	_, err = n.events.Append(ctx, notice.RecipientID, payload.FcmType(), key, *payload, expiresAt)
	return err
}

// currentPayload reads the recipient, the actor and their relation in one short read transaction, never around the
// network; nil when the relation is no longer the one the notice announces.
func (n *Notifier) currentPayload(ctx context.Context, notice ports.FriendshipNotice) (*wire.FriendshipEventPayload, error) {
	var out *wire.FriendshipEventPayload
	err := n.db.InReadTx(ctx, func(ctx context.Context) error {
		recipient, err := n.users.User(ctx, notice.RecipientID)
		if err != nil {
			return err
		}
		actor, err := n.users.UserByISU(ctx, notice.ActorISU)
		if err != nil {
			return err
		}
		expected := wire.RelationshipStateFriends
		if notice.Event == wire.FriendshipEventRequestReceived {
			expected = wire.RelationshipStateIncoming
		}
		rel, err := n.friends.Relation(ctx, recipient.ISU, actor.ISU)
		if err != nil || rel.State != expected {
			return err
		}
		data, err := n.privacy.UserDataFor(ctx, recipient, actor)
		if err != nil {
			return err
		}
		// The payload leaves through FCM and to agents: the birthday stays in the answers of the API.
		data.Birthday = nil
		out = &wire.FriendshipEventPayload{Event: notice.Event, User: data, OccurredAt: jsonx.NewOffsetDateTime(notice.OccurredAt)}
		return nil
	})
	return out, err
}

// alert mirrors Android's FriendshipPushHandler: the friends title and the event text naming the actor.
func alert(payload wire.FriendshipEventPayload) wire.PushAlert {
	locKey := wire.PushLocKeysFriendAccepted
	if payload.Event == wire.FriendshipEventRequestReceived {
		locKey = wire.PushLocKeysFriendRequest
	}
	name := strings.TrimSpace(payload.User.Name)
	if name == "" {
		name = strconv.Itoa(payload.User.ISU)
	}
	return wire.PushAlert{
		TitleLocKey:       wire.PushLocKeysFriendsTitle,
		LocKey:            locKey,
		LocArgs:           []string{name},
		CollapseID:        "friend-" + strconv.Itoa(payload.User.ISU),
		ThreadID:          "friends",
		InterruptionLevel: wire.PushAlertInterruptionLevelActive,
	}
}
