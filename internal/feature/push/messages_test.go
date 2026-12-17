package push

import (
	"encoding/json"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"firebase.google.com/go/v4/messaging"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

var testAlert = wire.PushAlert{TitleLocKey: "title", LocKey: "text", CollapseID: "sport-1", ThreadID: "sport",
	InterruptionLevel: wire.PushAlertInterruptionLevelActive}

func factory() (messages, time.Time) {
	c := testclock.Default()
	return messages{clock: c}, c.Now()
}

// sent is the message as the SDK writes it to FCM.
func sent(t *testing.T, m *messaging.Message) map[string]any {
	t.Helper()
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func envelopeOf(t *testing.T, p wire.FcmPayload) string {
	t.Helper()
	b, err := jsonx.MarshalOmitNull(wire.FcmTypedWrapper[any]{Type: p.FcmType(), Payload: p})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestAndroidMessagesAreDataOnlyWithHighPriority(t *testing.T) {
	f, now := factory()
	payloads := []wire.FcmPayload{
		wire.SportAutoSignLessonsPayload{SportLessons: []wire.SportLessonDto{}},
		wire.FriendshipEventPayload{Event: wire.FriendshipEventRequestReceived, User: wire.UserData{ISU: 100002, Name: "Synthetic actor"}},
	}
	for _, p := range payloads {
		m, err := f.data("synthetic-fcm-token", envelopeOf(t, p), 100001, now.Add(time.Hour), nil)
		if err != nil {
			t.Fatal(err)
		}
		got := sent(t, m)
		if _, ok := got["notification"]; ok {
			t.Fatalf("%s carries a notification block", p.FcmType())
		}
		android := got["android"].(map[string]any)
		if _, ok := android["notification"]; ok || android["priority"] != "high" {
			t.Fatalf("%s android %v", p.FcmType(), android)
		}
		if _, ok := got["apns"]; ok {
			t.Fatalf("%s carries APNs options", p.FcmType())
		}
		data := got["data"].(map[string]any)
		if len(data) != 2 || data["recipient_isu"] != "100001" || data["data"] != envelopeOf(t, p) {
			t.Fatalf("%s data %v", p.FcmType(), data)
		}
	}
}

func TestAndroidTTLIsTheTimeLeftClampedToZeroAndTheFCMMaximum(t *testing.T) {
	f, now := factory()
	cases := map[time.Duration]string{
		90 * time.Minute:         "5400s",
		1500 * time.Millisecond:  "1.500000000s",
		0:                        "0s",
		-2 * time.Hour:           "0s",
		28 * 24 * time.Hour:      "2419200s",
		40 * 24 * time.Hour:      "2419200s",
		28*24*time.Hour + 1:      "2419200s",
		-1 * time.Nanosecond:     "0s",
		999 * time.Millisecond:   "0.999000000s",
		24*time.Hour + time.Hour: "90000s",
	}
	for remaining, ttl := range cases {
		m, err := f.data("t", `{"type":"x"}`, 100001, now.Add(remaining), nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := sent(t, m)["android"].(map[string]any)["ttl"]; got != ttl {
			t.Errorf("TTL for %v: %v, want %s", remaining, got, ttl)
		}
	}
}

func TestIOSAlertsCarryTheAPNsHeadersTheLocKeysAndTheSameDataAsAndroid(t *testing.T) {
	f, now := factory()
	expiresAt := now.Add(90 * time.Minute)
	lesson := wire.SportAutoSignLessonsPayload{SportLessons: []wire.SportLessonDto{}}
	friendship := wire.FriendshipEventPayload{Event: wire.FriendshipEventRequestAccepted, User: wire.UserData{ISU: 100002, Name: "Synthetic actor"}}
	cases := []struct {
		payload wire.FcmPayload
		alert   wire.PushAlert
	}{
		{lesson, wire.PushAlert{TitleLocKey: wire.PushLocKeysSportPlaceFree, LocKey: "notification_sport_lesson",
			LocArgs: []string{"Плавание", "07.10 10:00"}, CollapseID: "sport-42", ThreadID: "sport",
			InterruptionLevel: wire.PushAlertInterruptionLevelTimeSensitive}},
		{friendship, wire.PushAlert{TitleLocKey: wire.PushLocKeysFriendsTitle, LocKey: wire.PushLocKeysFriendAccepted,
			LocArgs: []string{"Synthetic actor"}, CollapseID: "friend-100002", ThreadID: "friends",
			InterruptionLevel: wire.PushAlertInterruptionLevelActive}},
	}
	for _, c := range cases {
		envelope := envelopeOf(t, c.payload)
		m, err := f.alert("synthetic-fcm-token", envelope, 100001, expiresAt, c.alert, nil)
		if err != nil {
			t.Fatal(err)
		}
		got := sent(t, m)
		android, _ := f.data("synthetic-fcm-token", envelope, 100001, expiresAt, nil)
		if !reflect.DeepEqual(got["data"], sent(t, android)["data"]) {
			t.Fatalf("%s data %v", c.payload.FcmType(), got["data"])
		}
		if _, ok := got["notification"]; ok {
			t.Fatalf("%s carries a cross-platform notification", c.payload.FcmType())
		}
		if _, ok := got["android"]; ok {
			t.Fatalf("%s carries Android options", c.payload.FcmType())
		}
		apns := got["apns"].(map[string]any)
		wantHeaders := map[string]any{"apns-push-type": "alert", "apns-priority": "10", "apns-collapse-id": c.alert.CollapseID,
			"apns-expiration": strconv.FormatInt(expiresAt.Unix(), 10)}
		if !reflect.DeepEqual(apns["headers"], wantHeaders) {
			t.Fatalf("headers %v", apns["headers"])
		}
		aps := apns["payload"].(map[string]any)["aps"].(map[string]any)
		if aps["mutable-content"] != 1.0 || aps["thread-id"] != c.alert.ThreadID || aps["interruption-level"] != string(c.alert.InterruptionLevel) {
			t.Fatalf("aps %v", aps)
		}
		alert := aps["alert"].(map[string]any)
		args := []any{}
		for _, a := range c.alert.LocArgs {
			args = append(args, a)
		}
		want := map[string]any{"title-loc-key": c.alert.TitleLocKey, "loc-key": c.alert.LocKey, "loc-args": args}
		if !reflect.DeepEqual(alert, want) {
			t.Fatalf("alert %v, want %v (Backend sends no alert copy)", alert, want)
		}
	}
}

func TestIOSExpirationIsZeroPastTheDeadline(t *testing.T) {
	f, now := factory()
	for _, remaining := range []time.Duration{0, -2 * time.Hour} {
		m, err := f.alert("t", `{"type":"x"}`, 100001, now.Add(remaining), testAlert, nil)
		if err != nil {
			t.Fatal(err)
		}
		if got := m.APNS.Headers["apns-expiration"]; got != "0" {
			t.Fatalf("%v: %s", remaining, got)
		}
	}
}

func TestAnIOSAlertAbove4096BytesIsAnError(t *testing.T) {
	f, now := factory()
	huge := `{"type":"synthetic","payload":"` + strings.Repeat("x", maxAPNSBytes) + `"}`
	if _, err := f.alert("t", huge, 100001, now, testAlert, nil); err == nil {
		t.Fatal("no error")
	}
}

func TestTheAPNsSizeEstimateCountsTheExtraKeys(t *testing.T) {
	f, now := factory()
	// Just below the limit without the extra key, above it with a large one.
	fits := ""
	for n := 1; n <= maxAPNSBytes; n++ {
		body := strings.Repeat("x", n)
		if _, err := f.alert("t", body, 100001, now, testAlert, nil); err != nil {
			break
		}
		fits = body
	}
	if fits == "" {
		t.Fatal("nothing fits")
	}
	if _, err := f.alert("t", fits, 100001, now, testAlert, map[string]string{"attempt": strings.Repeat("x", 200)}); err == nil {
		t.Fatal("the extra key is not counted")
	}
	// Quotes and backslashes count twice, each loc-arg with its quotes and comma.
	want := len(fits) + 2 + 2 + (3 + jsonStringOverhead) + apsReserve
	if got := estimatedAPNSBytes(fits+`"\`, wire.PushAlert{LocArgs: []string{"abc"}}, nil); got != want {
		t.Fatalf("%d, want %d", got, want)
	}
}

func TestExtraKeysSitNextToRecipientISUOnAndroidAndIOSOutsideTheEnvelope(t *testing.T) {
	f, now := factory()
	envelope := envelopeOf(t, wire.SportFreeSignLessonsPayload{SportLessons: []wire.SportLessonDto{}})
	extra := map[string]string{"attempt": "sport-free:42:3"}
	android, err := f.data("t", envelope, 100001, now.Add(time.Hour), extra)
	if err != nil {
		t.Fatal(err)
	}
	ios, err := f.alert("t", envelope, 100001, now.Add(time.Hour), testAlert, extra)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range []*messaging.Message{android, ios} {
		want := map[string]string{"data": envelope, "recipient_isu": "100001", "attempt": "sport-free:42:3"}
		if !reflect.DeepEqual(m.Data, want) {
			t.Fatalf("%v", m.Data)
		}
		var keys map[string]any
		if err := json.Unmarshal([]byte(m.Data["data"]), &keys); err != nil || len(keys) != 2 || keys["type"] == nil || keys["payload"] == nil {
			t.Fatalf("envelope %v %v", keys, err)
		}
	}
}

func TestAnExtraKeyNeverReplacesDataOrRecipientISUNorTakesANameFCMReserves(t *testing.T) {
	f, now := factory()
	for _, key := range []string{"data", "recipient_isu", "from", "google.c.a", "gcm_x", "googlex", "Attempt", "",
		"notification", "message_type", "collapse_key", "a" + strings.Repeat("b", 32)} {
		if _, err := f.data("t", "{}", 100001, now, map[string]string{key: "x"}); err == nil {
			t.Errorf("data: key %q accepted", key)
		}
		if _, err := f.alert("t", "{}", 100001, now, testAlert, map[string]string{key: "x"}); err == nil {
			t.Errorf("alert: key %q accepted", key)
		}
	}
	if _, err := f.data("t", "{}", 100001, now, map[string]string{"a" + strings.Repeat("b", 31): "x"}); err != nil {
		t.Fatal(err)
	}
}
