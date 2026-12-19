package queue

import (
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
)

// Ports of the sport attempt part of the Kotlin SportUpdateLogRetentionTest (J7) and of the job wiring of
// TechnicalLogRetentionService and the expiry schedulers (J4, J5). The harness keeps 30 days and a batch of 1000.

func (h *harness) insertAttempt(owner uuid.UUID, attempt int, reservedAt time.Time) int64 {
	var id int64
	h.scalar(&id, `INSERT INTO sport_attempts (queue, entry_id, attempt, user_id, lesson_id, executor, reserved_at)
		VALUES ('FREE', 9201, $1, $2, 9101, 'PUSH', $3) RETURNING id`, attempt, owner, reservedAt)
	return id
}

func (h *harness) insertAttemptReport(attempt int64) {
	h.exec(`INSERT INTO sport_attempt_reports (attempt_id, outcome, received_at, finished_at, reported_at)
		VALUES ($1, 'BOOKED', now(), now(), now())`, attempt)
}

func (h *harness) int64List(sql string) []int64 {
	h.t.Helper()
	rows, err := h.db.Pool().Query(h.ctx(), sql)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var v int64
		if err := rows.Scan(&v); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, v)
	}
	return out
}

// retainedTables are what attempt retention must never touch.
var retainedTables = []string{
	"sport_lessons", "sport_sections", "sport_buildings", "sport_teachers", "sport_time_slots",
	"sport_auto_sign_entries", "sport_free_sign_entries", "sport_bookings", "users",
}

func (h *harness) tableRows() map[string][]string {
	h.t.Helper()
	out := map[string][]string{}
	for _, table := range retainedTables {
		rows, err := h.db.Pool().Query(h.ctx(), `SELECT to_jsonb(e)::text FROM `+table+` e ORDER BY 1`)
		if err != nil {
			h.t.Fatal(err)
		}
		var list []string
		for rows.Next() {
			var s string
			if err := rows.Scan(&s); err != nil {
				h.t.Fatal(err)
			}
			list = append(list, s)
		}
		rows.Close()
		out[table] = list
	}
	return out
}

func TestRetentionDeletesAttemptsOlderThan30DaysWithTheirReportsAndNothingElse(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()
	// Queue history that must survive.
	start := h.now().Add(3 * time.Hour)
	target := h.lesson(lessonOpt{start: start})
	h.auto(owner, h.lesson(lessonOpt{start: start.Add(-predictionPeriod)}), entryOpt{})
	h.free(owner, target, entryOpt{})
	h.book(owner, target)

	cutoff := h.now().Add(-30 * 24 * time.Hour)
	expired := h.insertAttempt(owner, 1, cutoff.Add(-time.Microsecond))
	boundary := h.insertAttempt(owner, 2, cutoff)
	fresh := h.insertAttempt(owner, 3, h.now())
	h.insertAttemptReport(expired)
	h.insertAttemptReport(fresh)
	before := h.tableRows()

	if n := must(h.s.deleteOldAttempts(h.ctx())); n != 1 {
		t.Fatalf("deleted %d", n)
	}

	if after := h.tableRows(); !reflect.DeepEqual(after, before) {
		t.Fatal("other tables changed")
	}
	if got := h.int64List(`SELECT id FROM sport_attempts ORDER BY id`); !reflect.DeepEqual(got, []int64{boundary, fresh}) {
		t.Fatalf("attempts %v", got)
	}
	if got := h.int64List(`SELECT attempt_id FROM sport_attempt_reports`); !reflect.DeepEqual(got, []int64{fresh}) {
		t.Fatalf("reports %v", got)
	}
	if n := must(h.s.deleteOldAttempts(h.ctx())); n != 0 {
		t.Fatalf("second run deleted %d", n)
	}
}

func TestRetentionCutoffFollowsTheConfiguredDays(t *testing.T) {
	h := newHarness(t)
	h.s.attemptDays = 7
	owner := h.owner()
	old := h.insertAttempt(owner, 1, h.now().Add(-7*24*time.Hour-time.Second))
	kept := h.insertAttempt(owner, 2, h.now().Add(-7*24*time.Hour+time.Second))
	if n := must(h.s.deleteOldAttempts(h.ctx())); n != 1 {
		t.Fatalf("deleted %d", n)
	}
	if got := h.int64List(`SELECT id FROM sport_attempts`); !reflect.DeepEqual(got, []int64{kept}) {
		t.Fatalf("attempts %v, old %d", got, old)
	}
}

func TestRetentionRunsInBoundedBatches(t *testing.T) {
	h := newHarness(t)
	h.s.retentionBatch = 1
	owner := h.owner()
	cutoff := h.now().Add(-30 * 24 * time.Hour)
	for i := 1; i <= 3; i++ {
		h.insertAttempt(owner, i, cutoff.Add(-time.Duration(i)*time.Second))
	}
	// Batch size 1: three batches; the fourth, short of a full batch, ends the run.
	if n := must(h.s.deleteOldAttempts(h.ctx())); n != 3 {
		t.Fatalf("deleted %d", n)
	}
	if n := h.count(`SELECT count(*) FROM sport_attempts`); n != 0 {
		t.Fatalf("%d left", n)
	}
}

