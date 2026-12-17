package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin SportNotificationDeliveryTest and SportNotificationDeliveryServiceTest: a committed reservation
// is delivered once to its executor, only while it is still the entry's current attempt, outside any transaction,
// with the iOS alert and the attempt key; plus the agent-booked push (SportAgentBookedNotificationService) and the
// FCM fixtures the built payloads must match.

// hookPush runs before ahead of every push, in the sender's goroutine, so a test can act while a send is in flight.
type hookPush struct {
	inner  *fakePush
	before func(ctx context.Context)
}

func (p *hookPush) SendData(ctx context.Context, userID uuid.UUID, data wire.FcmPayload, expiresAt time.Time,
	alert wire.PushAlert, extra map[string]string) error {
	if p.before != nil {
		p.before(ctx)
	}
	return p.inner.SendData(ctx, userID, data, expiresAt, alert, extra)
}

func (p *hookPush) SendTyped(ctx context.Context, userID uuid.UUID, typ string, payload any, expiresAt time.Time,
	alert wire.PushAlert) error {
	if p.before != nil {
		p.before(ctx)
	}
	return p.inner.SendTyped(ctx, userID, typ, payload, expiresAt, alert)
}

// onPush makes before run ahead of every push of the harness.
func (h *harness) onPush(before func(ctx context.Context)) {
	h.s.push = &hookPush{inner: h.push, before: before}
}

type hookEvents struct {
	inner *fakeEvents
	after func()
}

func (e *hookEvents) Append(ctx context.Context, userID uuid.UUID, typ, key string, payload any, expiresAt time.Time) (bool, error) {
	ok, err := e.inner.Append(ctx, userID, typ, key, payload, expiresAt)
	if e.after != nil {
		e.after()
	}
	return ok, err
}

type countingAgents struct {
	inner ports.AgentReachability
	calls atomic.Int32
}

func (a *countingAgents) IsLive(ctx context.Context, userID uuid.UUID, scope wire.ConnectionScope) (bool, error) {
	a.calls.Add(1)
	return a.inner.IsLive(ctx, userID, scope)
}

func kindTable(kind queueKind) string {
	if kind == kindAuto {
		return autoTable
	}
	return freeTable
}

// attemptRows counts the sport_attempts rows of an entry.
func (h *harness) entryAttemptRows(kind queueKind, entryID int64) int {
	h.t.Helper()
	return h.count(`SELECT count(*) FROM sport_attempts WHERE queue = $1 AND entry_id = $2`, string(kind), entryID)
}

// reservedCounts drains the counters and returns the sport_attempt counts by "<queue>/<executor>".
func (h *harness) reservedCounts() map[string]int64 {
	out := map[string]int64{}
	for k, n := range h.counters.Drain() {
		if k.Metric == metricAttempt {
			out[k.Dim1+"/"+k.Dim2] += n
		}
	}
	return out
}

type deliveryFixture struct {
	kind     queueKind
	owner    uuid.UUID
	lessonID int64
	c        candidate
	deadline time.Time
}

type deliveryOpt struct {
	maxAttempts int
	force       bool
	noDevice    bool
	// start is the target lesson's start; zero is three hours from now. The lesson lasts an hour.
	start time.Time
}

// deliveryFixture is the Kotlin fixture(kind, ...): an owner, a target lesson and an entry waiting for it.
func (h *harness) deliveryFixture(kind queueKind, o deliveryOpt) deliveryFixture {
	h.t.Helper()
	user := h.owner()
	start := o.start
	if start.IsZero() {
		start = h.now().Add(3 * time.Hour)
	}
	end := start.Add(time.Hour)
	target := h.lesson(lessonOpt{start: start, end: end})
	var c candidate
	deadline := end
	if kind == kindAuto {
		prototype := h.lesson(lessonOpt{start: start.Add(-predictionPeriod), end: end.Add(-predictionPeriod)})
		c = h.auto(user, prototype, entryOpt{maxAttempts: o.maxAttempts})
	} else {
		c = h.free(user, target, entryOpt{maxAttempts: o.maxAttempts, force: o.force})
		if !o.force {
			deadline = start.Add(-time.Hour)
		}
	}
	if !o.noDevice {
		h.registerDevice(user, "ANDROID", true)
	}
	return deliveryFixture{kind: kind, owner: user, lessonID: target, c: c, deadline: deadline}
}

