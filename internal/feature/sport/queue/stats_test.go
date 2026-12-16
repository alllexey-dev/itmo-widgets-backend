package queue

import (
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin SportStatisticsTest: every sport aggregate on PostgreSQL with synthetic entries in 2031. Moscow
// is UTC+3: its day starts at 21:00 UTC.

const statsSection = 983001

// Target lesson starts as UTC instants: Monday 10:00, Monday 01:30 and Wednesday 18:45 in Moscow.
const (
	statsMonday10      = "2031-03-10T07:00:00Z"
	statsMonday0130    = "2031-03-09T22:30:00Z"
	statsWednesday1845 = "2031-03-12T15:45:00Z"
)

type statsFixture struct {
	h                *harness
	nextLesson       int64
	nextSubscription int
}

func newStatsFixture(h *harness) *statsFixture {
	h.exec(`INSERT INTO sport_sections (id, name) VALUES ($1, 'Stat Swim') ON CONFLICT DO NOTHING`, statsSection)
	h.exec(`INSERT INTO sport_teachers (isu, name) VALUES ($1, 'Synthetic teacher') ON CONFLICT DO NOTHING`, statsSection)
	h.exec(`INSERT INTO sport_time_slots (id, time_start, time_end) VALUES ($1, '10:00', '11:30') ON CONFLICT DO NOTHING`, statsSection)
	return &statsFixture{h: h, nextLesson: 983001}
}

func statsAt(text string) time.Time {
	t, err := time.Parse(time.RFC3339, text)
	if err != nil {
		panic(err)
	}
	return t
}

func statsPeriod(t *testing.T, from, to string) stats.Period {
	t.Helper()
	f, err := jsonx.ParseLocalDate(from)
	if err != nil {
		t.Fatal(err)
	}
	l, err := jsonx.ParseLocalDate(to)
	if err != nil {
		t.Fatal(err)
	}
	p, err := stats.NewPeriod(f, l)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// lesson is a catalog lesson; its name carries spaces, and free entries count under the trimmed name auto entries
// store.
func (f *statsFixture) lesson() int64 {
	id := f.nextLesson
	f.nextLesson++
	f.h.exec(`INSERT INTO sport_lessons (id, section_id, section_level, lesson_level, type_id, section_name, time_slot_id,
			building_id, teacher_isu, room_id, room_name, starts_at, ends_at, last_seen_at)
		VALUES ($1, $2, 1, 1, 1, ' Stat Swim ', $2, NULL, $2, 1, 'Synthetic room', $3, $4, $5)`,
		id, statsSection, statsAt("2031-03-10T07:00:00Z"), statsAt("2031-03-10T08:30:00Z"), statsAt("2031-03-01T00:00:00Z"))
	return id
}

type statsAutoOpt struct {
	section             string
	cancelled           bool
	notified, satisfied string
}

func optionalAt(text string) *time.Time {
	if text == "" {
		return nil
	}
	t := statsAt(text)
	return &t
}

func (f *statsFixture) auto(user uuid.UUID, created string, status wire.QueueEntryStatus, target string, o statsAutoOpt) {
	if o.section == "" {
		o.section = "Stat Swim"
	}
	start := statsAt(target)
	end := start.Add(5400 * time.Second)
	f.h.exec(`INSERT INTO sport_auto_sign_entries (user_id, prototype_lesson_id, target_section_id, target_section_name,
			target_section_level, target_lesson_level, target_type_id, target_time_slot_id, target_teacher_isu,
			target_teacher_name, target_room_id, target_room_name, target_starts_at, target_ends_at,
			predicted_starts_at, predicted_ends_at, status, is_cancelled, created_at, first_notified_at, satisfied_at)
		VALUES ($1, $2, $3, $4, 1, 1, 1, $3, $3, 'Synthetic teacher', 1, 'Synthetic room', $5, $6, $5, $6,
			$7, $8, $9, $10, $11)`,
		user, f.lesson(), statsSection, o.section, start, end, string(status), o.cancelled, statsAt(created),
		optionalAt(o.notified), optionalAt(o.satisfied))
}

func (f *statsFixture) free(user uuid.UUID, lesson int64, created string, status wire.QueueEntryStatus, cancelled bool, satisfied string) {
	f.h.exec(`INSERT INTO sport_free_sign_entries (user_id, lesson_id, status, is_cancelled, created_at, satisfied_at, force_sign)
		VALUES ($1, $2, $3, $4, $5, $6, false)`, user, lesson, string(status), cancelled, statsAt(created), optionalAt(satisfied))
}

func (f *statsFixture) subscription(user uuid.UUID, created string, stopped wire.SportSectionStopReason) int64 {
	status := "ACTIVE"
	var reason *string
	var stoppedAt *time.Time
	if stopped != "" {
		status = "STOPPED"
		r := string(stopped)
		reason, stoppedAt = &r, optionalAt(created)
	}
	var id int64
	f.h.scalar(&id, `INSERT INTO sport_slot_subscriptions (user_id, slot_key, source_lesson_id, last_opened_ends_at, status,
			stop_reason, stopped_at, created_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
		user, fmt.Sprintf("stats-slot-%d", f.nextSubscription), f.lesson(), statsAt("2031-03-10T08:30:00Z"), status,
		reason, stoppedAt, statsAt(created))
	f.nextSubscription++
	return id
}

func (f *statsFixture) occurrence(subscription int64, start string, state wire.SportSectionOccurrenceState) {
	s := statsAt(start)
	f.h.exec(`INSERT INTO sport_slot_occurrences (subscription_id, starts_at, ends_at, state) VALUES ($1, $2, $3, $4)`,
		subscription, s, s.Add(5400*time.Second), string(state))
}

// statsOutcomes is every outcome, 0 unless given.
func statsOutcomes(given map[wire.SportEntryOutcome]int64) map[wire.SportEntryOutcome]int64 {
	out := map[wire.SportEntryOutcome]int64{}
	for _, name := range wire.SportEntryOutcome("").EnumValues() {
		out[wire.SportEntryOutcome(name)] = given[wire.SportEntryOutcome(name)]
	}
	return out
}

func statsUsers(ids ...uuid.UUID) map[uuid.UUID]struct{} {
	out := map[uuid.UUID]struct{}{}
	for _, id := range ids {
		out[id] = struct{}{}
	}
	return out
}

func statsSeconds(n int64) *int64 { return &n }

func (h *harness) usage(period stats.Period) map[string]stats.FeatureUsage {
	h.t.Helper()
	out := map[string]stats.FeatureUsage{}
	for _, src := range h.s.usageSources() {
		out[src.Feature()] = must(src.Usage(h.ctx(), period))
	}
	return out
}

func TestStatsEmptyPeriod(t *testing.T) {
	h := newHarness(t)
	newStatsFixture(h)
	empty := statsPeriod(t, "2031-06-01", "2031-06-03")
	got := must(h.m.Admin().Stats(h.ctx(), empty))

	var days []jsonx.LocalDate
	for _, d := range got.Days {
		days = append(days, d.Day)
		if d.AutoSign != (ports.SportDayEntries{}) || d.FreeSign != (ports.SportDayEntries{}) || d.SignUps != 0 {
			t.Fatalf("day %+v", d)
		}
	}
	if !reflect.DeepEqual(days, empty.Days()) {
		t.Fatalf("days %v", days)
	}
	for _, e := range []ports.SportEntryStats{got.AutoSign, got.FreeSign} {
		if e.Created != 0 || !reflect.DeepEqual(e.Outcomes, statsOutcomes(nil)) || !reflect.DeepEqual(e.Waits, ports.SportWaitTimes{}) {
			t.Fatalf("entries %+v", e)
		}
	}
	if len(got.Sections) != 0 || len(got.Slots) != 0 || got.Sections == nil || got.Slots == nil {
		t.Fatalf("sections %v slots %v", got.Sections, got.Slots)
	}
	subs := got.Subscriptions
	if subs.Created != 0 {
		t.Fatalf("created %d", subs.Created)
	}
	for _, s := range wire.SportSectionOccurrenceState("").EnumValues() {
		if n, ok := subs.Occurrences[wire.SportSectionOccurrenceState(s)]; !ok || n != 0 {
			t.Fatalf("occurrences %v", subs.Occurrences)
		}
	}
	if len(subs.Occurrences) != len(wire.SportSectionOccurrenceState("").EnumValues()) {
		t.Fatalf("occurrences %v", subs.Occurrences)
	}
	for _, r := range wire.SportSectionStopReason("").EnumValues() {
		if _, ok := subs.Stopped[wire.SportSectionStopReason(r)]; !ok {
			t.Fatalf("stopped %v", subs.Stopped)
		}
	}
	if len(subs.Stopped) != len(wire.SportSectionStopReason("").EnumValues()) {
		t.Fatalf("stopped %v", subs.Stopped)
	}
	for name, u := range h.usage(empty) {
		if u.Events == nil || *u.Events != 0 || len(u.Users) != 0 {
			t.Fatalf("%s: %+v", name, u)
		}
	}
}

func TestStatsEntriesByMoscowDayOutcomeWaitSectionAndSlot(t *testing.T) {
	h := newHarness(t)
	f := newStatsFixture(h)
	period := statsPeriod(t, "2031-03-01", "2031-03-07")
	first, second, third := h.owner(), h.owner(), h.owner()
	swim, otherSwim := f.lesson(), f.lesson()
	const (
		satisfied = wire.QueueEntryStatusSatisfied
		waiting   = wire.QueueEntryStatusWaiting
		expired   = wire.QueueEntryStatusExpired
	)

	// Auto entries: created in the period unless noted.
	f.auto(first, "2031-02-28T21:00:00Z", satisfied, statsMonday10, statsAutoOpt{notified: "2031-03-02T10:00:00Z", satisfied: "2031-03-02T10:01:40Z"})
	f.auto(third, "2031-02-28T20:59:59Z", satisfied, statsMonday10, statsAutoOpt{satisfied: "2031-03-01T09:00:00Z"}) // before the period
	f.auto(first, "2031-03-03T12:00:00Z", satisfied, statsMonday10, statsAutoOpt{cancelled: true, satisfied: "2031-03-03T13:00:00Z"})
	f.auto(first, "2031-03-03T20:59:00Z", satisfied, statsMonday10, statsAutoOpt{satisfied: "2031-03-04T05:00:00Z"}) // not timed
	f.auto(first, "2031-03-07T20:59:59Z", waiting, statsMonday0130, statsAutoOpt{})
	f.auto(third, "2031-03-07T21:00:00Z", satisfied, statsMonday0130, statsAutoOpt{satisfied: "2031-03-07T21:00:00Z"}) // after it
	f.auto(second, "2031-03-05T09:00:00Z", satisfied, statsWednesday1845,
		statsAutoOpt{section: "Stat Gym", notified: "2031-03-05T10:00:00Z", satisfied: "2031-03-05T10:05:00Z"})
	f.auto(second, "2031-03-02T10:00:00Z", expired, statsMonday0130, statsAutoOpt{})
	f.auto(second, "2031-03-04T10:00:00Z", wire.QueueEntryStatusGaveUpNotifying, statsWednesday1845, statsAutoOpt{})
	f.auto(second, "2031-03-06T10:00:00Z", wire.QueueEntryStatusNotified, statsWednesday1845, statsAutoOpt{notified: "2031-03-06T11:00:00Z"})
	// Queue entries.
	f.free(first, swim, "2031-03-02T08:00:00Z", satisfied, false, "2031-03-02T09:00:00Z")
	f.free(third, swim, "2031-03-02T08:00:00Z", waiting, true, "")
	f.free(third, otherSwim, "2031-03-06T10:00:00Z", expired, false, "")
	f.free(second, swim, "2031-02-20T10:00:00Z", satisfied, false, "2031-03-06T22:00:00Z") // before

	got := must(h.m.Admin().Stats(h.ctx(), period))

	var days []jsonx.LocalDate
	var autos, frees [][2]int64
	var signUps []int64
	for _, d := range got.Days {
		days = append(days, d.Day)
		autos = append(autos, [2]int64{d.AutoSign.Created, d.AutoSign.Satisfied})
		frees = append(frees, [2]int64{d.FreeSign.Created, d.FreeSign.Satisfied})
		signUps = append(signUps, d.SignUps)
	}
	if !reflect.DeepEqual(days, period.Days()) {
		t.Fatalf("days %v", days)
	}
	if want := [][2]int64{{1, 1}, {1, 0}, {2, 1}, {1, 0}, {1, 1}, {1, 0}, {1, 0}}; !reflect.DeepEqual(autos, want) {
		t.Errorf("auto days %v", autos)
	}
	if want := [][2]int64{{0, 0}, {2, 1}, {0, 0}, {0, 0}, {0, 0}, {1, 0}, {0, 0}}; !reflect.DeepEqual(frees, want) {
		t.Errorf("free days %v", frees)
	}
	// Satisfied on the day whenever created, a cancelled one included; the Moscow day of 22:00 UTC is the next one.
	if want := []int64{1, 2, 1, 1, 1, 0, 1}; !reflect.DeepEqual(signUps, want) {
		t.Errorf("sign-ups %v", signUps)
	}

	if got.AutoSign.Created != 8 || !reflect.DeepEqual(got.AutoSign.Outcomes, statsOutcomes(map[wire.SportEntryOutcome]int64{
		"SATISFIED": 3, "CANCELLED": 1, "WAITING": 1, "EXPIRED": 1, "GAVE_UP_NOTIFYING": 1, "NOTIFIED": 1,
	})) {
		t.Errorf("auto %+v", got.AutoSign)
	}
	// From the first notification: 100 s and 300 s; the entry without one is not timed.
	if want := (ports.SportWaitTimes{Timed: 2, MedianSeconds: statsSeconds(200), P90Seconds: statsSeconds(280)}); !reflect.DeepEqual(got.AutoSign.Waits, want) {
		t.Errorf("auto waits %+v", got.AutoSign.Waits)
	}
	if got.FreeSign.Created != 3 || !reflect.DeepEqual(got.FreeSign.Outcomes, statsOutcomes(map[wire.SportEntryOutcome]int64{
		"SATISFIED": 1, "CANCELLED": 1, "EXPIRED": 1,
	})) {
		t.Errorf("free %+v", got.FreeSign)
	}
	// From the creation.
	if want := (ports.SportWaitTimes{Timed: 1, MedianSeconds: statsSeconds(3600), P90Seconds: statsSeconds(3600)}); !reflect.DeepEqual(got.FreeSign.Waits, want) {
		t.Errorf("free waits %+v", got.FreeSign.Waits)
	}

	// Waits from creation: 133300 s, 28860 s and 3600 s for the swim, 3900 s for the gym.
	wantSections := []ports.SportSectionStats{
		{SectionName: "Stat Swim", AutoSignEntries: 7, FreeSignEntries: 3, Satisfied: 3, MedianWaitSeconds: statsSeconds(28860)},
		{SectionName: "Stat Gym", AutoSignEntries: 1, FreeSignEntries: 0, Satisfied: 1, MedianWaitSeconds: statsSeconds(3900)},
	}
	if !reflect.DeepEqual(got.Sections, wantSections) {
		t.Errorf("sections %+v", got.Sections)
	}
	// Monday 01:30 in Moscow is still Sunday in UTC.
	wantSlots := []ports.SportSlotStats{
		{Weekday: time.Monday, TimeStart: jsonx.LocalTime{Hour: 1, Minute: 30}, Entries: 2, Satisfied: 0},
		{Weekday: time.Monday, TimeStart: jsonx.LocalTime{Hour: 10}, Entries: 3, Satisfied: 2},
		{Weekday: time.Wednesday, TimeStart: jsonx.LocalTime{Hour: 18, Minute: 45}, Entries: 3, Satisfied: 1},
	}
	if !reflect.DeepEqual(got.Slots, wantSlots) {
		t.Errorf("slots %+v", got.Slots)
	}

	usage := h.usage(period)
	if len(usage) != 3 {
		t.Fatalf("usage %v", usage)
	}
	for name, want := range map[string]struct {
		events int64
		users  map[uuid.UUID]struct{}
	}{
		"SPORT_AUTO_SIGN": {8, statsUsers(first, second)},
		"SPORT_FREE_SIGN": {3, statsUsers(first, third)},
	} {
		u, ok := usage[name]
		if !ok || u.Events == nil || *u.Events != want.events || !reflect.DeepEqual(u.Users, want.users) {
			t.Errorf("%s: %+v", name, u)
		}
	}
	if _, ok := usage["SPORT_SECTIONS"]; !ok {
		t.Error("no SPORT_SECTIONS")
	}
}

func TestStatsSectionWithoutSatisfiedEntryHasNoMedianAndAtMost50AreListed(t *testing.T) {
	h := newHarness(t)
	f := newStatsFixture(h)
	user := h.owner()
	for i := 1; i <= 51; i++ {
		f.auto(user, "2031-03-02T10:00:00Z", wire.QueueEntryStatusWaiting, statsMonday10, statsAutoOpt{section: fmt.Sprintf("Cap %02d", i)})
	}
	f.auto(user, "2031-03-02T10:00:00Z", wire.QueueEntryStatusExpired, statsMonday10, statsAutoOpt{section: "Cap 51"})

	sections := must(h.m.Admin().Stats(h.ctx(), statsPeriod(t, "2031-03-01", "2031-03-07"))).Sections

	if len(sections) != 50 {
		t.Fatalf("%d sections", len(sections))
	}
	if want := (ports.SportSectionStats{SectionName: "Cap 51", AutoSignEntries: 2}); !reflect.DeepEqual(sections[0], want) {
		t.Fatalf("first %+v", sections[0])
	}
	for i, s := range sections[1:] {
		if s.SectionName != fmt.Sprintf("Cap %02d", i+1) {
			t.Fatalf("%d: %s", i+1, s.SectionName)
		}
	}
	for _, s := range sections {
		if s.MedianWaitSeconds != nil {
			t.Fatalf("median %+v", s)
		}
	}
}

func TestStatsSubscriptionsAreCountedAsTheyAreNowAndOccurrencesByStart(t *testing.T) {
	h := newHarness(t)
	f := newStatsFixture(h)
	period := statsPeriod(t, "2031-03-01", "2031-03-07")
	before := must(h.m.Admin().Stats(h.ctx(), period)).Subscriptions
	first, second, third := h.owner(), h.owner(), h.owner()
	active := f.subscription(first, "2031-03-02T10:00:00Z", "")
	expired := f.subscription(second, "2031-03-04T10:00:00Z", wire.SportSectionStopReasonExpired)
	f.subscription(third, "2031-02-01T10:00:00Z", wire.SportSectionStopReasonUser)
	f.subscription(third, "2031-03-07T21:00:00Z", "")
	f.occurrence(active, "2031-03-03T07:00:00Z", wire.SportSectionOccurrenceStateQueued)
	f.occurrence(active, "2031-03-05T07:00:00Z", wire.SportSectionOccurrenceStateLimit)
	f.occurrence(expired, "2031-02-28T21:00:00Z", wire.SportSectionOccurrenceStateSkipped)
	f.occurrence(expired, "2031-02-28T20:59:00Z", wire.SportSectionOccurrenceStateQueued)
	f.occurrence(expired, "2031-03-07T21:00:00Z", wire.SportSectionOccurrenceStateLimit)

	after := must(h.m.Admin().Stats(h.ctx(), period)).Subscriptions

	if after.Active-before.Active != 2 || after.Created-before.Created != 2 {
		t.Fatalf("active %d created %d", after.Active-before.Active, after.Created-before.Created)
	}
	for _, r := range wire.SportSectionStopReason("").EnumValues() {
		reason := wire.SportSectionStopReason(r)
		want := int64(0)
		if reason == wire.SportSectionStopReasonUser || reason == wire.SportSectionStopReasonExpired {
			want = 1
		}
		if d := after.Stopped[reason] - before.Stopped[reason]; d != want {
			t.Errorf("stopped %s: %d", r, d)
		}
	}
	for _, s := range wire.SportSectionOccurrenceState("").EnumValues() {
		state := wire.SportSectionOccurrenceState(s)
		if d := after.Occurrences[state] - before.Occurrences[state]; d != 1 {
			t.Errorf("occurrences %s: %d", s, d)
		}
	}
	u := h.usage(period)["SPORT_SECTIONS"]
	if u.Events == nil || *u.Events != 2 || !reflect.DeepEqual(u.Users, statsUsers(first, second)) {
		t.Fatalf("usage %+v", u)
	}
}
