package wire

import (
	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// The types below belong to moderation.go (Kotlin feature `moderation`). They are here only because
// `GET /api/users/me/restrictions` (http/users/myRestrictions.json) answers them; the integrator keeps the
// moderation.go definitions and deletes this file.

// RestrictionCapability is what a moderation restriction takes away. Only the enum name string is read.
type RestrictionCapability string

const (
	RestrictionCapabilitySubmitResources RestrictionCapability = "SUBMIT_RESOURCES"
	RestrictionCapabilityVote            RestrictionCapability = "VOTE"
	RestrictionCapabilityReport          RestrictionCapability = "REPORT"
	RestrictionCapabilityWriteReviews    RestrictionCapability = "WRITE_REVIEWS"
	RestrictionCapabilityAll             RestrictionCapability = "ALL"
)

func (RestrictionCapability) EnumValues() []string {
	return []string{"SUBMIT_RESOURCES", "VOTE", "REPORT", "WRITE_REVIEWS", "ALL"}
}

// UserRestriction is a moderation restriction in force for a user.
type UserRestriction struct {
	ID         uuid.UUID             `json:"id"`
	Capability RestrictionCapability `json:"capability"`
	Reason     string                `json:"reason"`
	StartsAt   jsonx.Instant         `json:"startsAt"`
	ExpiresAt  *jsonx.Instant        `json:"expiresAt"`
}
