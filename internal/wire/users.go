package wire

import (
	"bytes"
	"encoding/json"
	"strconv"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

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

// UserLookupRequestMaxISUs is the most ISUs one lookup takes.
const UserLookupRequestMaxISUs = 50

// UserLookupRequest is the body of `POST /api/users/lookup`: at most 50 positive ISUs.
type UserLookupRequest struct {
	ISUs []int `json:"isus"`
}

func userLookupRequestInvalid() error {
	return apierr.InvalidRequestDataf("Lookup requires at most 50 positive ISUs")
}

// Validate is the rule of a request built in code; a request read from JSON has passed it already.
func (r UserLookupRequest) Validate() error {
	if len(r.ISUs) > UserLookupRequestMaxISUs {
		return userLookupRequestInvalid()
	}
	for _, isu := range r.ISUs {
		if isu <= 0 {
			return userLookupRequestInvalid()
		}
	}
	return nil
}

// UnmarshalJSON reads the body the way the Kotlin deserializer does: `isus` must be an array of at most 50 positive
// integers that fit 32 bits, written as integer literals (no "12", no 12.0). Anything else, a body that is not an
// object included, is 400 invalid_request_data and not the invalid_request of an unreadable body.
func (r *UserLookupRequest) UnmarshalJSON(b []byte) error {
	var members map[string]json.RawMessage
	if err := json.Unmarshal(b, &members); err != nil {
		return userLookupRequestInvalid()
	}
	node := bytes.TrimSpace(members["isus"])
	var items []json.RawMessage
	if len(node) == 0 || node[0] != '[' || json.Unmarshal(node, &items) != nil || len(items) > UserLookupRequestMaxISUs {
		return userLookupRequestInvalid()
	}
	isus := make([]int, len(items))
	for i, item := range items {
		item = bytes.TrimSpace(item)
		if len(item) == 0 || (item[0] != '-' && (item[0] < '0' || item[0] > '9')) || bytes.ContainsAny(item, ".eE") {
			return userLookupRequestInvalid()
		}
		n, err := strconv.ParseInt(string(item), 10, 32)
		if err != nil || n <= 0 {
			return userLookupRequestInvalid()
		}
		isus[i] = int(n)
	}
	r.ISUs = isus
	return nil
}

// SharingVisibility is the owner-selected audience. ALL still requires an authenticated API caller. Only the enum
// name string is read: a numeric 0 must never open an ALL audience.
type SharingVisibility string

const (
	SharingVisibilityAll     SharingVisibility = "ALL"
	SharingVisibilityFriends SharingVisibility = "FRIENDS"
	SharingVisibilityNobody  SharingVisibility = "NOBODY"
)

func (SharingVisibility) EnumValues() []string { return []string{"ALL", "FRIENDS", "NOBODY"} }

// UserPrivacySettings is the owner's own settings, as Backend answers. BirthdayVisibility is FRIENDS or NOBODY;
// null means the owner has not chosen yet, which hides the birthday.
type UserPrivacySettings struct {
	ScheduleVisibility SharingVisibility  `json:"scheduleVisibility"`
	SportVisibility    SharingVisibility  `json:"sportVisibility"`
	FriendsVisibility  SharingVisibility  `json:"friendsVisibility"`
	BirthdayVisibility *SharingVisibility `json:"birthdayVisibility"`
}

// UserPrivacyUpdate is the body of `PUT /api/users/me/privacy`. The first three values are required; absent values
// never widen access. BirthdayVisibility is optional: absent or null keeps the stored value, so an app that does not
// know the field never changes it. ALL is refused.
type UserPrivacyUpdate struct {
	ScheduleVisibility SharingVisibility  `json:"scheduleVisibility" jsonx:"required"`
	SportVisibility    SharingVisibility  `json:"sportVisibility" jsonx:"required"`
	FriendsVisibility  SharingVisibility  `json:"friendsVisibility" jsonx:"required"`
	BirthdayVisibility *SharingVisibility `json:"birthdayVisibility"`
}

// UserRole is a role name of `GET /api/users/me/roles`, which answers the caller's roles in this order.
type UserRole string

const (
	UserRoleModerator UserRole = "MODERATOR"
	UserRoleAdmin     UserRole = "ADMIN"
)

func (UserRole) EnumValues() []string { return []string{"MODERATOR", "ADMIN"} }

// IdTokenRequest is the body of `PUT /api/users/me/id-token`: the ITMO.ID id token of the caller.
type IdTokenRequest struct {
	IDToken string `json:"idToken" jsonx:"required"`
}

// ConsentRequest is the body of `PUT /api/users/me/consent`. Version is the version of the consent text the user
// accepted in the app.
type ConsentRequest struct {
	// A JVM Int: a number past it is an unreadable body (400), not a 500 of the integer column.
	Version int32 `json:"version"`
}
