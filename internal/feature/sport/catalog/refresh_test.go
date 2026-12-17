package catalog

import (
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

const refs = int64(100_000_001)

func caps(pairs ...int64) map[int64]int64 {
	out := map[int64]int64{}
	for i := 0; i < len(pairs); i += 2 {
		out[pairs[i]] = pairs[i+1]
	}
	return out
}

func assertCaps(t *testing.T, got updateResult, want map[int64]int64) {
	t.Helper()
	if !maps.Equal(got.capacities, want) {
		t.Fatalf("capacities %v, want %v", got.capacities, want)
	}
}

func assertResult(t *testing.T, got updateResult, capacities map[int64]int64, received, added, updated, skipped int) {
	t.Helper()
	assertCaps(t, got, capacities)
	if got.received != received || got.added != added || got.updated != updated || got.skipped != skipped {
		t.Fatalf("result %+v, want received %d added %d updated %d skipped %d", got, received, added, updated, skipped)
	}
}

func TestKnownLessonRefreshesEveryFieldInPlace(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	assertCaps(t, h.apply(apiLesson(1, start, refs)), caps(1, 0))
	owner := h.users.add(t, 100001, "NOBODY")
	h.exec(`INSERT INTO sport_bookings (user_id, lesson_id, created_at) VALUES ($1, 1, now())`, owner.ID)
	bookingID := h.count(`SELECT id FROM sport_bookings WHERE lesson_id = 1`)
	newRefs := refs + 1
	h.refs(newRefs)
	h.clock.Advance(10 * time.Minute)
	changedStart := start.Add(20 * time.Minute)
	changed := with(apiLesson(1, changedStart, newRefs), func(l *ports.MyItmoSportLesson) {
		l.SectionLevel, l.LessonLevel, l.TypeID = ptr(int64(2)), ptr(int64(3)), ptr(int64(5))
		l.SectionName, l.RoomID, l.RoomName = ptr("  Updated lesson section  "), ptr(int64(77)), ptr("  Updated hall  ")
		end := changedStart.Add(90 * time.Minute)
		l.DateEnd, l.Available = &end, ptr(int64(4))
	})

	assertCaps(t, h.apply(changed), caps(1, 4))

	want := storedLesson{ID: 1, Section: newRefs, SectionLevel: 2, Level: 3, Type: 5, SectionName: "Updated lesson section",
		Slot: newRefs, Building: ptr(newRefs), Teacher: newRefs, Room: 77, RoomName: "Updated hall",
		Start: changedStart.UTC(), End: changedStart.Add(90 * time.Minute).UTC(), LastSeen: h.clock.Now().UTC()}
	if got := h.row(1); !sameLesson(got, want) {
		t.Fatalf("row %+v, want %+v", got, want)
	}
	if h.count(`SELECT id FROM sport_bookings WHERE lesson_id = 1`) != bookingID {
		t.Fatal("booking replaced")
	}
	if h.count(`SELECT count(*) FROM sport_update_logs_new_lessons WHERE new_lessons_id = 1`) != 1 {
		t.Fatal("new lesson linked twice")
	}
}

func sameLesson(a, b storedLesson) bool {
	return a.ID == b.ID && a.Section == b.Section && a.SectionLevel == b.SectionLevel && a.Level == b.Level &&
		a.Type == b.Type && a.SectionName == b.SectionName && a.Slot == b.Slot && equalPtr(a.Building, b.Building) &&
		a.Teacher == b.Teacher && a.Room == b.Room && a.RoomName == b.RoomName && a.Start.Equal(b.Start) &&
		a.End.Equal(b.End) && a.LastSeen.Equal(b.LastSeen)
}

func TestIdenticalSnapshotOnlyAdvancesLastSeen(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	incoming := apiLesson(1, h.clock.Now().Add(3*time.Hour), refs)
	h.apply(incoming)
	original := h.row(1)
	h.clock.Advance(10 * time.Minute)

	assertResult(t, h.apply(incoming), caps(1, 0), 1, 0, 0, 0)

	original.LastSeen = h.clock.Now().UTC()
	if !sameLesson(h.row(1), original) {
		t.Fatalf("row %+v", h.row(1))
	}
}

func TestInvalidRowsNeverPartiallyOverwrite(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	h.apply(apiLesson(1, start, refs))
	original := h.row(1)
	h.clock.Advance(10 * time.Minute)
	long := strings.Repeat("x", 256)
	invalidations := []func(*ports.MyItmoSportLesson){
		func(l *ports.MyItmoSportLesson) { l.SectionID = nil },
		func(l *ports.MyItmoSportLesson) { l.TeacherISU = nil },
		func(l *ports.MyItmoSportLesson) { l.TimeSlotID = nil },
		func(l *ports.MyItmoSportLesson) { l.TeacherISU, l.TeacherFio = ptr(int64(1<<62)), ptr("   ") },
		func(l *ports.MyItmoSportLesson) {
			l.TimeSlotID, l.TimeSlotStart, l.TimeSlotEnd = ptr(int64(1<<62)), ptr("08:20"), nil
		},
		func(l *ports.MyItmoSportLesson) { l.SectionLevel = nil },
		func(l *ports.MyItmoSportLesson) { l.LessonLevel = nil },
		func(l *ports.MyItmoSportLesson) { l.TypeID = nil },
		func(l *ports.MyItmoSportLesson) { l.RoomID = nil },
		func(l *ports.MyItmoSportLesson) { l.Date = nil },
		func(l *ports.MyItmoSportLesson) { l.DateEnd = nil },
		func(l *ports.MyItmoSportLesson) { l.DateEnd = l.Date },
		func(l *ports.MyItmoSportLesson) { e := l.Date.Add(-time.Minute); l.DateEnd = &e },
		func(l *ports.MyItmoSportLesson) { l.SectionName = nil },
		func(l *ports.MyItmoSportLesson) { l.SectionName = ptr("   ") },
		func(l *ports.MyItmoSportLesson) { l.RoomName = nil },
		func(l *ports.MyItmoSportLesson) { l.SectionName = ptr(long) },
		func(l *ports.MyItmoSportLesson) { l.RoomName = ptr(long) },
		func(l *ports.MyItmoSportLesson) { l.SectionName = ptr("invalid\x00name") },
		func(l *ports.MyItmoSportLesson) { l.RoomName = ptr("invalid\x00room") },
	}
	for i, invalidate := range invalidations {
		invalid := with(apiLesson(1, start.Add(20*time.Minute), refs), func(l *ports.MyItmoSportLesson) {
			l.SectionName, l.RoomName = ptr("Must not be partially applied"), ptr("Changed but rejected")
			invalidate(l)
		})
		if res := h.apply(invalid); len(res.capacities) != 0 {
			t.Fatalf("case %d: capacities %v", i, res.capacities)
		}
		if !sameLesson(h.row(1), original) {
			t.Fatalf("case %d changed the row: %+v", i, h.row(1))
		}
	}
}

func TestExternalAndOnlineVenuesSurvive(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	res := h.apply(
		with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) {
			l.BuildingID, l.RoomID, l.RoomName = ptr(int64(335)), ptr(int64(20013)), ptr(" External pool address ")
		}),
		with(apiLesson(2, start, refs), func(l *ports.MyItmoSportLesson) {
			l.BuildingID, l.RoomID, l.RoomName = nil, ptr(int64(-1)), ptr(" Online ")
		}),
		with(apiLesson(3, start, refs), func(l *ports.MyItmoSportLesson) { l.BuildingID, l.RoomID = nil, ptr(int64(99)) }),
	)
	assertResult(t, res, caps(1, 0, 2, 0, 3, 0), 3, 3, 0, 0)
	if r := h.row(1); *r.Building != 335 || r.Room != 20013 || r.RoomName != "External pool address" {
		t.Fatalf("external %+v", r)
	}
	if r := h.row(2); r.Building != nil || r.Room != -1 || r.RoomName != "Online" {
		t.Fatalf("online %+v", r)
	}
	if r := h.row(3); r.Building != nil || r.Room != 99 {
		t.Fatalf("unspecified %+v", r)
	}
	if h.count(`SELECT count(*) FROM sport_buildings WHERE id = 335`) != 0 {
		t.Fatal("a venue became a filter category")
	}
	changed := with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) {
		l.BuildingID, l.RoomID, l.RoomName = ptr(int64(493)), ptr(int64(21765)), ptr(" External pool address ")
	})
	if res := h.apply(changed); res.updated != 1 {
		t.Fatalf("updated %d", res.updated)
	}
	if r := h.row(1); *r.Building != 493 || r.Room != 21765 {
		t.Fatalf("changed venue %+v", r)
	}
	if res := h.apply(changed); res.updated != 0 {
		t.Fatalf("repeat updated %d", res.updated)
	}
}

