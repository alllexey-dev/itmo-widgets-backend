// Package apierr is the error model of the API: the response envelope, the error codes and the errors services
// return (docs/go-rewrite/platform.md, "Envelope and error model"). The code strings are part of the contract
// (docs/contracts/compatibility.md#error-codes): never rename one, and treat a new one as a contract change.
package apierr

import (
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	"github.com/jackc/pgx/v5/pgconn"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// Code is an error.code value.
type Code string

const (
	InvalidRequest       Code = "invalid_request"         // 400: the body, a path or query parameter could not be read
	InvalidRequestData   Code = "invalid_request_data"    // 400: the request was read, but a value breaks a documented rule
	ValidationError      Code = "validation_error"        // 400: unreachable today, kept for the contract
	Unauthorized         Code = "unauthorized"            // 401: missing or invalid credentials
	ReauthRequired       Code = "reauth_required"         // 401: a web connection approved too long ago for admin routes
	InvalidClient        Code = "invalid_client"          // 401: a confidential client failed to prove itself
	PermissionDenied     Code = "permission_denied"       // 403: the target's owner or a role does not allow the caller
	AccessDenied         Code = "access_denied"           // 403: the security chain denied the call
	Restricted           Code = "restricted"              // 403: a moderation restriction blocks the action
	CSRF                 Code = "csrf"                    // 403: a cookie request without X-Web-Request: 1
	ClientSession        Code = "client_session"          // 403: an ITMO.ID token of a connected client's own session
	NotEnrolled          Code = "not_enrolled"            // 403: the user has not turned the services on yet
	RecentSignInRequired Code = "recent_sign_in_required" // 403: the action needs a more recent sign-in
	NotFound             Code = "not_found"               // 404
	BusinessRule         Code = "business_rule_violation" // 409: the request conflicts with a business rule
	Conflict             Code = "conflict"                // 409: the resource already exists
	UpdateRequired       Code = "update_required"         // 409: a pairing needs a newer app
	IdentityUnavailable  Code = "identity_unavailable"    // 409: no key to sign an identity token with
	RateLimited          Code = "rate_limited"            // 429
	InternalServerError  Code = "internal_server_error"   // 500: details stay in the server log
)

// Codes lists every code, in the order of the Kotlin enum.
var Codes = []Code{
	InvalidRequest, InvalidRequestData, ValidationError, Unauthorized, ReauthRequired, InvalidClient, PermissionDenied,
	AccessDenied, Restricted, CSRF, ClientSession, NotEnrolled, RecentSignInRequired, NotFound, BusinessRule, Conflict,
	UpdateRequired, IdentityUnavailable, RateLimited, InternalServerError,
}

// Response is the envelope of every JSON response. Data is null on an error and Error is null on a success; a route
// without a result answers Data = struct{}{}, which is written as {}.
type Response[T any] struct {
	Success bool     `json:"success"`
	Data    T        `json:"data"`
	Error   *Details `json:"error"`
}

// Details is the error part of the envelope.
type Details struct {
	Message string `json:"message"`
	Code    Code   `json:"code"`
}

// Error is an answer other than success: the status, the code and the message a caller sees. Nothing else of it
// reaches the response body.
type Error struct {
	Status  int
	Code    Code
	Message string
	// Capability and ExpiresAt describe a restriction (RestrictedException); they are for callers that catch the
	// error and are never written to the body.
	Capability string
	ExpiresAt  *time.Time
}

func (e *Error) Error() string { return fmt.Sprintf("%d %s: %s", e.Status, e.Code, e.Message) }

// New builds an error with any status, code and message.
func New(status int, code Code, message string) *Error {
	return &Error{Status: status, Code: code, Message: message}
}

// The errors services return, one per Kotlin ServiceException. The message is part of the module's behavior.

func NotFoundf(format string, a ...any) *Error {
	return New(http.StatusNotFound, NotFound, fmt.Sprintf(format, a...))
}

func PermissionDeniedf(format string, a ...any) *Error {
	return New(http.StatusForbidden, PermissionDenied, fmt.Sprintf(format, a...))
}

func BusinessRulef(format string, a ...any) *Error {
	return New(http.StatusConflict, BusinessRule, fmt.Sprintf(format, a...))
}

func InvalidRequestDataf(format string, a ...any) *Error {
	return New(http.StatusBadRequest, InvalidRequestData, fmt.Sprintf(format, a...))
}

func TooManyRequestsf(format string, a ...any) *Error {
	return New(http.StatusTooManyRequests, RateLimited, fmt.Sprintf(format, a...))
}

func RecentSignInRequiredf(format string, a ...any) *Error {
	return New(http.StatusForbidden, RecentSignInRequired, fmt.Sprintf(format, a...))
}

func UpdateRequiredf(format string, a ...any) *Error {
	return New(http.StatusConflict, UpdateRequired, fmt.Sprintf(format, a...))
}

// InvalidClientf never says which check failed.
func InvalidClientf(format string, a ...any) *Error {
	return New(http.StatusUnauthorized, InvalidClient, fmt.Sprintf(format, a...))
}

func IdentityUnavailablef(format string, a ...any) *Error {
	return New(http.StatusConflict, IdentityUnavailable, fmt.Sprintf(format, a...))
}

// RestrictedBy is a moderation restriction of capability (a wire.RestrictionCapability name) until expiresAt.
func RestrictedBy(capability string, expiresAt *time.Time, message string) *Error {
	return &Error{Status: http.StatusForbidden, Code: Restricted, Message: message, Capability: capability, ExpiresAt: expiresAt}
}

// The fixed answers of the framework layer (GlobalExceptionHandler and the security chain).

// InvalidBody: an unreadable or missing body, bad JSON, a wrong type, an unknown enum, a missing non-null field.
func InvalidBody() *Error { return New(http.StatusBadRequest, InvalidRequest, "Invalid request body") }

// InvalidParameter: a path or query parameter of the wrong type.
func InvalidParameter() *Error {
	return New(http.StatusBadRequest, InvalidRequest, "Invalid request parameter")
}

// AuthenticationFailed: an authentication error raised inside a handler.
func AuthenticationFailed() *Error {
	return New(http.StatusUnauthorized, Unauthorized, "Authentication failed")
}

// Denied: an access denial raised inside a handler or by the connection route policy.
func Denied() *Error { return New(http.StatusForbidden, AccessDenied, "Access denied") }

// AlreadyExists: a unique violation on one of the expected constraints.
func AlreadyExists() *Error { return New(http.StatusConflict, Conflict, "Resource already exists") }

// Internal: anything unexpected. Details stay in the log.
func Internal() *Error {
	return New(http.StatusInternalServerError, InternalServerError, "An internal server error occurred")
}

// Unhandled is a request the router or the framework layer refused with a 4xx status: an unknown route, a wrong
// method, an unsupported content type, a missing required parameter.
func Unhandled(status int) *Error {
	code := InvalidRequest
	if status == http.StatusNotFound {
		code = NotFound
	}
	return New(status, code, "Request could not be handled")
}

// From maps any error to the answer it gets: an *Error as it is, an unreadable body to [InvalidBody], an expected
// unique violation to [AlreadyExists] and everything else to [Internal].
func From(err error) *Error {
	var e *Error
	if errors.As(err, &e) {
		return e
	}
	var je *jsonx.Error
	if errors.As(err, &je) {
		return InvalidBody()
	}
	if IsExpectedUniqueConflict(err) {
		return AlreadyExists()
	}
	return Internal()
}

// IsInternal reports whether err answers 500 and so deserves an error log line.
func IsInternal(err error) bool { return From(err).Status >= 500 }

// Unique constraints a request may hit in normal use; any other violation is a bug and answers 500.
var expectedUniqueConstraints = map[string]bool{
	"uq_auto_sign_not_cancelled": true, "uq_free_sign_not_cancelled": true,
	"uq_devices_fcm_token": true, "uq_friendships_pair": true, "uq_users_isu": true,
	"uq_subject_link_revisions_pending": true, "uq_subject_link_revisions_number": true,
	"uq_moderation_reports_reporter": true, "uq_moderation_cases_open": true,
}

// IsExpectedUniqueConflict reports a unique violation (SQLSTATE 23505) on an expected constraint.
func IsExpectedUniqueConflict(err error) bool {
	var pg *pgconn.PgError
	return errors.As(err, &pg) && pg.Code == "23505" && expectedUniqueConstraints[pg.ConstraintName]
}

var sqlStatePattern = regexp.MustCompile(`^[A-Z0-9]{5}$`)

// Describe is the only text form of an error that is safe outside the process: its Go type, the SQLSTATE and the
// constraint name when it is an expected one. Messages, SQL and provider payloads never appear. It is not a
// substitute for a log: a caller that logs Describe also attaches the error itself for the operator.
func Describe(err error) string {
	if err == nil {
		return "nil"
	}
	out := fmt.Sprintf("%T", err)
	var pg *pgconn.PgError
	if errors.As(err, &pg) {
		if sqlStatePattern.MatchString(pg.Code) {
			out += " sqlState=" + pg.Code
		}
		if expectedUniqueConstraints[pg.ConstraintName] {
			out += " constraint=" + pg.ConstraintName
		}
	}
	return out
}

// Body is the encoded error envelope.
func Body(message string, code Code) []byte {
	b, err := jsonx.Marshal(Response[*struct{}]{Error: &Details{Message: message, Code: code}})
	if err != nil {
		panic(err) // the envelope always encodes
	}
	return b
}

// Content types: handlers answer application/json; errors written by the middleware chain (authentication, the body
// limit, the 401 entry point) carry the charset, as Spring Security's writers do.
const (
	ContentTypeJSON       = "application/json"
	ContentTypeFilterJSON = "application/json;charset=UTF-8"
)

// Write answers e from a handler.
func Write(w http.ResponseWriter, e *Error) { write(w, e, ContentTypeJSON) }

// WriteFilter answers e from the middleware chain.
func WriteFilter(w http.ResponseWriter, e *Error) { write(w, e, ContentTypeFilterJSON) }

func write(w http.ResponseWriter, e *Error, contentType string) {
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(e.Status)
	_, _ = w.Write(Body(e.Message, e.Code))
}
