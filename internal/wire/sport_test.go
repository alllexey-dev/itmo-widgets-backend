package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestSportFixtures(t *testing.T) {
	contract.RoundTripHTTP[string](t, "http/sport/syncSportLessons.json")
	contract.Request[[]int64](t, "requests/SportLessonIds.json")

	own := contract.RoundTripHTTP[wire.UserSportBookingsResponse](t, "http/sport/userSportBookings.json")
	if len(own.Entries) != 2 {
		t.Fatalf("userSportBookings: want 2 entries, got %d", len(own.Entries))
	}
	if _, ok := own.Entries[0].Value.(wire.SportFreeSignEntry); !ok {
		t.Errorf("userSportBookings: entry 0 is %T, want a free-sign entry", own.Entries[0].Value)
	}
	if _, ok := own.Entries[1].Value.(wire.SportAutoSignEntry); !ok {
		t.Errorf("userSportBookings: entry 1 is %T, want an auto-sign entry", own.Entries[1].Value)
	}

	friends := contract.RoundTripHTTP[wire.FriendsSportBookingsResponse](t, "http/sport/friendsSportBookings.json")
	if len(friends.Bookings) != 3 {
		t.Fatalf("friendsSportBookings: want 3 bookings, got %d", len(friends.Bookings))
	}
	if friends.Bookings[0].Entry != nil {
		t.Errorf("friendsSportBookings: booking 0 has an entry, want null")
	}
	if _, ok := friends.Bookings[1].Entry.Value.(wire.SportFreeSignEntry); !ok {
		t.Errorf("friendsSportBookings: booking 1 is %T, want a free-sign entry", friends.Bookings[1].Entry.Value)
	}
	if _, ok := friends.Bookings[2].Entry.Value.(wire.SportAutoSignEntry); !ok {
		t.Errorf("friendsSportBookings: booking 2 is %T, want an auto-sign entry", friends.Bookings[2].Entry.Value)
	}
}

func TestSportFreeSignFixtures(t *testing.T) {
	contract.RoundTripHTTP[[]wire.SportFreeSignEntry](t, "http/sport-free-sign/mySportFreeSignEntries.json")
	contract.RoundTripHTTP[wire.SportFreeSignEntry](t, "http/sport-free-sign/createSportFreeSignEntry.json")
	contract.RoundTripHTTP[string](t, "http/sport-free-sign/cancelSportFreeSignEntry.json")
	contract.RoundTripHTTP[string](t, "http/sport-free-sign/cancelSportFreeSignEntryByLesson.json")
	contract.RoundTripHTTP[[]wire.SportFreeSignQueue](t, "http/sport-free-sign/currentSportFreeSignQueues.json")
	contract.RoundTripHTTP[string](t, "http/sport-free-sign/markSportFreeSignEntrySatisfied.json")
	contract.RoundTripHTTP[string](t, "http/sport-free-sign/markSportFreeSignEntrySatisfiedByLesson.json")
	contract.Request[wire.SportFreeSignRequest](t, "requests/SportFreeSignRequest.json")
}

func TestSportAutoSignFixtures(t *testing.T) {
	contract.RoundTripHTTP[wire.SportAutoSignLimits](t, "http/sport-auto-sign/sportAutoSignLimits.json")
	contract.RoundTripHTTP[[]wire.SportAutoSignEntry](t, "http/sport-auto-sign/mySportAutoSignEntries.json")
	contract.RoundTripHTTP[wire.SportAutoSignEntry](t, "http/sport-auto-sign/createSportAutoSignEntry.json")
	contract.RoundTripHTTP[string](t, "http/sport-auto-sign/cancelSportAutoSignEntry.json")
	contract.RoundTripHTTP[string](t, "http/sport-auto-sign/cancelSportAutoSignEntryByLesson.json")
	contract.RoundTripHTTP[[]wire.SportAutoSignQueue](t, "http/sport-auto-sign/currentSportAutoSignQueues.json")
	contract.RoundTripHTTP[string](t, "http/sport-auto-sign/markSportAutoSignEntrySatisfied.json")
	contract.RoundTripHTTP[string](t, "http/sport-auto-sign/markSportAutoSignEntrySatisfiedByLesson.json")
	contract.Request[wire.SportAutoSignRequest](t, "requests/SportAutoSignRequest.json")
}

func TestSportSectionsFixtures(t *testing.T) {
	contract.RoundTripHTTP[[]wire.MySportSection](t, "http/sport-sections/mySportSections.json")
	contract.RoundTripHTTP[[]wire.SportSectionSlot](t, "http/sport-sections/sportSectionSlots.json")
	contract.RoundTripHTTP[wire.MySportSection](t, "http/sport-sections/createSportSection.json")
	contract.RoundTripHTTP[wire.MySportSection](t, "http/sport-sections/updateSportSectionOccurrence.json")
	contract.RoundTripHTTP[string](t, "http/sport-sections/stopSportSection.json")
	contract.Request[wire.SportSectionRequest](t, "requests/SportSectionRequest.json")
	contract.Request[wire.SportSectionOccurrenceRequest](t, "requests/SportSectionOccurrenceRequest.json")
}

func TestSportAttemptsFixtures(t *testing.T) {
	contract.RoundTripHTTP[string](t, "http/sport-attempts/reportSportAttempt.json")
	contract.RoundTripHTTP[string](t, "http/sport-attempts/reportSportAttemptAndroid.json")
	contract.Request[wire.SportAttemptReportRequest](t, "requests/SportAttemptReportRequest.json")
	contract.Request[wire.SportAttemptReportRequest](t, "requests/SportAttemptReportRequestAndroid.json")
}