func TestUnicodeLimitCountsCodePointsAndBlankRoomIsValid(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	name := strings.Repeat("\U0001F600", 255)
	assertCaps(t, h.apply(with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) {
		l.SectionName, l.RoomName = ptr("  "+name+"  "), ptr("   ")
	})), caps(1, 0))
	accepted := h.row(1)
	if accepted.SectionName != name || accepted.RoomName != "" {
		t.Fatalf("row %+v", accepted)
	}
	h.clock.Advance(time.Minute)
	assertCaps(t, h.apply(with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) {
		l.SectionName = ptr(name + "\U0001F600")
	})), caps())
	if !sameLesson(h.row(1), accepted) {
		t.Fatal("an over-long name changed the row")
	}
}

func TestInvalidFirstDuplicateDoesNotHideValidRow(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	res := h.apply(
		with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) { l.RoomName = nil }),
		with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) {
			l.SectionName, l.Available = ptr("First valid"), ptr(int64(3))
		}),
		with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) {
			l.SectionName, l.Available = ptr("Ignored duplicate"), ptr(int64(9))
		}),
	)
	assertCaps(t, res, caps(1, 3))
	if h.row(1).SectionName != "First valid" || h.count(`SELECT count(*) FROM sport_lessons`) != 1 {
		t.Fatal("the first valid row did not win")
	}
}

