package users

import (
	"context"
	"slices"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Privacy is owner-only policy: the viewer's own sharing preference never restricts another owner's ALL audience.
// A FRIENDS audience reads the friendship at most once per owner; the ...OfFriend variants take it as known, for a
// caller that has just read the owner from the viewer's accepted friends, so a list of friends costs no friendship
// read per owner. Backend is the authority: clients only render what these answers allow.

// friendship is whether viewer and owner are accepted friends, read at most once and only when an audience asks.
type friendship struct {
	read  func() (bool, error)
	done  bool
	value bool
}

func knownFriendship(friends bool) *friendship { return &friendship{done: true, value: friends} }

func (s *Service) lazyFriendship(ctx context.Context, viewer, owner ports.User) *friendship {
	return &friendship{read: func() (bool, error) { return s.friends.AreFriends(ctx, viewer.ISU, owner.ISU) }}
}

func (f *friendship) get() (bool, error) {
	if !f.done {
		v, err := f.read()
		if err != nil {
			return false, err
		}
		f.done, f.value = true, v
	}
	return f.value, nil
}

// canView decides one audience in this order: the owner itself, then ALL, then FRIENDS by the friendship, then
// NOBODY.
func canView(viewer, owner ports.User, audience wire.SharingVisibility, friends *friendship) (bool, error) {
	if viewer.ID == owner.ID {
		return true, nil
	}
	switch audience {
	case wire.SharingVisibilityAll:
		return true, nil
	case wire.SharingVisibilityFriends:
		return friends.get()
	default:
		return false, nil
	}
}

// canViewBirthday: the birthday audience has no ALL and starts unchosen, so only the owner, or a friend after the
// owner chose FRIENDS, sees it.
func canViewBirthday(viewer, owner ports.User, friends *friendship) (bool, error) {
	if viewer.ID == owner.ID {
		return true, nil
	}
	if b := owner.Privacy.BirthdayVisibility; b == nil || *b != wire.SharingVisibilityFriends {
		return false, nil
	}
	return friends.get()
}

func (s *Service) CanViewSchedule(ctx context.Context, viewer, owner ports.User) (bool, error) {
	return canView(viewer, owner, owner.Privacy.ScheduleVisibility, s.lazyFriendship(ctx, viewer, owner))
}

func (s *Service) CanViewScheduleOfFriend(_ context.Context, viewer, friend ports.User) (bool, error) {
	return canView(viewer, friend, friend.Privacy.ScheduleVisibility, knownFriendship(true))
}

func (s *Service) CanViewSport(ctx context.Context, viewer, owner ports.User) (bool, error) {
	return canView(viewer, owner, owner.Privacy.SportVisibility, s.lazyFriendship(ctx, viewer, owner))
}

func (s *Service) canViewFriends(ctx context.Context, viewer, owner ports.User) (bool, error) {
	return canView(viewer, owner, owner.Privacy.FriendsVisibility, s.lazyFriendship(ctx, viewer, owner))
}

func (s *Service) UserDataFor(ctx context.Context, viewer, owner ports.User) (wire.UserData, error) {
	return userDataFor(viewer, owner, s.lazyFriendship(ctx, viewer, owner))
}

func (s *Service) UserDataForFriend(_ context.Context, viewer, friend ports.User) (wire.UserData, error) {
	return userDataFor(viewer, friend, knownFriendship(true))
}

// userDataFor is owner's public identity with the capabilities of viewer; the raw audiences never leave.
func userDataFor(viewer, owner ports.User, friends *friendship) (wire.UserData, error) {
	data := wire.UserData{
		ISU:        owner.ISU,
		PictureURL: owner.PictureURL,
		Groups:     slices.Clone(owner.Groups),
		Gender:     owner.Gender,
		FamilyName: owner.FamilyName,
		GivenName:  owner.GivenName,
	}
	// Empty means "not published yet"; clients render their own placeholder.
	if owner.Name != nil {
		data.Name = *owner.Name
	}
	if data.Groups == nil {
		data.Groups = []wire.GroupData{}
	}
	var err error
	if data.Capabilities.CanViewSchedule, err = canView(viewer, owner, owner.Privacy.ScheduleVisibility, friends); err != nil {
		return wire.UserData{}, err
	}
	if data.Capabilities.CanViewSport, err = canView(viewer, owner, owner.Privacy.SportVisibility, friends); err != nil {
		return wire.UserData{}, err
	}
	if data.Capabilities.CanViewFriends, err = canView(viewer, owner, owner.Privacy.FriendsVisibility, friends); err != nil {
		return wire.UserData{}, err
	}
	if owner.Birthday != nil {
		visible, err := canViewBirthday(viewer, owner, friends)
		if err != nil {
			return wire.UserData{}, err
		}
		if visible {
			data.Birthday = owner.Birthday
		}
	}
	return data, nil
}
