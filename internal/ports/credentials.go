package ports

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Provider: credentials (internal/feature/credentials). It owns `service_credentials` and the My ITMO client of the
// technical account (the Go replacement of my-itmo-api 2.5.1: ITMO.ID token refresh, the four sport GETs and the
// personality GET).

// MyItmoFailureReason is which Kotlin MyItmoResult.Failure subclass a failure is.
type MyItmoFailureReason string

const (
	// MyItmoFailureHTTPStatus: My ITMO answered outside 2xx; 401 and 403 reject the technical credential.
	MyItmoFailureHTTPStatus MyItmoFailureReason = "HTTP_STATUS"
	// MyItmoFailureInvalidEnvelope: a 2xx answer with a nonzero `error_code` or without `result`.
	MyItmoFailureInvalidEnvelope MyItmoFailureReason = "INVALID_ENVELOPE"
	// MyItmoFailureCredentialRefresh: the technical credential could not be refreshed.
	MyItmoFailureCredentialRefresh MyItmoFailureReason = "CREDENTIAL_REFRESH_FAILED"
	// MyItmoFailureTransport: no answer, the connection failed or timed out.
	MyItmoFailureTransport MyItmoFailureReason = "TRANSPORT_FAILED"
	// MyItmoFailureMalformedBody: the answer is not JSON of the expected shape (also a null list row).
	MyItmoFailureMalformedBody MyItmoFailureReason = "MALFORMED_BODY"
)

// MyItmoFailure is a failure the gateway attributes to My ITMO (Kotlin MyItmoResult.Failure). It carries no response
// body, message or token.
type MyItmoFailure struct {
	Reason MyItmoFailureReason
	// Kind is AUTH for HTTP 401/403 and a failed refresh, HTTP for other statuses and a bad envelope, NETWORK for
	// transport, MAPPING for a malformed body.
	Kind wire.MyItmoFailureKind
	// Temporary: the failure says nothing about the requested record, so the same call may succeed later.
	Temporary bool
	// Status is the HTTP status of MyItmoFailureHTTPStatus, 0 otherwise.
	Status int
	// Cause is only for the stack of an operator log.
	Cause error
}

// MyItmoResult is the outcome of one gateway call: Value when Failure is nil. Errors My ITMO cannot be blamed for (a
// failed credential write, a bug) are the method's error instead, as Kotlin throws them.
type MyItmoResult[T any] struct {
	Value   T
	Failure *MyItmoFailure
}

// MyItmoTimeSlot is a time slot as it arrives.
type MyItmoTimeSlot struct {
	ID        int64
	TimeStart *string
	TimeEnd   *string
}

// MyItmoCatalogEntry is an entry of a filter list: a building, a section, or a teacher whose ID is the ISU.
type MyItmoCatalogEntry struct {
	ID    int64
	Value *string
}

// MyItmoSportFilters are the filter lists; nil elements are rows the consumer counts and rejects.
type MyItmoSportFilters struct {
	Buildings []*MyItmoCatalogEntry
	Sections  []*MyItmoCatalogEntry
	Teachers  []*MyItmoCatalogEntry
}

// MyItmoSportSemester is the current sport semester as it arrives; a date My ITMO omits is nil.
type MyItmoSportSemester struct {
	ID    int64
	Start *time.Time
	End   *time.Time
}

// MyItmoSportLesson is a lesson as it arrives; every field My ITMO may omit is nil and validated by the consumer.
type MyItmoSportLesson struct {
	ID            int64
	Date          *time.Time
	DateEnd       *time.Time
	SectionID     *int64
	SectionName   *string
	SectionLevel  *int64
	LessonLevel   *int64
	TypeID        *int64
	BuildingID    *int64
	RoomID        *int64
	RoomName      *string
	Available     *int64
	TimeSlotID    *int64
	TimeSlotStart *string
	TimeSlotEnd   *string
	TeacherISU    *int64
	TeacherFio    *string
}

// MyItmoSportSignLimit is the places of one lesson.
type MyItmoSportSignLimit struct {
	Limit     int
	Available int
}

// MyItmoPersonality is the part of a directory entry Backend reads.
type MyItmoPersonality struct {
	ISU int64
	Fio *string
}