func TestNilRowIsSkipped(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	assertCaps(t, h.apply(nil, apiLesson(1, h.clock.Now().Add(3*time.Hour), refs)), caps(1, 0))
	if !h.row(1).LastSeen.Equal(h.clock.Now()) {
		t.Fatal("last seen")
	}
}

func TestPartialEmptyAndInvalidSnapshotsKeepOmittedRows(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	h.apply(apiLesson(1, start, refs), apiLesson(2, start, refs))
	second := h.row(2)
	h.clock.Advance(10 * time.Minute)
	h.apply(with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) { l.RoomName = ptr("Changed first") }))
	first := h.row(1)
	if first.RoomName != "Changed first" || !sameLesson(h.row(2), second) {
		t.Fatal("partial snapshot")
	}
	assertCaps(t, h.apply(), caps())
	assertCaps(t, h.apply(with(apiLesson(2, start, refs), func(l *ports.MyItmoSportLesson) { l.Date = nil })), caps())
	if !sameLesson(h.row(1), first) || !sameLesson(h.row(2), second) {
		t.Fatal("omitted rows changed")
	}
}

func TestUnknownCapacitiesInventNoPlaces(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	marker := h.lastLogID()
	created := h.apply(
		with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) { l.Available = nil }),
		with(apiLesson(2, start, refs), func(l *ports.MyItmoSportLesson) { l.Available = ptr(int64(-1)) }),
		apiLesson(3, start, refs),
	)
	assertResult(t, created, caps(3, 0), 3, 3, 0, 0)
	h.assertLogged(marker, created, "SUCCESS", nil)
	h.clock.Advance(10 * time.Minute)
	marker = h.lastLogID()
	updated := h.apply(with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) {
		l.Available, l.RoomName = nil, ptr("Changed despite unknown capacity")
	}))
	assertResult(t, updated, caps(), 1, 0, 1, 0)
	h.assertLogged(marker, updated, "SUCCESS", nil)
	if r := h.row(1); r.RoomName != "Changed despite unknown capacity" || !r.LastSeen.Equal(h.clock.Now()) {
		t.Fatalf("row %+v", r)
	}
}

