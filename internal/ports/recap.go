package ports

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
)

// What the year recap (internal/feature/recap, docs/contracts/recap.md) reads of other features. Temporary: this file,
// the recap.go of each provider and the module go together.

// RecapUsers is provided by users. Every method joins the caller's tx (read).
type RecapUsers interface {
	// AccountNumber is which account in order of registration userID is, from 1.
	AccountNumber(ctx context.Context, userID uuid.UUID) (int64, error)
	// FacultyAccounts are the accounts whose current group is of the faculty of userID's, userID included; nil when
	// userID has no stored group.
	FacultyAccounts(ctx context.Context, userID uuid.UUID) (*int64, error)
	// Accounts are all accounts now.
	Accounts(ctx context.Context) (int64, error)
}

// SectionSignUps is the places one user got in a sport section through each queue.
type SectionSignUps struct {
	SectionName string
	AutoSign    int64
	FreeSign    int64
}

// RecapSport is provided by sportqueue. A place is an entry created in the period that ended SATISFIED. Every method
// joins the caller's tx (read).
type RecapSport interface {
	// SignUpsOf are userID's places by section, most first, then by name.
	SignUpsOf(ctx context.Context, userID uuid.UUID, period stats.Period) ([]SectionSignUps, error)
	// SignUps are everybody's places.
	SignUps(ctx context.Context, period stats.Period) (int64, error)
}

// FriendLessons is a friend and how many uploaded lessons they have in common with the viewer.
type FriendLessons struct {
	Friend  User
	Lessons int64
}

// RecapSchedule is provided by schedule. Joins the caller's tx (read).
type RecapSchedule interface {
	// CommonLessons are the viewer's accepted friends whose schedule audience admits the viewer and who have a lesson of
	// from..to in common with the viewer (the same pair on the same date), most first, then in friend order. Only what
	// both uploaded counts.
	CommonLessons(ctx context.Context, viewer User, from, to jsonx.LocalDate) ([]FriendLessons, error)
}
