package wire

import (
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

type AdminSportRun struct {
	ID              int64                     `json:"id"`
	Timestamp       jsonx.Instant             `json:"timestamp"`
	Outcome         SportUpdateOutcome        `json:"outcome"`
	DurationMillis  int64                     `json:"durationMillis"`
	ReceivedLessons int                       `json:"receivedLessons"`
	NewLessonsAdded int                       `json:"newLessonsAdded"`
	UpdatedLessons  int                       `json:"updatedLessons"`
	SkippedLessons  int                       `json:"skippedLessons"`
	ErrorCategory   *SportUpdateErrorCategory `json:"errorCategory"`
}

// AdminSportStatus is the catalog refresh health: the last 50 runs, seven-day totals and the live queue sizes.
// Outcomes7d has every outcome key and Errors7d every error category key, zero when absent.
type AdminSportStatus struct {
	Runs                    []AdminSportRun                    `json:"runs"`
	Outcomes7d              map[SportUpdateOutcome]int64       `json:"outcomes7d"`
	Errors7d                map[SportUpdateErrorCategory]int64 `json:"errors7d"`
	AverageDurationMillis7d *int64                             `json:"averageDurationMillis7d"`
	LastSuccessAt           *jsonx.Instant                     `json:"lastSuccessAt"`
	ActiveAutoSignEntries   int64                              `json:"activeAutoSignEntries"`
	ActiveFreeSignEntries   int64                              `json:"activeFreeSignEntries"`
}

// AdminSportSettings is the sport automation settings an admin edits. AutoSignLimit is every user's monthly
// auto-sign limit, 0..100; Overridden is true once stored in settings, before that it is the default 10.
type AdminSportSettings struct {
	AutoSignLimit int            `json:"autoSignLimit"`
	Overridden    bool           `json:"overridden"`
	UpdatedAt     *jsonx.Instant `json:"updatedAt"`
}

// AdminSportSettingsRequest is the body of `PUT /api/admin/system/sport/settings`; the service validates the value
// against 0..100. The field is 32 bits as Kotlin's Int: a value past it is an unreadable body, not one out of range.
type AdminSportSettingsRequest struct {
	AutoSignLimit int32 `json:"autoSignLimit"`
}

// AdminAppVersion is one platform's version metadata served by `/api/app/version-info`; Overridden is true once
// stored in settings.
type AdminAppVersion struct {
	Latest     string         `json:"latest"`
	Minimum    string         `json:"minimum"`
	Note       string         `json:"note"`
	Overridden bool           `json:"overridden"`
	UpdatedAt  *jsonx.Instant `json:"updatedAt"`
}

// AdminAppVersionRequest is the body of `PUT /api/admin/system/app-version`; an absent Note is empty.
type AdminAppVersionRequest struct {
	Latest  string `json:"latest" jsonx:"required"`
	Minimum string `json:"minimum" jsonx:"required"`
	Note    string `json:"note"`
}

// AdminClientVersions is the active devices by the app build they last reported, over the rolling last 7 and 30
// days.
type AdminClientVersions struct {
	Last7d  AdminClientVersionWindow `json:"last7d"`
	Last30d AdminClientVersionWindow `json:"last30d"`
}

// AdminClientVersionWindow: ActiveDevices registered or reported a build in the window; UnknownDevices of them never
// reported one (Android 2.2 and older send no `X-App-Version`). Builds count the others, most devices first.
type AdminClientVersionWindow struct {
	ActiveDevices  int64              `json:"activeDevices"`
	UnknownDevices int64              `json:"unknownDevices"`
	Builds         []AdminClientBuild `json:"builds"`
}

type AdminClientBuild struct {
	Platform     AppPlatform `json:"platform"`
	Distribution string      `json:"distribution"`
	Version      string      `json:"version"`
	Build        int         `json:"build"`
	Devices      int64       `json:"devices"`
}

// AdminClients is the clients of signed-in users as their `X-Client` headers name them (ITMO.Widgets ADR 0034): per
// kind over the rolling last 1, 7 and 30 days, and the nightly totals of the last 90 days.
type AdminClients struct {
	Kinds   []AdminClientKind `json:"kinds"`
	History []AdminClientDay  `json:"history"`
}

// AdminClientKind: Builds are official and custom (fork or self-built) builds apart, a custom one under its upstream
// version, most clients first. Platforms are OS versions of apps, agents and MCP servers, browsers of the web, over
// 30 days.
type AdminClientKind struct {
	Kind      client.ClientKind       `json:"kind"`
	Active1d  int64                   `json:"active1d"`
	Active7d  int64                   `json:"active7d"`
	Active30d int64                   `json:"active30d"`
	Builds    []AdminClientBuildGroup `json:"builds"`
	Platforms []AdminClientCount      `json:"platforms"`
}

type AdminClientBuildGroup struct {
	Custom    bool    `json:"custom"`
	Version   string  `json:"version"`
	Channel   *string `json:"channel"`
	Source    *string `json:"source"`
	Active7d  int64   `json:"active7d"`
	Active30d int64   `json:"active30d"`
}

// AdminClientCount: Name is null for clients that did not say.
type AdminClientCount struct {
	Name      *string `json:"name"`
	Active30d int64   `json:"active30d"`
}

// AdminClientDay is one nightly total: clients of a kind and version seen in the 1, 7 and 30 days before that night.
type AdminClientDay struct {
	Day       jsonx.LocalDate   `json:"day"`
	Kind      client.ClientKind `json:"kind"`
	Custom    bool              `json:"custom"`
	Version   string            `json:"version"`
	Active1d  int64             `json:"active1d"`
	Active7d  int64             `json:"active7d"`
	Active30d int64             `json:"active30d"`
}

// AdminServiceCredential is everything an admin sees about a service credential; the value itself never leaves
// Backend.
type AdminServiceCredential struct {
	Key           ServiceCredential       `json:"key"`
	Kind          ServiceCredentialKind   `json:"kind"`
	Replaceable   bool                    `json:"replaceable"`
	Present       bool                    `json:"present"`
	Status        ServiceCredentialStatus `json:"status"`
	ExpiresAt     *jsonx.Instant          `json:"expiresAt"`
	ExpiresSoon   bool                    `json:"expiresSoon"`
	LastUsedAt    *jsonx.Instant          `json:"lastUsedAt"`
	LastRenewedAt *jsonx.Instant          `json:"lastRenewedAt"`
	LastErrorAt   *jsonx.Instant          `json:"lastErrorAt"`
	// LastError is a short technical line such as `EXPIRED login` or `AUTH sport`.
	LastError     *string           `json:"lastError"`
	UpdatedAt     jsonx.Instant     `json:"updatedAt"`
	UpdatedSource *CredentialSource `json:"updatedSource"`
	UpdatedByISU  *int              `json:"updatedByIsu"`
	UpdatedByName *string           `json:"updatedByName"`
}

// ServiceCredentialRequest is the body of `PUT /api/admin/system/credentials/{key}`: the new value of the
// credential. It never prints its value, as the Kotlin class does not.
type ServiceCredentialRequest struct {
	Value string `json:"value" jsonx:"required"`
}

func (ServiceCredentialRequest) String() string { return "ServiceCredentialRequest(redacted)" }

func (r ServiceCredentialRequest) GoString() string { return r.String() }

// AdminSheetRules is `GET /api/admin/system/sheet-rules`: the sheet rules now. Statuses has every SheetRuleStatus;
// Attempts is the sum over the sheets; Errors holds at most 10 codes, the most frequent first. BudgetDay is today in
// Europe/Moscow and BudgetUsed the analyses spent on it. No sheet id, URL or rule.
type AdminSheetRules struct {
	Enabled        bool                      `json:"enabled"`
	Running        bool                      `json:"running"`
	RunningSince   *jsonx.Instant            `json:"runningSince"`
	Statuses       map[SheetRuleStatus]int64 `json:"statuses"`
	Attempts       int64                     `json:"attempts"`
	LastAnalyzedAt *jsonx.Instant            `json:"lastAnalyzedAt"`
	Errors         []AdminSheetRuleError     `json:"errors"`
	BudgetDay      jsonx.LocalDate           `json:"budgetDay"`
	BudgetUsed     int                       `json:"budgetUsed"`
	DailyBudget    int                       `json:"dailyBudget"`
}

// AdminSheetRuleError: Sheets failed with the last reason code Error, a short technical code such as `closed`.
type AdminSheetRuleError struct {
	Error  string `json:"error"`
	Sheets int64  `json:"sheets"`
}