func TestDatabaseFailureRollsBackTheWholeRefresh(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	h.apply(apiLesson(1, start, refs))
	original := h.row(1)
	h.clock.Advance(10 * time.Minute)
	marker := h.lastLogID()
	h.exec(`ALTER TABLE sport_lessons ADD CONSTRAINT test_rejected CHECK (id <> 2) NOT VALID`)

	_, err := h.s.applySnapshot(h.ctx(), []*ports.MyItmoSportLesson{apiLesson(1, start.Add(20*time.Minute), refs),
		apiLesson(2, start, refs)}, time.Now())

	if err == nil || failureCategory(err) != "PERSISTENCE" {
		t.Fatalf("err %v", err)
	}
	if !sameLesson(h.row(1), original) || h.count(`SELECT count(*) FROM sport_lessons WHERE id = 2`) != 0 ||
		len(h.logsAfter(marker)) != 0 {
		t.Fatal("not rolled back")
	}
}

func TestLogInsertFailureRollsBackTheCatalog(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	h.apply(apiLesson(1, start, refs))
	original := h.row(1)
	marker := h.lastLogID()
	h.exec(`ALTER TABLE sport_update_logs ADD CONSTRAINT test_rejected CHECK (false) NOT VALID`)

	_, err := h.s.applySnapshot(h.ctx(), []*ports.MyItmoSportLesson{
		with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) { l.RoomName = ptr("Must roll back") }),
		apiLesson(2, start, refs)}, time.Now())

	if err == nil {
		t.Fatal("no error")
	}
	if !sameLesson(h.row(1), original) || h.count(`SELECT count(*) FROM sport_lessons WHERE id = 2`) != 0 ||
		len(h.logsAfter(marker)) != 0 {
		t.Fatal("not rolled back")
	}
}

func TestDictionaryNamesAndSlotsRefreshInPlaceTrimmed(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	h.apply(apiLesson(1, h.clock.Now().Add(3*time.Hour), refs))
	if err := h.s.applyFilters(h.ctx(), filters(refs, ptr("  Changed building  "), ptr("  Changed section  "),
		ptr("  Changed teacher  "))); err != nil {
		t.Fatal(err)
	}
	if err := h.s.applyTimeSlots(h.ctx(), []*ports.MyItmoTimeSlot{slot(refs, ptr("  08:20  "), ptr("  09:50  "))}); err != nil {
		t.Fatal(err)
	}
	if h.label("sport_buildings", "id", refs) != "Changed building" || h.label("sport_sections", "id", refs) != "Changed section" ||
		h.label("sport_teachers", "isu", refs) != "Changed teacher" || h.slotTimes(refs) != "08:20-09:50" {
		t.Fatal("labels")
	}
	r := h.row(1)
	if *r.Building != refs || r.Section != refs || r.Teacher != refs || r.Slot != refs {
		t.Fatalf("references %+v", r)
	}
}

func TestInvalidDictionaryFieldsNeverReplace(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	building, section := h.label("sport_buildings", "id", refs), h.label("sport_sections", "id", refs)
	teacher, slotTimes := h.label("sport_teachers", "isu", refs), h.slotTimes(refs)
	for _, invalid := range []*string{nil, ptr("  "), ptr(strings.Repeat("x", 256)), ptr("bad\x00name")} {
		if err := h.s.applyFilters(h.ctx(), filters(refs, invalid, invalid, invalid)); err != nil {
			t.Fatal(err)
		}
		if err := h.s.applyTimeSlots(h.ctx(), []*ports.MyItmoTimeSlot{slot(refs, ptr("New first field"), invalid)}); err != nil {
			t.Fatal(err)
		}
		if err := h.s.applyTimeSlots(h.ctx(), []*ports.MyItmoTimeSlot{slot(refs, invalid, ptr("New second field"))}); err != nil {
			t.Fatal(err)
		}
		if h.label("sport_buildings", "id", refs) != building || h.label("sport_sections", "id", refs) != section ||
			h.label("sport_teachers", "isu", refs) != teacher || h.slotTimes(refs) != slotTimes {
			t.Fatalf("replaced by %v", invalid)
		}
	}
	if err := h.s.applyFilters(h.ctx(), ports.MyItmoSportFilters{}); err != nil {
		t.Fatal(err)
	}
	if err := h.s.applyTimeSlots(h.ctx(), nil); err != nil {
		t.Fatal(err)
	}
	if h.label("sport_buildings", "id", refs) != building || h.slotTimes(refs) != slotTimes {
		t.Fatal("empty lists changed the dictionaries")
	}
}

