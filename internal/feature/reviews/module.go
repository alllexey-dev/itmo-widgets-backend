// Package reviews is the reviews module. It ports the own-reviews part of the Kotlin feature/reviews: reviews,
// revisions, votes, flows, the reads of and votes on Reviews copies, the moderation target of TEACHER_REVIEW, teacher
// display names, the verification queue the ISU job works through, the review rows the AI summaries read and
// TeacherReviewController.
//
// The integrations (ISU verification, the Reviews sync, the AI summaries) are the sub-packages isu, sync and summary:
// separate modules reached only through internal/ports. This module has no jobs.
package reviews

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Name is the module name and the switch name.
const Name = "reviews"

// Deps are what the module is built from. Kick, FlowTeachers, Copies, Summaries and MyItmo may be nil when their
// module is off: a save then queues no check, a teacher is known by the other sources only, there are no copies and
// no summaries, and official names are unavailable.
type Deps struct {
	DB    *db.DB
	Clock clock.Clock
	Log   *slog.Logger

	Users        ports.UserReader
	Locker       ports.UserLocker
	Privacy      ports.Privacy
	Cases        ports.ModerationCases
	Reports      ports.Reports
	Restrictions ports.Restrictions
	Policies     ports.ModerationPolicies
	Copies       ports.ExternalReviews
	Summaries    ports.TeacherSummaries
	Lessons      ports.TeacherLessons
	Coaches      ports.SportCoaches
	FlowTeachers ports.IsuFlowTeachers
	Kick         ports.IsuVerificationKick
	MyItmo       ports.MyItmo
}

// Module is the reviews feature.
type Module struct {
	svc *service
	// api is what the routes call: the service, replaced by a fake in the handler tests, which, like the Kotlin
	// controller tests, answer samples the service itself would never build.
	api   reviewService
	names teacherNames
}

// New builds the module.
func New(deps Deps) *Module {
	if deps.Log == nil {
		deps.Log = slog.Default()
	}
	s := &service{db: deps.DB, clock: deps.Clock, log: deps.Log, store: store{db: deps.DB}, deps: deps}
	return &Module{
		svc:   s,
		api:   s,
		names: teacherNames{copies: deps.Copies, official: newOfficialNames(myItmoNames(deps.MyItmo), deps.Clock)},
	}
}

// Name is the switch name: FEATURE_REVIEWS_ENABLED.
func (m *Module) Name() string { return Name }

// Jobs are none: the jobs of the reviews feature belong to its integration modules.
func (m *Module) Jobs() []sched.Job { return nil }

// Target is the moderation target of TEACHER_REVIEW: a target id is a revision id.
func (m *Module) Target() ports.ModerationTarget { return target{m.svc} }

// Names are teacher names as staff see them.
func (m *Module) Names() ports.TeacherNames { return m.names }

// VerificationQueue is the queue of ISU checks the ISU verification job works through.
func (m *Module) VerificationQueue() ports.ReviewVerificationQueue { return queue{m.svc} }

// SummaryCandidates are the own reviews the AI summaries read.
func (m *Module) SummaryCandidates() ports.SummaryCandidates { return candidates{m.svc} }

// Admin is what admin reads of own reviews.
func (m *Module) Admin() ports.ReviewsAdmin { return admin{m.svc} }

// UsageSources are the REVIEWS and REVIEW_VOTES rows of the feature-use statistics.
func (m *Module) UsageSources() []stats.UsageSource {
	return []stats.UsageSource{reviewUsage{s: m.svc}, voteUsage{s: m.svc}}
}

// Routes registers the routes of TeacherReviewController; each requires a signed-in user before anything else is
// read, so an anonymous call is 401 whatever its parameters.
func (m *Module) Routes(r *httpx.Router) {
	r.Handle("GET /api/teachers/summary-levels", m.summaryLevels)
	r.Handle("GET /api/teachers/{isu}/reviews", m.reviews)
	r.Handle("GET /api/teachers/{isu}/reviews/hints", m.hints)
	r.Handle("PUT /api/teachers/{isu}/reviews/mine", m.save)
	r.Handle("DELETE /api/teachers/{isu}/reviews/mine", m.delete)
	r.Handle("PUT /api/reviews/{id}/vote", m.vote)
	r.Handle("POST /api/reviews/{id}/report", m.report)
}

// queryInts reads a required list of Int query values as Spring binds List<Int>: one value is split at commas, each
// part trimmed; several values are read one by one. Absent is 400 "Request could not be handled", a part that is no
// Int 400 "Invalid request parameter"; an empty value is the empty list.
func queryInts(r *http.Request, name string) ([]int, error) {
	values, ok := r.URL.Query()[name]
	if !ok || len(values) == 0 {
		return nil, apierr.Unhandled(http.StatusBadRequest)
	}
	if len(values) == 1 {
		if values[0] == "" {
			return []int{}, nil
		}
		values = strings.Split(values[0], ",")
		for i, v := range values {
			values[i] = strings.TrimSpace(v)
		}
	}
	out := make([]int, len(values))
	for i, v := range values {
		n, err := strconv.ParseInt(v, 10, 32)
		if err != nil {
			return nil, apierr.InvalidParameter()
		}
		out[i] = int(n)
	}
	return out, nil
}

func (m *Module) summaryLevels(w http.ResponseWriter, r *http.Request) error {
	if _, err := auth.Require(r.Context()); err != nil {
		return err
	}
	isus, err := queryInts(r, "isu")
	if err != nil {
		return err
	}
	levels, err := m.api.summaryLevels(r.Context(), isus)
	if err != nil {
		return err
	}
	return httpx.OK(w, levels)
}

func (m *Module) reviews(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	return answer(w)(m.api.reviews(r.Context(), p.UserID, isu))
}

func (m *Module) hints(w http.ResponseWriter, r *http.Request) error {
	if _, err := auth.Require(r.Context()); err != nil {
		return err
	}
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	hints, err := m.api.hints(r.Context(), isu)
	if err != nil {
		return err
	}
	return httpx.OK(w, hints)
}

func (m *Module) save(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	var req wire.SaveTeacherReviewRequest
	if err := httpx.ReadJSON(r, &req); err != nil {
		return err
	}
	return answer(w)(m.api.save(r.Context(), p.UserID, isu, req))
}

func (m *Module) delete(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	return answer(w)(m.api.delete(r.Context(), p.UserID, isu))
}

func (m *Module) vote(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var req wire.ResourceVoteRequest
	if err := httpx.ReadJSON(r, &req); err != nil {
		return err
	}
	return answer(w)(m.api.vote(r.Context(), p.UserID, id, req.Value))
}

func (m *Module) report(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var req wire.ModerationReportRequest
	if err := httpx.ReadJSON(r, &req); err != nil {
		return err
	}
	return answer(w)(m.api.report(r.Context(), p.UserID, id, req))
}

// answer writes the teacher page a call returns, or passes on its error.
func answer(w http.ResponseWriter) func(wire.TeacherReviewsResponse, error) error {
	return func(resp wire.TeacherReviewsResponse, err error) error {
		if err != nil {
			return err
		}
		return httpx.OK(w, resp)
	}
}
