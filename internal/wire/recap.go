package wire

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"

// The year recap of 2026 (docs/contracts/recap.md). Temporary: it goes with the feature.

// Recap is the answer of `GET /api/recap/2026`. Me and Totals are null while the recap is not shown to the caller.
type Recap struct {
	Visible bool         `json:"visible"`
	Me      *RecapMe     `json:"me"`
	Totals  *RecapTotals `json:"totals"`
}

// RecapMe is the caller's own year in ITMO.Widgets. Number is which account in order the caller's is, from 1.
// FacultyStudents are the accounts of the caller's faculty, the caller included; null without a stored group. Sport
// is ordered by the bookings, most first; Friends by the lessons in common, most first, only friends with one.
type RecapMe struct {
	Number          int64          `json:"number"`
	FacultyStudents *int64         `json:"facultyStudents"`
	Sport           []RecapSection `json:"sport"`
	Friends         []RecapFriend  `json:"friends"`
}

// RecapSection is the places the caller got in one sport section through the auto-sign and the free-place queue.
type RecapSection struct {
	SectionName string `json:"sectionName"`
	AutoSign    int64  `json:"autoSign"`
	FreeSign    int64  `json:"freeSign"`
}

// RecapFriend is an accepted friend whose schedule audience admits the caller. FamilyName and GivenName are null until
// the friend uploads the id token; Name is always there.
type RecapFriend struct {
	Name          string  `json:"name"`
	FamilyName    *string `json:"familyName"`
	GivenName     *string `json:"givenName"`
	CommonLessons int64   `json:"commonLessons"`
}

// RecapTotals is everybody: the accounts now and the places both queues got in the year.
type RecapTotals struct {
	Students     int64 `json:"students"`
	SportSignUps int64 `json:"sportSignUps"`
}

// RecapMode is who sees the recap.
type RecapMode string

const (
	RecapModeOff    RecapMode = "OFF"
	RecapModeAdmins RecapMode = "ADMINS"
	RecapModeAll    RecapMode = "ALL"
)

func (RecapMode) EnumValues() []string { return []string{"OFF", "ADMINS", "ALL"} }

// AdminRecapSettings is who sees the recap; UpdatedAt is null until an admin stored it, the mode is OFF then.
type AdminRecapSettings struct {
	Mode      RecapMode      `json:"mode"`
	UpdatedAt *jsonx.Instant `json:"updatedAt"`
}

// AdminRecapSettingsRequest is the body of `PUT /api/admin/system/recap`.
type AdminRecapSettingsRequest struct {
	Mode RecapMode `json:"mode" jsonx:"required"`
}