func TestDictionaryNilRowsAndInvalidDuplicates(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	if err := h.s.applyFilters(h.ctx(), ports.MyItmoSportFilters{Buildings: []*ports.MyItmoCatalogEntry{
		nil, {ID: refs}, {ID: refs, Value: ptr("First valid")}, {ID: refs, Value: ptr("Ignored duplicate")}}}); err != nil {
		t.Fatal(err)
	}
	if err := h.s.applyTimeSlots(h.ctx(), []*ports.MyItmoTimeSlot{nil, slot(refs, nil, ptr("bad")),
		slot(refs, ptr("09:00"), ptr("10:00"))}); err != nil {
		t.Fatal(err)
	}
	if h.label("sport_buildings", "id", refs) != "First valid" || h.slotTimes(refs) != "09:00-10:00" {
		t.Fatal("valid rows hidden")
	}
}

func TestCommittedRefreshCountsAndDuration(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	h.apply(apiLesson(1, start, refs), apiLesson(2, start, refs))
	marker := h.lastLogID()
	h.clock.Advance(10 * 24 * time.Hour)
	began := time.Now().Add(-2 * time.Second)

	res, err := h.s.applySnapshot(h.ctx(), []*ports.MyItmoSportLesson{
		with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) {
			l.RoomName, l.Available = ptr("Changed room"), ptr(int64(1))
		}),
		with(apiLesson(2, start, refs), func(l *ports.MyItmoSportLesson) { l.Available = ptr(int64(2)) }),
		with(apiLesson(3, start, refs), func(l *ports.MyItmoSportLesson) { l.Available = ptr(int64(3)) }),
	}, began)
	elapsed := time.Since(began).Milliseconds()

	if err != nil {
		t.Fatal(err)
	}
	assertResult(t, res, caps(1, 1, 2, 2, 3, 3), 3, 1, 1, 0)
	l := h.assertLogged(marker, res, "SUCCESS", nil)
	if l.Duration < 2000 || l.Duration > elapsed {
		t.Fatalf("duration %d, elapsed %d", l.Duration, elapsed)
	}
	if h.count(`SELECT new_lessons_id FROM sport_update_logs_new_lessons WHERE sport_update_log_id = $1`, l.ID) != 3 {
		t.Fatal("new lesson link")
	}
	for _, id := range []int64{1, 2, 3} {
		if !h.row(id).LastSeen.Equal(h.clock.Now()) {
			t.Fatalf("last seen of %d", id)
		}
	}
}

func TestPartialUpdateCountsRejectedRowsWithoutTheirPayload(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	h.apply(apiLesson(1, start, refs))
	marker := h.lastLogID()
	h.logs.reset()
	const payload = "synthetic-upstream-payload-not-for-diagnostics"

	res := h.apply(
		nil,
		with(apiLesson(2, start, refs), func(l *ports.MyItmoSportLesson) { l.RoomName = nil }),
		apiLesson(2, start, refs),
		with(apiLesson(2, start, refs), func(l *ports.MyItmoSportLesson) { l.Available = ptr(int64(9)) }),
		with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) { l.RoomName = ptr("Changed room") }),
		with(apiLesson(3, start, refs), func(l *ports.MyItmoSportLesson) { l.SectionName, l.DateEnd = ptr(payload), &start }),
	)

	assertResult(t, res, caps(1, 0, 2, 0), 6, 1, 1, 4)
	mapping := "MAPPING"
	l := h.assertLogged(marker, res, "PARTIAL", &mapping)
	if strings.Contains(h.text(`SELECT row_to_json(l)::text FROM sport_update_logs l WHERE id = $1`, l.ID), payload) {
		t.Fatal("payload stored")
	}
	if len(h.logs.lines()) == 0 || len(h.logs.containing(payload)) != 0 {
		t.Fatalf("logs %q", h.logs.lines())
	}
	if h.count(`SELECT count(*) FROM sport_lessons WHERE id = 3`) != 0 || h.row(1).RoomName != "Changed room" {
		t.Fatal("rows")
	}
}

