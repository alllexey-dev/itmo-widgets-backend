package wire

import "github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"

// The statistics page: `/api/admin/stats/**`. Every answer repeats its period; daily series have one row per
// Europe/Moscow day of it, oldest first. Counts only: no user is named.

// AdminSportStats is `GET /api/admin/stats/sport`. Sections holds at most 50, by entries descending; Slots only
// slots with an entry.
type AdminSportStats struct {
	From          jsonx.LocalDate             `json:"from"`
	To            jsonx.LocalDate             `json:"to"`
	Days          []AdminSportStatsDay        `json:"days"`
	AutoSign      AdminSportEntryStats        `json:"autoSign"`
	FreeSign      AdminSportEntryStats        `json:"freeSign"`
	Subscriptions AdminSportSubscriptionStats `json:"subscriptions"`
	Sections      []AdminSportSectionStats    `json:"sections"`
	Slots         []AdminSportSlotStats       `json:"slots"`
}

// AdminSportStatsDay is the entries created on Date by kind, and SignUps, entries of both kinds satisfied on it
// whenever created.
type AdminSportStatsDay struct {
	Date     jsonx.LocalDate      `json:"date"`
	AutoSign AdminSportDayEntries `json:"autoSign"`
	FreeSign AdminSportDayEntries `json:"freeSign"`
	SignUps  int64                `json:"signUps"`
}

type AdminSportDayEntries struct {
	Created   int64 `json:"created"`
	Satisfied int64 `json:"satisfied"`
}

// AdminSportEntryStats: Outcomes has every SportEntryOutcome; the times are over Timed satisfied entries, null when
// it is 0.
type AdminSportEntryStats struct {
	Created       int64                       `json:"created"`
	Outcomes      map[SportEntryOutcome]int64 `json:"outcomes"`
	Timed         int64                       `json:"timed"`
	MedianSeconds *int64                      `json:"medianSeconds"`
	P90Seconds    *int64                      `json:"p90Seconds"`
}

// AdminSportSubscriptionStats: Active and Stopped are every subscription now; Created and Occurrences belong to the
// period.
type AdminSportSubscriptionStats struct {
	Active      int64                                 `json:"active"`
	Stopped     map[SportSectionStopReason]int64      `json:"stopped"`
	Created     int64                                 `json:"created"`
	Occurrences map[SportSectionOccurrenceState]int64 `json:"occurrences"`
}

type AdminSportSectionStats struct {
	SectionName       string `json:"sectionName"`
	AutoSignEntries   int64  `json:"autoSignEntries"`
	FreeSignEntries   int64  `json:"freeSignEntries"`
	Satisfied         int64  `json:"satisfied"`
	MedianWaitSeconds *int64 `json:"medianWaitSeconds"`
}

// AdminSportSlotStats: Weekday 1 (Monday) to 7 (Sunday) and TimeStart `HH:mm` of the targeted lesson in
// Europe/Moscow.
type AdminSportSlotStats struct {
	Weekday   int    `json:"weekday"`
	TimeStart string `json:"timeStart"`
	Entries   int64  `json:"entries"`
	Satisfied int64  `json:"satisfied"`
}

// AdminModerationStats is `GET /api/admin/stats/moderation`. OwnReviews is every own teacher review now; the lists
// belong to the period.
type AdminModerationStats struct {
	From       jsonx.LocalDate           `json:"from"`
	To         jsonx.LocalDate           `json:"to"`
	Days       []AdminModerationStatsDay `json:"days"`
	OwnReviews int64                     `json:"ownReviews"`
	Cases      []AdminCaseStats          `json:"cases"`
	Decisions  []AdminDecisionStats      `json:"decisions"`
	Reports    []AdminReportStats        `json:"reports"`
}

// AdminModerationStatsDay is the reviews and votes created on Date (the votes that still stand), cases opened,
// resolved and withdrawn on it, Backlog the cases open at its end, and Reports created on it.
type AdminModerationStatsDay struct {
	Date                jsonx.LocalDate `json:"date"`
	NewReviews          int64           `json:"newReviews"`
	ReviewVotes         int64           `json:"reviewVotes"`
	ExternalReviewVotes int64           `json:"externalReviewVotes"`
	LinkVotes           int64           `json:"linkVotes"`
	CasesOpened         int64           `json:"casesOpened"`
	CasesResolved       int64           `json:"casesResolved"`
	CasesWithdrawn      int64           `json:"casesWithdrawn"`
	Backlog             int64           `json:"backlog"`
	Reports             int64           `json:"reports"`
}

