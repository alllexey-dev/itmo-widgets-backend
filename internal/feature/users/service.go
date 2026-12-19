package users

import (
	"cmp"
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sync"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/audit"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Service is the users feature behind its ports: the security port auth.UserIdentity, UserReader, UserLocker,
// Enrollment, Privacy, Profiles and Roles; and the account deletion.
type Service struct {
	db       *db.DB
	store    *store
	clock    clock.Clock
	log      *slog.Logger
	idTokens IDTokens

	friends      ports.FriendReader
	friendships  ports.FriendshipMutator
	notifier     ports.FriendshipNotifier
	restrictions ports.Restrictions
	sessions     ports.ItmoSessionRecorder
	deleters     AccountDeleters
	audit        *audit.Writer

	// notices counts the friendship pushes in flight (deliver).
	notices sync.WaitGroup
}

func userNotFoundByID(id uuid.UUID) error { return apierr.NotFoundf("User not found with ID: %s", id) }

func userNotFoundByISU(isu int) error { return apierr.NotFoundf("User not found with isu: %d", isu) }

// Identity (auth.UserIdentity) and enrollment.

// EnrolledIDByISU is the user of isu once it turned the services on: a single read that never creates a user.
func (s *Service) EnrolledIDByISU(ctx context.Context, isu int) (uuid.UUID, bool, error) {
	return s.store.enrolledIDByISU(ctx, isu)
}

// ResolveIDByISU is the user of isu on the enrollment routes: one read for a registered user, and on a miss the
// idempotent registration in its own transaction. It also completes a user whose settings row is missing.
func (s *Service) ResolveIDByISU(ctx context.Context, isu int) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.db.InNewTx(ctx, func(ctx context.Context) error {
		var err error
		id, err = s.resolve(ctx, isu)
		return err
	})
	return id, err
}

func (s *Service) resolve(ctx context.Context, isu int) (uuid.UUID, error) {
	id, ok, err := s.store.registeredIDByISU(ctx, isu)
	if err != nil || ok {
		return id, err
	}
	inserted, err := s.store.insertIgnore(ctx, uuid.New(), isu, s.clock.Now())
	if err != nil {
		return uuid.Nil, err
	}
	// A competing registration may own this ISU: take the id that won before creating the settings.
	id, ok, err = s.store.idByISU(ctx, isu)
	if err != nil {
		return uuid.Nil, err
	}
	if !ok {
		return uuid.Nil, fmt.Errorf("users: the registration of an ISU did not resolve an identity")
	}
	// Only the transaction that created the account sets the initial birthday audience. Repairing
	// a pre-existing account with missing settings must not make its birthday visible.
	if _, err := s.store.insertSettingsIgnore(ctx, id, inserted == 1); err != nil {
		return uuid.Nil, err
	}
	return id, nil
}

// Enroll turns the services on once; consentVersion replaces the stored version, nil keeps it.
func (s *Service) Enroll(ctx context.Context, userID uuid.UUID, consentVersion *int) error {
	return s.store.enroll(ctx, userID, consentVersion, s.clock.Now())
}

// UserReader.

func (s *Service) User(ctx context.Context, id uuid.UUID) (ports.User, error) {
	u, err := s.store.byID(ctx, id)
	if err != nil {
		return ports.User{}, err
	}
	if u == nil {
		return ports.User{}, userNotFoundByID(id)
	}
	return *u, nil
}

func (s *Service) UserByISU(ctx context.Context, isu int) (ports.User, error) {
	u, err := s.store.byISU(ctx, isu)
	if err != nil {
		return ports.User{}, err
	}
	if u == nil {
		return ports.User{}, userNotFoundByISU(isu)
	}
	return *u, nil
}

func (s *Service) FindByID(ctx context.Context, id uuid.UUID) (*ports.User, error) {
	return s.store.byID(ctx, id)
}

func (s *Service) FindByISU(ctx context.Context, isu int) (*ports.User, error) {
	return s.store.byISU(ctx, isu)
}

func (s *Service) UsersByISUs(ctx context.Context, isus []int) ([]ports.User, error) {
	return s.store.byISUs(ctx, isus)
}

