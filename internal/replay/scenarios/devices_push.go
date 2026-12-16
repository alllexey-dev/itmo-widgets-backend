package scenarios

import (
	"encoding/json"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
)

// Pushes on the stand: both backends hold a made-up Firebase key (stand.MakeFirebaseKey) and really send, to the
// fake (fake/fcm.go). A scenario takes mark := s.OutsideMark() before the steps that push, then
// devicesComparePushes(s, "what", mark, n) waits for n FCM sends per side and compares the messages.

// devicesIsFCMSend is an FCM HTTP v1 send.
func devicesIsFCMSend(c fake.Call) bool {
	return c.Host == "fcm.googleapis.com" && c.Method == "POST" && strings.HasSuffix(c.Path, "/messages:send")
}

// devicesFcmMessage is the message of a send, with the JSON strings of its data map parsed, so that the comparison sees
// the payload's fields (key order, UUIDs, date-times) and not one opaque string. The SDK's own envelope
// (validate_only) is left out: it is the client library's, not the backend's.
func devicesFcmMessage(c fake.Call) any {
	var body struct {
		Message map[string]any `json:"message"`
	}
	if err := json.Unmarshal([]byte(c.Body), &body); err != nil || body.Message == nil {
		return map[string]any{"unreadable": c.Body}
	}
	if data, ok := body.Message["data"].(map[string]any); ok {
		for k, v := range data {
			if s, ok := v.(string); ok && (strings.HasPrefix(s, "{") || strings.HasPrefix(s, "[")) {
				var parsed any
				if json.Unmarshal([]byte(s), &parsed) == nil {
					data[k] = map[string]any{"json": parsed}
				}
			}
		}
	}
	devicesRoundClockFields(body.Message)
	return body.Message
}

// devicesRoundClockFields rounds the two fields each backend computes from its own clock at the send, the Android TTL
// ("43199.974s", the time left until the push expires) and the APNs expiration (epoch seconds), to 10 seconds: the
// sides send some milliseconds apart, and a real difference (another deadline) is minutes or hours.
func devicesRoundClockFields(m map[string]any) {
	if a, ok := m["android"].(map[string]any); ok {
		if ttl, ok := a["ttl"].(string); ok {
			if f, err := strconv.ParseFloat(strings.TrimSuffix(ttl, "s"), 64); err == nil {
				a["ttl"] = fmt.Sprintf("~%.0fs", math.Round(f/10)*10)
			}
		}
	}
	if a, ok := m["apns"].(map[string]any); ok {
		if h, ok := a["headers"].(map[string]any); ok {
			if e, ok := h["apns-expiration"].(string); ok {
				if n, err := strconv.ParseInt(e, 10, 64); err == nil && n > 0 {
					h["apns-expiration"] = fmt.Sprintf("~%d", (n+5)/10*10)
				}
			}
		}
	}
}

func devicesFcmToken(c fake.Call) string {
	var body struct {
		Message struct {
			Token string `json:"token"`
		} `json:"message"`
	}
	_ = json.Unmarshal([]byte(c.Body), &body)
	return body.Message.Token
}

// devicesComparePushes waits until each side sent want FCM messages since mark (10 s at most) and compares them, ordered
// by device token. want 0 waits 2 s and checks that both sides sent the same (none, usually).
func devicesComparePushes(s *replay.S, name string, mark int64, want int) {
	if want == 0 {
		time.Sleep(2 * time.Second)
	}
	s.CompareOutside("pushes: "+name, mark, replay.Outside{Match: devicesIsFCMSend, View: devicesFcmMessage, Key: devicesFcmToken,
		Want: want, Wait: 10 * time.Second})
}
