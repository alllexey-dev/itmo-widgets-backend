package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: users (internal/feature/users). Besides these, users provides auth.UserIdentity (see auth.go) and the
// Roles port re-homed from admin/service/AdminAccess.kt.

// User is a user as other features read it: the Kotlin User entity with its settings and groups loaded (the
// entity graph of UserRepository.findAllByIsuIn). Consumers read ID, ISU and Name; the rest is there so the users
// provider can answer Privacy for a snapshot it handed out without reading it again. The email never leaves users.
type User struct {
	ID         uuid.UUID
	ISU        int
	Name       *string
	PictureURL *string
	FamilyName *string
	GivenName  *string
	Gender     *string
	// Birthday is `MM-DD`; never the year.
	Birthday  *string
	CreatedAt time.Time
	Groups    []wire.GroupData
	Privacy   wire.UserPrivacySettings
}

// UserReader loads users.
//
// Consumers: social (FriendService, FriendshipNotificationService), schedule (ScheduleService,
// LessonContextService, ScheduleController), sportqueue (SportAutoSignService, SportFreeSignService),
// sportcatalog (UserSportLessonService), push (DeviceService), connections (PairingService, ClientController),
// links (SubjectLinkService), moderation (ModerationService, ModerationReportService, RestrictionService), reviews
// (TeacherReviewService), reviewsisu (the flow readers re-homed from links/FlowReaders.kt). Every method joins the
// caller's tx (read).
type UserReader interface {
	// User is the user of id; 404 not_found when there is none. Mirrors UserService.findUserById.
	User(ctx context.Context, id uuid.UUID) (User, error)

	// UserByISU is the user of isu; 404 not_found when there is none. Mirrors UserService.findUserByIsu.
	UserByISU(ctx context.Context, isu int) (User, error)

	// FindByID is the user of id, nil when there is none. Mirrors UserRepository.findById.
	FindByID(ctx context.Context, id uuid.UUID) (*User, error)

	// FindByISU is the user of isu, nil when there is none. Mirrors UserRepository.findByIsu.
	FindByISU(ctx context.Context, isu int) (*User, error)

	// UsersByISUs are the existing users among isus, in no particular order, with settings and groups in a fixed
	// number of queries. Mirrors UserRepository.findAllByIsuIn.
	UsersByISUs(ctx context.Context, isus []int) ([]User, error)

	// ISUOf is the ISU of id without loading the user; 404 not_found when there is none. Mirrors UserService.isuOf.
	ISUOf(ctx context.Context, id uuid.UUID) (int, error)

	// FindISUByID is the ISU of id, false when there is none. Mirrors UserRepository.findIsuById.
	FindISUByID(ctx context.Context, id uuid.UUID) (int, bool, error)
}

// UserLocker takes the row lock of a user (`SELECT id FROM users ... FOR UPDATE`): every feature serializes the
// writes of one owner on it (queue entries, links, reviews, reports, pairings, friendships, lessons).
//
// Consumers: connections (PairingService), links (SubjectLinkService), moderation (ModerationReportService), reviews
// (TeacherReviewService), sportqueue (SportAutoSignService, SportFreeSignService, SportAutoSignTransferService,
// SportQueueTransitionService, SportSectionService), sportcatalog (UserSportLessonService), schedule
// (LessonService), social (FriendService). Every method requires the caller's tx: the lock lasts until it ends.
type UserLocker interface {
	// LockByID locks the user of id; false when there is none. Mirrors UserRepository.lockById.
	LockByID(ctx context.Context, id uuid.UUID) (bool, error)

	// LockByISU locks the user of isu and returns its id; false when there is none. Mirrors UserRepository.lockByIsu.
	LockByISU(ctx context.Context, isu int) (uuid.UUID, bool, error)
}

// Privacy applies the owner's sharing settings to a viewer. Friendship is read through social's FriendReader.
//
// Consumers: social (FriendshipNotificationService), schedule (ScheduleService, LessonContextService), sportcatalog
// (UserSportLessonService, the bookings reads of SportController), links (SubjectLinkViews), reviews
// (TeacherReviewViews). Every method joins the caller's tx (read). Mirrors UserPrivacyService.
type Privacy interface {
	// CanViewSchedule mirrors UserPrivacyService.canViewSchedule.
	CanViewSchedule(ctx context.Context, viewer, owner User) (bool, error)

	// CanViewScheduleOfFriend is CanViewSchedule for an owner the caller already knows is the viewer's friend.
	// Mirrors UserPrivacyService.canViewScheduleOfFriend.
	CanViewScheduleOfFriend(ctx context.Context, viewer, friend User) (bool, error)

	// CanViewSport mirrors UserPrivacyService.canViewSport.
	CanViewSport(ctx context.Context, viewer, owner User) (bool, error)

	// UserDataFor is owner as viewer may see it, capabilities computed for viewer. Mirrors
	// UserPrivacyService.userDataFor.
	UserDataFor(ctx context.Context, viewer, owner User) (wire.UserData, error)

	// UserDataForFriend is UserDataFor for an owner the caller already knows is the viewer's friend. Mirrors
	// UserPrivacyService.userDataForFriend.
	UserDataForFriend(ctx context.Context, viewer, friend User) (wire.UserData, error)
}