func (s *Service) ISUOf(ctx context.Context, id uuid.UUID) (int, error) {
	isu, ok, err := s.store.isuOf(ctx, id)
	if err != nil {
		return 0, err
	}
	if !ok {
		return 0, userNotFoundByID(id)
	}
	return isu, nil
}

func (s *Service) FindISUByID(ctx context.Context, id uuid.UUID) (int, bool, error) {
	return s.store.isuOf(ctx, id)
}

// UserLocker.

func (s *Service) LockByID(ctx context.Context, id uuid.UUID) (bool, error) {
	if err := db.MustTx(ctx); err != nil {
		return false, err
	}
	return s.store.lockByID(ctx, id)
}

func (s *Service) LockByISU(ctx context.Context, isu int) (uuid.UUID, bool, error) {
	if err := db.MustTx(ctx); err != nil {
		return uuid.Nil, false, err
	}
	return s.store.lockByISU(ctx, isu)
}

// Roles (re-homed from admin's AdminAccess): ADMIN includes every moderator permission.

var roleOrder = wire.UserRole("").EnumValues()

// RolesOf is the user's roles, each once, in the order of the Kotlin enum (MODERATOR, ADMIN).
func (s *Service) RolesOf(ctx context.Context, userID uuid.UUID) ([]wire.UserRole, error) {
	roles, err := s.store.rolesOf(ctx, userID)
	if err != nil {
		return nil, err
	}
	slices.SortFunc(roles, func(a, b wire.UserRole) int {
		return cmp.Compare(slices.Index(roleOrder, string(a)), slices.Index(roleOrder, string(b)))
	})
	return slices.Compact(roles), nil
}

func (s *Service) RequireModerator(ctx context.Context, userID uuid.UUID) error {
	moderator, err := s.store.hasRole(ctx, userID, wire.UserRoleModerator)
	if err != nil || moderator {
		return err
	}
	admin, err := s.store.hasRole(ctx, userID, wire.UserRoleAdmin)
	if err != nil || admin {
		return err
	}
	return apierr.PermissionDeniedf("Moderator role required")
}

func (s *Service) RequireAdmin(ctx context.Context, userID uuid.UUID) error {
	admin, err := s.store.hasRole(ctx, userID, wire.UserRoleAdmin)
	if err != nil || admin {
		return err
	}
	return apierr.PermissionDeniedf("Admin role required")
}

// Own settings.

// PrivacySettings are the caller's own audiences.
func (s *Service) PrivacySettings(ctx context.Context, userID uuid.UUID) (wire.UserPrivacySettings, error) {
	u, err := s.User(ctx, userID)
	if err != nil {
		return wire.UserPrivacySettings{}, err
	}
	return u.Privacy, nil
}

// UpdatePrivacy stores the three audiences and, when given, the birthday audience, which is never ALL.
func (s *Service) UpdatePrivacy(ctx context.Context, userID uuid.UUID, update wire.UserPrivacyUpdate) (wire.UserPrivacySettings, error) {
	var out wire.UserPrivacySettings
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		// The caller's user is looked up first: an unknown caller is 404 before the body's rules.
		if _, err := s.User(ctx, userID); err != nil {
			return err
		}
		if update.BirthdayVisibility != nil && *update.BirthdayVisibility == wire.SharingVisibilityAll {
			return apierr.InvalidRequestDataf("birthdayVisibility is FRIENDS or NOBODY")
		}
		if err := s.store.updatePrivacy(ctx, userID, update); err != nil {
			return err
		}
		u, err := s.User(ctx, userID)
		out = u.Privacy
		return err
	})
	return out, err
}

// MyData is the caller's own UserData: every capability true, the birthday whatever its audience.
func (s *Service) MyData(ctx context.Context, userID uuid.UUID) (wire.UserData, error) {
	u, err := s.User(ctx, userID)
	if err != nil {
		return wire.UserData{}, err
	}
	return s.UserDataFor(ctx, u, u)
}

// Restrictions are the caller's moderation restrictions in force.
func (s *Service) Restrictions(ctx context.Context, userID uuid.UUID) ([]wire.UserRestriction, error) {
	return s.restrictions.ActiveFor(ctx, userID)
}
