package schedule

import (
	"context"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Limits of one upload. Production holds at most 718 lessons per user in total and MyITMO texts are far shorter
// (2026-10).
const (
	maxLessons = 2000
	maxName    = 1000
	maxNote    = 2000
	maxLabel   = 100
)

// length is the length of s as Kotlin counts it: UTF-16 code units.
func length(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

func optLength(s *string) int {
	if s == nil {
		return 0
	}
	return length(*s)
}

func (l lesson) textsFit() bool {
	for _, s := range []*string{&l.SubjectName, &l.GroupName, l.TeacherFio, l.Room, l.Building} {
		if optLength(s) > maxName {
			return false
		}
	}
	return optLength(l.Note) <= maxNote && length(l.Type) <= maxLabel && length(l.Format) <= maxLabel
}

// periodKey is the academic period `YYYY-S` of date: the academic year's start and 1 for September to January, 2 for
// February to August (Kotlin AcademicPeriods).
func periodKey(date jsonx.LocalDate) string {
	switch {
	case date.Month >= time.September:
		return fmt.Sprintf("%d-1", date.Year)
	case date.Month == time.January:
		return fmt.Sprintf("%d-1", date.Year-1)
	default:
		return fmt.Sprintf("%d-2", date.Year-1)
	}
}

var flowNumber = regexp.MustCompile(`(?:^|\s)(\d+(?:\.\d+)*)$`)

// depthOf is the number of parts of the trailing flow number of groupName: `ФИЗ ПИИКТ 3` is 1 (lectures), `3.2` is 2
// (practice), `3.2.1` is 3 (labs); a name without a number is 1.
func depthOf(groupName string) int {
	m := flowNumber.FindStringSubmatch(strings.TrimSpace(groupName))
	if m == nil {
		return 1
	}
	return len(strings.Split(m[1], "."))
}

// service is the schedule logic behind the routes (Kotlin ScheduleService, LessonService, LessonContextService).
type service struct {
	db    *db.DB
	store store
	clock clock.Clock
	deps  Deps
}

// sync replaces the owner's lessons from start to end with the upload, atomically; the last serialized writer wins,
// not necessarily the freshest client. Every lesson belongs to owner, whatever identity the body names. A snapshot
// over maxLessons or with a text over its limit is refused whole. My ITMO sometimes lists one pair twice in a long
// range; a user holds a pair once, so the first of them stays and the rest of the schedule is not lost to it.
func (s *service) sync(ctx context.Context, owner ports.User, req wire.LessonSyncRequest) error {
	snapshot := make([]lesson, len(req.Lessons))
	for i, dto := range req.Lessons {
		snapshot[i] = lesson{userISU: owner.ISU, LessonDto: dto}
	}
	return s.syncLessons(ctx, owner.ISU, req.From, req.To, snapshot)
}

func (s *service) syncLessons(ctx context.Context, isu int, from, to jsonx.LocalDate, snapshot []lesson) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		if from.After(to) {
			return apierr.InvalidRequestDataf("Invalid schedule date range")
		}
		if len(snapshot) > maxLessons {
			return apierr.InvalidRequestDataf("Schedule snapshot has more than %d lessons", maxLessons)
		}
		pairIDs := make([]int64, 0, len(snapshot))
		seen := make(map[int64]jsonx.LocalDate, len(snapshot))
		unique := make([]lesson, 0, len(snapshot))
		repeated, otherDay := 0, 0
		for _, l := range snapshot {
			if l.userISU != isu {
				return apierr.InvalidRequestDataf("Schedule lesson belongs to another user")
			}
			if !l.textsFit() {
				return apierr.InvalidRequestDataf("Schedule lesson text is too long")
			}
			if l.Date.Before(from) || l.Date.After(to) {
				return apierr.InvalidRequestDataf("Schedule lesson date is outside requested range")
			}
			if day, ok := seen[l.PairID]; ok {
				repeated++
				if day != l.Date {
					otherDay++
				}
				continue
			}
			seen[l.PairID] = l.Date
			pairIDs = append(pairIDs, l.PairID)
			unique = append(unique, l)
		}
		if repeated > 0 {
			s.deps.Log.Info("repeated pairs of an upload skipped", "repeated", repeated, "otherDay", otherDay, "lessons", len(unique))
		}
		// Lock before either change, also for an empty snapshot, so overlapping uploads serialize.
		ownerID, ok, err := s.deps.Locker().LockByISU(ctx, isu)
		if err != nil {
			return err
		}
		if !ok {
			return apierr.NotFoundf("Schedule owner not found")
		}
		if err := s.store.sync(ctx, isu, from, to, pairIDs, unique); err != nil {
			return err
		}
		return s.recordFlows(ctx, ownerID, unique)
	})
}

// recordFlows records the flows of the upload per subject and period; link audiences rely on them, so removing
// lessons never removes a flow.
func (s *service) recordFlows(ctx context.Context, userID uuid.UUID, lessons []lesson) error {
	type scope struct {
		subjectID int64
		period    string
		flowID    int64
	}
	var order []scope
	latest := map[scope]lesson{}
	for _, l := range lessons {
		k := scope{l.SubjectID, periodKey(l.Date), l.FlowID}
		cur, ok := latest[k]
		if !ok {
			order = append(order, k)
			latest[k] = l
		} else if l.Date.After(cur.Date) {
			latest[k] = l
		}
	}
	for _, k := range order {
		l := latest[k]
		if err := s.store.upsertFlow(ctx, userID, k.subjectID, k.period, k.flowID, l.GroupName, l.TypeID, l.Date); err != nil {
			return err
		}
	}
	return nil
}

