package queue

import (
	"errors"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
)

// Ports of the Kotlin SportAutoSignLimitTest, plus the parts of SportAutoSignService.getLimits and
// SportAutoSignSettings it relies on: the rolling window, the offsets of nextAvailableAt and the limit message.

// limitsAPIError is err as the API error it must be.
func limitsAPIError(t *testing.T, err error, status int) *apierr.Error {
	t.Helper()
	var e *apierr.Error
	if !errors.As(err, &e) || e.Status != status {
		t.Fatalf("want %d, got %v", status, err)
	}
	return e
}

func TestLimitsDefaultWithoutStoredSettingIgnoresRetiredColumn(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	// The retired per-user column must not be read.
	h.exec(`INSERT INTO user_settings (user_id, auto_sign_limit) VALUES ($1, 1)`, user)
	h.auto(user, h.lesson(lessonOpt{}), entryOpt{})

	limits := must(h.s.autoLimits(h.ctx(), user))
	if limits.Limit != defaultAutoSignLimit || limits.Available != defaultAutoSignLimit-1 {
		t.Fatalf("%+v", limits)
	}
	if stored := must(h.s.autoSignLimit(h.ctx())); stored.Overridden || stored.UpdatedAt != nil {
		t.Fatalf("%+v", stored)
	}
}

func TestLimitsStoredLimitAppliesToEveryUserAtOnce(t *testing.T) {
	h := newHarness(t)
	admin, busy, idle := h.owner(), h.owner(), h.owner()
	h.auto(busy, h.lesson(lessonOpt{}), entryOpt{})
	h.auto(busy, h.lesson(lessonOpt{roomID: 11}), entryOpt{})

	if err := h.s.storeAutoSignLimit(h.ctx(), 2, admin, h.now()); err != nil {
		t.Fatal(err)
	}
	b, i := must(h.s.autoLimits(h.ctx(), busy)), must(h.s.autoLimits(h.ctx(), idle))
	if b.Limit != 2 || i.Limit != 2 || b.Available != 0 || i.Available != 2 {
		t.Fatalf("busy %+v idle %+v", b, i)
	}
	_, err := h.s.createAuto(h.ctx(), busy, h.lesson(lessonOpt{roomID: 12}))
	e := limitsAPIError(t, err, http.StatusConflict)
	// Both entries were created at INITIAL_NOW without a notification: the slot frees 30 days later, written in UTC.
	if e.Code != apierr.BusinessRule || e.Message != "Auto-sign limit reached. Next available slot at 2026-10-21T06:00Z" {
		t.Fatalf("%+v", e)
	}

	if err := h.s.storeAutoSignLimit(h.ctx(), 3, admin, h.now()); err != nil {
		t.Fatal(err)
	}
	if l := must(h.s.autoLimits(h.ctx(), busy)); l.Available != 1 {
		t.Fatalf("%+v", l)
	}
	must(h.s.createAuto(h.ctx(), busy, h.lesson(lessonOpt{roomID: 12})))
	if l := must(h.s.autoLimits(h.ctx(), busy)); l.Available != 0 {
		t.Fatalf("%+v", l)
	}
	stored := must(h.s.autoSignLimit(h.ctx()))
	if stored.Limit != 3 || !stored.Overridden || stored.UpdatedAt == nil || !stored.UpdatedAt.Equal(h.now()) {
		t.Fatalf("%+v", stored)
	}
}

func TestLimitsZeroStopsNewEntriesAndKeepsQueuedOnes(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	queued := h.auto(user, h.lesson(lessonOpt{}), entryOpt{})
	h.autoSignLimit(0)

	if l := must(h.s.autoLimits(h.ctx(), user)); l.Available != 0 {
		t.Fatalf("%+v", l)
	}
	_, err := h.s.createAuto(h.ctx(), user, h.lesson(lessonOpt{roomID: 11}))
	limitsAPIError(t, err, http.StatusConflict)
	var ids []int64
	for _, e := range must(h.s.autoEntries(h.ctx(), user)) {
		if !e.IsCancelled {
			ids = append(ids, e.ID)
		}
	}
	if !slices.Equal(ids, []int64{queued.EntryID}) {
		t.Fatalf("%v", ids)
	}
}

