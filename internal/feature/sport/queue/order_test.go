package queue

import (
	"context"
	"slices"
	"testing"
)

// Ports of the Kotlin SportAutoQueueOrderTest. Kotlin mocked the occurrence repository; here the section side is real
// sport_slot_occurrences rows, so the QUEUED filter of the lookup is covered too.

// orderEntries creates n waiting auto entries of different owners, in creation order.
func (h *harness) orderEntries(n int) []int64 {
	h.t.Helper()
	ids := make([]int64, n)
	for i := range ids {
		ids[i] = h.auto(h.owner(), h.lesson(lessonOpt{}), entryOpt{}).EntryID
	}
	return ids
}

// orderSectionQueued records entryID as queued by a section occurrence in state, the way the section pass does.
func (h *harness) orderSectionQueued(entryID int64, state string) {
	h.t.Helper()
	e := h.findAuto(entryID)
	var sub int64
	h.scalar(&sub, `INSERT INTO sport_slot_subscriptions (user_id, slot_key, source_lesson_id, last_opened_ends_at,
			created_at)
		VALUES ($1, 'synthetic-slot', $2, $3, $3) RETURNING id`, e.UserID, e.PrototypeLessonID, h.now())
	h.exec(`INSERT INTO sport_slot_occurrences (subscription_id, starts_at, ends_at, state, entry_id)
		VALUES ($1, $2, $3, $4, $5)`, sub, e.Pred.PredictedStart, e.Pred.PredictedEnd, state, entryID)
}

func (h *harness) ordered(queue []int64) []int64 {
	h.t.Helper()
	return must(orderQueue(h.ctx(), h.s, queue, func(id int64) int64 { return id }))
}

func TestOrderSectionsAndManualTakeTurnsSectionFirst(t *testing.T) {
	h := newHarness(t)
	e := h.orderEntries(4)
	for _, id := range e[:3] {
		h.orderSectionQueued(id, "QUEUED")
	}
	if got, want := h.ordered(e), []int64{e[0], e[3], e[1], e[2]}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

func TestOrderLongerSideGoesOnWhenTheOtherRunsOut(t *testing.T) {
	h := newHarness(t)
	e := h.orderEntries(4)
	h.orderSectionQueued(e[3], "QUEUED")
	if got, want := h.ordered(e), []int64{e[3], e[0], e[1], e[2]}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

func TestOrderQueueOfOneSideKeepsItsOrder(t *testing.T) {
	h := newHarness(t)
	e := h.orderEntries(3)
	queue := []int64{e[2], e[0], e[1]}
	if got := h.ordered(queue); !slices.Equal(got, queue) {
		t.Fatalf("manual only: %v", got)
	}
	for _, id := range e {
		h.orderSectionQueued(id, "QUEUED")
	}
	if got := h.ordered(queue); !slices.Equal(got, queue) {
		t.Fatalf("sections only: %v", got)
	}
}

// Only a QUEUED occurrence puts its entry on the section side.
func TestOrderOnlyQueuedOccurrencesCountAsSections(t *testing.T) {
	h := newHarness(t)
	e := h.orderEntries(3)
	h.orderSectionQueued(e[1], "SKIPPED")
	h.orderSectionQueued(e[2], "QUEUED")
	if got, want := h.ordered(e), []int64{e[2], e[0], e[1]}; !slices.Equal(got, want) {
		t.Fatalf("%v, want %v", got, want)
	}
}

// FIFO and a queue too short to reorder never read the database: the service has no store here.
func TestOrderFIFOKeepsTheQueueAsItIs(t *testing.T) {
	ctx := context.Background()
	id := func(v int64) int64 { return v }
	if got := must(orderQueue(ctx, &service{order: QueueOrderFIFO}, []int64{2, 1}, id)); !slices.Equal(got, []int64{2, 1}) {
		t.Fatalf("fifo %v", got)
	}
	if got := must(orderQueue(ctx, &service{order: QueueOrderAlternating}, []int64{7}, id)); !slices.Equal(got, []int64{7}) {
		t.Fatalf("single %v", got)
	}
}

func TestOrderAlternateInterleavesFirstLeading(t *testing.T) {
	cases := []struct{ first, second, want []int }{
		{[]int{1, 2, 3}, []int{10}, []int{1, 10, 2, 3}},
		{[]int{5}, []int{1, 2, 3}, []int{5, 1, 2, 3}},
		{nil, []int{3, 1}, []int{3, 1}},
		{[]int{1, 2}, []int{3, 4}, []int{1, 3, 2, 4}},
	}
	for _, c := range cases {
		if got := alternate(c.first, c.second); !slices.Equal(got, c.want) {
			t.Errorf("alternate(%v, %v) = %v, want %v", c.first, c.second, got, c.want)
		}
	}
}
