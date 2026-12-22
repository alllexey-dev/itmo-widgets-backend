package moderation

import (
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The rules of the Kotlin model classes that are no rows: which actions resolve a case, what the author is told of
// a decision, the lengths of free text.

const (
	// maxText is the length of a note, a report comment and a restriction reason (varchar(500)).
	maxText = 500
	// noticeGrace: a notice is due this long after its decision's revert window, so a revert at its last instant
	// still wins.
	noticeGrace = time.Minute
	// day is how Kotlin counts a day of a restriction and of the daily report limit: 86400 seconds, not a calendar day.
	day = 24 * time.Hour
	// defaultRestrictionReason is the reason of a restriction whose decision has no note.
	defaultRestrictionReason = "Community rules violation"
)

// targetTypes are the target types in enum order: the order every lock over all of them is taken in.
var targetTypes = []wire.ModerationTargetType{
	wire.ModerationTargetTypeSubjectResource, wire.ModerationTargetTypeTeacherReview,
}

// resolvesCase: RESTRICT_USER and HIDE_ALL_BY_USER leave the case open for the next decision; every other action
// resolves it.
func resolvesCase(action wire.ModerationAction) bool {
	return action != wire.ModerationActionRestrictUser && action != wire.ModerationActionHideAllByUser
}

// followsResolution: a resolved case still takes what hides its target or shows it again, so a moderator can take down
// what was approved, and bring it back, without a new case.
func followsResolution(action wire.ModerationAction) bool {
	return action == wire.ModerationActionHide || action == wire.ModerationActionRestore
}

// revertible: exactly the actions that resolve a case can be reverted.
func revertible(action wire.ModerationAction) bool { return resolvesCase(action) }

// resolvingActions are the names of the resolving actions, the `IN` list of the queue outcome query.
func resolvingActions() []string {
	var out []string
	for _, a := range wire.ModerationAction("").EnumValues() {
		if resolvesCase(wire.ModerationAction(a)) {
			out = append(out, a)
		}
	}
	return out
}

// reviewReasons are the reasons a teacher review can be reported for.
var reviewReasons = []wire.ReportReason{
	wire.ReportReasonOffensive, wire.ReportReasonWrongTeacher, wire.ReportReasonSpam, wire.ReportReasonOther,
}

func isReviewReason(r wire.ReportReason) bool { return slices.Contains(reviewReasons, r) }

// outcomeOf is what the author is told of when action finds the target in prior (nil for a POLICY decision), or
// false when nothing changed for them: an APPROVE of an already approved revision (a report kept), a HIDE of a
// hidden or a RESTORE of a shown target, DISMISS and the decisions about the user rather than one target.
func outcomeOf(action wire.ModerationAction, prior *ports.TargetState) (wire.ModerationOutcome, bool) {
	switch action {
	case wire.ModerationActionApprove:
		return wire.ModerationOutcomeApproved, prior == nil || prior.RevisionStatus == ports.TargetRevisionPending
	case wire.ModerationActionReject:
		return wire.ModerationOutcomeRejected, true
	case wire.ModerationActionHide:
		return wire.ModerationOutcomeHidden, prior == nil || prior.HiddenAt == nil
	case wire.ModerationActionRestore:
		return wire.ModerationOutcomeRestored, prior == nil || prior.HiddenAt != nil
	default:
		return "", false
	}
}

// textLength is the length of user text as Kotlin's String.length counts it: UTF-16 code units, so a character
// outside the BMP counts twice, as it does for the varchar limits Kotlin checked against.
func textLength(s string) int {
	n := 0
	for _, r := range s {
		if r >= 0x10000 {
			n += 2
		} else {
			n++
		}
	}
	return n
}

// trimmedOrNil is text trimmed, nil when nothing is left.
func trimmedOrNil(text *string) *string {
	if text == nil {
		return nil
	}
	t := strings.TrimSpace(*text)
	if t == "" {
		return nil
	}
	return &t
}

func instant(t time.Time) jsonx.Instant { return jsonx.NewInstant(t) }

func instantPtr(t *time.Time) *jsonx.Instant { return jsonx.InstantPtr(t) }

// isNotFound reports whether err is a 404 answer: a target that is gone.
func isNotFound(err error) bool {
	var e *apierr.Error
	return errors.As(err, &e) && e.Code == apierr.NotFound
}

func hasRole(roles []wire.UserRole, role wire.UserRole) bool { return slices.Contains(roles, role) }
