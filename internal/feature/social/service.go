package social

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Metric is the daily counter of the friendship changes (docs/contracts/server-statistics.md): the action as dim1, an
// empty dim2. Only a change that happened counts: a repeated request or a no-op removal does not.
var Metric = metrics.MustDailyMetric("friends")

// The actions of Metric.
const (
	actionRequested = "REQUESTED"
	// actionAccepted is an explicit accept or a crossed request.
	actionAccepted  = "ACCEPTED"
	actionRejected  = "REJECTED"
	actionCancelled = "CANCELLED"
	actionRemoved   = "REMOVED"
)

// Service is the friendships: FriendReader and FriendshipMutator. Each change that happened is counted once its
// transaction commits.
type Service struct {
	db      *db.DB
	store   *store
	clock   clock.Clock
	locker  ports.UserLocker
	actions *metrics.DailyCounter
}

// FriendReader.

func (s *Service) Friends(ctx context.Context, isu int) ([]int, error) {
	return s.store.friends(ctx, isu)
}

func (s *Service) IncomingRequests(ctx context.Context, isu int) ([]int, error) {
	return s.store.incoming(ctx, isu)
}

func (s *Service) OutgoingRequests(ctx context.Context, isu int) ([]int, error) {
	return s.store.outgoing(ctx, isu)
}

// Relation is the viewer's state with the other user and, while a request between them is pending, when it was
// sent. Reject, cancel and remove delete the row, so the time of a pending row is the current request's.
func (s *Service) Relation(ctx context.Context, viewerISU, otherISU int) (ports.Relation, error) {
	if viewerISU == otherISU {
		return ports.Relation{State: wire.RelationshipStateNone}, nil
	}
	f, err := s.store.between(ctx, viewerISU, otherISU)
	if err != nil {
		return ports.Relation{}, err
	}
	switch {
	case f == nil:
		return ports.Relation{State: wire.RelationshipStateNone}, nil
	case f.Status == ports.FriendshipStatusAccepted:
		return ports.Relation{State: wire.RelationshipStateFriends}, nil
	case f.RequesterISU == viewerISU:
		return ports.Relation{State: wire.RelationshipStateOutgoing, RequestedAt: &f.CreatedAt}, nil
	default:
		return ports.Relation{State: wire.RelationshipStateIncoming, RequestedAt: &f.CreatedAt}, nil
	}
}

func (s *Service) AreFriends(ctx context.Context, isu1, isu2 int) (bool, error) {
	rel, err := s.Relation(ctx, isu1, isu2)
	return rel.State == wire.RelationshipStateFriends, err
}

// FriendshipMutator. Every change runs in the caller's transaction or its own.

func (s *Service) SendRequest(ctx context.Context, fromISU, toISU int) ([]ports.FriendshipNotice, error) {
	var out []ports.FriendshipNotice
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		ids, err := s.lockPair(ctx, fromISU, toISU)
		if err != nil {
			return err
		}
		f, err := s.store.between(ctx, fromISU, toISU)
		if err != nil {
			return err
		}
		switch {
		case f == nil:
			if err := s.store.insert(ctx, ids[fromISU], ids[toISU], s.clock.Now()); err != nil {
				return err
			}
			s.actions.Inc(ctx, actionRequested, "")
			out = []ports.FriendshipNotice{{
				RecipientID: ids[toISU], ActorISU: fromISU, Event: wire.FriendshipEventRequestReceived, OccurredAt: s.clock.Now(),
			}}
		case f.Status == ports.FriendshipStatusPending && f.AddresseeISU == fromISU:
			// A crossed request accepts the one it meets.
			out, err = s.accept(ctx, f)
			return err
		}
		// A repeated request notifies nobody.
		return nil
	})
	return out, err
}

