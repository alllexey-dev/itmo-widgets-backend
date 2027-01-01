package catalog

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	maxTextCodePoints = 255
	// maxReported bounds each set of log lines reported once per process.
	maxReported = 256
)

// updateResult is the catalog-only summary of a snapshot: received and skipped count wire rows, nil and duplicate
// rows included.
type updateResult struct {
	// capacities are the accepted lesson ids with a known non-negative capacity; zero is a meaningful observation.
	capacities map[int64]int64
	received   int
	added      int
	// updated counts semantic lesson changes, not last-seen times or dictionary labels.
	updated int
	skipped int
}

// rejectedRow is why a row of My ITMO was not taken: our own wording with field names, catalog ids and times, never
// names or another person's id, so it may be logged.
type rejectedRow struct{ reason, detail string }

func (r *rejectedRow) Error() string { return r.reason }

func reject(reason string) error { return &rejectedRow{reason: reason} }

// reporter logs each distinct rejection reason and each normalized lesson end once per process at WARN or INFO and
// at DEBUG afterwards: upstream repeats a bad row on every refresh, the per-run count stays in sport_update_logs.
type reporter struct {
	log        *slog.Logger
	mu         sync.Mutex
	reasons    map[string]bool
	normalized map[int64]bool
}

func newReporter(log *slog.Logger) *reporter {
	return &reporter{log: log, reasons: map[string]bool{}, normalized: map[int64]bool{}}
}

func (r *reporter) rejection(kind string, rowID *int64, err error) {
	reason, detail := apierr.Describe(err), ""
	if rejected, ok := err.(*rejectedRow); ok {
		reason = rejected.reason
		if rejected.detail != "" {
			detail = " (" + rejected.detail + ")"
		}
	}
	row := kind
	if rowID != nil {
		row = fmt.Sprintf("%s %d", kind, *rowID)
	}
	r.mu.Lock()
	key := kind + ": " + reason
	first := len(r.reasons) < maxReported && !r.reasons[key]
	if first {
		r.reasons[key] = true
	}
	r.mu.Unlock()
	if first {
		r.log.Warn(fmt.Sprintf("Sport %s rejected: %s%s; repeats are logged at DEBUG", row, reason, detail))
	} else {
		r.log.Debug(fmt.Sprintf("Sport %s rejected: %s%s", row, reason, detail))
	}
}

func (r *reporter) normalizedEnd(id int64, rawEnd, end time.Time) {
	r.mu.Lock()
	first := len(r.normalized) < maxReported && !r.normalized[id]
	if first {
		r.normalized[id] = true
	}
	r.mu.Unlock()
	if first {
		r.log.Info(fmt.Sprintf("Sport lesson %d date_end normalized from %s to %s; repeats are logged at DEBUG", id,
			rawEnd.Format(time.RFC3339), end.Format(time.RFC3339)))
	} else {
		r.log.Debug(fmt.Sprintf("Sport lesson %d date_end normalized from %s to %s", id,
			rawEnd.Format(time.RFC3339), end.Format(time.RFC3339)))
	}
}

// persistedText is value trimmed; nil, blank (unless allowBlank), a NUL or more than 255 code points reject it.
func persistedText(field string, value *string, allowBlank bool) (string, error) {
	if value == nil {
		return "", reject(field + " is null")
	}
	normalized := strings.TrimSpace(*value)
	if !allowBlank && normalized == "" {
		return "", reject(field + " is blank")
	}
	if strings.ContainsRune(normalized, 0) {
		return "", reject(field + " contains NUL")
	}
	if utf8.RuneCountInString(normalized) > maxTextCodePoints {
		return "", reject(fmt.Sprintf("%s is longer than %d code points", field, maxTextCodePoints))
	}
	return normalized, nil
}

// usableText is persistedText of a label a lesson brings for a reference the dictionaries lack, or false.
func usableText(value *string) (string, bool) {
	s, err := persistedText("text", value, false)
	return s, err == nil
}

func required[T any](field string, value *T) (T, error) {
	if value == nil {
		var zero T
		return zero, reject(field + " is null")
	}
	return *value, nil
}

// validatedUnique maps every row and keeps the first valid one of each id: an invalid first occurrence cannot hide
// a later valid row, later valid duplicates are ignored. Rejections are reported, nothing else.
func validatedUnique[W any, T any](rep *reporter, incoming []*W, kind string, rowID func(*W) *int64,
	mapper func(*W) (T, error), id func(T) int64) []T {
	seen := map[int64]bool{}
	var accepted []T
	for _, row := range incoming {
		var mapped T
		var err error
		if row == nil {
			err = reject("row is null")
		} else {
			mapped, err = mapper(row)
		}
		if err != nil {
			var rid *int64
			if row != nil && rowID != nil {
				rid = rowID(row)
			}
			rep.rejection(kind, rid, err)
			continue
		}
		if key := id(mapped); !seen[key] {
			seen[key] = true
			accepted = append(accepted, mapped)
		}
	}
	return accepted
}

