package wire

import (
	"encoding/json"
	"strings"
)

// FcmPayload is a payload of an FCM data message. FcmType goes into the envelope and never into the payload.
type FcmPayload interface {
	FcmType() string
}

// FcmTypedWrapper is the `data` envelope `{type, payload}` released clients decode.
type FcmTypedWrapper[P any] struct {
	Type    string `json:"type"`
	Payload P      `json:"payload"`
}

// FcmJsonWrapper is the same envelope read back with the payload left undecoded.
type FcmJsonWrapper struct {
	Type    string          `json:"type" jsonx:"required"`
	Payload json.RawMessage `json:"payload" jsonx:"required"`
}

// PushAlert is what an iOS device shows for a push. Android ignores it and keeps rendering from `data`. It is never
// a JSON body: the push sender maps it to the APNs alert, so the fields carry no `json` tags.
type PushAlert struct {
	TitleLocKey string
	LocKey      string
	LocArgs     []string
	// CollapseID is `apns-collapse-id`: a newer alert with the same id replaces the shown one. At most 64 bytes.
	CollapseID        string
	ThreadID          string
	InterruptionLevel PushAlertInterruptionLevel
}

// PushAlertInterruptionLevel is the APNs `interruption-level`; the value is the wire string.
type PushAlertInterruptionLevel string

const (
	PushAlertInterruptionLevelActive PushAlertInterruptionLevel = "active"
	// PushAlertInterruptionLevelTimeSensitive breaks through Focus only with the app's time-sensitive entitlement;
	// without it iOS treats it as active.
	PushAlertInterruptionLevelTimeSensitive PushAlertInterruptionLevel = "time-sensitive"
)

func (PushAlertInterruptionLevel) EnumValues() []string { return []string{"active", "time-sensitive"} }

// PushLocKeys: the `loc-key`s of iOS alerts. Each value is a frozen key of the app's string catalog
// (`scripts/strings-frozen-keys.txt` in ITMO.Widgets), so iOS resolves it from `Localizable`; Backend sends no copy.
const (
	PushLocKeysFriendsTitle = "notification_channel_friends"
	// PushLocKeysFriendRequest has `loc-args`: the actor's name.
	PushLocKeysFriendRequest = "notification_friend_request"
	// PushLocKeysFriendAccepted has `loc-args`: the actor's name.
	PushLocKeysFriendAccepted = "notification_friend_accepted"
	// PushLocKeysSportPlaceFree is the neutral title the NSE keeps when it cannot book; on an outcome it swaps in
	// `notification_sport_success`/`_failure`.
	PushLocKeysSportPlaceFree = "notification_sport_place_free"
	// PushLocKeysSportSuccess is the title of a booking a self-hosted agent made; the NSE uses it for its own
	// bookings too.
	PushLocKeysSportSuccess = "notification_sport_success"
	// PushLocKeysSportFailure is the existing argument-free title for a refused sport sign-up.
	PushLocKeysSportFailure = "notification_sport_failure"
	// PushLocKeysSportLesson has `loc-args`: the section name and the lesson start as `dd.MM HH:mm` in Europe/Moscow.
	PushLocKeysSportLesson = "notification_sport_lesson"
	// PushLocKeysDeviceConnectedTitle is the title of a new connection; added to the app's catalog with the pairing UI.
	PushLocKeysDeviceConnectedTitle = "notification_device_connected_title"
	// PushLocKeysDeviceConnectedAgent has `loc-args`: the agent's or MCP server's name.
	PushLocKeysDeviceConnectedAgent = "notification_device_connected_agent"
	// PushLocKeysDeviceConnectedWeb is a new web connection; no `loc-args`.
	PushLocKeysDeviceConnectedWeb = "notification_device_connected_web"
	// PushLocKeysModerationLinkBody has `loc-args`: the link's title (else its host) and the subject.
	PushLocKeysModerationLinkBody = "notification_moderation_link_body"
	// PushLocKeysModerationLinkBodyNote has `loc-args`: the link's title (else its host), the subject and the
	// moderator's note.
	PushLocKeysModerationLinkBodyNote = "notification_moderation_link_body_note"
	// PushLocKeysModerationReviewBody has `loc-args`: the teacher's name, else the review's subject.
	PushLocKeysModerationReviewBody = "notification_moderation_review_body"
	// PushLocKeysModerationReviewBodyNote has `loc-args`: the teacher's name (else the review's subject) and the
	// moderator's note.
	PushLocKeysModerationReviewBodyNote = "notification_moderation_review_body_note"
	// PushLocKeysModerationReviewNote is a review with neither a teacher's name nor a subject; `loc-args`: the
	// moderator's note.
	PushLocKeysModerationReviewNote = "notification_moderation_review_note"
	// PushLocKeysModerationReviewUnnamed is a review with neither a teacher's name nor a subject, and no note; no
	// `loc-args`.
	PushLocKeysModerationReviewUnnamed = "notification_moderation_review_unnamed"
)

// PushLocKeysModerationTitle is the title of a moderation notice:
// `notification_moderation_<link|review>_<approved|rejected|hidden|restored>`, eight keys, none with `loc-args`.
func PushLocKeysModerationTitle(review bool, outcome string) string {
	target := "link"
	if review {
		target = "review"
	}
	return "notification_moderation_" + target + "_" + strings.ToLower(outcome)
}

// CheckKind names a source the phone can recheck locally, never the source data.
type CheckKind string

const (
	CheckKindSchedule CheckKind = "schedule"
	CheckKindMarks    CheckKind = "marks"
	CheckKindBars     CheckKind = "bars"
	CheckKindSheets   CheckKind = "sheets"
	CheckKindQR       CheckKind = "qr"
)

func (CheckKind) EnumValues() []string {
	return []string{string(CheckKindSchedule), string(CheckKindMarks), string(CheckKindBars), string(CheckKindSheets), string(CheckKindQR)}
}

const CheckRequestPayloadType = "CHECK_REQUEST_PAYLOAD"

// CheckRequestPayload is background-only. It deliberately does not implement FcmPayload,
// whose sender requires a visible iOS alert.
type CheckRequestPayload struct {
	Kinds []CheckKind `json:"kinds" jsonx:"required"`
}
