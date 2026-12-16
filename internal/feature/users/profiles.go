package users

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// NoticeDeliveryTimeout bounds the delivery of the friendship pushes one action causes.
const NoticeDeliveryTimeout = 10 * time.Second

// Profiles: other users as the viewer sees them, and the friendship actions that answer with one.

// Profile is the profile of isu for the viewer. Negative ISUs are the placeholders of deleted accounts, which
// clients open from authors; zero is no ISU.
func (s *Service) Profile(ctx context.Context, viewerID uuid.UUID, isu int) (wire.UserProfile, error) {
	if isu == 0 {
		return wire.UserProfile{}, apierr.InvalidRequestDataf("ISU must not be zero")
	}
	var out wire.UserProfile
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		viewer, err := s.User(ctx, viewerID)
		if err != nil {
			return err
		}
		owner, err := s.UserByISU(ctx, isu)
		if err != nil {
			return err
		}
		out, err = s.profileFor(ctx, viewer, owner)
		return err
	})
	return out, err
}

// Lookup is the profiles of the registered users among isus, in first-occurrence order; unknown ISUs are left out
// and no account is created. isus passed the request's rules (at most 50, all positive) already.
func (s *Service) Lookup(ctx context.Context, viewerID uuid.UUID, isus []int) (wire.UserLookupResponse, error) {
	out := wire.UserLookupResponse{Users: []wire.UserProfile{}}
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		viewer, err := s.User(ctx, viewerID)
		if err != nil {
			return err
		}
		out.Users, err = s.profilesFor(ctx, viewer, distinct(isus))
		return err
	})
	return out, err
}

// UserFriends is the accepted friends of isu, each relative to the viewer, when the owner's friends audience admits
// the viewer; the audience is checked before any friendship is read.
func (s *Service) UserFriends(ctx context.Context, viewerID uuid.UUID, isu int) ([]wire.UserProfile, error) {
	if isu <= 0 {
		return nil, apierr.InvalidRequestDataf("ISU must be positive")
	}
	var out []wire.UserProfile
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		viewer, err := s.User(ctx, viewerID)
		if err != nil {
			return err
		}
		owner, err := s.UserByISU(ctx, isu)
		if err != nil {
			return err
		}
		allowed, err := s.canViewFriends(ctx, viewer, owner)
		if err != nil {
			return err
		}
		if !allowed {
			return apierr.PermissionDeniedf("Friends are private")
		}
		friends, err := s.friends.Friends(ctx, owner.ISU)
		if err != nil {
			return err
		}
		out, err = s.profilesFor(ctx, viewer, friends)
		return err
	})
	return out, err
}

// Friends is the viewer's accepted friends, most recently accepted first.
func (s *Service) Friends(ctx context.Context, viewerID uuid.UUID) ([]wire.UserProfile, error) {
	return s.listOf(ctx, viewerID, s.friends.Friends)
}

// Incoming is the pending requests sent to the viewer, newest first.
func (s *Service) Incoming(ctx context.Context, viewerID uuid.UUID) ([]wire.UserProfile, error) {
	return s.listOf(ctx, viewerID, s.friends.IncomingRequests)
}

// Outgoing is the viewer's pending requests, newest first.
func (s *Service) Outgoing(ctx context.Context, viewerID uuid.UUID) ([]wire.UserProfile, error) {
	return s.listOf(ctx, viewerID, s.friends.OutgoingRequests)
}

func (s *Service) listOf(ctx context.Context, viewerID uuid.UUID, isusOf func(context.Context, int) ([]int, error)) ([]wire.UserProfile, error) {
	var out []wire.UserProfile
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		viewer, err := s.User(ctx, viewerID)
		if err != nil {
			return err
		}
		isus, err := isusOf(ctx, viewer.ISU)
		if err != nil {
			return err
		}
		out, err = s.profilesFor(ctx, viewer, isus)
		return err
	})
	return out, err
}