func (h *harness) reserveIn(ctx context.Context, f deliveryFixture, bindUnresolved bool) (*intent, error) {
	if f.kind == kindAuto {
		return h.s.prepareAuto(ctx, f.c, f.lessonID, bindUnresolved)
	}
	return h.s.prepareFree(ctx, f.c, f.lessonID)
}

func (h *harness) reserveFixture(f deliveryFixture, bindUnresolved bool) *intent {
	h.t.Helper()
	in, err := h.reserveIn(h.ctx(), f, bindUnresolved)
	if err != nil || in == nil {
		h.t.Fatalf("reservation: %v %v", in, err)
	}
	return in
}

func (h *harness) deliverOK(in *intent) {
	h.t.Helper()
	if err := h.s.deliver(h.ctx(), in); err != nil {
		h.t.Fatalf("deliver: %v", err)
	}
}

func (h *harness) cancelFixture(f deliveryFixture) error {
	if f.kind == kindAuto {
		return h.s.cancelAuto(h.ctx(), f.owner, f.c.EntryID)
	}
	return h.s.cancelFree(h.ctx(), f.owner, f.c.EntryID)
}

func (h *harness) assertFixture(f deliveryFixture, status string, attempts int) {
	h.t.Helper()
	if got := h.status(kindTable(f.kind), f.c); got != status {
		h.t.Fatalf("status %s, want %s", got, status)
	}
	if got := h.attempts(kindTable(f.kind), f.c); got != attempts {
		h.t.Fatalf("attempts %d, want %d", got, attempts)
	}
}

func (h *harness) assertCancelled(f deliveryFixture) {
	h.t.Helper()
	if !h.cancelled(kindTable(f.kind), f.c) || h.timestamp(kindTable(f.kind), f.c, "cancelled_at") == nil {
		h.t.Fatal("not cancelled")
	}
}

func (h *harness) assertNoPush() {
	h.t.Helper()
	if sent := h.push.all(); len(sent) != 0 {
		h.t.Fatalf("%d pushes sent", len(sent))
	}
}

// eachQueueKind runs test for both queues, each with its own database.
func eachQueueKind(t *testing.T, test func(t *testing.T, h *harness, kind queueKind)) {
	for _, kind := range []queueKind{kindAuto, kindFree} {
		t.Run(string(kind), func(t *testing.T) { test(t, newHarness(t), kind) })
	}
}

func TestRolledBackReservationCannotDeliverAnEscapedIntent(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		var in *intent
		rollback := errors.New("synthetic reservation rollback")
		err := h.db.InTx(h.ctx(), func(ctx context.Context) error {
			in = must(h.reserveIn(ctx, f, true))
			return rollback
		})
		if !errors.Is(err, rollback) || in == nil {
			t.Fatalf("%v %v", in, err)
		}
		h.deliverOK(in)
		h.assertNoPush()
		h.assertFixture(f, "WAITING", 0)
		if h.entryAttemptRows(kind, f.c.EntryID) != 0 || len(h.reservedCounts()) != 0 {
			t.Fatal("a rolled back reservation was recorded")
		}
	})
}

