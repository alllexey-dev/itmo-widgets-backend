package wire

import (
	"errors"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// QueueEntryStatus is also the stored `status` value: constants are never renamed, and no new value reaches
// released clients.
type QueueEntryStatus string

const (
	QueueEntryStatusWaiting         QueueEntryStatus = "WAITING"
	QueueEntryStatusNotified        QueueEntryStatus = "NOTIFIED"
	QueueEntryStatusGaveUpNotifying QueueEntryStatus = "GAVE_UP_NOTIFYING"
	QueueEntryStatusSatisfied       QueueEntryStatus = "SATISFIED"
	QueueEntryStatusExpired         QueueEntryStatus = "EXPIRED"
)

func (QueueEntryStatus) EnumValues() []string {
	return []string{"WAITING", "NOTIFIED", "GAVE_UP_NOTIFYING", "SATISFIED", "EXPIRED"}
}

// The values of the `type` property of sport entries and queues, a closed set for released apps.
const (
	SportQueueTypeFree = "free"
	SportQueueTypeAuto = "auto"
)

// SportQueueEntry is a SportFreeSignEntry or a SportAutoSignEntry. Clients tell the kinds apart by the plain `type`
// property ("free" or "auto"); there is no Jackson type info, so `type` is a regular field of each struct and whoever
// builds an entry sets it. A field that carries either kind is an AnySportQueueEntry.
type SportQueueEntry interface {
	// EntryType is the `type` value of the kind, whatever the Type field holds.
	EntryType() string
}

// SportForecastLesson is a lesson My ITMO has not published yet: its prototype, the published lesson two weeks earlier
// it repeats, and its own time. Auto-sign waits for it through the prototype.
type SportForecastLesson struct {
	PrototypeLessonID int64                `json:"prototypeLessonId"`
	Start             jsonx.OffsetDateTime `json:"start"`
	End               jsonx.OffsetDateTime `json:"end"`
}

// AnySportQueueEntry is a SportQueueEntry on the wire where either kind may stand: it is written as the entry itself
// and read into the struct the `type` member names.
type AnySportQueueEntry struct {
	Value SportQueueEntry
}

func (e AnySportQueueEntry) MarshalJSON() ([]byte, error) {
	if e.Value == nil {
		return nil, errors.New("wire: sport queue entry is not set")
	}
	return jsonx.Marshal(e.Value)
}

func (e *AnySportQueueEntry) UnmarshalJSON(b []byte) error { return e.read(b, jsonx.Unmarshal) }

// UnmarshalFixture is UnmarshalJSON for fixture tests: unknown keys are refused and lesson times keep their offset.
func (e *AnySportQueueEntry) UnmarshalFixture(b []byte) error {
	return e.read(b, jsonx.UnmarshalStrict)
}

func (e *AnySportQueueEntry) read(b []byte, unmarshal func([]byte, any) error) error {
	var kind struct {
		Type string `json:"type"`
	}
	if err := jsonx.Unmarshal(b, &kind); err != nil {
		return err
	}
	switch kind.Type {
	case SportQueueTypeFree:
		var entry SportFreeSignEntry
		if err := unmarshal(b, &entry); err != nil {
			return err
		}
		e.Value = entry
	case SportQueueTypeAuto:
		var entry SportAutoSignEntry
		if err := unmarshal(b, &entry); err != nil {
			return err
		}
		e.Value = entry
	default:
		return &jsonx.Error{Path: "type", Msg: "unknown sport queue entry type"}
	}
	return nil
}

// SportFreeSignEntry is a place in the queue of a published lesson. TargetLesson is that lesson.
type SportFreeSignEntry struct {
	ID                      int64                 `json:"id"`
	LessonID                int64                 `json:"lessonId"`
	Position                int                   `json:"position"`
	Total                   int                   `json:"total"`
	IsCancelled             bool                  `json:"isCancelled"`
	Status                  QueueEntryStatus      `json:"status"`
	CreatedAt               jsonx.OffsetDateTime  `json:"createdAt"`
	FirstNotifiedAt         *jsonx.OffsetDateTime `json:"firstNotifiedAt"`
	LastNotifiedAt          *jsonx.OffsetDateTime `json:"lastNotifiedAt"`
	CancelledAt             *jsonx.OffsetDateTime `json:"cancelledAt"`
	SatisfiedAt             *jsonx.OffsetDateTime `json:"satisfiedAt"`
	ExpiredAt               *jsonx.OffsetDateTime `json:"expiredAt"`
	NotificationAttempts    int                   `json:"notificationAttempts"`
	MaxNotificationAttempts int                   `json:"maxNotificationAttempts"`
	TargetLesson            SportLessonDto        `json:"targetLesson"`
	ForceSign               bool                  `json:"forceSign"`
	// Type is always "free".
	Type string `json:"type"`
}

func (SportFreeSignEntry) EntryType() string { return SportQueueTypeFree }

// SportAutoSignEntry is a place in the queue of a forecast slot. TargetLesson is the prototype lesson; RealLesson is
// the published lesson once the forecast came true.
type SportAutoSignEntry struct {
	ID                      int64                 `json:"id"`
	PrototypeLessonID       int64                 `json:"prototypeLessonId"`
	RealLessonID            *int64                `json:"realLessonId"`
	Position                int                   `json:"position"`
	Total                   int                   `json:"total"`
	IsCancelled             bool                  `json:"isCancelled"`
	Status                  QueueEntryStatus      `json:"status"`
	CreatedAt               jsonx.OffsetDateTime  `json:"createdAt"`
	FirstNotifiedAt         *jsonx.OffsetDateTime `json:"firstNotifiedAt"`
	LastNotifiedAt          *jsonx.OffsetDateTime `json:"lastNotifiedAt"`
	CancelledAt             *jsonx.OffsetDateTime `json:"cancelledAt"`
	SatisfiedAt             *jsonx.OffsetDateTime `json:"satisfiedAt"`
	ExpiredAt               *jsonx.OffsetDateTime `json:"expiredAt"`
	NotificationAttempts    int                   `json:"notificationAttempts"`
	MaxNotificationAttempts int                   `json:"maxNotificationAttempts"`
	TargetLesson            SportLessonDto        `json:"targetLesson"`
	RealLesson              *SportLessonDto       `json:"realLesson"`
	// Type is always "auto".
	Type string `json:"type"`
}

func (SportAutoSignEntry) EntryType() string { return SportQueueTypeAuto }

// SportQueue is a SportFreeSignQueue or a SportAutoSignQueue, with the same closed `type` set as SportQueueEntry.
// No route mixes the two kinds in one list.
type SportQueue interface {
	// QueueType is the `type` value of the kind, whatever the Type field holds.
	QueueType() string
}

type SportFreeSignQueue struct {
	LessonID int64 `json:"lessonId"`
	Total    int   `json:"total"`
	// Type is always "free".
	Type string `json:"type"`
}

func (SportFreeSignQueue) QueueType() string { return SportQueueTypeFree }

type SportAutoSignQueue struct {
	LessonID     int64  `json:"lessonId"`
	Total        int    `json:"total"`
	RealLessonID *int64 `json:"realLessonId"`
	// Type is always "auto".
	Type string `json:"type"`
}

func (SportAutoSignQueue) QueueType() string { return SportQueueTypeAuto }

type SportAutoSignLimits struct {
	Limit           int                  `json:"limit"`
	Available       int                  `json:"available"`
	NextAvailableAt jsonx.OffsetDateTime `json:"nextAvailableAt"`
}

type SportFreeSignRequest struct {
	LessonID  int64 `json:"lessonId"`
	ForceSign bool  `json:"forceSign"`
}

type SportAutoSignRequest struct {
	PrototypeLessonID int64 `json:"prototypeLessonId"`
}
