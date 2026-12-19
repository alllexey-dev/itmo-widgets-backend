package ports

import (
	"context"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
)

// Provider: reviewsisu (internal/feature/reviews/isu; part of U9 in features.md): the ISU client and session, the
// flow caches (`isu_flows`, `isu_flow_members`, `isu_flow_teachers`) and the ISU job (J18, J19). It also implements
// credentials' CredentialReplacedListener for ISU_KEYCLOAK_IDENTITY (see credentials.go).
//
// Re-homing: links/service/FlowReaders.kt (who may read FLOW links, with an in-memory queue of flows waiting for a
// member fetch) reads reviews' ISU flow tables and is drained by IsuVerificationService. It moves here behind
// IsuFlowMembers, so links no longer reads ISU tables and reviewsisu no longer calls links for it.

// IsuVerificationKick queues a run of the ISU job (reviews checks, FLOW-link checks, member fetches). It never
// blocks: a run already queued or going absorbs it.
//
// Consumers: links (SubjectLinkService after a FLOW submit), reviews (TeacherReviewService after a save). Call it
// after commit (db.AfterCommit); no tx. Mirrors the Kotlin fun interface ReviewVerificationKick.kick.
type IsuVerificationKick interface {
	Kick(ctx context.Context) error
}

// IsuFlowMembers tells whether ISU lists a user among the members of a flow, which is what lets the user read a FLOW
// link. The uploaded schedule never proves membership.
//
// Consumer: links (SubjectLinkViews). Joins the caller's tx (read). A member list older than its TTL, or a flow ISU
// has not been asked about, is queued for the ISU job at most once per 30 minutes; without a usable list the call
// waits up to 5 s for the queued fetch, inside the caller's tx as in Kotlin, and answers false after a failed or slow
// fetch. Mirrors links/service/FlowReaders.isMember.
type IsuFlowMembers interface {
	IsMember(ctx context.Context, userID uuid.UUID, flowID int64) (bool, error)
	// MatchMembers: no tx. Returns only fresh rosters that include the viewer, after one shared wait.
	MatchMembers(ctx context.Context, viewerID uuid.UUID, flowIDs []int64) (map[int64][]FlowMember, error)
}

// IsuFlowTeachers tells whether ISU lists a teacher on some cached flow.
//
// Consumer: reviews (TeacherReviewService.reviews: knownTeacher). Joins the caller's tx (read). Mirrors
// IsuPotokTeacherRepository.existsByIdTeacherIsu.
type IsuFlowTeachers interface {
	IsFlowTeacher(ctx context.Context, teacherISU int) (bool, error)
}

// FlowMember is local matching evidence. Never exposed on the wire or written to logs.
type FlowMember struct {
	ISU     int
	Name    string
	NameKey string
}

// FlowNameKey is a surname and first initial; the full name is needed to disambiguate collisions.
func FlowNameKey(name string) string {
	parts := strings.Fields(strings.ReplaceAll(strings.ToLower(name), "ё", "е"))
	if len(parts) < 2 {
		return ""
	}
	initial, _ := utf8.DecodeRuneInString(parts[1])
	if !unicode.IsLetter(initial) {
		return ""
	}
	return parts[0] + " " + string(initial)
}
