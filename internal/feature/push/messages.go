package push

import (
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"firebase.google.com/go/v4/messaging"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	// maxTTL is the longest Android TTL FCM accepts.
	maxTTL = 28 * 24 * time.Hour
	// maxAPNSBytes is the largest alert payload APNs accepts.
	maxAPNSBytes = 4096
	// jsonStringOverhead is the quotes and a comma around one string.
	jsonStringOverhead = 3
	// jsonPairOverhead is two quoted strings, a colon and a comma.
	jsonPairOverhead = 6
	// apsReserve covers the keys, loc-keys, `recipient_isu` and the keys FCM adds itself (`gcm.message_id`, `google.c.*`).
	apsReserve = 512
)

var (
	extraKey     = regexp.MustCompile(`^[a-z][a-z_]{0,31}$`)
	reservedKeys = map[string]bool{"data": true, "recipient_isu": true, "from": true, "notification": true,
		"message_type": true, "collapse_key": true}
)

// messages builds the FCM message for one device.
//
// Android messages stay data-only: 2.0.1 would display a `notification` block itself, and 2.1/2.2 would not get
// `onMessageReceived` for it in the background. HIGH priority wakes a dozing device; the TTL drops a message that
// would arrive after it stopped being actionable.
//
// Except for explicit check requests (checks.go), iOS messages are alerts: iOS throttles silent pushes and never delivers them after a force-quit, while an alert with
// `mutable-content` reaches the Notification Service Extension. FCM passes `data` and `recipient_isu` as custom keys
// of the APNs payload.
type messages struct {
	clock clock.Clock
}

// data is the Android message. extra are top-level data keys next to `recipient_isu`, outside the stable
// `{type, payload}` envelope, like the sport push's `attempt`; released clients read only `data` and `recipient_isu`
// and ignore the rest.
func (f messages) data(token, envelope string, recipientISU int, expiresAt time.Time, extra map[string]string) (*messaging.Message, error) {
	if err := checkExtra(extra); err != nil {
		return nil, err
	}
	ttl := f.ttlUntil(expiresAt)
	return &messaging.Message{
		Token:   token,
		Data:    messageData(envelope, recipientISU, extra),
		Android: &messaging.AndroidConfig{Priority: "high", TTL: &ttl},
	}, nil
}

// alert is the iOS message: the same data under an APNs alert. A payload APNs would reject is an error.
func (f messages) alert(token, envelope string, recipientISU int, expiresAt time.Time, alert wire.PushAlert, extra map[string]string) (*messaging.Message, error) {
	if err := checkExtra(extra); err != nil {
		return nil, err
	}
	if size := estimatedAPNSBytes(envelope, alert, extra); size > maxAPNSBytes {
		return nil, fmt.Errorf("push: APNs payload of about %d bytes exceeds %d", size, maxAPNSBytes)
	}
	return &messaging.Message{
		Token: token,
		Data:  messageData(envelope, recipientISU, extra),
		APNS: &messaging.APNSConfig{
			Headers: map[string]string{
				"apns-push-type":   "alert",
				"apns-priority":    "10",
				"apns-collapse-id": alert.CollapseID,
				"apns-expiration":  f.apnsExpiration(expiresAt),
			},
			Payload: &messaging.APNSPayload{Aps: &messaging.Aps{
				Alert:          &messaging.ApsAlert{TitleLocKey: alert.TitleLocKey, LocKey: alert.LocKey, LocArgs: alert.LocArgs},
				MutableContent: true,
				ThreadID:       alert.ThreadID,
				CustomData:     map[string]any{"interruption-level": string(alert.InterruptionLevel)},
			}},
		},
	}, nil
}

func messageData(envelope string, recipientISU int, extra map[string]string) map[string]string {
	data := make(map[string]string, len(extra)+2)
	for k, v := range extra {
		data[k] = v
	}
	data["data"] = envelope
	// Outside the stable {type, payload} envelope; older clients ignore this extra key.
	data["recipient_isu"] = strconv.Itoa(recipientISU)
	return data
}

// ttlUntil is zero past the deadline (FCM then tries once, without storing) and never above FCM's maximum.
func (f messages) ttlUntil(expiresAt time.Time) time.Duration {
	return min(max(expiresAt.Sub(f.clock.Now()), 0), maxTTL)
}

// apnsExpiration is epoch seconds; `0` past the deadline, which APNs reads as "try once, do not store", like a zero
// Android TTL.
func (f messages) apnsExpiration(expiresAt time.Time) string {
	if expiresAt.After(f.clock.Now()) {
		return strconv.FormatInt(expiresAt.Unix(), 10)
	}
	return "0"
}

// estimatedAPNSBytes: `data` is a JSON string inside the payload, so every quote and backslash in it gains an escape.
// Each extra key is one more custom key of the APNs payload.
func estimatedAPNSBytes(envelope string, alert wire.PushAlert, extra map[string]string) int {
	size := len(envelope) + strings.Count(envelope, `"`) + strings.Count(envelope, `\`) + apsReserve
	for _, arg := range alert.LocArgs {
		size += len(arg) + jsonStringOverhead
	}
	for k, v := range extra {
		size += len(k) + len(v) + jsonPairOverhead
	}
	return size
}

// checkExtra: an extra key never replaces `data` or `recipient_isu` nor takes a name FCM reserves.
func checkExtra(extra map[string]string) error {
	for key := range extra {
		if !extraKey.MatchString(key) || reservedKeys[key] || strings.HasPrefix(key, "google") || strings.HasPrefix(key, "gcm") {
			return fmt.Errorf("push: FCM data key %q is reserved or malformed", key)
		}
	}
	return nil
}