func dtos(lessons []lesson) []wire.LessonDto {
	out := make([]wire.LessonDto, len(lessons))
	for i, l := range lessons {
		out[i] = l.LessonDto
	}
	return out
}

// lessonsOf: the owner's audience decides; a denied viewer gets 403 before any lesson is read.
func (s *service) lessonsOf(ctx context.Context, viewer ports.User, ownerISU int, from, to jsonx.LocalDate) ([]wire.LessonDto, error) {
	owner, err := s.deps.Users().UserByISU(ctx, ownerISU)
	if err != nil {
		return nil, err
	}
	allowed, err := s.deps.Privacy().CanViewSchedule(ctx, viewer, owner)
	if err != nil {
		return nil, err
	}
	if !allowed {
		return nil, apierr.PermissionDeniedf("Schedule is not shared with this user")
	}
	lessons, err := s.store.lessonsOf(ctx, ownerISU, from, to)
	if err != nil {
		return nil, err
	}
	return dtos(lessons), nil
}

// friendsOnLesson are the viewer's accepted friends on one occurrence whose schedule audience admits the viewer. A
// MyITMO pair_id names one occurrence; the date guards against rows of owners who stopped syncing after the pair
// moved. Bounded to friends the viewer could read one by one, so no "viewer attends" check is needed.
func (s *service) friendsOnLesson(ctx context.Context, viewer ports.User, pairID int64, date jsonx.LocalDate) ([]wire.UserProfile, error) {
	out := []wire.UserProfile{}
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		found, err := s.store.attendees(ctx, pairID, date)
		if err != nil {
			return err
		}
		attendees := map[int]bool{}
		for _, isu := range found {
			if int(isu) != viewer.ISU {
				attendees[int(isu)] = true
			}
		}
		if len(attendees) == 0 {
			return nil
		}
		friends, err := s.deps.Friends().Friends(ctx, viewer.ISU)
		if err != nil {
			return err
		}
		var attending []int
		for _, isu := range friends {
			if attendees[isu] {
				attending = append(attending, isu)
			}
		}
		visible, err := s.scheduleAudience(ctx, viewer, attending)
		if err != nil {
			return err
		}
		for _, friend := range visible {
			data, err := s.deps.Privacy().UserDataForFriend(ctx, viewer, friend)
			if err != nil {
				return err
			}
			out = append(out, wire.UserProfile{User: data, Relationship: wire.RelationshipStateFriends})
		}
		return nil
	})
	return out, err
}

// friendsOnDay are the viewer's visible friends with a lesson on date (a Europe/Moscow day, today when nil), in
// friend order, each with the day's lessons by start; a friend without one is left out. A fixed number of queries
// whatever the number of friends: the friend list, the friends with their settings and groups, the lessons.
func (s *service) friendsOnDay(ctx context.Context, viewer ports.User, date *jsonx.LocalDate) ([]wire.FriendDay, error) {
	day := clock.Today(s.clock)
	if date != nil {
		day = *date
	}
	out := []wire.FriendDay{}
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		friends, err := s.deps.Friends().Friends(ctx, viewer.ISU)
		if err != nil {
			return err
		}
		visible, err := s.scheduleAudience(ctx, viewer, friends)
		if err != nil || len(visible) == 0 {
			return err
		}
		isus := make([]int, len(visible))
		for i, f := range visible {
			isus[i] = f.ISU
		}
		lessons, err := s.store.lessonsOn(ctx, isus, day)
		if err != nil {
			return err
		}
		byOwner := map[int][]lesson{}
		for _, l := range lessons {
			byOwner[l.userISU] = append(byOwner[l.userISU], l)
		}
		for _, friend := range visible {
			own, ok := byOwner[friend.ISU]
			if !ok {
				continue
			}
			data, err := s.deps.Privacy().UserDataForFriend(ctx, viewer, friend)
			if err != nil {
				return err
			}
			out = append(out, wire.FriendDay{User: data, Lessons: dtos(own)})
		}
		return nil
	})
	return out, err
}

// scheduleAudience is, of friendISUs (accepted friends of viewer, in friend order), the users whose schedule audience
// admits the viewer.
func (s *service) scheduleAudience(ctx context.Context, viewer ports.User, friendISUs []int) ([]ports.User, error) {
	if len(friendISUs) == 0 {
		return nil, nil
	}
	users, err := s.deps.Users().UsersByISUs(ctx, friendISUs)
	if err != nil {
		return nil, err
	}
	found := make(map[int]ports.User, len(users))
	for _, u := range users {
		found[u.ISU] = u
	}
	var out []ports.User
	for _, isu := range friendISUs {
		u, ok := found[isu]
		if !ok {
			continue
		}
		allowed, err := s.deps.Privacy().CanViewScheduleOfFriend(ctx, viewer, u)
		if err != nil {
			return nil, err
		}
		if allowed {
			out = append(out, u)
		}
	}
	return out, nil
}
