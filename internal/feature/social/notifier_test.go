package social

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var moscow = time.FixedZone("MSK", 3*3600)

// notice is what a change of the pair owes the first user, with the state that makes it current: the second user
// asked the first, or the first asked and the second accepted.
func (f *fixture) notice(t *testing.T, event wire.FriendshipEvent) ports.FriendshipNotice {
	t.Helper()
	ctx := context.Background()
	var err error
	if event == wire.FriendshipEventRequestReceived {
		_, err = f.s.SendRequest(ctx, second, first)
	} else if _, err = f.s.SendRequest(ctx, first, second); err == nil {
		_, err = f.s.AcceptRequest(ctx, second, first)
	}
	if err != nil {
		t.Fatal(err)
	}
	return ports.FriendshipNotice{RecipientID: f.ids[first], ActorISU: second, Event: event,
		OccurredAt: time.Date(2026, 9, 15, 10, 0, 0, 0, moscow)}
}

func TestThePushCarriesTheActorAsTheRecipientSeesItAndTheEventTime(t *testing.T) {
	for _, event := range []wire.FriendshipEvent{wire.FriendshipEventRequestReceived, wire.FriendshipEventRequestAccepted} {
		f := setup(t)
		n := f.notice(t, event)
		f.privacy.data[second] = wire.UserData{ISU: second, Name: "Actor", Groups: []wire.GroupData{},
			Capabilities: wire.UserCapabilities{CanViewSchedule: true}}
		if err := f.m.Notifier().Deliver(context.Background(), n); err != nil {
			t.Fatal(err)
		}
		if len(f.pushes.sent) != 1 {
			t.Fatalf("%+v", f.pushes.sent)
		}
		got := f.pushes.sent[0]
		payload := got.data.(wire.FriendshipEventPayload)
		text := wire.PushLocKeysFriendAccepted
		if event == wire.FriendshipEventRequestReceived {
			text = wire.PushLocKeysFriendRequest
		}
		alert := wire.PushAlert{TitleLocKey: "notification_channel_friends", LocKey: text, LocArgs: []string{"Actor"},
			CollapseID: "friend-100002", ThreadID: "friends", InterruptionLevel: wire.PushAlertInterruptionLevelActive}
		if got.user != f.ids[first] || payload.Event != event || payload.User.ISU != second || !payload.User.Capabilities.CanViewSchedule ||
			payload.User.Capabilities.CanViewSport || payload.OccurredAt.String() != "2026-09-15T10:00:00+03:00" ||
			!got.expiresAt.Equal(n.OccurredAt.Add(12*time.Hour)) || got.data.FcmType() != "FRIENDSHIP_EVENT_PAYLOAD" ||
			got.inTx || alert.LocKey != got.alert.LocKey || alert.TitleLocKey != got.alert.TitleLocKey || got.alert.LocArgs[0] != "Actor" ||
			got.alert.CollapseID != alert.CollapseID || got.alert.ThreadID != alert.ThreadID || got.alert.InterruptionLevel != alert.InterruptionLevel {
			t.Fatalf("%s: %+v", event, got)
		}
	}
}

func TestAPushNeverCarriesTheBirthdayAFriendShares(t *testing.T) {
	f := setup(t)
	n := f.notice(t, wire.FriendshipEventRequestAccepted)
	birthday := "03-12"
	f.privacy.data[second] = wire.UserData{ISU: second, Name: "Actor", Groups: []wire.GroupData{}, Birthday: &birthday}
	if err := f.m.Notifier().Deliver(context.Background(), n); err != nil {
		t.Fatal(err)
	}
	if p := f.pushes.sent[0].data.(wire.FriendshipEventPayload); p.User.Birthday != nil || p.User.ISU != second {
		t.Fatalf("%+v", p)
	}
}