// A stored value only SQL can write, out of range or not a number, counts as the default but is still an override.
func TestLimitsStoredValueOutsideTheRangeCountsAsDefault(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	for _, value := range []string{"1000", "101", "-1", "ten", ""} {
		h.exec(`INSERT INTO app_settings (key, value, updated_at) VALUES ($1, $2, now())
			ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value`, autoSignLimitKey, value)
		if l := must(h.s.autoLimits(h.ctx(), user)); l.Limit != defaultAutoSignLimit {
			t.Errorf("%q: %+v", value, l)
		}
		if stored := must(h.s.autoSignLimit(h.ctx())); !stored.Overridden {
			t.Errorf("%q: %+v", value, stored)
		}
	}
	for _, value := range []string{"0", "100"} {
		h.exec(`UPDATE app_settings SET value = $2 WHERE key = $1`, autoSignLimitKey, value)
		if stored := must(h.s.autoSignLimit(h.ctx())); stored.Limit == defaultAutoSignLimit {
			t.Errorf("%q: %+v", value, stored)
		}
	}
}

func TestLimitsStoreRejectsValuesOutsideTheRange(t *testing.T) {
	h := newHarness(t)
	admin := h.owner()
	for _, limit := range []int{-1, 101} {
		e := limitsAPIError(t, h.s.storeAutoSignLimit(h.ctx(), limit, admin, h.now()), http.StatusBadRequest)
		if e.Code != apierr.InvalidRequestData || e.Message != "Auto-sign limit must be in 0..100" {
			t.Fatalf("%d: %+v", limit, e)
		}
	}
	if n := h.count(`SELECT count(*) FROM app_settings WHERE key = $1`, autoSignLimitKey); n != 0 {
		t.Fatalf("a rejected limit was stored")
	}
	for _, limit := range []int{0, 100} {
		if err := h.s.storeAutoSignLimit(h.ctx(), limit, admin, h.now()); err != nil {
			t.Fatalf("%d: %v", limit, err)
		}
		if got := must(h.s.autoSignLimit(h.ctx())).Limit; got != limit {
			t.Fatalf("%d stored as %d", limit, got)
		}
	}
}

// nextAvailableAt is OffsetDateTime.now(clock) in the clock's zone while a slot is free, and the oldest active usage
// plus 30 days at ZoneOffset.UTC otherwise; a first notification counts instead of the creation.
func TestLimitsNextAvailableAtOffsets(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	free := must(h.s.autoLimits(h.ctx(), user))
	if _, offset := free.NextAvailableAt.Zone(); offset != 3*3600 || !free.NextAvailableAt.Equal(h.now()) {
		t.Fatalf("free %v", free.NextAvailableAt)
	}

	h.autoSignLimit(1)
	entry := h.auto(user, h.lesson(lessonOpt{}), entryOpt{})
	notified := h.now().Add(-time.Hour - 5*time.Second - 120*time.Millisecond)
	h.exec(`UPDATE sport_auto_sign_entries SET status = 'NOTIFIED', first_notified_at = $2, notification_attempts = 1
		WHERE id = $1`, entry.EntryID, notified)
	full := must(h.s.autoLimits(h.ctx(), user))
	want := notified.Add(limitWindow)
	if _, offset := full.NextAvailableAt.Zone(); offset != 0 || full.NextAvailableAt.Location() != time.UTC ||
		!full.NextAvailableAt.Equal(want) || full.Available != 0 {
		t.Fatalf("full %+v", full)
	}
	_, err := h.s.createAuto(h.ctx(), user, h.lesson(lessonOpt{roomID: 11}))
	e := limitsAPIError(t, err, http.StatusConflict)
	if e.Message != "Auto-sign limit reached. Next available slot at 2026-10-21T04:59:54.880Z" {
		t.Fatalf("%q", e.Message)
	}
}