// ProfileAction is a friendship action of the `/api/friends/**` routes (Kotlin UserProfileService.Action).
type ProfileAction string

const (
	ProfileActionRequest ProfileAction = "REQUEST"
	ProfileActionAccept  ProfileAction = "ACCEPT"
	ProfileActionReject  ProfileAction = "REJECT"
	ProfileActionCancel  ProfileAction = "CANCEL"
	ProfileActionRemove  ProfileAction = "REMOVE"
)

// Profiles answers the friend routes with viewer-scoped profiles. In Kotlin the social FriendController calls the
// users UserProfileService, which calls back into social's FriendService; the Go port keeps that split.
//
// Consumer: social (FriendController). Mirrors UserProfileService.
type Profiles interface {
	// Act applies action between the viewer and isu and returns isu's profile, in one tx that joins the caller's
	// (pair locks are taken by social). The friendship pushes it causes are delivered after commit through
	// social's FriendshipNotifier on a goroutine of their own, so the caller does not wait for FCM; the Kotlin
	// executor queue goes away (README, multi-node requirement 8).
	// Mirrors UserProfileService.act.
	Act(ctx context.Context, viewerID uuid.UUID, isu int, action ProfileAction) (wire.UserProfile, error)

	// Friends mirrors UserProfileService.friends; joins the caller's tx (read).
	Friends(ctx context.Context, viewerID uuid.UUID) ([]wire.UserProfile, error)

	// Incoming mirrors UserProfileService.incoming; joins the caller's tx (read).
	Incoming(ctx context.Context, viewerID uuid.UUID) ([]wire.UserProfile, error)

	// Outgoing mirrors UserProfileService.outgoing; joins the caller's tx (read).
	Outgoing(ctx context.Context, viewerID uuid.UUID) ([]wire.UserProfile, error)
}

// Enrollment turns the services on for a user.
//
// Consumer: push (DeviceService.registerOrUpdateDevice: registering a device enrolls). Joins the caller's tx.
type Enrollment interface {
	// Enroll sets enrolled_at once (database time); consentVersion replaces the stored version, nil keeps it.
	// Mirrors UserService.enroll.
	Enroll(ctx context.Context, userID uuid.UUID, consentVersion *int) error
}

// Roles are the role checks, re-homed from admin/service/AdminAccess.kt; ADMIN includes every moderator permission.
//
// Consumers: moderation (ModeratorAccess, and the moderator part of AdminModerationService it takes over), admin
// (every admin service). Joins the caller's tx (read).
type Roles interface {
	// RolesOf is the user's roles. Mirrors AdminAccess.rolesOf.
	RolesOf(ctx context.Context, userID uuid.UUID) ([]wire.UserRole, error)

	// RequireModerator fails with 403 permission_denied "Moderator role required" unless the user is a moderator or
	// an admin. Mirrors AdminAccess.requireModerator.
	RequireModerator(ctx context.Context, userID uuid.UUID) error

	// RequireAdmin fails with 403 permission_denied "Admin role required" unless the user is an admin. Mirrors
	// AdminAccess.requireAdmin.
	RequireAdmin(ctx context.Context, userID uuid.UUID) error
}

// UserAccounts answers which ids are accounts, for the statistics of other features.
//
// Consumers: schedule (ScheduleUsage), activity (PeopleStatistics). Joins the caller's tx (read).
type UserAccounts interface {
	// AccountIDs are the ids of the accounts among isus. Mirrors UserStatistics.accountIds.
	AccountIDs(ctx context.Context, isus []int) (map[uuid.UUID]struct{}, error)

	// Registrations are the accounts created in [from, until) with their creation time. Mirrors
	// UserStatistics.registrations.
	Registrations(ctx context.Context, from, until time.Time) (map[uuid.UUID]time.Time, error)
}

// Admin and statistics (consumed by admin in wave 2).

// UserStats is the account figures now (Kotlin UserStats).
type UserStats struct {
	Accounts int64
	Privacy  PrivacyCounts
}

// PrivacyCounts is accounts per value of each privacy setting; every map has every SharingVisibility.
type PrivacyCounts struct {
	Schedule map[wire.SharingVisibility]int64
	Sport    map[wire.SharingVisibility]int64
	Friends  map[wire.SharingVisibility]int64
}

// UserGrowth is the accounts created before the period and per day of it (only days with one).
type UserGrowth struct {
	Before  int64
	Created []stats.DayCount
}

