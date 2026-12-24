package app

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/feature/users"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// wireUsers builds the users module (internal/feature/users) from the app's dependencies. It is the only place that
// binds this module's internal/ports providers to their consumers; only the users unit edits this file.
//
// Provides auth.UserIdentity (the bearer filter) and UserReader, UserLocker, Enrollment, Privacy,
// Profiles, Roles, UserAccounts, UserStatistics and UserAdmin (ports/users.go). Social and moderation are built after
// users, so their ports are looked up when first called (lateUsersSocial, lateUsersRestrictions).
func wireUsers(a *App) module.Module {
	social := lateUsersSocial{a}
	m := users.New(users.Deps{
		DB:           a.db,
		Clock:        a.clock,
		Log:          a.log,
		IDTokens:     a.verifier,
		Friends:      social,
		Friendships:  social,
		Notifier:     social,
		Restrictions: lateUsersRestrictions{a},
		Sessions:     provided[ports.ItmoSessionRecorder](a),
		RecentAuth:   a.cfg.Account.RecentAuth,
	})
	s := m.Service()
	provide[auth.UserIdentity](a, s)
	a.noticeWaits = append(a.noticeWaits, s.WaitNotices)
	provide[ports.UserReader](a, s)
	provide[ports.UserLocker](a, s)
	provide[ports.Enrollment](a, s)
	provide[ports.Privacy](a, s)
	provide[ports.Profiles](a, s)
	provide[ports.Roles](a, s)
	st := m.Statistics()
	provide[ports.UserAccounts](a, st)
	provide[ports.UserStatistics](a, st)
	provide[ports.UserAdmin](a, st)
	provide[ports.RecapUsers](a, st)
	// Every feature deletes its own rows of a deleted account; most of them are built after users. A module that is
	// off still deletes its rows: its tables and their foreign keys to users exist.
	afterBuild(a, func() {
		m.BindDeletion(users.AccountDeleters{
			Cases:        provided[ports.ModerationCases](a),
			Links:        provided[ports.LinksAccountDeletion](a),
			Reviews:      provided[ports.ReviewsAccountDeletion](a),
			Moderation:   provided[ports.ModerationAccountDeletion](a),
			Schedule:     provided[ports.ScheduleAccountDeletion](a),
			Social:       provided[ports.SocialAccountDeletion](a),
			Push:         provided[ports.PushAccountDeletion](a),
			SportQueue:   provided[ports.SportQueueAccountDeletion](a),
			SportCatalog: provided[ports.SportCatalogAccountDeletion](a),
			Connections:  provided[ports.ConnectionsAccountDeletion](a),
			Activity:     provided[ports.ActivityAccountDeletion](a),
			Services:     provided[ports.ServicesAccountDeletion](a),
		})
	})
	return m
}

// lateUsersSocial is ports.FriendReader, ports.FriendshipMutator and ports.FriendshipNotifier of the social module,
// looked up at the call.
type lateUsersSocial struct{ a *App }

func (l lateUsersSocial) reader() (ports.FriendReader, error) {
	if p := provided[ports.FriendReader](l.a); p != nil {
		return p, nil
	}
	return nil, errPortUnbound
}

func (l lateUsersSocial) mutator() (ports.FriendshipMutator, error) {
	if p := provided[ports.FriendshipMutator](l.a); p != nil {
		return p, nil
	}
	return nil, errPortUnbound
}

func (l lateUsersSocial) Friends(ctx context.Context, isu int) ([]int, error) {
	p, err := l.reader()
	if err != nil {
		return nil, err
	}
	return p.Friends(ctx, isu)
}

func (l lateUsersSocial) IncomingRequests(ctx context.Context, isu int) ([]int, error) {
	p, err := l.reader()
	if err != nil {
		return nil, err
	}
	return p.IncomingRequests(ctx, isu)
}

func (l lateUsersSocial) OutgoingRequests(ctx context.Context, isu int) ([]int, error) {
	p, err := l.reader()
	if err != nil {
		return nil, err
	}
	return p.OutgoingRequests(ctx, isu)
}

func (l lateUsersSocial) Relation(ctx context.Context, viewerISU, otherISU int) (ports.Relation, error) {
	p, err := l.reader()
	if err != nil {
		return ports.Relation{}, err
	}
	return p.Relation(ctx, viewerISU, otherISU)
}

func (l lateUsersSocial) AreFriends(ctx context.Context, isu1, isu2 int) (bool, error) {
	p, err := l.reader()
	if err != nil {
		return false, err
	}
	return p.AreFriends(ctx, isu1, isu2)
}

func (l lateUsersSocial) SendRequest(ctx context.Context, fromISU, toISU int) ([]ports.FriendshipNotice, error) {
	p, err := l.mutator()
	if err != nil {
		return nil, err
	}
	return p.SendRequest(ctx, fromISU, toISU)
}

func (l lateUsersSocial) AcceptRequest(ctx context.Context, viewerISU, otherISU int) ([]ports.FriendshipNotice, error) {
	p, err := l.mutator()
	if err != nil {
		return nil, err
	}
	return p.AcceptRequest(ctx, viewerISU, otherISU)
}

func (l lateUsersSocial) RejectRequest(ctx context.Context, viewerISU, otherISU int) ([]ports.FriendshipNotice, error) {
	p, err := l.mutator()
	if err != nil {
		return nil, err
	}
	return p.RejectRequest(ctx, viewerISU, otherISU)
}

func (l lateUsersSocial) CancelRequest(ctx context.Context, viewerISU, otherISU int) ([]ports.FriendshipNotice, error) {
	p, err := l.mutator()
	if err != nil {
		return nil, err
	}
	return p.CancelRequest(ctx, viewerISU, otherISU)
}

func (l lateUsersSocial) RemoveFriend(ctx context.Context, viewerISU, otherISU int) ([]ports.FriendshipNotice, error) {
	p, err := l.mutator()
	if err != nil {
		return nil, err
	}
	return p.RemoveFriend(ctx, viewerISU, otherISU)
}

func (l lateUsersSocial) Deliver(ctx context.Context, notice ports.FriendshipNotice) error {
	p := provided[ports.FriendshipNotifier](l.a)
	if p == nil {
		return errPortUnbound
	}
	return p.Deliver(ctx, notice)
}

// lateUsersRestrictions is ports.Restrictions of the moderation module, looked up at the call.
type lateUsersRestrictions struct{ a *App }

func (l lateUsersRestrictions) ActiveFor(ctx context.Context, userID uuid.UUID) ([]wire.UserRestriction, error) {
	p := provided[ports.Restrictions](l.a)
	if p == nil {
		return nil, errPortUnbound
	}
	return p.ActiveFor(ctx, userID)
}

func (l lateUsersRestrictions) Require(ctx context.Context, userID uuid.UUID, capability wire.RestrictionCapability) error {
	p := provided[ports.Restrictions](l.a)
	if p == nil {
		return errPortUnbound
	}
	return p.Require(ctx, userID, capability)
}
