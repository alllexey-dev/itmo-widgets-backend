package queue

import (
	"reflect"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Only the places the queues got count, in the Moscow days of the period.
func TestRecapSignUps(t *testing.T) {
	h := newHarness(t)
	f := newStatsFixture(h)
	me, other := h.owner(), h.owner()
	const inside, before, after = "2031-03-10T06:00:00Z", "2031-03-09T20:59:59Z", "2031-03-12T21:00:00Z"
	satisfied, waiting := wire.QueueEntryStatusSatisfied, wire.QueueEntryStatusWaiting
	f.auto(me, inside, satisfied, statsMonday10, statsAutoOpt{satisfied: inside})
	f.auto(me, inside, satisfied, statsMonday10, statsAutoOpt{section: "Stat Tennis", satisfied: inside})
	f.auto(me, inside, waiting, statsMonday10, statsAutoOpt{})
	f.auto(me, before, satisfied, statsMonday10, statsAutoOpt{satisfied: inside})
	f.auto(me, after, satisfied, statsMonday10, statsAutoOpt{satisfied: after})
	f.free(me, f.lesson(), inside, satisfied, false, inside)
	f.free(me, f.lesson(), inside, waiting, true, "")
	f.free(other, f.lesson(), inside, satisfied, false, inside)

	period := statsPeriod(t, "2031-03-10", "2031-03-12")
	want := []ports.SectionSignUps{{SectionName: "Stat Swim", AutoSign: 1, FreeSign: 1}, {SectionName: "Stat Tennis", AutoSign: 1}}
	if got := must(h.m.Recap().SignUpsOf(h.ctx(), me, period)); !reflect.DeepEqual(got, want) {
		t.Fatalf("mine %+v", got)
	}
	if got := must(h.m.Recap().SignUps(h.ctx(), period)); got != 4 {
		t.Fatalf("everybody's %d", got)
	}
	if got := must(h.m.Recap().SignUpsOf(h.ctx(), h.owner(), period)); len(got) != 0 {
		t.Fatalf("a newcomer's %+v", got)
	}
}