func TestLessonAddsUnlistedReferences(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	const unlisted = int64(200_000_001)
	marker := h.lastLogID()
	res := h.apply(with(apiLesson(1, h.clock.Now().Add(3*time.Hour), refs), func(l *ports.MyItmoSportLesson) {
		l.SectionID, l.SectionName = ptr(unlisted), ptr("  Running club  ")
		l.TeacherISU, l.TeacherFio = ptr(unlisted), ptr("  Unlisted Teacher  ")
		l.TimeSlotID, l.TimeSlotStart, l.TimeSlotEnd = ptr(unlisted), ptr("19:00"), ptr("21:00")
	}))
	assertResult(t, res, caps(1, 0), 1, 1, 0, 0)
	h.assertLogged(marker, res, "SUCCESS", nil)
	if r := h.row(1); r.Section != unlisted || r.Teacher != unlisted || r.Slot != unlisted {
		t.Fatalf("row %+v", r)
	}
	if h.label("sport_sections", "id", unlisted) != "Running club" || h.label("sport_teachers", "isu", unlisted) != "Unlisted Teacher" ||
		h.slotTimes(unlisted) != "19:00-21:00" {
		t.Fatal("labels")
	}
	if err := h.s.applyFilters(h.ctx(), filters(unlisted, ptr("Building"), ptr("Running club - Sport sections"),
		ptr("Listed Teacher"))); err != nil {
		t.Fatal(err)
	}
	if h.label("sport_sections", "id", unlisted) != "Running club - Sport sections" ||
		h.label("sport_teachers", "isu", unlisted) != "Listed Teacher" {
		t.Fatal("the filters did not rename")
	}
}

func TestLessonFieldsNeverRenameListedReferences(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	h.apply(with(apiLesson(1, h.clock.Now().Add(3*time.Hour), refs), func(l *ports.MyItmoSportLesson) {
		l.TeacherFio, l.TimeSlotStart, l.TimeSlotEnd = ptr("Lesson spelling"), ptr("00:00"), ptr("00:01")
	}))
	if h.label("sport_sections", "id", refs) != "Section 100000001" || h.label("sport_teachers", "isu", refs) != "Teacher 100000001" ||
		h.slotTimes(refs) != "12:00-13:00" {
		t.Fatal("renamed")
	}
}

func TestUnlistedReferenceWithoutNameIsRejectedAndLoggedOnce(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	const unlisted = int64(200_000_002)
	rejected := with(apiLesson(1, h.clock.Now().Add(3*time.Hour), refs), func(l *ports.MyItmoSportLesson) {
		l.SectionID, l.SectionName = ptr(unlisted), ptr("   ")
	})
	for range 2 {
		assertResult(t, h.apply(rejected), caps(), 1, 0, 0, 1)
	}
	events := h.logs.containing("section_id=200000002 is unlisted and section_name is unusable")
	if len(events) != 2 || !strings.HasPrefix(events[0], "WARN Sport lesson 1 rejected") ||
		!strings.HasPrefix(events[1], "DEBUG Sport lesson 1 rejected") {
		t.Fatalf("events %q", events)
	}
	if len(h.logs.containing("100000001")) != 0 {
		t.Fatal("a reference id was logged")
	}
	if h.count(`SELECT count(*) FROM sport_sections WHERE id = $1`, unlisted) != 0 ||
		h.count(`SELECT count(*) FROM sport_lessons`) != 0 {
		t.Fatal("stored")
	}
}