func TestALiveAgentGetsTheSamePayloadAsAnEventNextToThePush(t *testing.T) {
	f := setup(t)
	n := f.notice(t, wire.FriendshipEventRequestAccepted)
	ctx := context.Background()
	if err := f.m.Notifier().Deliver(ctx, n); err != nil || len(f.agents.events) != 0 {
		t.Fatal(err, f.agents.events)
	}
	f.agents.live[f.ids[first]] = true
	if err := f.m.Notifier().Deliver(ctx, n); err != nil {
		t.Fatal(err)
	}
	if len(f.agents.events) != 1 || len(f.pushes.sent) != 2 {
		t.Fatalf("%+v", f.agents.events)
	}
	e := f.agents.events[0]
	if e.user != f.ids[first] || e.typ != "FRIENDSHIP_EVENT_PAYLOAD" || e.key != "friend:REQUEST_ACCEPTED:100002:1789455600" ||
		!e.expiresAt.Equal(n.OccurredAt.Add(12*time.Hour)) || !reflect.DeepEqual(e.payload, any(f.pushes.sent[1].data)) {
		t.Fatalf("%+v", e)
	}
}

func TestAnActorWithoutANameIsNamedByISU(t *testing.T) {
	f := setup(t)
	n := f.notice(t, wire.FriendshipEventRequestReceived)
	f.privacy.data[second] = wire.UserData{ISU: second, Name: " ", Groups: []wire.GroupData{}}
	if err := f.m.Notifier().Deliver(context.Background(), n); err != nil {
		t.Fatal(err)
	}
	if a := f.pushes.sent[0].alert; len(a.LocArgs) != 1 || a.LocArgs[0] != "100002" || a.LocKey != wire.PushLocKeysFriendRequest {
		t.Fatalf("%+v", a)
	}
}

func TestObsoleteNoticesAreDroppedAndErrorsReturned(t *testing.T) {
	f := setup(t)
	ctx := context.Background()
	n := f.notice(t, wire.FriendshipEventRequestReceived)
	// The request was cancelled before the push went out.
	if _, err := f.s.CancelRequest(ctx, second, first); err != nil {
		t.Fatal(err)
	}
	if err := f.m.Notifier().Deliver(ctx, n); err != nil || len(f.pushes.sent) != 0 {
		t.Fatal(err, f.pushes.sent)
	}
	// An accepted request is no longer a request.
	accepted := f.notice(t, wire.FriendshipEventRequestAccepted)
	n.OccurredAt = accepted.OccurredAt
	if err := f.m.Notifier().Deliver(ctx, n); err != nil || len(f.pushes.sent) != 0 {
		t.Fatal(err, f.pushes.sent)
	}
	f.users.err = errors.New("synthetic failure")
	if err := f.m.Notifier().Deliver(ctx, accepted); err == nil || len(f.pushes.sent) != 0 {
		t.Fatal(err)
	}
	f.users.err = nil
	f.pushes.err = errors.New("synthetic FCM failure")
	f.agents.live[f.ids[first]] = true
	if err := f.m.Notifier().Deliver(ctx, accepted); err == nil || len(f.agents.events) != 0 {
		t.Fatal(err, f.agents.events)
	}
}

// The FCM fixture: the payload as the envelope `{type, payload}` writes it, without null members.
func TestThePayloadMatchesTheFCMFixture(t *testing.T) {
	f := setup(t)
	n := f.notice(t, wire.FriendshipEventRequestReceived)
	n.OccurredAt = time.Date(2026, 10, 5, 12, 0, 0, 0, moscow)
	var fixture struct {
		Data struct {
			Payload wire.FriendshipEventPayload `json:"payload"`
		} `json:"data"`
	}
	if err := json.Unmarshal(contract.Read(t, "fcm/FRIENDSHIP_EVENT_PAYLOAD.json"), &fixture); err != nil {
		t.Fatal(err)
	}
	actor := fixture.Data.Payload.User
	birthday := "02-29"
	actor.Birthday = &birthday
	f.privacy.data[second] = actor
	if err := f.m.Notifier().Deliver(context.Background(), n); err != nil {
		t.Fatal(err)
	}
	p := f.pushes.sent[0].data
	body, err := jsonx.MarshalOmitNull(map[string]any{
		"data":          map[string]any{"type": p.FcmType(), "payload": p},
		"recipient_isu": "100001",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := contract.Equal(contract.Read(t, "fcm/FRIENDSHIP_EVENT_PAYLOAD.json"), body); err != nil {
		t.Fatal(err)
	}
}