// MyItmo is the My ITMO calls Backend makes under the technical credential, in Backend types. On 401 the client
// refreshes the token once and retries once.
//
// Consumers: sportcatalog (SportUpdateService: the five sport calls), reviews (OfficialPersonNamesSource behind
// TeacherDisplayNames: Personality). No tx: network I/O. A token refresh holds a PostgreSQL advisory lock (on its own
// connection, outside any tx) around the one ITMO.ID call, so two processes never spend the same refresh token, and
// writes the rotation in its own short tx. A canceled ctx is an error, not a result, and is not counted. Mirrors
// credentials/service/MyItmoGateway.kt.
type MyItmo interface {
	SportTimeSlots(ctx context.Context) (MyItmoResult[[]*MyItmoTimeSlot], error)
	SportFilters(ctx context.Context) (MyItmoResult[MyItmoSportFilters], error)
	// SportSemester is the current sport semester.
	SportSemester(ctx context.Context) (MyItmoResult[MyItmoSportSemester], error)
	// SportSchedule is the lessons of every day from from to to, in My ITMO's order.
	SportSchedule(ctx context.Context, from, to jsonx.LocalDate) (MyItmoResult[[]*MyItmoSportLesson], error)
	// SportSignLimits are the free places by lesson id.
	SportSignLimits(ctx context.Context) (MyItmoResult[map[int64]MyItmoSportSignLimit], error)
	// Personality is the directory entry of isu, the name only, within a three-second deadline.
	Personality(ctx context.Context, isu int) (MyItmoResult[MyItmoPersonality], error)
	// Configured tells whether the technical credential has a refresh token stored (after seeding it from
	// MY_ITMO_REFRESH_TOKEN), so a call can be attempted at all. Without one every call fails with AUTH; a job asks
	// first and stays idle instead of logging that failure on every run. An admin may store a token at any time, so
	// the answer is read again on every call. Own tx (read).
	Configured(ctx context.Context) (bool, error)
}

// MyItmoAuthFailures records that My ITMO rejected the technical credential.
//
// Consumer: sportcatalog (SportUpdateService on an AUTH failure). Own tx. Mirrors MyItmoService.recordAuthFailure:
// MY_ITMO_REFRESH_TOKEN becomes FAILED with the summary `AUTH <where>`.
type MyItmoAuthFailures interface {
	RecordAuthFailure(ctx context.Context, where string) error
}

// ServiceCredentialState is everything known about a credential except its value. Kind, Replaceable and
// ExpiresSoonWithin are the fixed properties of the credential (Kotlin ServiceCredential enum): whether an admin may
// replace the value, and how long before ExpiresAt it counts as expiring soon (zero: never).
type ServiceCredentialState struct {
	Credential        wire.ServiceCredential
	Kind              wire.ServiceCredentialKind
	Replaceable       bool
	ExpiresSoonWithin time.Duration

	Present       bool
	Status        wire.ServiceCredentialStatus
	ExpiresAt     *time.Time
	LastUsedAt    *time.Time
	LastRenewedAt *time.Time
	LastErrorAt   *time.Time
	LastError     *string
	UpdatedAt     time.Time
	UpdatedBy     *uuid.UUID
	UpdatedSource *wire.CredentialSource
}

// CredentialStore is the only reader and writer of `service_credentials` for the features that use a credential of
// their own (the ISU cookie, the Gemini key). No value ever appears in a log or an error.
//
// Consumers: reviewsisu (IsuVerificationService: ISU_KEYCLOAK_IDENTITY), reviewssummary (TeacherSummaryService:
// GEMINI_API_KEY). Every method commits in its own tx, independently of the caller's (Kotlin REQUIRES_NEW on the
// whole ServiceCredentialStore). Mirrors ServiceCredentialStore.
type CredentialStore interface {
	// InitializeFromBootstrap writes a trimmed seed only into a row without a value; a stored value always wins.
	InitializeFromBootstrap(ctx context.Context, credential wire.ServiceCredential, seed *string) error

	// Value is the stored value, nil when there is none.
	Value(ctx context.Context, credential wire.ServiceCredential) (*string, error)

	State(ctx context.Context, credential wire.ServiceCredential) (ServiceCredentialState, error)

	// RecordRenewal: the issuing service accepted the credential and possibly rotated it.
	RecordRenewal(ctx context.Context, credential wire.ServiceCredential, rotatedValue *string,
		rotatedExpiresAt *time.Time) error

	RecordUse(ctx context.Context, credential wire.ServiceCredential) error

	// RecordFailure: summary is a short diagnostic such as `EXPIRED login`, never a value or a payload.
	RecordFailure(ctx context.Context, credential wire.ServiceCredential, status wire.ServiceCredentialStatus,
		summary string) error
}