// sportQueuePushData is the FCM data map of a sport queue push: next to `data` and `recipient_isu` it names its
// reserved attempt in the top-level `attempt` key, which contract.FCM does not have.
type sportQueuePushData[P any] struct {
	contract.FCM[P]
	Attempt string `json:"attempt"`
}

// sportQueuePush writes sportQueuePushData the way the FCM mapper does, nulls left out, so contract.RoundTrip can
// stand in for contract.RoundTripFCM.
type sportQueuePush[P any] struct{ sportQueuePushData[P] }

func (d sportQueuePush[P]) MarshalJSON() ([]byte, error) {
	return jsonx.MarshalOmitNull(d.sportQueuePushData)
}

func TestAgentSportRejectionFixtures(t *testing.T) {
	req := contract.Request[wire.SportRejectedAttemptRequest](t, "requests/SportRejectedAttemptRequest.json")
	contract.RoundTripHTTP[struct{}](t, "http/client/reportAgentSportRejection.json")
	rejected := contract.RoundTripFCM[wire.SportAgentRejectedPayload](t, "fcm/SPORT_AGENT_REJECTED_PAYLOAD.json")
	if rejected.FcmType() != "SPORT_AGENT_REJECTED_PAYLOAD" || len(rejected.SportLessons) != 1 || req.LessonID != rejected.SportLessons[0].ID || req.Attempt != "sport-free:11:1" {
		t.Fatal("wrong rejection fixtures")
	}
}

func TestSportFCMFixtures(t *testing.T) {
	booked := contract.RoundTripFCM[wire.SportAgentBookedPayload](t, "fcm/SPORT_AGENT_BOOKED_PAYLOAD.json")
	if got := booked.FcmType(); got != "SPORT_AGENT_BOOKED_PAYLOAD" {
		t.Errorf("SportAgentBookedPayload: FcmType is %q", got)
	}

	auto := contract.RoundTrip[sportQueuePush[wire.SportAutoSignLessonsPayload]](t, "fcm/SPORT_AUTO_SIGN_LESSONS_PAYLOAD.json")
	if got := auto.Data.Payload.FcmType(); got != auto.Data.Type {
		t.Errorf("SportAutoSignLessonsPayload: FcmType is %q, the fixture says %q", got, auto.Data.Type)
	}
	if auto.Attempt != "sport-auto:21:1" {
		t.Errorf("SPORT_AUTO_SIGN_LESSONS_PAYLOAD: attempt is %q", auto.Attempt)
	}

	free := contract.RoundTrip[sportQueuePush[wire.SportFreeSignLessonsPayload]](t, "fcm/SPORT_FREE_SIGN_LESSONS_PAYLOAD.json")
	if got := free.Data.Payload.FcmType(); got != free.Data.Type {
		t.Errorf("SportFreeSignLessonsPayload: FcmType is %q, the fixture says %q", got, free.Data.Type)
	}
	if free.Attempt != "sport-free:11:2" {
		t.Errorf("SPORT_FREE_SIGN_LESSONS_PAYLOAD: attempt is %q", free.Attempt)
	}
}

func TestAnySportQueueEntry(t *testing.T) {
	// A reader that is not a fixture test ignores unknown keys and still picks the struct by `type`.
	var entry wire.AnySportQueueEntry
	if err := jsonx.Unmarshal([]byte(`{"type":"auto","id":7,"realLesson":null,"later":1}`), &entry); err != nil {
		t.Fatalf("auto entry: %v", err)
	}
	auto, ok := entry.Value.(wire.SportAutoSignEntry)
	if !ok || auto.ID != 7 || auto.Type != wire.SportQueueTypeAuto || auto.EntryType() != wire.SportQueueTypeAuto {
		t.Errorf("auto entry: got %#v", entry.Value)
	}
	if err := jsonx.UnmarshalStrict([]byte(`{"type":"free","later":1}`), &entry); err == nil {
		t.Error("a fixture reader accepted an unknown key inside an entry")
	}
	for _, doc := range []string{`{"type":"paid","id":7}`, `{"id":7}`} {
		if err := jsonx.Unmarshal([]byte(doc), &entry); err == nil {
			t.Errorf("%s: accepted an entry of an unknown type", doc)
		}
	}
	if _, err := jsonx.Marshal(wire.AnySportQueueEntry{}); err == nil {
		t.Error("an entry that is not set was written")
	}
}

func TestSportRequestsRequireReferences(t *testing.T) {
	report := `{"attempt":"sport-free:11:3","lessonId":9001,"receivedAt":"2026-10-07T06:00:01Z","finishedAt":"2026-10-07T06:04:45Z"}`
	if err := jsonx.Unmarshal([]byte(report), new(wire.SportAttemptReportRequest)); err == nil {
		t.Error("SportAttemptReportRequest: read without outcome")
	}
	if err := jsonx.Unmarshal([]byte(`{"skipped":true}`), new(wire.SportSectionOccurrenceRequest)); err == nil {
		t.Error("SportSectionOccurrenceRequest: read without start")
	}
	// Primitives are never required: an absent Long or Boolean reads as zero.
	var free wire.SportFreeSignRequest
	if err := jsonx.Unmarshal([]byte(`{}`), &free); err != nil || free.LessonID != 0 || free.ForceSign {
		t.Errorf("SportFreeSignRequest: got %+v, %v", free, err)
	}
}
