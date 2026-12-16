package catalog

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of SportUpdateLogRetentionTest (J6): 90 days, batch size 1 as there.

func retentionHarness(t *testing.T) *harness {
	h := newHarness(t)
	h.s.batch = 1
	return h
}

func (h *harness) cutoff() time.Time { return h.clock.Now().Add(-90 * 24 * time.Hour) }

func (h *harness) insertLog(at time.Time) int64 {
	h.t.Helper()
	var id int64
	if err := h.db.Pool().QueryRow(h.ctx(), `INSERT INTO sport_update_logs (update_timestamp, outcome, duration_millis,
		received_lessons, new_lessons_added, updated_lessons, skipped_lessons) VALUES ($1, 'SUCCESS', 5, 1, 1, 0, 0)
		RETURNING id`, at).Scan(&id); err != nil {
		h.t.Fatal(err)
	}
	return id
}

func (h *harness) logIDs() []int64 {
	h.t.Helper()
	rows, err := h.db.Pool().Query(h.ctx(), `SELECT id FROM sport_update_logs ORDER BY id`)
	if err != nil {
		h.t.Fatal(err)
	}
	defer rows.Close()
	out := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			h.t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

func (h *harness) retain(want int64) {
	h.t.Helper()
	got, err := h.s.deleteOldLogs(h.ctx())
	if err != nil || got != want {
		h.t.Fatalf("deleted %d (%v), want %d", got, err, want)
	}
}

func TestRetentionOfEmptyHistory(t *testing.T) {
	h := retentionHarness(t)
	h.retain(0)
	if len(h.logIDs()) != 0 {
		t.Fatal(h.logIDs())
	}
}

func TestRetentionCutoffIsStrict(t *testing.T) {
	h := retentionHarness(t)
	h.insertLog(h.cutoff().Add(-time.Microsecond))
	boundary := h.insertLog(h.cutoff())
	newer := h.insertLog(h.cutoff().Add(time.Microsecond))
	h.retain(1)
	if got := h.logIDs(); !slices.Equal(got, []int64{boundary, newer}) {
		t.Fatal(got)
	}
	h.retain(0)
}

func TestRetentionBatchOrdersByTimeThenID(t *testing.T) {
	h := retentionHarness(t)
	c := h.cutoff()
	newest := h.insertLog(c.Add(-time.Second))
	h.insertLog(c.Add(-3 * time.Second))
	laterTie := h.insertLog(c.Add(-3 * time.Second))
	h.insertLog(c.Add(-5 * time.Second))
	middle := h.insertLog(c.Add(-2 * time.Second))
	n, err := h.s.st.deleteLogsBefore(h.ctx(), c, 2)
	if err != nil || n != 2 {
		t.Fatal(n, err)
	}
	if got := h.logIDs(); !slices.Equal(got, []int64{newest, laterTie, middle}) {
		t.Fatal(got)
	}
	if n, err := h.s.st.deleteLogsBefore(h.ctx(), c, 10); err != nil || n != 3 {
		t.Fatal(n, err)
	}
}

func TestRetentionStopsAtHundredBatches(t *testing.T) {
	h := retentionHarness(t)
	var last int64
	for range 101 {
		last = h.insertLog(h.cutoff().Add(-time.Second))
	}
	fresh := h.insertLog(h.clock.Now())
	h.retain(100)
	if got := h.logIDs(); !slices.Equal(got, []int64{last, fresh}) {
		t.Fatal(got)
	}
	h.retain(1)
	h.retain(0)
	if got := h.logIDs(); !slices.Equal(got, []int64{fresh}) {
		t.Fatal(got)
	}
}

// preserved are the tables retention must not touch, as JSON.
var preserved = []string{"users", "sport_lessons", "sport_bookings", "sport_buildings", "sport_sections",
	"sport_teachers", "sport_time_slots", "sport_free_sign_entries", "sport_auto_sign_entries", "user_settings"}

func (h *harness) snapshot() map[string]string {
	h.t.Helper()
	out := map[string]string{}
	for _, table := range preserved {
		out[table] = h.text(`SELECT COALESCE(jsonb_agg(to_jsonb(t) ORDER BY to_jsonb(t)::text)::text, '') FROM ` + table + ` t`)
	}
	return out
}

func TestRetentionCascadesLinksOnly(t *testing.T) {
	h := retentionHarness(t)
	h.clock.Set(time.Date(2026, 9, 9, 12, 0, 0, 0, h.clock.Now().Location()))
	owner := h.users.add(t, 100000, wire.SharingVisibilityNobody)
	h.refs(refsID)
	h.apply(apiLesson(9101, h.clock.Now().Add(time.Hour), refsID), apiLesson(9102, h.clock.Now().Add(2*time.Hour), refsID))
	h.book(owner, 9101)
	h.exec(`DELETE FROM sport_update_logs`)
	expired := h.insertLog(h.cutoff().Add(-time.Second))
	fresh := h.insertLog(h.clock.Now())
	h.exec(`INSERT INTO sport_update_logs_new_lessons VALUES ($1, 9101), ($2, 9102)`, expired, fresh)
	before := h.snapshot()
	freshRow := h.text(`SELECT to_jsonb(l)::text FROM sport_update_logs l WHERE id = $1`, fresh)

	h.retain(1)

	if after := h.snapshot(); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("changed:\n%v\n%v", before, after)
	}
	if got := h.logIDs(); !slices.Equal(got, []int64{fresh}) {
		t.Fatal(got)
	}
	if got := h.text(`SELECT to_jsonb(l)::text FROM sport_update_logs l WHERE id = $1`, fresh); got != freshRow {
		t.Fatal(got)
	}
	if got := h.text(`SELECT string_agg(sport_update_log_id || ':' || new_lessons_id, ',') FROM sport_update_logs_new_lessons`); got != fmt.Sprintf("%d:9102", fresh) {
		t.Fatal(got)
	}
}