// CredentialRotation uses a credential that the issuing service may rotate while it is used (the ISU cookie: a
// login can bring a new KEYCLOAK_IDENTITY), so two instances that overlap during a failover never log in with the
// same old value at once and never store a stale value over a newer one (docs/go-rewrite/multi-node.md). The guard is
// the one of the My ITMO refresh: a PostgreSQL session advisory lock keyed by the credential, on a connection of its
// own, around the whole rotation, and a compare-and-set write; no transaction is open across the upstream call.
// Implemented by credentials next to CredentialStore.
//
// Consumer: reviewsisu (IsuVerificationService.login). Own transactions, whatever ctx carries.
type CredentialRotation interface {
	// Rotate takes the rotation lock of credential (waiting for another holder, bounded) and reads the row. Without
	// a value it answers false and use is not called. Otherwise it calls use with the value and the state, with a
	// context that carries no transaction (use does network I/O while the lock is held; it is bounded by its own
	// timeouts). When use returns nil, a short transaction records the renewal exactly as RecordRenewal(credential,
	// rotated, rotatedExpiresAt) does, but only while the row still holds the value that was used: if it was
	// replaced meanwhile (an admin replacement does not take the lock), the stored value wins and nothing is written.
	// When use returns an error, nothing is written, the lock is released and the error is returned as it is (the
	// caller records the failure with RecordFailure). use must not write the row itself.
	Rotate(ctx context.Context, credential wire.ServiceCredential,
		use func(ctx context.Context, value string, state ServiceCredentialState) (rotated *string, rotatedExpiresAt *time.Time, err error),
	) (bool, error)
}

// CredentialReplacedListener hears that an admin replaced a credential's value. Credentials calls every bound
// listener after the replacement commits (Kotlin Spring event ServiceCredentialReplaced, handled by
// @TransactionalEventListener(AFTER_COMMIT)).
//
// This interface is credentials' SPI: credentials consumes it, reviewsisu implements it (IsuVerificationService: a
// new ISU cookie drops the session, reschedules every pending review and flow-link check and kicks the ISU job).
// Called with no tx; the listener opens its own.
type CredentialReplacedListener interface {
	CredentialReplaced(ctx context.Context, credential wire.ServiceCredential) error
}

// Admin and statistics (consumed by admin in wave 2).

// MyItmoOperationStats is one gateway operation as counted, with every MyItmoFailureKind a key of Failures.
type MyItmoOperationStats struct {
	Operation string
	Calls     int64
	Failures  map[wire.MyItmoFailureKind]int64
}

// MyItmoStats is the technical My ITMO calls of a period (Kotlin MyItmoStats).
type MyItmoStats struct {
	Calls      []stats.DayCount
	Failures   []stats.DayCount
	Operations []MyItmoOperationStats
}

// CredentialsAdmin is the admin side of the service credentials.
//
// Consumer: admin (AdminSystemService, AdminServerStatsService, AdminAiSummariesService).
type CredentialsAdmin interface {
	// States is every credential, in ServiceCredential order. Own tx (read).
	States(ctx context.Context) ([]ServiceCredentialState, error)

	// State is one credential. Own tx (read).
	State(ctx context.Context, credential wire.ServiceCredential) (ServiceCredentialState, error)

	// Replace stores value (MY_ITMO_REFRESH_TOKEN replaces the three My ITMO rows) under row locks and writes the
	// audit row SERVICE_CREDENTIAL_REPLACED in the same own tx; then calls every CredentialReplacedListener. The
	// caller validates and authorizes. Mirrors ServiceCredentialStore.replace.
	Replace(ctx context.Context, credential wire.ServiceCredential, value string, adminID uuid.UUID) error

	// MyItmoStats mirrors MyItmoStatistics.stats; the caller holds a read-only tx.
	MyItmoStats(ctx context.Context, period stats.Period) (MyItmoStats, error)
}