// Kotlin proved the send runs outside a transaction even with a transactional caller; the Go passes strip the
// caller's transaction (db.NoTx), so the same call goes through Runs inside one.
func TestPushRunsOutsideTransactionsEvenWithATransactionalCaller(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		var sends int
		h.onPush(func(ctx context.Context) {
			sends++
			if db.MustTx(ctx) == nil {
				t.Error("push sent inside a transaction")
			}
			// Read on its own connection: the reservation has committed before the send.
			if n := h.attempts(kindTable(kind), f.c); n != 1 {
				t.Errorf("attempts %d before the send", n)
			}
		})
		err := h.db.InTx(h.ctx(), func(ctx context.Context) error {
			if kind == kindAuto {
				return h.m.Runs().ReconcileForecasts(ctx, map[int64]int64{f.lessonID: 2})
			}
			return h.m.Runs().NotifyFreeQueue(ctx, map[int64]ports.MyItmoSportSignLimit{f.lessonID: {Limit: 20, Available: 1}})
		})
		if err != nil || sends != 1 {
			t.Fatalf("%v, %d sends", err, sends)
		}
		h.assertFixture(f, "NOTIFIED", 1)
	})
}

func TestCancellationBeforeTheFreshCheckSuppressesDelivery(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		in := h.reserveFixture(f, true)
		if err := h.cancelFixture(f); err != nil {
			t.Fatal(err)
		}
		h.deliverOK(in)
		h.assertNoPush()
		h.assertCancelled(f)
	})
}

func TestSatisfactionBeforeTheFreshCheckSuppressesDelivery(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		in := h.reserveFixture(f, true)
		var err error
		if kind == kindAuto {
			err = h.s.satisfyAuto(h.ctx(), f.owner, f.c.EntryID)
		} else {
			err = h.s.satisfyFree(h.ctx(), f.owner, f.c.EntryID)
		}
		if err != nil {
			t.Fatal(err)
		}
		h.deliverOK(in)
		h.assertNoPush()
		if h.status(kindTable(kind), f.c) != "SATISFIED" {
			t.Fatal("not satisfied")
		}
	})
}

func TestCancellationWhilePushIsInFlightSurvivesSendCompletion(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		in := h.reserveFixture(f, true)
		sending, finish := make(chan struct{}), make(chan struct{})
		h.onPush(func(ctx context.Context) {
			if db.MustTx(ctx) == nil {
				t.Error("push sent inside a transaction")
			}
			close(sending)
			select {
			case <-finish:
			case <-time.After(10 * time.Second):
				t.Error("send was not released")
			}
		})
		done := make(chan error, 1)
		go func() { done <- h.s.deliver(h.ctx(), in) }()
		select {
		case <-sending:
		case <-time.After(10 * time.Second):
			t.Fatal("send did not start")
		}
		if err := h.cancelFixture(f); err != nil {
			close(finish)
			t.Fatal(err)
		}
		h.assertCancelled(f)
		close(finish)
		select {
		case err := <-done:
			if err != nil {
				t.Fatal(err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("delivery did not finish")
		}
		if n := len(h.push.all()); n != 1 {
			t.Fatalf("%d pushes", n)
		}
		h.assertCancelled(f)
		if h.attempts(kindTable(kind), f.c) != 1 {
			t.Fatal("attempt released")
		}
	})
}

func TestTheLastReservedGaveUpAttemptIsStillDeliverable(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{maxAttempts: 1})
		in := h.reserveFixture(f, true)
		h.assertFixture(f, "GAVE_UP_NOTIFYING", 1)
		if in.Attempt != 1 {
			t.Fatalf("attempt %d", in.Attempt)
		}
		h.deliverOK(in)
		if n := len(h.push.all()); n != 1 {
			t.Fatalf("%d pushes", n)
		}
		h.assertFixture(f, "GAVE_UP_NOTIFYING", 1)
	})
}

func TestANewerAttemptSuppressesAnOlderIntentButIsDelivered(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		first := h.reserveFixture(f, true)
		h.clock.Advance(debounce)
		second := h.reserveFixture(f, false)
		if second.Attempt != 2 {
			t.Fatalf("attempt %d", second.Attempt)
		}
		h.deliverOK(first)
		h.assertNoPush()
		h.deliverOK(second)
		sent := h.push.all()
		if len(sent) != 1 || sent[0].Extra[attemptKeyData] != fmt.Sprintf("%s:%d:2", "sport-"+queueKindLower(kind), f.c.EntryID) {
			t.Fatalf("pushes %+v", sent)
		}
		h.assertFixture(f, "NOTIFIED", 2)
	})
}