func (s *Service) AcceptRequest(ctx context.Context, viewerISU, otherISU int) ([]ports.FriendshipNotice, error) {
	var out []ports.FriendshipNotice
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		f, err := s.lockedBetween(ctx, viewerISU, otherISU)
		if err != nil {
			return err
		}
		switch {
		case f == nil:
			return apierr.BusinessRulef("No incoming friend request")
		case f.Status == ports.FriendshipStatusAccepted:
			return nil
		case f.AddresseeISU != viewerISU:
			return apierr.BusinessRulef("No incoming friend request")
		}
		out, err = s.accept(ctx, f)
		return err
	})
	return out, err
}

func (s *Service) RejectRequest(ctx context.Context, viewerISU, otherISU int) ([]ports.FriendshipNotice, error) {
	return nil, s.drop(ctx, viewerISU, otherISU, actionRejected, func(f *friendship) error {
		if f.Status != ports.FriendshipStatusPending || f.AddresseeISU != viewerISU {
			return apierr.BusinessRulef("No incoming friend request")
		}
		return nil
	})
}

func (s *Service) CancelRequest(ctx context.Context, viewerISU, otherISU int) ([]ports.FriendshipNotice, error) {
	return nil, s.drop(ctx, viewerISU, otherISU, actionCancelled, func(f *friendship) error {
		if f.Status != ports.FriendshipStatusPending || f.RequesterISU != viewerISU {
			return apierr.BusinessRulef("No outgoing friend request")
		}
		return nil
	})
}

func (s *Service) RemoveFriend(ctx context.Context, viewerISU, otherISU int) ([]ports.FriendshipNotice, error) {
	return nil, s.drop(ctx, viewerISU, otherISU, actionRemoved, func(f *friendship) error {
		if f.Status != ports.FriendshipStatusAccepted {
			return apierr.BusinessRulef("Users are not friends")
		}
		return nil
	})
}

// drop deletes the pair's row when allowed admits it; no row is nothing to do.
func (s *Service) drop(ctx context.Context, viewerISU, otherISU int, action string, allowed func(*friendship) error) error {
	return s.db.InTx(ctx, func(ctx context.Context) error {
		f, err := s.lockedBetween(ctx, viewerISU, otherISU)
		if err != nil || f == nil {
			return err
		}
		if err := allowed(f); err != nil {
			return err
		}
		if err := s.store.delete(ctx, f.ID); err != nil {
			return err
		}
		s.actions.Inc(ctx, action, "")
		return nil
	})
}

func (s *Service) lockedBetween(ctx context.Context, first, second int) (*friendship, error) {
	if _, err := s.lockPair(ctx, first, second); err != nil {
		return nil, err
	}
	return s.store.between(ctx, first, second)
}

// accept accepts a pending request: the requester learns that the addressee accepted.
func (s *Service) accept(ctx context.Context, f *friendship) ([]ports.FriendshipNotice, error) {
	if err := s.store.accept(ctx, f.ID, s.clock.Now()); err != nil {
		return nil, err
	}
	s.actions.Inc(ctx, actionAccepted, "")
	return []ports.FriendshipNotice{{
		RecipientID: f.RequesterID, ActorISU: f.AddresseeISU, Event: wire.FriendshipEventRequestAccepted, OccurredAt: s.clock.Now(),
	}}, nil
}

// lockPair checks the pair and locks both users. An absent friendship cannot be row-locked, so every change of a
// pair, crossed first requests included, serializes on its users, locked in ascending ISU order. The answer maps
// each ISU to its user's id.
func (s *Service) lockPair(ctx context.Context, first, second int) (map[int]uuid.UUID, error) {
	if first <= 0 || second <= 0 || first == second {
		return nil, apierr.InvalidRequestDataf("Friendship requires two different positive ISUs")
	}
	isus := []int{first, second}
	slices.Sort(isus)
	ids := make(map[int]uuid.UUID, 2)
	for _, isu := range isus {
		id, ok, err := s.locker.LockByISU(ctx, isu)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, apierr.NotFoundf("User not found")
		}
		ids[isu] = id
	}
	return ids, nil
}
