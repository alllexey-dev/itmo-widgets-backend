package schedule

import (
	"context"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// A lesson in common is the same pair on the same date, of friends who show the viewer their schedule.
func TestRecapCommonLessons(t *testing.T) {
	w, m := newContext(t)
	from, to := date("2026-01-01"), date("2026-12-23")
	viewer := w.person(t, 991001, wire.SharingVisibilityNobody)
	few := w.person(t, 991002, wire.SharingVisibilityFriends)
	many := w.person(t, 991003, wire.SharingVisibilityFriends)
	hidden := w.person(t, 991004, wire.SharingVisibilityNobody)
	stranger := w.person(t, 991005, wire.SharingVisibilityFriends)
	apart := w.person(t, 991006, wire.SharingVisibilityFriends)
	for _, f := range []int{few.ISU, many.ISU, hidden.ISU, apart.ISU} {
		w.befriend(viewer.ISU, f)
	}
	for i, d := range []string{"2025-12-31", "2026-01-01", "2026-10-05", "2026-12-23", "2026-12-24"} {
		pair := int64(100 + i)
		for _, p := range []int{viewer.ISU, many.ISU, hidden.ISU, stranger.ISU} {
			addLesson(t, w, p, pair, date(d), "09:00")
		}
	}
	addLesson(t, w, few.ISU, 102, date("2026-10-05"), "09:00")
	addLesson(t, w, few.ISU, 200, date("2026-10-05"), "11:00")
	addLesson(t, w, apart.ISU, 102, date("2026-10-06"), "09:00")

	got, err := m.Recap().CommonLessons(context.Background(), *viewer, from, to)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Friend.ISU != many.ISU || got[0].Lessons != 3 || got[1].Friend.ISU != few.ISU || got[1].Lessons != 1 {
		t.Fatalf("common lessons %+v", got)
	}
	if got, err = m.Recap().CommonLessons(context.Background(), *stranger, from, to); err != nil || len(got) != 0 {
		t.Fatalf("without friends: %+v, %v", got, err)
	}
}
