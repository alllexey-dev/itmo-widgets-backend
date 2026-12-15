package wire

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"

// GroupData is a study group of a user.
type GroupData struct {
	Name             string `json:"name"`
	Course           int    `json:"course"`
	FacultyShortName string `json:"facultyShortName"`
}

// UserCapabilities is what the authenticated viewer may read; self access is true for every owner audience.
type UserCapabilities struct {
	CanViewSchedule bool `json:"canViewSchedule"`
	CanViewSport    bool `json:"canViewSport"`
	CanViewFriends  bool `json:"canViewFriends"`
}

// UserData is a public identity with access computed for the authenticated viewer, never the owner's privacy
// settings.
type UserData struct {
	ISU          int              `json:"isu"`
	Name         string           `json:"name"`
	PictureURL   *string          `json:"pictureUrl"`
	Groups       []GroupData      `json:"groups"`
	Capabilities UserCapabilities `json:"capabilities"`
	// Gender is `male` or `female` as ITMO.ID sends it; null until the owner uploads the id token.
	Gender *string `json:"gender"`
	// FamilyName and GivenName are the ITMO.ID claims; null until the owner uploads the id token.
	FamilyName *string `json:"familyName"`
	GivenName  *string `json:"givenName"`
	// Birthday is the day and month of birth as MM-DD: for the owner always, for an accepted friend when the owner
	// shares it. Null when hidden, not chosen yet or not uploaded; the cases are not told apart.
	Birthday *string `json:"birthday"`
}

// RelationshipState is relative to the authenticated viewer; BLOCKED is reserved.
type RelationshipState string

const (
	RelationshipStateNone     RelationshipState = "NONE"
	RelationshipStateOutgoing RelationshipState = "OUTGOING"
	RelationshipStateIncoming RelationshipState = "INCOMING"
	RelationshipStateFriends  RelationshipState = "FRIENDS"
	RelationshipStateBlocked  RelationshipState = "BLOCKED"
)

func (RelationshipState) EnumValues() []string {
	return []string{"NONE", "OUTGOING", "INCOMING", "FRIENDS", "BLOCKED"}
}

// UserProfile is a user with the viewer's relationship. RequestedAt is when the viewer's pending request with this
// user was sent; set only for OUTGOING and INCOMING.
type UserProfile struct {
	User         UserData              `json:"user"`
	Relationship RelationshipState     `json:"relationship"`
	RequestedAt  *jsonx.OffsetDateTime `json:"requestedAt"`
}

// UserLookupResponse lists registered users only, in first-occurrence request order; unknown ISUs are omitted.
type UserLookupResponse struct {
	Users []UserProfile `json:"users"`
}
