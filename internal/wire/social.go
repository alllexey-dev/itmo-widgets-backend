package wire

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"

// FriendshipEvent is what happened to the recipient of a friendship push.
type FriendshipEvent string

const (
	FriendshipEventRequestReceived FriendshipEvent = "REQUEST_RECEIVED"
	FriendshipEventRequestAccepted FriendshipEvent = "REQUEST_ACCEPTED"
)

func (FriendshipEvent) EnumValues() []string { return []string{"REQUEST_RECEIVED", "REQUEST_ACCEPTED"} }

// FriendshipEventPayload is a server-owned wire contract. Identity and capabilities are scoped to the recipient.
type FriendshipEventPayload struct {
	Event      FriendshipEvent      `json:"event"`
	User       UserData             `json:"user"`
	OccurredAt jsonx.OffsetDateTime `json:"occurredAt"`
}

func (FriendshipEventPayload) FcmType() string { return "FRIENDSHIP_EVENT_PAYLOAD" }