// applyTimeSlots refreshes the time slot dictionary in its own transaction.
func (s *service) applyTimeSlots(ctx context.Context, incoming []*ports.MyItmoTimeSlot) error {
	mapped := validatedUnique(s.rep, incoming, "time slot", func(r *ports.MyItmoTimeSlot) *int64 { return &r.ID },
		func(r *ports.MyItmoTimeSlot) (timeSlot, error) {
			start, err := persistedText("time_start", r.TimeStart, false)
			if err != nil {
				return timeSlot{}, err
			}
			end, err := persistedText("time_end", r.TimeEnd, false)
			if err != nil {
				return timeSlot{}, err
			}
			return timeSlot{id: r.ID, start: start, end: end}, nil
		}, func(t timeSlot) int64 { return t.id })
	return s.db.InNewTx(ctx, func(ctx context.Context) error {
		return s.st.upsertTimeSlots(ctx, mapped, true)
	})
}

// applyFilters refreshes the buildings, sections and teachers in one own transaction.
func (s *service) applyFilters(ctx context.Context, incoming ports.MyItmoSportFilters) error {
	labels := func(rows []*ports.MyItmoCatalogEntry, kind string, logID bool) []label {
		var rowID func(*ports.MyItmoCatalogEntry) *int64
		if logID {
			rowID = func(r *ports.MyItmoCatalogEntry) *int64 { return &r.ID }
		}
		return validatedUnique(s.rep, rows, kind, rowID, func(r *ports.MyItmoCatalogEntry) (label, error) {
			name, err := persistedText("value", r.Value, false)
			return label{id: r.ID, name: name}, err
		}, func(l label) int64 { return l.id })
	}
	buildings := labels(incoming.Buildings, "building", true)
	sections := labels(incoming.Sections, "section", true)
	// A teacher row's id is the person's ISU, so the log names only the reason.
	teachers := labels(incoming.Teachers, "teacher", false)
	return s.db.InNewTx(ctx, func(ctx context.Context) error {
		if err := s.st.upsertLabels(ctx, buildingsTable, buildings); err != nil {
			return err
		}
		if err := s.st.upsertLabels(ctx, sectionsTable, sections); err != nil {
			return err
		}
		return s.st.upsertLabels(ctx, teachersTable, teachers)
	})
}

// maxTermDays bounds a plausible term; My ITMO fills dates it does not have with the year 1.
const maxTermDays = 300

// applyTerm stores the current semester in its own transaction; one without plausible dates is rejected as a row.
func (s *service) applyTerm(ctx context.Context, incoming ports.MyItmoSportSemester) error {
	if incoming.ID <= 0 || incoming.Start == nil || incoming.End == nil {
		s.rep.rejection("semester", &incoming.ID, reject("id or dates are missing"))
		return nil
	}
	t := ports.SportTerm{ID: incoming.ID, StartsOn: jsonx.DateOf(incoming.Start.In(clock.Moscow)),
		EndsOn: jsonx.DateOf(incoming.End.In(clock.Moscow))}
	if days := incoming.End.Sub(*incoming.Start) / (24 * time.Hour); days <= 0 || days > maxTermDays {
		s.rep.rejection("semester", &incoming.ID, reject("dates are implausible"))
		return nil
	}
	return s.db.InNewTx(ctx, func(ctx context.Context) error { return s.st.upsertTerm(ctx, t) })
}

// acceptedLesson is a fully validated row and its capacity, nil when unknown or negative.
type acceptedLesson struct {
	row      lessonRow
	capacity *int64
}

// applySnapshot writes the lessons of a schedule response and its update log in one own transaction, committed
// before any queue work; neither HTTP nor FCM runs in it. Accepted known and new ids keep zero capacity; a missing
// or negative capacity triggers no queue action. Omission is never evidence of cancellation, partial and empty
// responses included. started is when the refresh began, for its duration.
func (s *service) applySnapshot(ctx context.Context, incoming []*ports.MyItmoSportLesson, started time.Time) (updateResult, error) {
	var result updateResult
	err := s.db.InNewTx(ctx, func(ctx context.Context) error {
		if err := s.fence(ctx); err != nil {
			return err
		}
		var err error
		result, err = s.applySnapshotTx(ctx, incoming, started)
		return err
	})
	return result, err
}

