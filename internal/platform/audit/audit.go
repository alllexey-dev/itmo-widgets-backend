// Package audit writes the admin audit: the insert-only record of admin changes in the admin_audit table, a port of
// the Kotlin AdminAuditService.record. The admin feature reads the table; this package only writes it, so every
// feature that makes an admin change can record it without importing another feature.
//
// Rules:
//
//   - A record is written in the transaction of the change itself: Record fails with db.ErrNoTransaction when ctx
//     carries none (Spring Propagation.MANDATORY), and a rolled-back change leaves no record.
//   - The actor is a users row (foreign key); the action is one of the Action constants, stored by its name.
//   - The target is cut to 200 and the details to 1000 characters, the widths of their columns. A character is a
//     UTF-16 code unit, as in Kotlin String.take; a character outside the Basic Multilingual Plane is two units and
//     is never cut in half (Kotlin would keep a lone surrogate there, which PostgreSQL cannot store).
//   - Details are short plain text, never a payload, token or JSON; nil details are stored as NULL.
//   - The id is a random UUID and created_at is the clock's instant.
package audit

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
)

// Action is what an admin did (Kotlin AdminAuditAction). The value is the name stored in admin_audit.action and
// answered by the audit page.
type Action string

const (
	RoleGranted                    Action = "ROLE_GRANTED"
	RoleRevoked                    Action = "ROLE_REVOKED"
	ModerationSettingsChanged      Action = "MODERATION_SETTINGS_CHANGED"
	AppVersionChanged              Action = "APP_VERSION_CHANGED"
	SportSettingsChanged           Action = "SPORT_SETTINGS_CHANGED"
	ReviewsSyncStarted             Action = "REVIEWS_SYNC_STARTED"
	ServiceCredentialReplaced      Action = "SERVICE_CREDENTIAL_REPLACED"
	AISummariesRunStarted          Action = "AI_SUMMARIES_RUN_STARTED"
	AISummaryHidden                Action = "AI_SUMMARY_HIDDEN"
	AISummaryShown                 Action = "AI_SUMMARY_SHOWN"
	AISummaryRegenerationRequested Action = "AI_SUMMARY_REGENERATION_REQUESTED"
	AgentAccessGranted             Action = "AGENT_ACCESS_GRANTED"
	AgentAccessRevoked             Action = "AGENT_ACCESS_REVOKED"
	ConnectionClientChanged        Action = "CONNECTION_CLIENT_CHANGED"
)

// Actions lists every action, in the order of the Kotlin enum.
var Actions = []Action{
	RoleGranted, RoleRevoked, ModerationSettingsChanged, AppVersionChanged, SportSettingsChanged, ReviewsSyncStarted,
	ServiceCredentialReplaced, AISummariesRunStarted, AISummaryHidden, AISummaryShown, AISummaryRegenerationRequested,
	AgentAccessGranted, AgentAccessRevoked, ConnectionClientChanged,
}

// EnumValues lists the wire strings of the actions, for the codec and for a query parameter that names one.
func (Action) EnumValues() []string {
	values := make([]string, len(Actions))
	for i, action := range Actions {
		values[i] = string(action)
	}
	return values
}

// Valid reports whether a is one of the Actions.
func (a Action) Valid() bool {
	for _, action := range Actions {
		if a == action {
			return true
		}
	}
	return false
}

// The widths of admin_audit.target and admin_audit.details.
const (
	TargetLength  = 200
	DetailsLength = 1000
)

// Writer records admin changes.
type Writer struct {
	db    *db.DB
	clock clock.Clock
}

// New is a writer on d that stamps records with c.
func New(d *db.DB, c clock.Clock) *Writer { return &Writer{db: d, clock: c} }

// Record writes one audit row in the transaction of ctx. An action outside Actions is a programming error and is
// refused before anything is written (the Kotlin enum cannot hold one).
func (w *Writer) Record(ctx context.Context, actorID uuid.UUID, action Action, target string, details *string) error {
	if err := db.MustTx(ctx); err != nil {
		return err
	}
	if !action.Valid() {
		return fmt.Errorf("audit: unknown action %q", string(action))
	}
	var cut *string
	if details != nil {
		text := take(*details, DetailsLength)
		cut = &text
	}
	_, err := w.db.Q(ctx).Exec(ctx,
		`INSERT INTO admin_audit (id, actor_id, action, target, details, created_at) VALUES ($1, $2, $3, $4, $5, $6)`,
		uuid.New(), actorID, string(action), take(target, TargetLength), cut, w.clock.Now())
	if err != nil {
		return fmt.Errorf("audit: record %s: %w", action, err)
	}
	return nil
}

// take is Kotlin String.take(n) over UTF-16 code units, except that it never splits a surrogate pair: the result
// is the longest prefix of whole characters that is at most n units long. A byte that is not valid UTF-8 counts as
// one unit.
func take(s string, n int) string {
	units := 0
	for i, r := range s {
		width := 1
		if r > 0xFFFF {
			width = 2
		}
		if units+width > n {
			return s[:i]
		}
		units += width
	}
	return s
}