func queueKindLower(kind queueKind) string {
	if kind == kindAuto {
		return "auto"
	}
	return "free"
}

func TestWrongTargetAndUnreservedAttemptsCannotBeDelivered(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		in := h.reserveFixture(f, true)
		for _, change := range []func(x *intent){
			func(x *intent) { x.LessonID = math.MaxInt64 },
			func(x *intent) { x.Attempt = 0 },
			func(x *intent) { x.Attempt++ },
		} {
			x := *in
			change(&x)
			h.deliverOK(&x)
		}
		h.assertNoPush()
		h.assertFixture(f, "NOTIFIED", 1)
	})
}

func TestDeadlineIsCheckedAgainAtDeliveryBeforeCleanup(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		in := h.reserveFixture(f, true)
		h.clock.Set(f.deadline.Add(-time.Nanosecond))
		if !must(h.s.isIntentCurrent(h.ctx(), in)) {
			t.Fatal("not current before the deadline")
		}
		h.clock.Set(f.deadline)
		h.deliverOK(in)
		h.assertNoPush()
		h.assertFixture(f, "NOTIFIED", 1)
	})
}

func TestThePushExpiresAtTheEntryEligibilityDeadline(t *testing.T) {
	for _, tc := range []struct {
		kind  queueKind
		force bool
	}{{kindAuto, false}, {kindFree, false}, {kindFree, true}} {
		t.Run(fmt.Sprintf("%s-force=%v", tc.kind, tc.force), func(t *testing.T) {
			h := newHarness(t)
			f := h.deliveryFixture(tc.kind, deliveryOpt{force: tc.force})
			in := h.reserveFixture(f, true)
			if !in.Deadline.Equal(f.deadline) {
				t.Fatalf("deadline %v, want %v", in.Deadline, f.deadline)
			}
			h.deliverOK(in)
			sent := h.push.all()
			if len(sent) != 1 || !sent[0].ExpiresAt.Equal(f.deadline) {
				t.Fatalf("pushes %+v", sent)
			}
		})
	}
}

func TestForceFreeDeliveryStaysAllowedDuringTheLessonButStopsAtItsEnd(t *testing.T) {
	h := newHarness(t)
	f := h.deliveryFixture(kindFree, deliveryOpt{force: true})
	in := h.reserveFixture(f, true)
	h.clock.Set(f.deadline.Add(-time.Second))
	if !must(h.s.isIntentCurrent(h.ctx(), in)) {
		t.Fatal("not current during the lesson")
	}
	h.clock.Set(f.deadline)
	h.deliverOK(in)
	h.assertNoPush()
}

func TestALiveAgentWithoutADeviceGetsTheAttemptAsAnEventNeverAsAPush(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{noDevice: true})
		h.agents.set(f.owner, true)
		in := h.reserveFixture(f, true)
		if in.Executor != executorAgent {
			t.Fatalf("executor %s", in.Executor)
		}
		h.deliverOK(in)

		h.assertFixture(f, "NOTIFIED", 1)
		h.assertNoPush()
		events := h.events.all()
		key := fmt.Sprintf("sport-%s:%d:1", queueKindLower(kind), f.c.EntryID)
		if len(events) != 1 {
			t.Fatalf("%d events", len(events))
		}
		e := events[0]
		if e.UserID != f.owner || e.Type != in.Payload.FcmType() || e.Key != key ||
			!reflect.DeepEqual(e.Payload, in.Payload) || !e.ExpiresAt.Equal(f.deadline) {
			t.Fatalf("event %+v", e)
		}
		if n := h.count(`SELECT count(*) FROM sport_attempts WHERE queue = $1 AND entry_id = $2 AND attempt = 1
			AND executor = 'AGENT'`, string(kind), f.c.EntryID); n != 1 {
			t.Fatalf("%d attempt rows", n)
		}
		if got := h.reservedCounts(); !reflect.DeepEqual(got, map[string]int64{string(kind) + "/AGENT": 1}) {
			t.Fatalf("counters %v", got)
		}
	})
}

