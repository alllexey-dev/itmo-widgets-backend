package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestFcmJsonWrapperKeepsThePayload(t *testing.T) {
	var w wire.FcmJsonWrapper
	if err := jsonx.Unmarshal([]byte(`{"type":"T","payload":{"a":[1,2]}}`), &w); err != nil {
		t.Fatal(err)
	}
	if w.Type != "T" || string(w.Payload) != `{"a":[1,2]}` {
		t.Errorf("read %q with payload %s", w.Type, w.Payload)
	}
	got, err := jsonx.Marshal(w)
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"type":"T","payload":{"a":[1,2]}}`; string(got) != want {
		t.Errorf("written %s, want %s", got, want)
	}
	for _, body := range []string{`{"payload":{}}`, `{"type":"T"}`} {
		if err := jsonx.Unmarshal([]byte(body), &w); err == nil {
			t.Errorf("%s was read", body)
		}
	}
}

func TestPushLocKeysModerationTitle(t *testing.T) {
	if got, want := wire.PushLocKeysModerationTitle(false, "APPROVED"), "notification_moderation_link_approved"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
	if got, want := wire.PushLocKeysModerationTitle(true, "HIDDEN"), "notification_moderation_review_hidden"; got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestCheckKindsAreExactWireNames(t *testing.T) {
	for _, raw := range []string{`{}`, `{"kinds":null}`, `{"kinds":["QR"]}`, `{"kinds":["qr","unrecognised"]}`, `{"kinds":[1]}`, `{"kinds":[null]}`} {
		var req wire.CheckRequestPayload
		if err := jsonx.Unmarshal([]byte(raw), &req); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
}
