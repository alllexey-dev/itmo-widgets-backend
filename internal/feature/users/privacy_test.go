package users

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func person(isu int, schedule, sport, friends wire.SharingVisibility) ports.User {
	return ports.User{ID: uuid.New(), ISU: isu, Groups: []wire.GroupData{},
		Privacy: wire.UserPrivacySettings{ScheduleVisibility: schedule, SportVisibility: sport, FriendsVisibility: friends}}
}

func TestEveryAudienceDependsOnlyOnTheOwnerAndTheFriendshipNeverOnTheViewer(t *testing.T) {
	ctx := context.Background()
	for _, friends := range []bool{false, true} {
		for _, own := range audiences {
			for _, viewerOwn := range audiences {
				social := newFakeSocial(nil)
				s := &Service{friends: social}
				viewer := person(viewerISU, viewerOwn, viewerOwn, viewerOwn)
				owner := person(ownerISU, own, own, own)
				if friends {
					social.set(viewerISU, ownerISU, wire.RelationshipStateFriends, sent)
				}
				state := wire.RelationshipStateNone
				if friends {
					state = wire.RelationshipStateFriends
				}
				want := visible(own, state)
				schedule, _ := s.CanViewSchedule(ctx, viewer, owner)
				sport, _ := s.CanViewSport(ctx, viewer, owner)
				data, err := s.UserDataFor(ctx, viewer, owner)
				if err != nil || schedule != want || sport != want || data.Capabilities != (wire.UserCapabilities{CanViewSchedule: want, CanViewSport: want, CanViewFriends: want}) {
					t.Fatalf("friends %v, owner %s, viewer %s: %v %v %+v", friends, own, viewerOwn, schedule, sport, data)
				}
				// The friendship is read only for a FRIENDS audience, and once for the three of them.
				reads := social.reads["AreFriends"]
				if (own == wire.SharingVisibilityFriends) != (reads > 0) || reads > 3 {
					t.Fatalf("owner %s: %d reads", own, reads)
				}
			}
		}
	}
}

func TestOneUserDataReadsTheFriendshipOnce(t *testing.T) {
	social := newFakeSocial(nil)
	s := &Service{friends: social}
	viewer := person(viewerISU, wire.SharingVisibilityAll, wire.SharingVisibilityAll, wire.SharingVisibilityAll)
	owner := person(ownerISU, wire.SharingVisibilityFriends, wire.SharingVisibilityFriends, wire.SharingVisibilityFriends)
	b := wire.SharingVisibilityFriends
	owner.Privacy.BirthdayVisibility = &b
	if _, err := s.UserDataFor(context.Background(), viewer, owner); err != nil || social.reads["AreFriends"] != 1 {
		t.Fatal(err, social.reads)
	}
}

func TestSelfReadsEverythingEvenSharingWithNobody(t *testing.T) {
	s := &Service{friends: newFakeSocial(nil)}
	me := person(viewerISU, wire.SharingVisibilityNobody, wire.SharingVisibilityNobody, wire.SharingVisibilityNobody)
	birthday := "03-12"
	me.Birthday = &birthday
	data, err := s.UserDataFor(context.Background(), me, me)
	if err != nil || data.Capabilities != (wire.UserCapabilities{CanViewSchedule: true, CanViewSport: true, CanViewFriends: true}) ||
		data.Birthday == nil || *data.Birthday != "03-12" {
		t.Fatalf("%+v %v", data, err)
	}
}

func TestTheFriendVariantsTakeTheFriendshipAsKnown(t *testing.T) {
	social := newFakeSocial(nil)
	s := &Service{friends: social}
	viewer := person(viewerISU, wire.SharingVisibilityNobody, wire.SharingVisibilityNobody, wire.SharingVisibilityNobody)
	friend := person(ownerISU, wire.SharingVisibilityFriends, wire.SharingVisibilityNobody, wire.SharingVisibilityAll)
	ctx := context.Background()
	schedule, _ := s.CanViewScheduleOfFriend(ctx, viewer, friend)
	data, _ := s.UserDataForFriend(ctx, viewer, friend)
	if !schedule || data.Capabilities != (wire.UserCapabilities{CanViewSchedule: true, CanViewSport: false, CanViewFriends: true}) ||
		len(social.reads) != 0 {
		t.Fatalf("%v %+v %v", schedule, data, social.reads)
	}
}