func TestWithoutADeviceOrALiveAgentNothingIsReserved(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{noDevice: true})
		agents := &countingAgents{inner: h.agents}
		h.s.agents = agents
		if in := must(h.reserveIn(h.ctx(), f, true)); in != nil {
			t.Fatal("reserved without an executor")
		}
		h.assertFixture(f, "WAITING", 0)
		if agents.calls.Load() == 0 {
			t.Fatal("agent reachability not asked")
		}
		if h.entryAttemptRows(kind, f.c.EntryID) != 0 || h.lease.fences.Load() != 0 {
			t.Fatal("a reservation was recorded or fenced")
		}
	})
}

// The SportNotificationDeliveryServiceTest scenario: 07:00 UTC is 10:00 in Moscow, and the offset the lesson carries
// must not leak into the text.
func TestTheIOSAlertIsTheNeutralFreePlaceWithSectionAndMoscowStart(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		start := time.Date(2026, 10, 7, 7, 0, 0, 0, time.UTC)
		f := h.deliveryFixture(kind, deliveryOpt{start: start})
		h.exec(`UPDATE sport_lessons SET section_name = 'Swimming' WHERE id = $1`, f.lessonID)
		in := h.reserveFixture(f, true)
		in.Lesson.Start = jsonx.NewOffsetDateTime(in.Lesson.Start.Time.UTC())
		h.deliverOK(in)

		sent := h.push.all()
		if len(sent) != 1 {
			t.Fatalf("%d pushes", len(sent))
		}
		p := sent[0]
		alert := wire.PushAlert{
			TitleLocKey:       "notification_sport_place_free",
			LocKey:            "notification_sport_lesson",
			LocArgs:           []string{"Swimming", "07.10 10:00"},
			CollapseID:        fmt.Sprintf("sport-%d", f.c.EntryID),
			ThreadID:          "sport",
			InterruptionLevel: "time-sensitive",
		}
		if !reflect.DeepEqual(p.Alert, alert) {
			t.Fatalf("alert %+v", p.Alert)
		}
		wantType := "SPORT_AUTO_SIGN_LESSONS_PAYLOAD"
		if kind == kindFree {
			wantType = "SPORT_FREE_SIGN_LESSONS_PAYLOAD"
		}
		key := fmt.Sprintf("sport-%s:%d:1", queueKindLower(kind), f.c.EntryID)
		if p.UserID != f.owner || p.Type != wantType || !reflect.DeepEqual(p.Payload, in.Payload) ||
			!p.ExpiresAt.Equal(f.deadline) || !reflect.DeepEqual(p.Extra, map[string]string{"attempt": key}) {
			t.Fatalf("push %+v", p)
		}
		if len(h.events.all()) != 0 {
			t.Fatal("an agent event for a push attempt")
		}
	})
}

func TestAPushReservationRecordsItsAttemptRowAndCounter(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		in := h.reserveFixture(f, true)
		if in.Executor != executorPush || h.lease.fences.Load() != 1 {
			t.Fatalf("executor %s, %d fences", in.Executor, h.lease.fences.Load())
		}
		var user uuid.UUID
		var lessonID int64
		var executor string
		var reservedAt time.Time
		if err := h.db.Pool().QueryRow(h.ctx(), `SELECT user_id, lesson_id, executor, reserved_at FROM sport_attempts
			WHERE queue = $1 AND entry_id = $2 AND attempt = 1`, string(kind), f.c.EntryID).
			Scan(&user, &lessonID, &executor, &reservedAt); err != nil {
			t.Fatal(err)
		}
		if user != f.owner || lessonID != f.lessonID || executor != "PUSH" || !reservedAt.Equal(h.now()) {
			t.Fatalf("row %v %d %s %v", user, lessonID, executor, reservedAt)
		}
		if got := h.reservedCounts(); !reflect.DeepEqual(got, map[string]int64{string(kind) + "/PUSH": 1}) {
			t.Fatalf("counters %v", got)
		}
	})
}

