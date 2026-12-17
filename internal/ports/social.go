package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: social (internal/feature/social).

// Relation is the viewer's state with another user and, while a request between them is pending, when it was sent
// (Kotlin FriendService.Relation).
type Relation struct {
	State       wire.RelationshipState
	RequestedAt *time.Time
}

// FriendshipNotice is a push a friendship change owes its recipient (Kotlin FriendshipNotificationIntent).
type FriendshipNotice struct {
	RecipientID uuid.UUID
	ActorISU    int
	Event       wire.FriendshipEvent
	// OccurredAt keeps the offset of the Kotlin OffsetDateTime (the dedup key uses its epoch second).
	OccurredAt time.Time
}

// FriendReader reads friendships by ISU.
//
// Consumers: users (UserPrivacyService.areFriends, UserProfileService), schedule (LessonContextService),
// sportcatalog (UserSportLessonService friends' bookings). Every method joins the caller's tx (read). Mirrors
// FriendService.
type FriendReader interface {
	// Friends are the ISUs of isu's accepted friends. Mirrors FriendService.getFriends.
	Friends(ctx context.Context, isu int) ([]int, error)

	// IncomingRequests mirrors FriendService.getIncomingRequests.
	IncomingRequests(ctx context.Context, isu int) ([]int, error)

	// OutgoingRequests mirrors FriendService.getOutgoingRequests.
	OutgoingRequests(ctx context.Context, isu int) ([]int, error)

	// Relation mirrors FriendService.relation; NONE for the viewer itself.
	Relation(ctx context.Context, viewerISU, otherISU int) (Relation, error)

	// AreFriends mirrors FriendService.areFriends.
	AreFriends(ctx context.Context, isu1, isu2 int) (bool, error)
}

// FriendshipMutator changes friendships. Each method locks both users (by ISU, in a fixed order) and returns the
// notices to deliver once the change commits; a repeated request notifies nobody.
//
// Consumer: users (UserProfileService.act). Every method joins the caller's tx (read-write). Mirrors FriendService.
type FriendshipMutator interface {
	SendRequest(ctx context.Context, fromISU, toISU int) ([]FriendshipNotice, error)
	AcceptRequest(ctx context.Context, viewerISU, otherISU int) ([]FriendshipNotice, error)
	RejectRequest(ctx context.Context, viewerISU, otherISU int) ([]FriendshipNotice, error)
	CancelRequest(ctx context.Context, viewerISU, otherISU int) ([]FriendshipNotice, error)
	RemoveFriend(ctx context.Context, viewerISU, otherISU int) ([]FriendshipNotice, error)
}

// FriendshipNotifier delivers one friendship notice: the push to the recipient's devices and, when the recipient has
// a live agent with friends:read, an agent event deduplicated by `friend:<event>:<actorIsu>:<epoch>`. It rereads the
// current state first and drops a notice that no longer holds.
//
// Consumer: users (UserProfileService.act, after commit). No tx: FCM and agent-event delivery (Kotlin
// FriendshipNotificationService.deliver, NOT_SUPPORTED). Errors are the caller's to log; the change stands.
type FriendshipNotifier interface {
	Deliver(ctx context.Context, notice FriendshipNotice) error
}

// Admin and statistics (consumed by admin in wave 2).

// FriendshipStatus is a friendships row status (Kotlin FriendshipEntity.Status).
type FriendshipStatus string

const (
	FriendshipStatusPending  FriendshipStatus = "PENDING"
	FriendshipStatusAccepted FriendshipStatus = "ACCEPTED"
)

// SocialStats is the friendship figures of one period (Kotlin SocialStats).
type SocialStats struct {
	UsersWithFriends int64
	Days             []FriendshipStatsDay
}

// FriendshipStatsDay is one Europe/Moscow day: requests sent and friendships accepted that still stand.
type FriendshipStatsDay struct {
	Day      jsonx.LocalDate
	Requests int64
	Accepts  int64
}

// GraphLinkRow is a friendship as an edge of the admin friends graph (Kotlin AdminRows.kt GraphLinkRow).
type GraphLinkRow struct {
	RequesterISU int
	AddresseeISU int
	Status       FriendshipStatus
}

// SocialAdmin is what admin reads on friendships.
//
// Consumer: admin (AdminFeatureStatsService, AdminDashboardService, AdminUsersService, AdminFriendsService). The
// caller holds a read-only tx. Mirrors SocialStatistics.stats and FriendshipRepository.
type SocialAdmin interface {
	Stats(ctx context.Context, period stats.Period) (SocialStats, error)
	CountByStatus(ctx context.Context, status FriendshipStatus) (int64, error)
	CountFriendsOf(ctx context.Context, userID uuid.UUID) (int64, error)
	GraphRows(ctx context.Context) ([]GraphLinkRow, error)
}

// SocialAccountDeletion is social's part of deleting an account (docs/ops/account-deletion.md).
//
// Consumer: users (account deletion, Kotlin AccountDeletionService). Requires the caller's tx.
type SocialAccountDeletion interface {
	// DeleteAccount deletes the account's friendships and requests in both directions, without any push.
	DeleteAccount(ctx context.Context, userID uuid.UUID) error
}