// Act applies action between the viewer and isu and answers isu's profile from the same transaction, which holds
// the pair's locks. The pushes the change owes are delivered once it commits (deliver), never from a queue.
func (s *Service) Act(ctx context.Context, viewerID uuid.UUID, isu int, action ports.ProfileAction) (wire.UserProfile, error) {
	var out wire.UserProfile
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		viewer, err := s.User(ctx, viewerID)
		if err != nil {
			return err
		}
		var notices []ports.FriendshipNotice
		switch action {
		case ports.ProfileActionRequest:
			notices, err = s.friendships.SendRequest(ctx, viewer.ISU, isu)
		case ports.ProfileActionAccept:
			notices, err = s.friendships.AcceptRequest(ctx, viewer.ISU, isu)
		case ports.ProfileActionReject:
			notices, err = s.friendships.RejectRequest(ctx, viewer.ISU, isu)
		case ports.ProfileActionCancel:
			notices, err = s.friendships.CancelRequest(ctx, viewer.ISU, isu)
		case ports.ProfileActionRemove:
			notices, err = s.friendships.RemoveFriend(ctx, viewer.ISU, isu)
		default:
			return apierr.InvalidRequestDataf("Unknown friendship action")
		}
		if err != nil {
			return err
		}
		if len(notices) > 0 {
			db.AfterCommit(ctx, func() { s.notices.Go(func() { s.deliver(ctx, notices) }) })
		}
		owner, err := s.UserByISU(ctx, isu)
		if err != nil {
			return err
		}
		out, err = s.profileFor(ctx, viewer, owner)
		return err
	})
	return out, err
}

// deliver hands the notices of a committed change to social's notifier. It runs after the commit on a goroutine of
// its own, so the answer does not wait for FCM: no transaction, not cancelled when the request ends, bounded by
// NoticeDeliveryTimeout. A failure is logged and the change stands: a push is at most once, and one in flight when
// the process dies is lost, as it was in the Kotlin executor queue.
func (s *Service) deliver(ctx context.Context, notices []ports.FriendshipNotice) {
	defer func() {
		if p := recover(); p != nil {
			s.log.Error("Friendship notification panicked", "panic", fmt.Sprint(p))
		}
	}()
	ctx, cancel := context.WithTimeout(context.WithoutCancel(db.NoTx(ctx)), NoticeDeliveryTimeout)
	defer cancel()
	for _, notice := range notices {
		if err := s.notifier.Deliver(ctx, notice); err != nil {
			s.log.Warn("Friendship notification failed", "cause", apierr.Describe(err))
		}
	}
}

// profilesFor are the profiles of the users among isus, in the order of isus; an ISU without a user is left out.
// The users come in a fixed number of queries; each relation is one read.
func (s *Service) profilesFor(ctx context.Context, viewer ports.User, isus []int) ([]wire.UserProfile, error) {
	out := []wire.UserProfile{}
	if len(isus) == 0 {
		return out, nil
	}
	found, err := s.store.byISUs(ctx, isus)
	if err != nil {
		return nil, err
	}
	byISU := make(map[int]ports.User, len(found))
	for _, u := range found {
		byISU[u.ISU] = u
	}
	for _, isu := range isus {
		owner, ok := byISU[isu]
		if !ok {
			continue
		}
		p, err := s.profileFor(ctx, viewer, owner)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// profileFor is owner relative to viewer. The relation already says whether they are friends, so the audiences
// read no friendship of their own.
func (s *Service) profileFor(ctx context.Context, viewer, owner ports.User) (wire.UserProfile, error) {
	rel, err := s.friends.Relation(ctx, viewer.ISU, owner.ISU)
	if err != nil {
		return wire.UserProfile{}, err
	}
	data, err := userDataFor(viewer, owner, knownFriendship(rel.State == wire.RelationshipStateFriends))
	if err != nil {
		return wire.UserProfile{}, err
	}
	p := wire.UserProfile{User: data, Relationship: rel.State}
	if rel.RequestedAt != nil {
		at := jsonx.NewOffsetDateTime(rel.RequestedAt.UTC())
		p.RequestedAt = &at
	}
	return p, nil
}

func distinct(isus []int) []int {
	seen := make(map[int]bool, len(isus))
	out := make([]int, 0, len(isus))
	for _, isu := range isus {
		if !seen[isu] {
			seen[isu] = true
			out = append(out, isu)
		}
	}
	return out
}

// WaitNotices returns once the friendship pushes handed off so far were delivered or gave up. Tests call it before
// they look at what was sent; a shutdown may call it to let the pushes in flight finish.
func (s *Service) WaitNotices() { s.notices.Wait() }