// fcmFixture is the part of an fcm/<TYPE>.json fixture the built payloads are compared with.
type fcmFixture struct {
	Data struct {
		Type    string `json:"type"`
		Payload struct {
			SportLessons []wire.SportLessonDto `json:"sportLessons"`
			AgentName    string                `json:"agentName"`
		} `json:"payload"`
	} `json:"data"`
	Attempt string `json:"attempt"`
}

func readFCMFixture(t *testing.T, file string) (fcmFixture, map[string]any) {
	t.Helper()
	raw := contract.Read(t, file)
	var f fcmFixture
	if err := jsonx.Unmarshal(raw, &f); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	data := doc["data"].(map[string]any)
	// The fixtures write the lesson times with the upstream +03:00; Kotlin in production sends the same instants in
	// UTC (hibernate.jdbc.time_zone=UTC, the replay stand's push comparison), so the wire form compared is UTC.
	if payload, ok := data["payload"].(map[string]any); ok {
		lessons, _ := payload["sportLessons"].([]any)
		for _, l := range lessons {
			lesson := l.(map[string]any)
			for _, k := range []string{"start", "end"} {
				v, _ := lesson[k].(string)
				var at jsonx.OffsetDateTime
				if err := jsonx.Unmarshal([]byte(`"`+v+`"`), &at); err != nil {
					t.Fatalf("%s: %s %q: %v", file, k, v, err)
				}
				lesson[k] = at.Time.UTC().Format(time.RFC3339)
			}
		}
	}
	return f, data
}