// AdminCaseStats is the cases opened in the period; the decision times are over the Resolved ones, null without one.
type AdminCaseStats struct {
	TargetType              ModerationTargetType `json:"targetType"`
	Reason                  ModerationCaseReason `json:"reason"`
	Opened                  int64                `json:"opened"`
	Resolved                int64                `json:"resolved"`
	Withdrawn               int64                `json:"withdrawn"`
	MedianSecondsToDecision *int64               `json:"medianSecondsToDecision"`
	MaxSecondsToDecision    *int64               `json:"maxSecondsToDecision"`
}

// AdminDecisionStats is the decisions made in the period; Actor is a moderator, or the policy and the ISU check.
type AdminDecisionStats struct {
	TargetType ModerationTargetType `json:"targetType"`
	Action     ModerationAction     `json:"action"`
	Actor      ModerationActor      `json:"actor"`
	Count      int64                `json:"count"`
}

// AdminReportStats is the reports created in the period and how many of them are dismissed now.
type AdminReportStats struct {
	TargetType ModerationTargetType `json:"targetType"`
	Reason     ReportReason         `json:"reason"`
	Total      int64                `json:"total"`
	Dismissed  int64                `json:"dismissed"`
}

// AdminFeatureStats is `GET /api/admin/stats/features`. Users is every account now and UsersWithFriends the accounts
// with an accepted friendship now; SocialUsers the distinct people behind the Features rows of their own actions
// (every row but `SCHEDULE`). Pairing has one row per client.
type AdminFeatureStats struct {
	From             jsonx.LocalDate        `json:"from"`
	To               jsonx.LocalDate        `json:"to"`
	Users            int64                  `json:"users"`
	UsersWithFriends int64                  `json:"usersWithFriends"`
	SocialUsers      int64                  `json:"socialUsers"`
	Features         []AdminFeatureUsage    `json:"features"`
	Days             []AdminFeatureStatsDay `json:"days"`
	Privacy          AdminPrivacyStats      `json:"privacy"`
	Pairing          []AdminPairingFunnel   `json:"pairing"`
}

// AdminFeatureUsage is one feature over the period: Events it counts (null for `SCHEDULE`) and the distinct Users
// behind them.
type AdminFeatureUsage struct {
	Feature string `json:"feature"`
	Events  *int64 `json:"events"`
	Users   int64  `json:"users"`
}

// AdminFeatureStatsDay is the friend requests sent and accepted on Date, and connections created and revoked on it
// per client.
type AdminFeatureStatsDay struct {
	Date               jsonx.LocalDate      `json:"date"`
	FriendRequests     int64                `json:"friendRequests"`
	FriendAccepts      int64                `json:"friendAccepts"`
	ConnectionsCreated map[ClientType]int64 `json:"connectionsCreated"`
	ConnectionsRevoked map[ClientType]int64 `json:"connectionsRevoked"`
}

// AdminPrivacyStats is the accounts per value of each privacy setting now; every map has every SharingVisibility.
type AdminPrivacyStats struct {
	Schedule map[SharingVisibility]int64 `json:"schedule"`
	Sport    map[SharingVisibility]int64 `json:"sport"`
	Friends  map[SharingVisibility]int64 `json:"friends"`
}

// AdminPairingFunnel is the `CONNECT` pairings of one client over the period, step by step, from the pairing
// counters.
type AdminPairingFunnel struct {
	Client   ClientType `json:"client"`
	Created  int64      `json:"created"`
	Opened   int64      `json:"opened"`
	Approved int64      `json:"approved"`
	Claimed  int64      `json:"claimed"`
	Expired  int64      `json:"expired"`
}

// AdminAudienceStats is `GET /api/admin/stats/audience`. UsersBefore and Days are the growth of the accounts;
// ActivePeople, Faculties and Courses are the state now; PeopleHistory the nightly rows of the last 90 days;
// Retention and RetentionClassic one row per registration week starting in the period, the latest 26.
type AdminAudienceStats struct {
	From             jsonx.LocalDate        `json:"from"`
	To               jsonx.LocalDate        `json:"to"`
	UsersBefore      int64                  `json:"usersBefore"`
	Days             []AdminAudienceDay     `json:"days"`
	ActivePeople     AdminActivePeople      `json:"activePeople"`
	PeopleHistory    []AdminPeopleDay       `json:"peopleHistory"`
	Retention        []AdminRetentionCohort `json:"retention"`
	RetentionClassic []AdminClassicCohort   `json:"retentionClassic"`
	Faculties        []AdminFacultyCount    `json:"faculties"`
	Courses          []AdminCourseCount     `json:"courses"`
}