func (s *service) applySnapshotTx(ctx context.Context, incoming []*ports.MyItmoSportLesson, started time.Time) (updateResult, error) {
	var lessonIDs, sectionIDs, teacherISUs, slotIDs []int64
	for _, row := range incoming {
		if row == nil {
			continue
		}
		lessonIDs = append(lessonIDs, row.ID)
		if row.SectionID != nil {
			sectionIDs = append(sectionIDs, *row.SectionID)
		}
		if row.TeacherISU != nil {
			teacherISUs = append(teacherISUs, *row.TeacherISU)
		}
		if row.TimeSlotID != nil {
			slotIDs = append(slotIDs, *row.TimeSlotID)
		}
	}
	existing, err := s.st.lessonRows(ctx, lessonIDs)
	if err != nil {
		return updateResult{}, err
	}
	sections, err := s.st.existingIDs(ctx, sectionsTable.table, sectionsTable.key, sectionIDs)
	if err != nil {
		return updateResult{}, err
	}
	teachers, err := s.st.existingIDs(ctx, teachersTable.table, teachersTable.key, teacherISUs)
	if err != nil {
		return updateResult{}, err
	}
	slots, err := s.st.existingIDs(ctx, "sport_time_slots", "id", slotIDs)
	if err != nil {
		return updateResult{}, err
	}
	if err := s.addUnlistedReferences(ctx, incoming, sections, teachers, slots); err != nil {
		return updateResult{}, err
	}
	seenAt := s.clock.Now()
	accepted := validatedUnique(s.rep, incoming, "lesson", func(r *ports.MyItmoSportLesson) *int64 { return &r.ID },
		func(r *ports.MyItmoSportLesson) (acceptedLesson, error) {
			return s.mapLesson(r, sections, teachers, slots, seenAt)
		}, func(a acceptedLesson) int64 { return a.row.id })

	result := updateResult{capacities: map[int64]int64{}, received: len(incoming), skipped: len(incoming) - len(accepted)}
	var added, changed []lessonRow
	var touched, newIDs []int64
	for _, a := range accepted {
		previous, known := existing[a.row.id]
		switch {
		case !known:
			added = append(added, a.row)
			newIDs = append(newIDs, a.row.id)
		case !previous.sameContent(a.row):
			changed = append(changed, a.row)
			result.updated++
		default:
			// A successful observation is not itself a semantic lesson update.
			touched = append(touched, a.row.id)
		}
		if a.capacity != nil {
			result.capacities[a.row.id] = *a.capacity
		}
	}
	if err := s.st.writeLessons(ctx, added, changed); err != nil {
		return updateResult{}, err
	}
	if err := s.st.touchLessons(ctx, touched, seenAt); err != nil {
		return updateResult{}, err
	}
	result.added = len(added)
	log := updateLog{at: seenAt, outcome: wire.SportUpdateOutcomeSuccess, durationMs: elapsedMillis(started),
		received: result.received, added: result.added, updated: result.updated, skipped: result.skipped}
	if result.skipped > 0 {
		mapping := wire.SportUpdateErrorCategoryMapping
		log.outcome, log.errorCategory = wire.SportUpdateOutcomePartial, &mapping
	}
	if _, err := s.st.insertLog(ctx, log, newIDs); err != nil {
		return updateResult{}, err
	}
	return result, nil
}

