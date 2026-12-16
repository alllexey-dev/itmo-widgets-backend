package catalog

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// maxSynced caps one sync: the app sends only future confirmed sign-ups, a handful at a time.
const maxSynced = 500

// notifiable are the queue states an entry still waits in (SportQueueTransitionService.notifiableStatuses).
func notifiable(s wire.QueueEntryStatus) bool {
	return s == wire.QueueEntryStatusWaiting || s == wire.QueueEntryStatusNotified
}

// syncLessons stores the caller's own confirmed sign-ups from My ITMO, whoever may see them: storage supports self
// reads regardless of visibility, access is enforced on every read. Under the owner lock the queue entries are
// reconciled first, then the future bookings are replaced.
func (s *service) syncLessons(ctx context.Context, userID uuid.UUID, lessonIDs []int64) error {
	if len(lessonIDs) > maxSynced {
		return apierr.InvalidRequestDataf("More than %d sport lessons", maxSynced)
	}
	if lessonIDs == nil {
		lessonIDs = []int64{}
	}
	return s.db.InTx(ctx, func(ctx context.Context) error {
		found, err := s.locker.LockByID(ctx, userID)
		if err != nil {
			return err
		}
		if !found {
			return apierr.NotFoundf("User not found")
		}
		now := s.clock.Now()
		if _, err := s.users.User(ctx, userID); err != nil {
			return err
		}
		if err := s.entries.SyncBookings(ctx, userID, lessonIDs); err != nil {
			return err
		}
		return s.st.replaceFutureBookings(ctx, userID, lessonIDs, now)
	})
}

// userBookings are the owner's current and upcoming confirmed lessons and active queue entries, both only when the
// owner shares sport with the viewer.
func (s *service) userBookings(ctx context.Context, viewerID uuid.UUID, ownerISU int) (wire.UserSportBookingsResponse, error) {
	var out wire.UserSportBookingsResponse
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		viewer, err := s.users.User(ctx, viewerID)
		if err != nil {
			return err
		}
		owner, err := s.users.UserByISU(ctx, ownerISU)
		if err != nil {
			return err
		}
		allowed, err := s.privacy.CanViewSport(ctx, viewer, owner)
		if err != nil {
			return err
		}
		if !allowed {
			return apierr.PermissionDeniedf("Sport activity is not shared with this user")
		}
		booked, err := s.st.bookingsOf(ctx, []int{owner.ISU}, s.clock.Now())
		if err != nil {
			return err
		}
		ids := []int64{}
		for _, b := range booked {
			ids = append(ids, b.lessonID)
		}
		slices.Sort(ids)
		out.LessonIDs = slices.Compact(ids)
		free, err := s.entries.FreeEntries(ctx, owner.ID)
		if err != nil {
			return err
		}
		auto, err := s.entries.AutoEntries(ctx, owner.ID)
		if err != nil {
			return err
		}
		out.Entries = []wire.AnySportQueueEntry{}
		for _, e := range free {
			if !e.IsCancelled && notifiable(e.Status) {
				out.Entries = append(out.Entries, wire.AnySportQueueEntry{Value: e})
			}
		}
		for _, e := range auto {
			if !e.IsCancelled && notifiable(e.Status) {
				out.Entries = append(out.Entries, wire.AnySportQueueEntry{Value: e})
			}
		}
		return nil
	})
	return out, err
}

// friendsBookings are what the viewer's friends who share sport with them booked and wait for: confirmed lessons
// first (no entry), then free and auto entries still waiting, cancelled ones included as Kotlin does.
func (s *service) friendsBookings(ctx context.Context, viewerID uuid.UUID) (wire.FriendsSportBookingsResponse, error) {
	out := wire.FriendsSportBookingsResponse{Bookings: []wire.FriendSportBooking{}}
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		viewer, err := s.users.User(ctx, viewerID)
		if err != nil {
			return err
		}
		friendISUs, err := s.friends.Friends(ctx, viewer.ISU)
		if err != nil {
			return err
		}
		friends, err := s.users.UsersByISUs(ctx, friendISUs)
		if err != nil {
			return err
		}
		var visible []ports.User
		for _, f := range friends {
			ok, err := s.privacy.CanViewSport(ctx, viewer, f)
			if err != nil {
				return err
			}
			if ok {
				visible = append(visible, f)
			}
		}
		if len(visible) == 0 {
			return nil
		}
		isus := make([]int, len(visible))
		for i, f := range visible {
			isus[i] = f.ISU
		}
		booked, err := s.st.bookingsOf(ctx, isus, s.clock.Now())
		if err != nil {
			return err
		}
		for _, b := range booked {
			out.Bookings = append(out.Bookings, wire.FriendSportBooking{ISU: b.isu, LessonID: b.lessonID})
		}
		for _, f := range visible {
			free, err := s.entries.FreeEntries(ctx, f.ID)
			if err != nil {
				return err
			}
			for _, e := range free {
				if notifiable(e.Status) {
					out.Bookings = append(out.Bookings, wire.FriendSportBooking{ISU: f.ISU, LessonID: e.LessonID,
						Entry: &wire.AnySportQueueEntry{Value: e}})
				}
			}
		}
		for _, f := range visible {
			auto, err := s.entries.AutoEntries(ctx, f.ID)
			if err != nil {
				return err
			}
			for _, e := range auto {
				if notifiable(e.Status) {
					out.Bookings = append(out.Bookings, wire.FriendSportBooking{ISU: f.ISU, LessonID: e.PrototypeLessonID,
						Entry: &wire.AnySportQueueEntry{Value: e}})
				}
			}
		}
		return nil
	})
	return out, err
}