func TestWrongDateEndIsNormalizedAndLoggedOnce(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := h.clock.Now().Add(3 * time.Hour)
	wrong := with(apiLesson(1, start, refs), func(l *ports.MyItmoSportLesson) {
		end := start.Add(-48 * time.Hour).Add(2 * time.Hour)
		l.DateEnd, l.TimeSlotEnd = &end, ptr("05:30")
	})
	for range 2 {
		if res := h.apply(wrong); res.skipped != 0 {
			t.Fatalf("skipped %d", res.skipped)
		}
	}
	if !h.row(1).End.Equal(start.Add(2 * time.Hour)) {
		t.Fatalf("end %v", h.row(1).End)
	}
	events := h.logs.containing("Sport lesson 1 date_end normalized")
	if len(events) != 2 || !strings.HasPrefix(events[0], "INFO") || !strings.HasPrefix(events[1], "DEBUG") {
		t.Fatalf("events %q", events)
	}
}

func TestEmptyCatalogIsSuccessful(t *testing.T) {
	h := newHarness(t)
	marker := h.lastLogID()
	res := h.apply()
	assertResult(t, res, caps(), 0, 0, 0, 0)
	l := h.assertLogged(marker, res, "SUCCESS", nil)
	if h.count(`SELECT count(*) FROM sport_update_logs_new_lessons WHERE sport_update_log_id = $1`, l.ID) != 0 {
		t.Fatal("links")
	}
}

func TestEntirelyInvalidResponseIsPartial(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	marker := h.lastLogID()
	res := h.apply(nil, with(apiLesson(1, h.clock.Now().Add(3*time.Hour), refs), func(l *ports.MyItmoSportLesson) {
		l.TeacherISU = ptr(int64(1 << 62))
	}))
	assertResult(t, res, caps(), 2, 0, 0, 2)
	mapping := "MAPPING"
	h.assertLogged(marker, res, "PARTIAL", &mapping)
}

func TestLabelRefreshAndLastSeenAreNoLessonUpdates(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	incoming := apiLesson(1, h.clock.Now().Add(3*time.Hour), refs)
	h.apply(incoming)
	original := h.row(1)
	h.clock.Advance(10 * time.Minute)
	if err := h.s.applyFilters(h.ctx(), filters(refs, ptr("Renamed building"), ptr("Renamed section"), ptr("Renamed teacher"))); err != nil {
		t.Fatal(err)
	}
	marker := h.lastLogID()
	res := h.apply(incoming)
	assertResult(t, res, caps(1, 0), 1, 0, 0, 0)
	h.assertLogged(marker, res, "SUCCESS", nil)
	original.LastSeen = h.clock.Now().UTC()
	if !sameLesson(h.row(1), original) {
		t.Fatal("row")
	}
}

func TestFutureDurationOriginIsClamped(t *testing.T) {
	h := newHarness(t)
	marker := h.lastLogID()
	res, err := h.s.applySnapshot(h.ctx(), nil, time.Now().Add(24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if l := h.assertLogged(marker, res, "SUCCESS", nil); l.Duration != 0 {
		t.Fatalf("duration %d", l.Duration)
	}
}

// The lessons read back in UTC, whatever offset the upstream sent: Kotlin's entity reads them so, and the wire writes
// lesson start and end with Z (seen on the replay stand).
func TestLessonsReadInUTC(t *testing.T) {
	h := newHarness(t)
	h.refs(refs)
	start := time.Date(2026, 9, 10, 10, 0, 0, 0, time.FixedZone("", 3*3600))
	h.apply(apiLesson(1, start, refs))
	got, err := h.m.Lessons().Lesson(h.ctx(), 1)
	if err != nil {
		t.Fatal(err)
	}
	if got.Start.Format(time.RFC3339) != "2026-09-10T07:00:00Z" || got.TeacherName != "Teacher 100000001" ||
		got.TimeSlotStart != "12:00" || got.SectionName != "Synthetic section" || got.RoomName != "Synthetic room" {
		t.Fatalf("lesson %+v", got)
	}
}