// mapLesson validates one row; the order of the checks decides which reason a bad row logs.
func (s *service) mapLesson(r *ports.MyItmoSportLesson, sections, teachers, slots map[int64]bool,
	seenAt time.Time) (acceptedLesson, error) {
	start, err := required("date", r.Date)
	if err != nil {
		return acceptedLesson{}, err
	}
	rawEnd, err := required("date_end", r.DateEnd)
	if err != nil {
		return acceptedLesson{}, err
	}
	end, ok := normalizedLessonEnd(start, rawEnd, r.TimeSlotEnd)
	if !ok {
		return acceptedLesson{}, &rejectedRow{reason: "date_end is not after date and no sane end can be built",
			detail: fmt.Sprintf("date=%s date_end=%s", start.Format(time.RFC3339), rawEnd.Format(time.RFC3339))}
	}
	if !end.Equal(rawEnd) {
		s.rep.normalizedEnd(r.ID, rawEnd, end)
	}
	sectionID, err := required("section_id", r.SectionID)
	if err != nil {
		return acceptedLesson{}, err
	}
	teacherISU, err := required("teacher_isu", r.TeacherISU)
	if err != nil {
		return acceptedLesson{}, err
	}
	timeSlotID, err := required("time_slot_id", r.TimeSlotID)
	if err != nil {
		return acceptedLesson{}, err
	}
	if !sections[sectionID] {
		return acceptedLesson{}, reject(fmt.Sprintf("section_id=%d is unlisted and section_name is unusable", sectionID))
	}
	row := lessonRow{id: r.ID, sectionID: sectionID, timeSlotID: timeSlotID, teacherISU: teacherISU,
		buildingID: r.BuildingID, start: start, end: end, lastSeenAt: seenAt}
	if row.sectionLevel, err = required("section_level", r.SectionLevel); err != nil {
		return acceptedLesson{}, err
	}
	if row.lessonLevel, err = required("lesson_level", r.LessonLevel); err != nil {
		return acceptedLesson{}, err
	}
	if row.typeID, err = required("type_id", r.TypeID); err != nil {
		return acceptedLesson{}, err
	}
	if row.sectionName, err = persistedText("section_name", r.SectionName, false); err != nil {
		return acceptedLesson{}, err
	}
	if !slots[timeSlotID] {
		return acceptedLesson{}, reject(fmt.Sprintf("time_slot_id=%d is unlisted and time_slot_start/end are unusable", timeSlotID))
	}
	if !teachers[teacherISU] {
		return acceptedLesson{}, reject("teacher_isu is unlisted and teacher_fio is unusable")
	}
	if row.roomID, err = required("room_id", r.RoomID); err != nil {
		return acceptedLesson{}, err
	}
	if row.roomName, err = persistedText("room_name", r.RoomName, true); err != nil {
		return acceptedLesson{}, err
	}
	a := acceptedLesson{row: row}
	if r.Available != nil && *r.Available >= 0 {
		available := *r.Available
		a.capacity = &available
	}
	return a, nil
}

// addUnlistedReferences adds the sections, teachers and slots lessons name before the filters list them: the filters
// may list a section or teacher days after its lessons appear, so a lesson adds a missing reference from its own
// fields rather than being dropped; the hourly dictionary refresh later replaces the name with the filters' wording.
// Existing entries are never touched. The maps are updated with what was added.
func (s *service) addUnlistedReferences(ctx context.Context, rows []*ports.MyItmoSportLesson,
	sections, teachers, slots map[int64]bool) error {
	var newSections, newTeachers []label
	var newSlots []timeSlot
	for _, row := range rows {
		if row == nil {
			continue
		}
		if id := row.SectionID; id != nil && !sections[*id] {
			if name, ok := usableText(row.SectionName); ok {
				sections[*id] = true
				newSections = append(newSections, label{id: *id, name: name})
			}
		}
		if isu := row.TeacherISU; isu != nil && !teachers[*isu] {
			if name, ok := usableText(row.TeacherFio); ok {
				teachers[*isu] = true
				newTeachers = append(newTeachers, label{id: *isu, name: name})
			}
		}
		if id := row.TimeSlotID; id != nil && !slots[*id] {
			start, okStart := usableText(row.TimeSlotStart)
			end, okEnd := usableText(row.TimeSlotEnd)
			if okStart && okEnd {
				slots[*id] = true
				newSlots = append(newSlots, timeSlot{id: *id, start: start, end: end})
			}
		}
	}
	if len(newSections) == 0 && len(newTeachers) == 0 && len(newSlots) == 0 {
		return nil
	}
	// Concurrent dictionary refreshes may add the same row first: theirs wins, as an existing entry always does.
	if err := s.st.insertLabels(ctx, sectionsTable, newSections); err != nil {
		return err
	}
	if err := s.st.insertLabels(ctx, teachersTable, newTeachers); err != nil {
		return err
	}
	if err := s.st.upsertTimeSlots(ctx, newSlots, false); err != nil {
		return err
	}
	s.log.Info(fmt.Sprintf("Sport catalog added unlisted references from lessons: %d sections, %d teachers, %d time slots",
		len(newSections), len(newTeachers), len(newSlots)))
	return nil
}

// recordFailure writes the log of a failed refresh in its own transaction, after the catalog's has rolled back.
func (s *service) recordFailure(ctx context.Context, durationMs int64, received int, category wire.SportUpdateErrorCategory) error {
	return s.db.InNewTx(ctx, func(ctx context.Context) error {
		_, err := s.st.insertLog(ctx, updateLog{at: s.clock.Now(), outcome: wire.SportUpdateOutcomeFailed,
			durationMs: durationMs, received: received, errorCategory: &category}, nil)
		return err
	})
}

// elapsedMillis is the monotonic time since started, never negative: a duration, independent of the academic clock.
func elapsedMillis(started time.Time) int64 {
	return max(time.Since(started).Milliseconds(), 0)
}