// The window counts waiting entries that are not cancelled, and any entry first notified within the last 30 days,
// cancelled or not; the oldest of them by COALESCE(first_notified_at, created_at) frees the next slot.
func TestLimitsRollingWindowCountsActiveUsage(t *testing.T) {
	h := newHarness(t)
	user := h.owner()
	old := h.auto(user, h.lesson(lessonOpt{}), entryOpt{})
	cancelledWaiting := h.auto(user, h.lesson(lessonOpt{roomID: 11}), entryOpt{})
	notifiedCancelled := h.auto(user, h.lesson(lessonOpt{roomID: 12}), entryOpt{})
	waiting := h.auto(user, h.lesson(lessonOpt{roomID: 13}), entryOpt{})
	h.exec(`UPDATE sport_auto_sign_entries SET status = 'SATISFIED', first_notified_at = $2 WHERE id = $1`,
		old.EntryID, h.now().Add(-limitWindow-time.Second))
	h.exec(`UPDATE sport_auto_sign_entries SET is_cancelled = true, cancelled_at = $2 WHERE id = $1`,
		cancelledWaiting.EntryID, h.now())
	h.exec(`UPDATE sport_auto_sign_entries SET status = 'NOTIFIED', is_cancelled = true, first_notified_at = $2
		WHERE id = $1`, notifiedCancelled.EntryID, h.now().Add(-limitWindow))
	h.exec(`UPDATE sport_auto_sign_entries SET created_at = $2 WHERE id = $1`, waiting.EntryID, h.now().Add(-time.Minute))

	h.autoSignLimit(2)
	l := must(h.s.autoLimits(h.ctx(), user))
	if l.Available != 0 {
		t.Fatalf("%+v", l)
	}
	// The cancelled notified entry sits exactly on the cutoff and is the oldest usage.
	if !l.NextAvailableAt.Equal(h.now()) {
		t.Fatalf("next %v", l.NextAvailableAt)
	}
	h.autoSignLimit(3)
	if l := must(h.s.autoLimits(h.ctx(), user)); l.Available != 1 {
		t.Fatalf("%+v", l)
	}
}

// javaOffsetDateTime is OffsetDateTime.toString at UTC: seconds and the fraction only when not zero, the fraction in
// groups of three digits.
func TestLimitsJavaOffsetDateTime(t *testing.T) {
	base := time.Date(2026, 10, 21, 6, 0, 0, 0, time.UTC)
	cases := []struct {
		at   time.Time
		want string
	}{
		{base, "2026-10-21T06:00Z"},
		{base.Add(5 * time.Second), "2026-10-21T06:00:05Z"},
		{base.Add(500 * time.Millisecond), "2026-10-21T06:00:00.500Z"},
		{base.Add(5*time.Second + 120*time.Millisecond), "2026-10-21T06:00:05.120Z"},
		{base.Add(123456 * time.Microsecond), "2026-10-21T06:00:00.123456Z"},
		{base.Add(10 * time.Microsecond), "2026-10-21T06:00:00.000010Z"},
		{base.Add(123456789 * time.Nanosecond), "2026-10-21T06:00:00.123456789Z"},
		{base.Add(time.Nanosecond), "2026-10-21T06:00:00.000000001Z"},
		{base.In(clock.Moscow), "2026-10-21T06:00Z"},
		{time.Date(2026, 12, 31, 23, 59, 59, 0, clock.Moscow), "2026-12-31T20:59:59Z"},
	}
	for _, c := range cases {
		if got := javaOffsetDateTime(c.at); got != c.want {
			t.Errorf("%v: %s, want %s", c.at, got, c.want)
		}
	}
}
