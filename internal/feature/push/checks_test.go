package push

import (
	"encoding/json"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var _ ports.CheckRequestSender = (*Service)(nil)

func TestCheckRequestTargetsAndFCMContract(t *testing.T) {
	f := setup(t)
	ctx := t.Context()
	owner := insertUser(t, f.d, 100001)
	f.seed(t, owner, "android")
	f.seed(t, owner, "android-data", func(d *device) { d.AlertsAllowed = false })
	f.seed(t, owner, "ios", func(d *device) { d.Platform = client.AppPlatformIOS })
	f.seed(t, owner, "muted", func(d *device) { d.Platform = client.AppPlatformIOS; d.AlertsAllowed = false })
	f.seed(t, f.other, "foreign")
	fixture := "fcm/CHECK_REQUEST_PAYLOAD.json"
	payload := contract.RoundTripFCM[wire.CheckRequestPayload](t, fixture)
	if err := f.s.SendCheckRequest(ctx, owner, payload.Kinds); err != nil {
		t.Fatal(err)
	}
	if len(f.sender.sent) != 3 {
		t.Fatalf("sent %d, want 3", len(f.sender.sent))
	}
	seen := map[string]bool{}
	for _, m := range f.sender.sent {
		if seen[m.Token] {
			t.Fatal("duplicate device")
		}
		seen[m.Token] = true
		got, err := json.Marshal(map[string]any{"data": json.RawMessage(m.Data["data"]), "recipient_isu": m.Data["recipient_isu"]})
		if err != nil {
			t.Fatal(err)
		}
		if err := contract.Equal(contract.Read(t, fixture), got); err != nil {
			t.Fatal(err)
		}
		out := sent(t, m)
		if len(m.Data) != 2 || len(out) != 3 || out["notification"] != nil {
			t.Fatalf("extra fields: %v", out)
		}
		switch m.Token {
		case "android", "android-data":
			if !reflect.DeepEqual(out["android"], map[string]any{"priority": "high", "ttl": "300s"}) {
				t.Fatalf("android: %v", out)
			}
		case "ios":
			want := map[string]any{
				"headers": map[string]any{"apns-push-type": "background", "apns-priority": "5", "apns-expiration": strconv.FormatInt(now.Add(5*time.Minute).Unix(), 10)},
				"payload": map[string]any{"aps": map[string]any{"content-available": 1.0}},
			}
			if !reflect.DeepEqual(out["apns"], want) {
				t.Fatalf("apns: %v", out)
			}
		default:
			t.Fatal("sent to another user or a disabled device")
		}
	}
	counts := f.counters.Drain()
	key := outcomeKey(ports.PushOutcomeSent)
	key.Dim1 = wire.CheckRequestPayloadType
	if len(counts) != 1 || counts[key] != 3 {
		t.Fatalf("unexpected counters: %v", counts)
	}
}

func TestCheckRequestOnlyQRUsesNormalPriorityAndRepeatsCollapse(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "android")
	for _, tc := range []struct {
		kinds    []wire.CheckKind
		priority string
		want     string
	}{
		{[]wire.CheckKind{"qr", "qr"}, "normal", `["qr"]`},
		{[]wire.CheckKind{"schedule"}, "high", `["schedule"]`},
		{[]wire.CheckKind{"sheets"}, "high", `["sheets"]`},
		{[]wire.CheckKind{"bars"}, "high", `["bars"]`},
		{[]wire.CheckKind{"marks"}, "high", `["marks"]`},
		{[]wire.CheckKind{"qr", "bars", "qr"}, "high", `["qr","bars"]`},
	} {
		f.sender.sent = nil
		if err := f.s.SendCheckRequest(t.Context(), f.user, tc.kinds); err != nil {
			t.Fatal(err)
		}
		if len(f.sender.sent) != 1 {
			t.Fatalf("sent %d", len(f.sender.sent))
		}
		m := f.sender.sent[0]
		if m.Android.Priority != tc.priority || m.Data["data"] != `{"type":"CHECK_REQUEST_PAYLOAD","payload":{"kinds":`+tc.want+`}}` {
			t.Fatalf("priority or body changed: %v, %v", m.Android.Priority, m.Data)
		}
	}
}

type forgedCheck struct{}

func (forgedCheck) FcmType() string { return wire.CheckRequestPayloadType }

func TestCheckRequestRejectsTheEntireInvalidBatchBeforeAnySend(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "android")
	f.seed(t, f.user, "ios", func(d *device) { d.Platform = client.AppPlatformIOS })
	for _, kinds := range [][]wire.CheckKind{nil, {}, {"qr", "schedule", "unknown"}, {"MARKS"}, {"bars", ""}, {"qr", "qr", "qr", "qr", "qr", "qr"}} {
		if err := f.s.SendCheckRequest(t.Context(), f.user, kinds); !errors.Is(err, errCheckKinds) {
			t.Fatalf("accepted %v: %v", kinds, err)
		}
	}
	if err := f.s.SendTyped(t.Context(), f.user, wire.CheckRequestPayloadType, "anything", now, testAlert); err == nil {
		t.Fatal("reserved type accepted by SendTyped")
	}
	if err := f.s.SendData(t.Context(), f.user, forgedCheck{}, now, testAlert, nil); err == nil {
		t.Fatal("reserved type accepted by SendData")
	}
	if len(f.sender.sent) != 0 || len(f.counters.Drain()) != 0 || f.logs.Len() != 0 {
		t.Fatal("invalid batch reached delivery")
	}
}

func TestCheckRequestUsesRecipientGuardAndTokenCleanup(t *testing.T) {
	f := setup(t)
	f.seed(t, f.user, "gone")
	f.seed(t, f.user, "valid")
	f.users.isu = ptr(0)
	if err := f.s.SendCheckRequest(t.Context(), f.user, []wire.CheckKind{"qr"}); err != nil {
		t.Fatal(err)
	}
	if len(f.sender.sent) != 0 {
		t.Fatal("sent without recipient")
	}
	f.users.isu = nil
	f.sender.fail = map[string]error{"gone": unregistered(), "valid": errors.New("synthetic-private-provider-response")}
	if err := f.s.SendCheckRequest(t.Context(), f.user, []wire.CheckKind{"marks"}); err != nil {
		t.Fatal(err)
	}
	if d := f.device(t); *d.FCMToken != "valid" {
		t.Fatal("wrong registration removed")
	}
	for _, s := range []string{"synthetic-private-provider-response", "marks", "recipient_isu"} {
		if strings.Contains(f.logs.String(), s) {
			t.Fatalf("check leaked %q to logs", s)
		}
	}
}
