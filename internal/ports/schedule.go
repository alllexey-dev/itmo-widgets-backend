package ports

import (
	"context"

	"github.com/google/uuid"
)

// Provider: schedule (internal/feature/schedule).

// SubjectFlow is a schedule flow of a subject the user uploaded (Kotlin schedule/service/FlowMembership.kt). Depth
// is the number of dot-separated parts of the trailing flow number in GroupName (1 without one).
type SubjectFlow struct {
	FlowID    int64
	GroupName string
	TypeID    int
	Depth     int
}

// FlowMembership is which schedule flows of a subject in a period a user belongs to, by the schedule the user
// uploaded. The client can forge it, so it picks audiences and candidates only; reading a FLOW link also needs ISU
// (reviewsisu IsuFlowMembers).
//
// Consumer: links (FlowOptions, SubjectLinkService, SubjectLinkViews). Joins the caller's tx (read). Mirrors the
// Kotlin interface FlowMembership (ScheduleFlowMembership).
type FlowMembership interface {
	FlowsOf(ctx context.Context, userID uuid.UUID, subjectID int64, periodKey string) ([]SubjectFlow, error)
	IsMember(ctx context.Context, userID uuid.UUID, subjectID int64, periodKey string, flowID int64) (bool, error)
}

// TeacherLessons answers what the uploaded schedules say about a teacher. Only academic pairs (flow type 2) count:
// a room booking lists the person who booked it as its teacher. Kotlin reviews read schedule's LessonRepository
// and UserSubjectFlowRepository directly (re-homed here, features.md section 1).
//
// Consumer: reviews (TeacherReviewService.reviews and hints; ReviewVerificationStore.candidates). Joins the caller's
// tx (read; the verification store calls it in its own read-only tx).
type TeacherLessons interface {
	// TeacherKnown reports that some uploaded schedule has an academic pair of the teacher. Mirrors
	// LessonRepository.existsTeacher.
	TeacherKnown(ctx context.Context, teacherISU int64) (bool, error)

	// TeacherSubjects are the teacher's subject names, most recently taught first, at most limit. Mirrors
	// LessonRepository.findTeacherSubjects.
	TeacherSubjects(ctx context.Context, teacherISU int64, limit int) ([]string, error)

	// TeacherFlows are the flows of userISU's loaded lessons with the teacher, most recent first. Mirrors
	// LessonRepository.findTeacherFlows.
	TeacherFlows(ctx context.Context, userISU int, teacherISU int64) ([]int64, error)

	// RecentFlowIDs are the user's schedule flows, most recently seen first, at most limit. Mirrors
	// UserSubjectFlowRepository.findRecentFlowIds.
	RecentFlowIDs(ctx context.Context, userID uuid.UUID, limit int) ([]int64, error)
}