// AdminAudienceDay is the accounts created on Date.
type AdminAudienceDay struct {
	Date     jsonx.LocalDate `json:"date"`
	NewUsers int64           `json:"newUsers"`
}

// AdminActivePeople is the distinct people whose last activity is in the rolling 1, 7 and 30 days.
type AdminActivePeople struct {
	Active1d  int64 `json:"active1d"`
	Active7d  int64 `json:"active7d"`
	Active30d int64 `json:"active30d"`
}

// AdminPeopleDay is the nightly count of Day: the people active in the 1, 7 and 30 days up to the end of it.
type AdminPeopleDay struct {
	Day       jsonx.LocalDate `json:"day"`
	Active1d  int64           `json:"active1d"`
	Active7d  int64           `json:"active7d"`
	Active30d int64           `json:"active30d"`
}

// AdminRetentionCohort: `retained[n-1]` is the accounts of the week with a last activity at least `n` weeks after
// their registration.
type AdminRetentionCohort struct {
	WeekStart jsonx.LocalDate `json:"weekStart"`
	Size      int64           `json:"size"`
	Retained  []int64         `json:"retained"`
}

// AdminClassicCohort: `active[n]` is the accounts of the week that made a request in its `n`-th calendar week; null
// before the collection.
type AdminClassicCohort struct {
	WeekStart jsonx.LocalDate `json:"weekStart"`
	Size      int64           `json:"size"`
	Active    []*int64        `json:"active"`
}

// AdminFacultyCount is the accounts of a faculty by their current group, and those active in 30 days; nulls for
// accounts without a group.
type AdminFacultyCount struct {
	FacultyShortName *string `json:"facultyShortName"`
	FacultyName      *string `json:"facultyName"`
	Users            int64   `json:"users"`
	Active30d        int64   `json:"active30d"`
}

// AdminCourseCount is the accounts of a course by their current group, and those active in 30 days; null for
// accounts without a group.
type AdminCourseCount struct {
	Course    *int  `json:"course"`
	Users     int64 `json:"users"`
	Active30d int64 `json:"active30d"`
}

// AdminServerStats is `GET /api/admin/stats/server`. CollectedSince is the first day with any counter, null before
// one; the days before it are zeros and nulls. Routes, MyItmo and Push cover the whole period, most used first.
type AdminServerStats struct {
	From           jsonx.LocalDate      `json:"from"`
	To             jsonx.LocalDate      `json:"to"`
	CollectedSince *jsonx.LocalDate     `json:"collectedSince"`
	Days           []AdminServerDay     `json:"days"`
	Routes         []AdminRouteStats    `json:"routes"`
	MyItmo         []AdminUpstreamStats `json:"myItmo"`
	Push           []AdminPushStats     `json:"push"`
}

// AdminServerDay is the answers, My ITMO calls and pushes of Date; the times are null on a day without a timed
// answer.
type AdminServerDay struct {
	Date           jsonx.LocalDate `json:"date"`
	Requests       int64           `json:"requests"`
	Errors5xx      int64           `json:"errors5xx"`
	P50Millis      *int            `json:"p50Millis"`
	P95Millis      *int            `json:"p95Millis"`
	MyItmoCalls    int64           `json:"myItmoCalls"`
	MyItmoFailures int64           `json:"myItmoFailures"`
	PushSent       int64           `json:"pushSent"`
	PushFailed     int64           `json:"pushFailed"`
	PushTokenGone  int64           `json:"pushTokenGone"`
}

// AdminRouteStats is one route group over the period; the times are null when none of its answers was timed.
type AdminRouteStats struct {
	Group     string `json:"group"`
	Requests  int64  `json:"requests"`
	Errors4xx int64  `json:"errors4xx"`
	Errors5xx int64  `json:"errors5xx"`
	P50Millis *int   `json:"p50Millis"`
	P95Millis *int   `json:"p95Millis"`
}

// AdminUpstreamStats is one My ITMO gateway operation over the period; Failures has every MyItmoFailureKind.
type AdminUpstreamStats struct {
	Operation string                      `json:"operation"`
	Calls     int64                       `json:"calls"`
	Failures  map[MyItmoFailureKind]int64 `json:"failures"`
}

// AdminPushStats is one FCM `type` over the period: per device sent, failed and token gone, and the users without a
// device.
type AdminPushStats struct {
	Type      string `json:"type"`
	Sent      int64  `json:"sent"`
	Failed    int64  `json:"failed"`
	TokenGone int64  `json:"tokenGone"`
	NoDevice  int64  `json:"noDevice"`
}