// Every batch commits on its own: a caller's rollback does not bring the logs back.
func TestRetentionSurvivesCallerRollback(t *testing.T) {
	h := retentionHarness(t)
	h.insertLog(h.cutoff().Add(-time.Second))
	err := h.db.InTx(h.ctx(), func(ctx context.Context) error {
		if _, err := h.db.Q(ctx).Exec(ctx, `INSERT INTO sport_buildings (id, name) VALUES (9999, 'Caller rollback fixture')`); err != nil {
			return err
		}
		if n, err := h.s.deleteOldLogs(ctx); err != nil || n != 1 {
			t.Fatalf("%d %v", n, err)
		}
		return errRollback
	})
	if !errors.Is(err, errRollback) {
		t.Fatal(err)
	}
	if len(h.logIDs()) != 0 || h.count(`SELECT count(*) FROM sport_buildings WHERE id = 9999`) != 0 {
		t.Fatal("rollback")
	}
}

// A later database failure keeps the committed batches, and J6 logs the SQL state without the database's message.
func TestRetentionFailureKeepsCommittedBatches(t *testing.T) {
	h := retentionHarness(t)
	first := h.insertLog(h.cutoff().Add(-3 * time.Second))
	blocked := h.insertLog(h.cutoff().Add(-2 * time.Second))
	last := h.insertLog(h.cutoff().Add(-time.Second))
	h.exec(fmt.Sprintf(`CREATE FUNCTION reject_retention_fixture() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF OLD.id = %d THEN
				RAISE EXCEPTION 'synthetic-retention-secret' USING ERRCODE = '45000';
			END IF;
			RETURN OLD;
		END;
		$$`, blocked))
	h.exec(`CREATE TRIGGER reject_retention_fixture BEFORE DELETE ON sport_update_logs FOR EACH ROW
		EXECUTE FUNCTION reject_retention_fixture()`)

	if err := h.s.cleanupUpdateLogs(h.ctx()); err != nil {
		t.Fatal(err)
	}
	if got := h.logIDs(); !slices.Equal(got, []int64{blocked, last}) || slices.Contains(got, first) {
		t.Fatal(got)
	}
	lines := h.logs.containing("retention")
	if len(lines) != 1 || !strings.Contains(lines[0], "sqlState=45000") || strings.Contains(lines[0], "synthetic-retention-secret") ||
		!strings.HasPrefix(lines[0], "ERROR ") {
		t.Fatalf("%q", lines)
	}

	h.exec(`DROP TRIGGER reject_retention_fixture ON sport_update_logs`)
	h.exec(`DROP FUNCTION reject_retention_fixture()`)
	h.retain(2)
	if len(h.logIDs()) != 0 {
		t.Fatal(h.logIDs())
	}
}