// AccountGroups is every account by faculty and by course of its current group (Kotlin AccountGroups).
type AccountGroups struct {
	Faculties []FacultyAccounts
	Courses   []CourseAccounts
}

// FacultyAccounts is one faculty row; nil names are the accounts without a stored group.
type FacultyAccounts struct {
	ShortName *string
	Name      *string
	Accounts  int64
	Selected  int64
}

// CourseAccounts is one course row; a nil course is the accounts without a stored group.
type CourseAccounts struct {
	Course   *int
	Accounts int64
	Selected int64
}

// UserStatistics is the users part of the admin statistics.
//
// Consumer: admin (AdminDashboardService, AdminAudienceStatsService, AdminFeatureStatsService). The caller holds a
// read-only tx. Mirrors UserStatistics.
type UserStatistics interface {
	Stats(ctx context.Context) (UserStats, error)
	Accounts(ctx context.Context) (int64, error)
	CreatedSince(ctx context.Context, since time.Time) (int64, error)
	Growth(ctx context.Context, period stats.Period) (UserGrowth, error)
	Groups(ctx context.Context, selected map[uuid.UUID]struct{}) (AccountGroups, error)
	// AccountsAmong are the accounts among ids (placeholders of deleted accounts are no accounts).
	AccountsAmong(ctx context.Context, ids map[uuid.UUID]struct{}) (map[uuid.UUID]struct{}, error)
}

// UserSummaryRow is a user of an admin list (Kotlin admin/persistence/AdminRows.kt).
type UserSummaryRow struct {
	ID         uuid.UUID
	ISU        int
	Name       *string
	PictureURL *string
	CreatedAt  time.Time
}

// GraphUserRow is a user as a node of the friends graph; ID only joins it to its groups.
type GraphUserRow struct {
	ID         uuid.UUID
	ISU        int
	Name       *string
	PictureURL *string
}

// UserGroupRow is one study group of a user.
type UserGroupRow struct {
	UserID           uuid.UUID
	Name             string
	Course           int
	FacultyShortName string
}

// UserRoleID is one role of one user (Kotlin UserRoleId).
type UserRoleID struct {
	UserID uuid.UUID
	Role   wire.UserRole
}

// UserSearch is the filter of the admin user list (Kotlin AdminUserSearchRepository.search). Pattern is a lowercase
// `%...%` LIKE pattern escaped with `!` that matches a part of the name or of a stored group name; ISUPrefix matches
// the ISU as text (empty matches nothing); a nil Pattern lists everybody. Role keeps holders of the role. Restricted
// keeps users among RestrictedIDs (true) or outside them (false); RestrictedIDs are the users with a restriction in
// force, which moderation answers (ModerationReads.RestrictedUserIDs).
type UserSearch struct {
	Pattern       *string
	ISUPrefix     string
	Role          *wire.UserRole
	Restricted    *bool
	RestrictedIDs []uuid.UUID
	Limit         int
	Offset        int64
}

// UserAdmin is what the admin pages read and change on users directly. Kotlin admin calls UserRepository and
// UserRoleRepository; the Go provider exposes the same queries.
//
// Consumers: admin (AdminUserSummaries, AdminUsersService, AdminFriendsService, AdminAuditPageService). Reads join
// the caller's tx; Grant and Revoke join it too (the caller audits in the same tx).
type UserAdmin interface {
	// Search is a page of the users that match, newest first (created_at DESC, id), and the number of all that match.
	Search(ctx context.Context, search UserSearch) ([]UserSummaryRow, int64, error)
	SummaryRows(ctx context.Context, ids []uuid.UUID) ([]UserSummaryRow, error)
	SummaryRowsByISU(ctx context.Context, isus []int) ([]UserSummaryRow, error)
	GroupRows(ctx context.Context, ids []uuid.UUID) ([]UserGroupRow, error)
	AllGroupRows(ctx context.Context) ([]UserGroupRow, error)
	GraphRows(ctx context.Context) ([]GraphUserRow, error)
	// IDByISU mirrors UserRepository.findIdByIsu; false when there is none.
	IDByISU(ctx context.Context, isu int) (uuid.UUID, bool, error)
	// RoleIDsOf mirrors UserRoleRepository.findRoleIdsOf.
	RoleIDsOf(ctx context.Context, userIDs []uuid.UUID) ([]UserRoleID, error)
	// Grant inserts the role unless held; returns the rows inserted. Mirrors UserRoleRepository.grant.
	Grant(ctx context.Context, userID uuid.UUID, role wire.UserRole, now time.Time) (int, error)
	// Revoke deletes the role; returns the rows deleted. Mirrors UserRoleRepository.revoke.
	Revoke(ctx context.Context, userID uuid.UUID, role wire.UserRole) (int, error)
}
