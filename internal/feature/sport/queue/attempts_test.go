package queue

import (
	"context"
	"errors"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin SportAttemptPersistenceTest: the sport_attempts row of a reservation, the push's attempt key
// and the report service of POST /api/sport/attempts/report.

var (
	attemptReceived = time.Date(2026, 9, 21, 6, 0, 1, 0, time.UTC)
	attemptStarted  = time.Date(2026, 9, 21, 6, 4, 30, 0, time.UTC)
	attemptFinished = time.Date(2026, 9, 21, 6, 4, 33, 0, time.UTC)
)

type attemptFixture struct {
	kind   queueKind
	owner  uuid.UUID
	lesson int64
	entry  candidate
}

// attemptFixture is a waiting entry of kind for a lesson three hours ahead, its owner with one device unless
// withDevice is false.
func (h *harness) attemptFixture(kind queueKind, withDevice bool) attemptFixture {
	h.t.Helper()
	owner := h.owner()
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	var c candidate
	if kind == kindAuto {
		c = h.auto(owner, h.lesson(lessonOpt{start: start.Add(-predictionPeriod)}), entryOpt{})
	} else {
		c = h.free(owner, target, entryOpt{})
	}
	if withDevice {
		h.registerDevice(owner, "ANDROID", true)
	}
	return attemptFixture{kind: kind, owner: owner, lesson: target, entry: c}
}

func (h *harness) prepareAttempt(f attemptFixture, bindUnresolved bool) *intent {
	h.t.Helper()
	var in *intent
	if f.kind == kindAuto {
		in = must(h.s.prepareAuto(h.ctx(), f.entry, f.lesson, bindUnresolved))
	} else {
		in = must(h.s.prepareFree(h.ctx(), f.entry, f.lesson))
	}
	if in == nil {
		h.t.Fatal("no attempt reserved")
	}
	return in
}

func attemptReport(in *intent, outcome wire.SportAttemptOutcome, reason string) wire.SportAttemptReportRequest {
	started := jsonx.NewOffsetDateTime(attemptStarted)
	r := wire.SportAttemptReportRequest{
		Attempt: in.key().wire(), LessonID: in.LessonID, Outcome: outcome,
		ReceivedAt: jsonx.NewOffsetDateTime(attemptReceived), StartedAt: &started,
		FinishedAt: jsonx.NewOffsetDateTime(attemptFinished),
	}
	if reason != "" {
		r.Reason = &reason
	}
	return r
}

func failedReport(in *intent) wire.SportAttemptReportRequest {
	return attemptReport(in, wire.SportAttemptOutcomeFailed, "network")
}

func androidReporter() reporter {
	id := uuid.New()
	p := client.AppPlatformAndroid
	v := "2.4.0"
	return reporter{InstallID: &id, Platform: &p, AppVersion: &v}
}

type attemptRow struct {
	Queue      string
	EntryID    int64
	Attempt    int
	UserID     uuid.UUID
	LessonID   int64
	Executor   string
	ReservedAt time.Time
}

func (h *harness) attemptRows(owner uuid.UUID) []attemptRow {
	h.t.Helper()
	rows, err := h.db.Pool().Query(h.ctx(), `SELECT queue, entry_id, attempt, user_id, lesson_id, executor, reserved_at
		FROM sport_attempts WHERE user_id = $1 ORDER BY attempt`, owner)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []attemptRow
	for rows.Next() {
		var r attemptRow
		if err := rows.Scan(&r.Queue, &r.EntryID, &r.Attempt, &r.UserID, &r.LessonID, &r.Executor, &r.ReservedAt); err != nil {
			h.t.Fatal(err)
		}
		r.ReservedAt = r.ReservedAt.UTC()
		out = append(out, r)
	}
	return out
}

type reportRow struct {
	InstallID                  *uuid.UUID
	Platform, AppVersion       *string
	Outcome                    string
	Reason                     *string
	ReceivedAt                 time.Time
	StartedAt                  *time.Time
	FinishedAt, ReportedAt     time.Time
	Priority, OriginalPriority *string
}

func (h *harness) attemptReports(in *intent) []reportRow {
	h.t.Helper()
	rows, err := h.db.Pool().Query(h.ctx(), `SELECT r.install_id, r.platform, r.app_version, r.outcome, r.reason,
			r.received_at, r.started_at, r.finished_at, r.reported_at, r.priority, r.original_priority
		FROM sport_attempt_reports r JOIN sport_attempts a ON a.id = r.attempt_id
		WHERE a.queue = $1 AND a.entry_id = $2 AND a.attempt = $3 ORDER BY r.id`, string(in.Kind), in.EntryID, in.Attempt)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	var out []reportRow
	for rows.Next() {
		var r reportRow
		if err := rows.Scan(&r.InstallID, &r.Platform, &r.AppVersion, &r.Outcome, &r.Reason, &r.ReceivedAt, &r.StartedAt,
			&r.FinishedAt, &r.ReportedAt, &r.Priority, &r.OriginalPriority); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

// attemptCounts drains the pending counts of the four attempt metrics as metric/dim1/dim2 -> sum.
func (h *harness) attemptCounts() map[[3]string]int64 {
	out := map[[3]string]int64{}
	for k, v := range h.counters.Drain() {
		switch k.Metric {
		case metricAttempt, metricReport, metricFirstReport, metricAttemptPriority:
			out[[3]string{k.Metric.Name(), k.Dim1, k.Dim2}] += v
		}
	}
	return out
}

func (h *harness) entryJSON(f attemptFixture) string {
	table := freeTable
	if f.kind == kindAuto {
		table = autoTable
	}
	var s string
	h.scalar(&s, `SELECT to_jsonb(e)::text FROM `+table+` e WHERE id = $1`, f.entry.EntryID)
	return s
}

func attemptStr(s string) *string { return &s }

func eachAttemptKind(t *testing.T, run func(t *testing.T, kind queueKind)) {
	for _, k := range []queueKind{kindAuto, kindFree} {
		t.Run(string(k), func(t *testing.T) { run(t, k) })
	}
}

func TestAttemptReservationWritesOneRowPerAttemptWithPushExecutor(t *testing.T) {
	eachAttemptKind(t, func(t *testing.T, kind queueKind) {
		h := newHarness(t)
		f := h.attemptFixture(kind, true)
		first := h.prepareAttempt(f, true)
		h.clock.Advance(15 * time.Minute)
		second := h.prepareAttempt(f, false)

		if first.Executor != executorPush || second.Attempt != 2 {
			t.Fatalf("executor %s attempt %d", first.Executor, second.Attempt)
		}
		want := []attemptRow{
			{string(kind), f.entry.EntryID, 1, f.owner, f.lesson, "PUSH", h.now().Add(-15 * time.Minute).UTC()},
			{string(kind), f.entry.EntryID, 2, f.owner, f.lesson, "PUSH", h.now().UTC()},
		}
		if got := h.attemptRows(f.owner); !reflect.DeepEqual(got, want) {
			t.Fatalf("rows %+v", got)
		}
		if got := h.attemptCounts(); !reflect.DeepEqual(got, map[[3]string]int64{{"sport_attempt", string(kind), "PUSH"}: 2}) {
			t.Fatalf("counts %v", got)
		}
	})
}

func TestAttemptReservedForALiveAgentRecordsTheAgent(t *testing.T) {
	eachAttemptKind(t, func(t *testing.T, kind queueKind) {
		h := newHarness(t)
		f := h.attemptFixture(kind, false)
		h.agents.set(f.owner, true)
		in := h.prepareAttempt(f, true)
		rows := h.attemptRows(f.owner)
		if in.Executor != executorAgent || len(rows) != 1 || rows[0].Executor != "AGENT" {
			t.Fatalf("%s %+v", in.Executor, rows)
		}
		if got := h.attemptCounts(); !reflect.DeepEqual(got, map[[3]string]int64{{"sport_attempt", string(kind), "AGENT"}: 1}) {
			t.Fatalf("counts %v", got)
		}
	})
}

func TestAttemptRolledBackReservationLeavesNoRowAndNoCount(t *testing.T) {
	eachAttemptKind(t, func(t *testing.T, kind queueKind) {
		h := newHarness(t)
		f := h.attemptFixture(kind, true)
		rollback := errors.New("synthetic reservation rollback")
		err := h.db.InTx(h.ctx(), func(ctx context.Context) error {
			var in *intent
			var err error
			if kind == kindAuto {
				in, err = h.s.prepareAuto(ctx, f.entry, f.lesson, true)
			} else {
				in, err = h.s.prepareFree(ctx, f.entry, f.lesson)
			}
			if err != nil || in == nil {
				t.Fatalf("prepare %v %v", in, err)
			}
			return rollback
		})
		if !errors.Is(err, rollback) {
			t.Fatal(err)
		}
		if rows := h.attemptRows(f.owner); len(rows) != 0 {
			t.Fatalf("rows %+v", rows)
		}
		if got := h.attemptCounts(); len(got) != 0 {
			t.Fatalf("counts %v", got)
		}
	})
}

// Kotlin checked the Android data push and the iOS alert apart; in Go both are one SendData whose platform split is
// the push sender's, so the attempt key in its extra data covers both.
func TestAttemptPushCarriesTheAttemptKey(t *testing.T) {
	eachAttemptKind(t, func(t *testing.T, kind queueKind) {
		h := newHarness(t)
		f := h.attemptFixture(kind, true)
		in := h.prepareAttempt(f, true)
		if err := h.s.deliver(h.ctx(), in); err != nil {
			t.Fatal(err)
		}
		sent := h.push.all()
		want := "sport-" + strings.ToLower(string(kind)) + ":" + entryIDText(f.entry.EntryID) + ":1"
		if len(sent) != 1 || sent[0].UserID != f.owner || !reflect.DeepEqual(sent[0].Extra, map[string]string{"attempt": want}) {
			t.Fatalf("sent %+v", sent)
		}
	})
}

func entryIDText(n int64) string { return strconv.FormatInt(n, 10) }

func TestAttemptOwnersReportIsStoredWithTheAppAndBackendTimeCountedOnce(t *testing.T) {
	h := newHarness(t)
	f := h.attemptFixture(kindFree, true)
	in := h.prepareAttempt(f, true)
	h.counters.Drain()
	install := uuid.New()
	ios := client.AppPlatformIOS
	stored, err := h.s.report(h.ctx(), f.owner, failedReport(in), reporter{InstallID: &install, Platform: &ios, AppVersion: attemptStr("2.4.0")})
	if err != nil || !stored {
		t.Fatal(stored, err)
	}
	rows := h.attemptReports(in)
	if len(rows) != 1 {
		t.Fatalf("rows %+v", rows)
	}
	r := rows[0]
	if *r.InstallID != install || *r.Platform != "IOS" || *r.AppVersion != "2.4.0" || r.Outcome != "FAILED" ||
		*r.Reason != "network" || !r.ReceivedAt.Equal(attemptReceived) || !r.StartedAt.Equal(attemptStarted) ||
		!r.FinishedAt.Equal(attemptFinished) || !r.ReportedAt.Equal(h.now()) {
		t.Fatalf("row %+v", r)
	}
	want := map[[3]string]int64{{"sport_attempt_report", "FREE", "FAILED"}: 1, {"sport_attempt_reported", "FREE", ""}: 1}
	if got := h.attemptCounts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("counts %v", got)
	}
}

func TestAttemptFailureAloneDoesNotReserveOrChangeStatus(t *testing.T) {
	h := newHarness(t)
	f := h.attemptFixture(kindAuto, true)
	in := h.prepareAttempt(f, true)
	before := h.entryJSON(f)
	if _, err := h.s.report(h.ctx(), f.owner, failedReport(in), androidReporter()); err != nil {
		t.Fatal(err)
	}
	if after := h.entryJSON(f); after != before {
		t.Fatalf("%s\n%s", before, after)
	}
}

func TestAttemptUnknownAndForeignAnswerTheSameNotFound(t *testing.T) {
	h := newHarness(t)
	f := h.attemptFixture(kindFree, true)
	in := h.prepareAttempt(f, true)
	_, foreign := h.s.report(h.ctx(), h.owner(), failedReport(in), androidReporter())
	unknownReq := failedReport(in)
	unknownReq.Attempt = "sport-free:" + entryIDText(f.entry.EntryID) + ":2"
	_, unknown := h.s.report(h.ctx(), f.owner, unknownReq, androidReporter())
	var a, b *apierr.Error
	if !errors.As(foreign, &a) || !errors.As(unknown, &b) || a.Code != apierr.NotFound || b.Code != apierr.NotFound ||
		a.Error() != b.Error() {
		t.Fatalf("%v / %v", foreign, unknown)
	}
	if rows := h.attemptReports(in); len(rows) != 0 {
		t.Fatalf("rows %+v", rows)
	}
	for k := range h.attemptCounts() {
		if k[0] != "sport_attempt" {
			t.Fatalf("counted %v", k)
		}
	}
}

func TestAttemptRepeatedReportOfTheSameInstallChangesNothing(t *testing.T) {
	h := newHarness(t)
	f := h.attemptFixture(kindFree, true)
	in := h.prepareAttempt(f, true)
	rep := androidReporter()
	must(h.s.report(h.ctx(), f.owner, failedReport(in), rep))
	h.counters.Drain()
	if stored := must(h.s.report(h.ctx(), f.owner, attemptReport(in, wire.SportAttemptOutcomeBooked, ""), rep)); stored {
		t.Fatal("stored twice")
	}
	if h.status(freeTable, f.entry) != "NOTIFIED" {
		t.Fatal("the ignored duplicate satisfied the entry")
	}
	if rows := h.attemptReports(in); len(rows) != 1 || rows[0].Outcome != "FAILED" {
		t.Fatalf("rows %+v", rows)
	}
	if got := h.attemptCounts(); len(got) != 0 {
		t.Fatalf("counts %v", got)
	}
}

func TestAttemptTwoDevicesKeepAReportEachAndTheFirstCountsAsFirst(t *testing.T) {
	h := newHarness(t)
	f := h.attemptFixture(kindAuto, true)
	in := h.prepareAttempt(f, true)
	h.counters.Drain()
	if !must(h.s.report(h.ctx(), f.owner, failedReport(in), androidReporter())) ||
		!must(h.s.report(h.ctx(), f.owner, attemptReport(in, wire.SportAttemptOutcomeBooked, ""), androidReporter())) {
		t.Fatal("not stored")
	}
	rows := h.attemptReports(in)
	if len(rows) != 2 || rows[0].Outcome != "FAILED" || rows[1].Outcome != "BOOKED" {
		t.Fatalf("rows %+v", rows)
	}
	want := map[[3]string]int64{
		{"sport_attempt_report", "AUTO", "FAILED"}: 1,
		{"sport_attempt_report", "AUTO", "BOOKED"}: 1,
		{"sport_attempt_reported", "AUTO", ""}:     1,
	}
	if got := h.attemptCounts(); !reflect.DeepEqual(got, want) {
		t.Fatalf("counts %v", got)
	}
}

func TestAttemptAppsThatNameNoInstallShareOneReport(t *testing.T) {
	h := newHarness(t)
	f := h.attemptFixture(kindFree, true)
	in := h.prepareAttempt(f, true)
	android := client.AppPlatformAndroid
	anonymous := reporter{Platform: &android, AppVersion: attemptStr("2.3.0")}
	if !must(h.s.report(h.ctx(), f.owner, failedReport(in), anonymous)) {
		t.Fatal("first not stored")
	}
	if must(h.s.report(h.ctx(), f.owner, attemptReport(in, wire.SportAttemptOutcomeFull, "network"), anonymous)) {
		t.Fatal("second anonymous stored")
	}
	if !must(h.s.report(h.ctx(), f.owner, failedReport(in), androidReporter())) {
		t.Fatal("named install not stored")
	}
	rows := h.attemptReports(in)
	if len(rows) != 2 || rows[0].InstallID != nil || rows[0].Outcome != "FAILED" {
		t.Fatalf("rows %+v", rows)
	}
}

func TestAttemptAtMostFiveInstallsReportOneAttempt(t *testing.T) {
	h := newHarness(t)
	f := h.attemptFixture(kindFree, true)
	in := h.prepareAttempt(f, true)
	var stored []bool
	for range 7 {
		stored = append(stored, must(h.s.report(h.ctx(), f.owner, failedReport(in), androidReporter())))
	}
	if !reflect.DeepEqual(stored, []bool{true, true, true, true, true, false, false}) {
		t.Fatalf("stored %v", stored)
	}
	if n := len(h.attemptReports(in)); n != maxReportsPerAttempt {
		t.Fatalf("%d reports", n)
	}
}

// Each request is refused with its own message, in the Kotlin order of checks: key, reason, instants, then (after
// the attempt is found) the lesson.
func TestAttemptMalformedReportsAreRefusedBeforeAnythingIsStored(t *testing.T) {
	h := newHarness(t)
	f := h.attemptFixture(kindFree, true)
	in := h.prepareAttempt(f, true)
	entry := entryIDText(f.entry.EntryID)
	with := func(change func(r *wire.SportAttemptReportRequest)) wire.SportAttemptReportRequest {
		r := failedReport(in)
		change(&r)
		return r
	}
	at := func(y int) jsonx.OffsetDateTime {
		return jsonx.NewOffsetDateTime(time.Date(y, 1, 1, 0, 0, 0, 0, time.UTC))
	}
	const badKey = "attempt is not a sport attempt key"
	const badReason = "reason must be 1-32 characters of [a-z0-9_]"
	cases := []struct {
		req  wire.SportAttemptReportRequest
		want string
	}{
		{with(func(r *wire.SportAttemptReportRequest) { r.Attempt = "sport-free:" + entry }), badKey},
		{with(func(r *wire.SportAttemptReportRequest) { r.Attempt = "sport-other:" + entry + ":1" }), badKey},
		{with(func(r *wire.SportAttemptReportRequest) { r.Attempt = "sport-free:0:1" }), badKey},
		{with(func(r *wire.SportAttemptReportRequest) { r.Attempt = "sport-free:" + strings.Repeat("9", 70) + ":1" }), badKey},
		{with(func(r *wire.SportAttemptReportRequest) { r.Reason = attemptStr("Network") }), badReason},
		{with(func(r *wire.SportAttemptReportRequest) { r.Reason = attemptStr(strings.Repeat("a", 33)) }), badReason},
		{with(func(r *wire.SportAttemptReportRequest) { r.Reason = attemptStr("") }), badReason},
		{with(func(r *wire.SportAttemptReportRequest) { r.LessonID++ }), "lessonId is not the lesson of the attempt"},
		{with(func(r *wire.SportAttemptReportRequest) { r.ReceivedAt = at(1970) }), "receivedAt must be between 2000 and 2100"},
		{with(func(r *wire.SportAttemptReportRequest) { v := at(2100); r.StartedAt = &v }), "startedAt must be between 2000 and 2100"},
		{with(func(r *wire.SportAttemptReportRequest) { r.FinishedAt = at(20000) }), "finishedAt must be between 2000 and 2100"},
		// The key is checked before the reason, the reason before the instants.
		{with(func(r *wire.SportAttemptReportRequest) {
			r.Attempt = "x"
			r.Reason = attemptStr("X")
			r.ReceivedAt = at(1970)
		}), badKey},
		{with(func(r *wire.SportAttemptReportRequest) { r.Reason = attemptStr("X"); r.ReceivedAt = at(1970) }), badReason},
		{with(func(r *wire.SportAttemptReportRequest) { r.ReceivedAt = at(1970); r.FinishedAt = at(1970) }),
			"receivedAt must be between 2000 and 2100"},
		// The instants are checked before the attempt is looked up: an unknown attempt with a bad instant is 400.
		{with(func(r *wire.SportAttemptReportRequest) {
			r.Attempt = "sport-free:" + entry + ":9"
			r.FinishedAt = at(1999)
		}),
			"finishedAt must be between 2000 and 2100"},
	}
	for _, c := range cases {
		_, err := h.s.report(h.ctx(), f.owner, c.req, androidReporter())
		var e *apierr.Error
		if !errors.As(err, &e) || e.Code != apierr.InvalidRequestData || e.Message != c.want {
			t.Errorf("%+v: %v, want %q", c.req, err, c.want)
		}
	}
	if rows := h.attemptReports(in); len(rows) != 0 {
		t.Fatalf("rows %+v", rows)
	}
}

func TestAttemptPrioritiesAreStoredAsSentAndADowngradeIsCounted(t *testing.T) {
	h := newHarness(t)
	f := h.attemptFixture(kindFree, true)
	in := h.prepareAttempt(f, true)
	h.counters.Drain()
	prio := func(p wire.SportAttemptPriority) *wire.SportAttemptPriority { return &p }
	pairs := [][2]*wire.SportAttemptPriority{
		{prio(wire.SportAttemptPriorityNormal), prio(wire.SportAttemptPriorityHigh)},
		{prio(wire.SportAttemptPriorityHigh), prio(wire.SportAttemptPriorityHigh)},
		{prio(wire.SportAttemptPriorityUnknown), prio(wire.SportAttemptPriorityUnknown)},
		{prio(wire.SportAttemptPriorityNormal), nil},
		{nil, nil},
	}
	for _, p := range pairs {
		r := failedReport(in)
		r.Priority, r.OriginalPriority = p[0], p[1]
		if !must(h.s.report(h.ctx(), f.owner, r, androidReporter())) {
			t.Fatal("not stored")
		}
	}
	var got [][2]*string
	for _, r := range h.attemptReports(in) {
		got = append(got, [2]*string{r.Priority, r.OriginalPriority})
	}
	want := [][2]*string{{attemptStr("NORMAL"), attemptStr("HIGH")}, {attemptStr("HIGH"), attemptStr("HIGH")}, {attemptStr("UNKNOWN"), attemptStr("UNKNOWN")},
		{attemptStr("NORMAL"), nil}, {nil, nil}}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("priorities %v", got)
	}
	counted := map[[3]string]int64{}
	for k, v := range h.attemptCounts() {
		if k[0] == "sport_attempt_priority" {
			counted[k] = v
		}
	}
	// By the priority sent with, then the one arrived with.
	wantCounts := map[[3]string]int64{
		{"sport_attempt_priority", "HIGH", "NORMAL"}:     1,
		{"sport_attempt_priority", "HIGH", "HIGH"}:       1,
		{"sport_attempt_priority", "UNKNOWN", "UNKNOWN"}: 1,
	}
	if !reflect.DeepEqual(counted, wantCounts) {
		t.Fatalf("counts %v", counted)
	}
}

func TestAttemptRepeatedReportCountsNoPriority(t *testing.T) {
	h := newHarness(t)
	f := h.attemptFixture(kindAuto, true)
	in := h.prepareAttempt(f, true)
	rep := androidReporter()
	r := failedReport(in)
	normal, high := wire.SportAttemptPriorityNormal, wire.SportAttemptPriorityHigh
	r.Priority, r.OriginalPriority = &normal, &high
	must(h.s.report(h.ctx(), f.owner, r, rep))
	h.counters.Drain()
	if must(h.s.report(h.ctx(), f.owner, r, rep)) {
		t.Fatal("stored twice")
	}
	if got := h.attemptCounts(); len(got) != 0 {
		t.Fatalf("counts %v", got)
	}
}

func TestAttemptDeviceClockFarOffIsStoredAsSentAndTheStartMayBeAbsent(t *testing.T) {
	h := newHarness(t)
	f := h.attemptFixture(kindFree, true)
	in := h.prepareAttempt(f, true)
	skewed := time.Date(2019, 5, 1, 3, 0, 0, 0, time.FixedZone("+03:00", 3*3600))
	r := attemptReport(in, wire.SportAttemptOutcomeSkipped, "signed_out")
	r.ReceivedAt, r.StartedAt, r.FinishedAt = jsonx.NewOffsetDateTime(skewed), nil, jsonx.NewOffsetDateTime(skewed.Add(time.Second))
	must(h.s.report(h.ctx(), f.owner, r, androidReporter()))
	rows := h.attemptReports(in)
	if len(rows) != 1 || !rows[0].ReceivedAt.Equal(skewed) || rows[0].StartedAt != nil ||
		!rows[0].FinishedAt.Equal(skewed.Add(time.Second)) || *rows[0].Reason != "signed_out" {
		t.Fatalf("rows %+v", rows)
	}
}

func TestAttemptRetentionDeletesTheAttemptWithItsReports(t *testing.T) {
	h := newHarness(t)
	f := h.attemptFixture(kindFree, true)
	in := h.prepareAttempt(f, true)
	must(h.s.report(h.ctx(), f.owner, failedReport(in), androidReporter()))
	if n := must(h.s.deleteAttemptsBefore(h.ctx(), h.now().Add(time.Second), 10)); n != 1 {
		t.Fatalf("deleted %d", n)
	}
	if rows := h.attemptRows(f.owner); len(rows) != 0 {
		t.Fatalf("rows %+v", rows)
	}
	if n := h.count(`SELECT count(*) FROM sport_attempt_reports`); n != 0 {
		t.Fatalf("%d reports", n)
	}
	if sent := h.push.all(); len(sent) != 0 {
		t.Fatalf("pushed %+v", sent)
	}
}

func TestAttemptKeyParsing(t *testing.T) {
	for _, c := range []struct {
		in   string
		want *attemptKey
	}{
		{"sport-free:42:3", &attemptKey{kindFree, 42, 3}},
		{"sport-auto:1:1", &attemptKey{kindAuto, 1, 1}},
		{"sport-auto:999999999999999999:999999999", &attemptKey{kindAuto, 999999999999999999, 999999999}},
		{"sport-auto:1000000000000000000:1", nil}, // 19 digits
		{"sport-auto:1:1000000000", nil},          // 10 digits
		{"sport-AUTO:1:1", nil},
		{"Sport-auto:1:1", nil},
		{"sport-free:01:1", nil},
		{"sport-free:1:0", nil},
		{"sport-free:-1:1", nil},
		{"sport-free:1:1 ", nil},
		{" sport-free:1:1", nil},
		{"sport-free:1:1\n", nil},
		{"sport-free:1", nil},
		{"", nil},
	} {
		got, ok := parseAttemptKey(c.in)
		if (c.want == nil) == ok || (ok && got != *c.want) {
			t.Errorf("%q: %+v %v", c.in, got, ok)
		}
		if ok && got.wire() != c.in {
			t.Errorf("%q: wire %q", c.in, got.wire())
		}
	}
	// The length cap applies before the pattern.
	if _, ok := parseAttemptKey("sport-free:1:1" + strings.Repeat(" ", 60)); ok {
		t.Error("long key parsed")
	}
}

// reporterOf is the SportAttemptController's choice: X-Client when it names an app, else X-App-Version.
func TestAttemptReporterOf(t *testing.T) {
	install := uuid.MustParse("00000000-0000-4000-8000-000000000702")
	android, ios := client.AppPlatformAndroid, client.AppPlatformIOS
	for _, c := range []struct {
		name, xClient, xAppVersion string
		want                       reporter
	}{
		{"X-Client wins", "kind=android; version=2.4.0; build=20400; install=" + install.String(), "2.3.0 (20300); ios; testflight",
			reporter{&install, &android, attemptStr("2.4.0")}},
		{"iOS X-Client", "kind=ios; version=2.4.1; install=" + install.String(), "", reporter{&install, &ios, attemptStr("2.4.1")}},
		{"X-App-Version only", "", "2.3.0 (20300); ios; testflight", reporter{nil, &ios, attemptStr("2.3.0")}},
		{"a non-app X-Client falls back", "kind=web; version=1.0.0", "2.3.0 (20300); ios; testflight", reporter{nil, &ios, attemptStr("2.3.0")}},
		{"nothing", "", "", reporter{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got := reporterOf(c.xClient, c.xAppVersion); !reflect.DeepEqual(got, c.want) {
				t.Fatalf("%+v", got)
			}
		})
	}
}