func TestRetentionStopsAt100BatchesAndTheNextRunFinishesTheBacklog(t *testing.T) {
	h := newHarness(t)
	h.s.retentionBatch = 1
	owner := h.owner()
	cutoff := h.now().Add(-30 * 24 * time.Hour)
	var expired []int64
	for i := 1; i <= 101; i++ {
		expired = append(expired, h.insertAttempt(owner, i, cutoff.Add(-time.Second)))
	}
	fresh := h.insertAttempt(owner, 102, h.now())

	if n := must(h.s.deleteOldAttempts(h.ctx())); n != 100 {
		t.Fatalf("first run %d", n)
	}
	// Batches go by id: the newest id of the backlog is the one left.
	if got := h.int64List(`SELECT id FROM sport_attempts ORDER BY id`); !reflect.DeepEqual(got, []int64{expired[100], fresh}) {
		t.Fatalf("after the first run %v", got)
	}
	if n := must(h.s.deleteOldAttempts(h.ctx())); n != 1 {
		t.Fatalf("second run %d", n)
	}
	if n := must(h.s.deleteOldAttempts(h.ctx())); n != 0 {
		t.Fatalf("third run %d", n)
	}
	if got := h.int64List(`SELECT id FROM sport_attempts`); !reflect.DeepEqual(got, []int64{fresh}) {
		t.Fatalf("left %v", got)
	}
}

func TestQueueJobs(t *testing.T) {
	h := newHarness(t)
	jobs := h.m.Jobs()
	type view struct {
		Name, Cron string
		Every      time.Duration
		Scope      sched.Scope
		Group      string
		HasRun     bool
	}
	var got []view
	for _, j := range jobs {
		got = append(got, view{j.Name, j.Cron, j.Every, j.Scope, j.Group, j.Run != nil})
	}
	want := []view{
		{"sport.free-expiry", "0 0 * * * *", 0, sched.Leader, "", true},
		{"sport.auto-expiry", "0 0 * * * *", 0, sched.Leader, "", true},
		{"sport.attempt-retention", "0 25 4 * * *", 0, sched.Leader, "", true},
		{"sport.unanswered", "", time.Minute, sched.Leader, "", true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("jobs %+v", got)
	}
}

func (h *harness) queueJob(name string) sched.Job {
	h.t.Helper()
	for _, j := range h.m.Jobs() {
		if j.Name == name {
			return j
		}
	}
	h.t.Fatalf("no job %s", name)
	return sched.Job{}
}

// J4: a non-force free entry expires one hour before its lesson.
func TestFreeExpiryJobExpiresEntriesPastTheirDeadline(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	due := h.free(user, h.lesson(lessonOpt{start: h.now().Add(30 * time.Minute)}), entryOpt{})
	later := h.free(user, h.lesson(lessonOpt{start: h.now().Add(3 * time.Hour)}), entryOpt{})
	if err := h.queueJob("sport.free-expiry").Run(h.ctx()); err != nil {
		t.Fatal(err)
	}
	if h.status(freeTable, due) != "EXPIRED" || !h.timestamp(freeTable, due, "expired_at").Equal(h.now()) ||
		h.status(freeTable, later) != "WAITING" {
		t.Fatalf("%s %s", h.status(freeTable, due), h.status(freeTable, later))
	}
}

// J5: an auto entry expires once its predicted lesson has ended.
func TestAutoExpiryJobExpiresEntriesPastTheirPredictedEnd(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	start := h.now().Add(3 * time.Hour)
	entry := h.auto(user, h.lesson(lessonOpt{start: start.Add(-predictionPeriod)}), entryOpt{})
	run := h.queueJob("sport.auto-expiry").Run

	h.clock.Set(start.Add(time.Hour - time.Second))
	if err := run(h.ctx()); err != nil {
		t.Fatal(err)
	}
	if s := h.status(autoTable, entry); s != "WAITING" {
		t.Fatalf("expired early: %s", s)
	}
	h.clock.Set(start.Add(time.Hour + time.Second))
	if err := run(h.ctx()); err != nil {
		t.Fatal(err)
	}
	if s := h.status(autoTable, entry); s != "EXPIRED" {
		t.Fatalf("status %s", s)
	}
}

// An expiry pass whose instance lost the lease stops before its next entry.
func TestExpiryJobStopsWhenTheLeaseIsLost(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	due := h.free(user, h.lesson(lessonOpt{start: h.now().Add(30 * time.Minute)}), entryOpt{})
	h.lease.held = false
	if err := h.queueJob("sport.free-expiry").Run(h.ctx()); !errors.Is(err, errLeaseLost) {
		t.Fatalf("err %v", err)
	}
	if s := h.status(freeTable, due); s != "WAITING" {
		t.Fatalf("status %s", s)
	}
}

func TestAttemptRetentionJobDeletesOldAttempts(t *testing.T) {
	h := newHarness(t)
	owner := h.owner()
	h.insertAttempt(owner, 1, h.now().Add(-31*24*time.Hour))
	fresh := h.insertAttempt(owner, 2, h.now())
	if err := h.queueJob("sport.attempt-retention").Run(h.ctx()); err != nil {
		t.Fatal(err)
	}
	if got := h.int64List(`SELECT id FROM sport_attempts`); !reflect.DeepEqual(got, []int64{fresh}) {
		t.Fatalf("left %v", got)
	}
}
