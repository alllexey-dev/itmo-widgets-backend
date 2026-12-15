package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var _ wire.FcmPayload = wire.FriendshipEventPayload{}

func TestFriendsFixtures(t *testing.T) {
	contract.RoundTripHTTP[wire.UserProfile](t, "http/friends/sendFriendRequest.json")
	contract.RoundTripHTTP[wire.UserProfile](t, "http/friends/acceptFriendRequest.json")
	contract.RoundTripHTTP[wire.UserProfile](t, "http/friends/rejectFriendRequest.json")
	contract.RoundTripHTTP[wire.UserProfile](t, "http/friends/cancelFriendRequest.json")
	contract.RoundTripHTTP[wire.UserProfile](t, "http/friends/removeFriend.json")
	contract.RoundTripHTTP[[]wire.UserProfile](t, "http/friends/friends.json")
	contract.RoundTripHTTP[[]wire.UserProfile](t, "http/friends/incomingFriendRequests.json")
	contract.RoundTripHTTP[[]wire.UserProfile](t, "http/friends/outgoingFriendRequests.json")
}

func TestFriendshipEventPayloadFixture(t *testing.T) {
	payload := contract.RoundTripFCM[wire.FriendshipEventPayload](t, "fcm/FRIENDSHIP_EVENT_PAYLOAD.json")
	if payload.Event != wire.FriendshipEventRequestReceived {
		t.Errorf("event = %q", payload.Event)
	}
	if _, offset := payload.OccurredAt.Zone(); offset != 3*60*60 {
		t.Errorf("occurredAt lost its offset: %s", payload.OccurredAt)
	}

	// The envelope Backend sends is the one the fixture carries: the type of the payload and the payload itself.
	got, err := jsonx.MarshalOmitNull(wire.FcmTypedWrapper[wire.FriendshipEventPayload]{Type: payload.FcmType(), Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	want, err := jsonx.MarshalOmitNull(contract.FCMData[wire.FriendshipEventPayload]{Type: "FRIENDSHIP_EVENT_PAYLOAD", Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	if err := contract.Equal(want, got); err != nil {
		t.Errorf("envelope differs: %v", err)
	}
}