// Admin reads the refresh history through its port.
func TestCatalogAdminPort(t *testing.T) {
	h := newHarness(t)
	p := h.m.Admin()
	ctx := h.ctx()
	if at, err := p.LastAt(ctx, wire.SportUpdateOutcomeSuccess); err != nil || at != nil {
		t.Fatalf("%v %v", at, err)
	}
	if rows, err := p.CountOutcomesSince(ctx, time.Time{}); err != nil || rows == nil || len(rows) != 0 {
		t.Fatalf("%v %v", rows, err)
	}
	now := h.clock.Now()
	insert := func(at time.Time, outcome string, duration int64, category any) int64 {
		var id int64
		if err := h.db.Pool().QueryRow(ctx, `INSERT INTO sport_update_logs (update_timestamp, outcome, duration_millis,
			received_lessons, new_lessons_added, updated_lessons, skipped_lessons, error_category)
			VALUES ($1, $2, $3, 3, 2, 1, 0, $4) RETURNING id`, at, outcome, duration, category).Scan(&id); err != nil {
			t.Fatal(err)
		}
		return id
	}
	insert(now.Add(-48*time.Hour), "SUCCESS", 100, nil)
	a := insert(now.Add(-time.Hour), "SUCCESS", 10, nil)
	b := insert(now.Add(-time.Hour), "SUCCESS", 20, nil)
	c := insert(now.Add(-30*time.Minute), "FAILED", 5, "NETWORK")
	d := insert(now.Add(-20*time.Minute), "PARTIAL", 7, "MAPPING")
	insert(now.Add(-72*time.Hour), "FAILED", 1, "AUTH")

	since := now.Add(-24 * time.Hour)
	outcomes, err := p.CountOutcomesSince(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(outcomes, func(x, y ports.SportOutcomeRow) int {
		return strings.Compare(string(x.Outcome), string(y.Outcome))
	})
	if fmt.Sprint(outcomes) != "[{FAILED 1 5} {PARTIAL 1 7} {SUCCESS 2 30}]" {
		t.Fatal(outcomes)
	}
	errs, err := p.CountErrorsSince(ctx, since)
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(errs, func(x, y ports.SportErrorRow) int {
		return strings.Compare(string(x.Category), string(y.Category))
	})
	if fmt.Sprint(errs) != "[{MAPPING 1} {NETWORK 1}]" {
		t.Fatal(errs)
	}
	if at, err := p.LastAt(ctx, wire.SportUpdateOutcomeSuccess); err != nil || at == nil || !at.Equal(now.Add(-time.Hour)) {
		t.Fatalf("%v %v", at, err)
	}
	latest, err := p.Latest(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, l := range latest {
		ids = append(ids, l.ID)
	}
	if len(ids) != 6 || !slices.Equal(ids[:4], []int64{d, c, b, a}) {
		t.Fatal(ids)
	}
	if l := latest[0]; l.Outcome != wire.SportUpdateOutcomePartial || l.ErrorCategory == nil ||
		*l.ErrorCategory != wire.SportUpdateErrorCategoryMapping || l.DurationMillis != 7 || l.ReceivedLessons != 3 ||
		l.NewLessonsAdded != 2 || l.UpdatedLessons != 1 {
		t.Fatalf("%+v", l)
	}
	for range 60 {
		insert(now, "SUCCESS", 1, nil)
	}
	if latest, err := p.Latest(ctx); err != nil || len(latest) != 50 {
		t.Fatal(len(latest), err)
	}
}