// fixtureLesson stores dto as a catalog lesson shifted by shift (room 10, so it has a match key) and returns its id.
func (h *harness) fixtureLesson(dto wire.SportLessonDto, id int64, shift time.Duration) int64 {
	h.t.Helper()
	h.exec(`INSERT INTO sport_sections (id, name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, dto.SectionID, dto.SectionName)
	if dto.BuildingID != nil {
		h.exec(`INSERT INTO sport_buildings (id, name) VALUES ($1, 'Synthetic building') ON CONFLICT DO NOTHING`, *dto.BuildingID)
	}
	h.exec(`INSERT INTO sport_teachers (isu, name) VALUES ($1, $2) ON CONFLICT DO NOTHING`, dto.TeacherISU, dto.TeacherFio)
	h.exec(`INSERT INTO sport_time_slots (id, time_start, time_end) VALUES ($1, '10:00', '11:30') ON CONFLICT DO NOTHING`, dto.TimeSlotID)
	h.exec(`INSERT INTO sport_lessons (id, section_id, section_level, lesson_level, type_id, section_name, time_slot_id,
			building_id, teacher_isu, room_id, room_name, starts_at, ends_at, last_seen_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, 10, $10, $11, $12, $13)`,
		id, dto.SectionID, dto.SectionLevel, dto.Level, dto.TypeID, dto.SectionName, dto.TimeSlotID, dto.BuildingID,
		dto.TeacherISU, dto.RoomName, dto.Start.Time.Add(shift), dto.End.Time.Add(shift), h.now())
	return id
}

// assertFixtureData compares the `data` envelope Backend would send for p with the fixture's.
func assertFixtureData(t *testing.T, want map[string]any, typ string, payload any) {
	t.Helper()
	wantJSON, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	got, err := jsonx.MarshalOmitNull(wire.FcmTypedWrapper[any]{Type: typ, Payload: payload})
	if err != nil {
		t.Fatal(err)
	}
	if err := contract.Equal(wantJSON, got); err != nil {
		t.Fatalf("payload differs from the fixture: %v\n%s", err, got)
	}
}

func TestSportQueuePushPayloadsMatchTheFCMFixtures(t *testing.T) {
	for _, tc := range []struct {
		kind queueKind
		file string
	}{
		{kindAuto, "fcm/SPORT_AUTO_SIGN_LESSONS_PAYLOAD.json"},
		{kindFree, "fcm/SPORT_FREE_SIGN_LESSONS_PAYLOAD.json"},
	} {
		t.Run(string(tc.kind), func(t *testing.T) {
			h := newHarness(t)
			fixture, data := readFCMFixture(t, tc.file)
			// One reservation carries one lesson: the auto fixture's second lesson only shows the list is a list.
			payload := data["payload"].(map[string]any)
			payload["sportLessons"] = payload["sportLessons"].([]any)[:1]
			dto := fixture.Data.Payload.SportLessons[0]
			target := h.fixtureLesson(dto, dto.ID, 0)
			user := h.owner()
			h.registerDevice(user, "IOS", true)
			var in *intent
			if tc.kind == kindAuto {
				prototype := h.fixtureLesson(dto, dto.ID-1, -predictionPeriod)
				in = must(h.s.prepareAuto(h.ctx(), h.auto(user, prototype, entryOpt{}), target, true))
			} else {
				in = must(h.s.prepareFree(h.ctx(), h.free(user, target, entryOpt{}), target))
			}
			if in == nil {
				t.Fatal("not reserved")
			}
			h.deliverOK(in)

			sent := h.push.all()
			if len(sent) != 1 || sent[0].Type != fixture.Data.Type {
				t.Fatalf("pushes %+v", sent)
			}
			assertFixtureData(t, data, sent[0].Type, sent[0].Payload)
			key, ok := parseAttemptKey(sent[0].Extra["attempt"])
			fixtureKey, fixtureOK := parseAttemptKey(fixture.Attempt)
			if !ok || !fixtureOK || key.Kind != fixtureKey.Kind || key.EntryID != in.EntryID || key.Attempt != 1 {
				t.Fatalf("attempt key %q, fixture %q", sent[0].Extra["attempt"], fixture.Attempt)
			}
			if got := sent[0].Alert.LocArgs; !reflect.DeepEqual(got, []string{dto.SectionName, "07.10 10:00"}) {
				t.Fatalf("loc args %v", got)
			}
		})
	}
}

func TestAgentBookedPushMatchesTheFixtureAndAlert(t *testing.T) {
	h := newHarness(t)
	fixture, data := readFCMFixture(t, "fcm/SPORT_AGENT_BOOKED_PAYLOAD.json")
	dto := fixture.Data.Payload.SportLessons[0]
	lessonID := h.fixtureLesson(dto, dto.ID, 0)
	user := h.owner()

	h.s.notifyAgentBooked(h.ctx(), user, lessonID, fixture.Data.Payload.AgentName)

	sent := h.push.all()
	if len(sent) != 1 {
		t.Fatalf("%d pushes", len(sent))
	}
	p := sent[0]
	if p.UserID != user || p.Type != "SPORT_AGENT_BOOKED_PAYLOAD" || !p.ExpiresAt.Equal(dto.End.Time) || p.Extra != nil {
		t.Fatalf("push %+v", p)
	}
	alert := wire.PushAlert{
		TitleLocKey:       "notification_sport_success",
		LocKey:            "notification_sport_lesson",
		LocArgs:           []string{dto.SectionName, "07.10 10:00"},
		CollapseID:        fmt.Sprintf("sport-booked-%d", dto.ID),
		ThreadID:          "sport",
		InterruptionLevel: "active",
	}
	if !reflect.DeepEqual(p.Alert, alert) {
		t.Fatalf("alert %+v", p.Alert)
	}
	assertFixtureData(t, data, p.Type, p.Payload)

	// Best effort: a lesson the catalog no longer holds sends nothing, a failed send is only logged.
	h.s.notifyAgentBooked(h.ctx(), user, 990999, "nas")
	h.push.err = errors.New("synthetic transport failure")
	h.s.notifyAgentBooked(h.ctx(), user, lessonID, "nas")
	if n := len(h.push.all()); n != 2 {
		t.Fatalf("%d pushes", n)
	}
}
