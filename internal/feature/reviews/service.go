package reviews

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Limits of the own reviews; lengths are code points, as char_length counts them in PostgreSQL.
const (
	minText          = 30
	maxText          = 3000
	maxSubject       = 200
	maxFlows         = 50
	maxLevelTeachers = 50
	maxHintSubjects  = 20
	sportSubject     = "Физическая культура"
	excerptLength    = 160
	day              = 24 * time.Hour

	// The ISU range of teachers: a Reviews teacher id in it is the ISU number.
	isuMin = 100_000
	isuMax = 9_999_999

	reviewsSite = "https://onetwozzzplus.github.io/reviews/"
)

const targetType = wire.ModerationTargetTypeTeacherReview

// reviewService is what the routes call; *service is the real one, tests put a fake in its place as Kotlin mocks
// TeacherReviewService.
type reviewService interface {
	reviews(ctx context.Context, viewerID uuid.UUID, isu int) (wire.TeacherReviewsResponse, error)
	hints(ctx context.Context, isu int) (wire.TeacherReviewHints, error)
	summaryLevels(ctx context.Context, isus []int) ([]wire.TeacherSummaryLevel, error)
	save(ctx context.Context, viewerID uuid.UUID, isu int, request wire.SaveTeacherReviewRequest) (wire.TeacherReviewsResponse, error)
	delete(ctx context.Context, viewerID uuid.UUID, isu int) (wire.TeacherReviewsResponse, error)
	vote(ctx context.Context, viewerID, id uuid.UUID, value int) (wire.TeacherReviewsResponse, error)
	report(ctx context.Context, viewerID, id uuid.UUID, request wire.ModerationReportRequest) (wire.TeacherReviewsResponse, error)
}

// service is the own reviews with premoderated revisions, and the reads and votes of the Reviews copies. The review
// row holds the author's current content; every content change becomes an immutable revision that always waits for a
// moderator, and other viewers see the latest approved revision. Case targets are revisions. Anonymity lives on the
// row and applies at once without a revision.
type service struct {
	db    *db.DB
	clock clock.Clock
	log   *slog.Logger
	store store
	deps  Deps
}

func siteURL(isu int) string { return fmt.Sprintf("%s#/teacher/%d", reviewsSite, isu) }

func isTeacherISU(isu int) bool { return isu >= isuMin && isu <= isuMax }

func (s *service) user(ctx context.Context, id uuid.UUID) (ports.User, error) {
	return s.deps.Users.User(ctx, id)
}

func (s *service) reviews(ctx context.Context, viewerID uuid.UUID, isu int) (wire.TeacherReviewsResponse, error) {
	var out wire.TeacherReviewsResponse
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		var err error
		out, err = s.response(ctx, viewerID, isu)
		return err
	})
	return out, err
}

// response is the reviews of the teacher for the viewer, in the caller's transaction.
func (s *service) response(ctx context.Context, viewerID uuid.UUID, isu int) (wire.TeacherReviewsResponse, error) {
	if isu <= 0 {
		return wire.TeacherReviewsResponse{}, apierr.InvalidRequestDataf("ISU must be positive")
	}
	viewer, err := s.user(ctx, viewerID)
	if err != nil {
		return wire.TeacherReviewsResponse{}, err
	}
	ownRow, err := s.store.reviewOf(ctx, viewerID, isu)
	if err != nil {
		return wire.TeacherReviewsResponse{}, err
	}
	visible, err := s.store.visibleOf(ctx, isu)
	if err != nil {
		return wire.TeacherReviewsResponse{}, err
	}
	others := visible[:0]
	for _, r := range visible {
		if r.AuthorID != viewerID {
			others = append(others, r)
		}
	}
	active, err := s.deps.Copies.ActiveForTeacher(ctx, isu)
	if err != nil {
		return wire.TeacherReviewsResponse{}, err
	}
	published, err := s.published(ctx, viewer, others)
	if err != nil {
		return wire.TeacherReviewsResponse{}, err
	}
	copies, err := s.external(ctx, viewer, active)
	if err != nil {
		return wire.TeacherReviewsResponse{}, err
	}
	listed := append(append([]wire.TeacherReview{}, published...), copies...)
	rank(listed)
	restrictions, err := s.deps.Restrictions.ActiveFor(ctx, viewerID)
	if err != nil {
		return wire.TeacherReviewsResponse{}, err
	}
	restricted := map[wire.RestrictionCapability]bool{}
	for _, r := range restrictions {
		restricted[r.Capability] = true
	}
	allowed := func(c wire.RestrictionCapability) bool {
		return !restricted[c] && !restricted[wire.RestrictionCapabilityAll]
	}
	self := viewer.ISU == isu
	var mine *wire.OwnTeacherReview
	if ownRow != nil {
		if mine, err = s.own(ctx, ownRow); err != nil {
			return wire.TeacherReviewsResponse{}, err
		}
	}
	known, err := s.knownTeacher(ctx, isu, len(active) > 0)
	if err != nil {
		return wire.TeacherReviewsResponse{}, err
	}
	summary, err := s.deps.Summaries.Shown(ctx, isu)
	if err != nil {
		return wire.TeacherReviewsResponse{}, err
	}
	return wire.TeacherReviewsResponse{
		TeacherISU:   isu,
		ProviderURL:  siteURL(isu),
		Reviews:      listed,
		Mine:         mine,
		CanWrite:     !self && allowed(wire.RestrictionCapabilityWriteReviews),
		CanVote:      !self && allowed(wire.RestrictionCapabilityVote),
		CanReport:    allowed(wire.RestrictionCapabilityReport),
		KnownTeacher: known,
		Summary:      summary,
	}, nil
}

// knownTeacher: the teacher appears in a loaded academic pair, the sport catalog, the ISU flow cache, an active
// Reviews copy or a published review.
func (s *service) knownTeacher(ctx context.Context, isu int, hasCopies bool) (bool, error) {
	checks := []func() (bool, error){
		func() (bool, error) { return s.deps.Lessons.TeacherKnown(ctx, int64(isu)) },
		func() (bool, error) { return s.deps.Coaches.IsCoach(ctx, int64(isu)) },
		func() (bool, error) { return s.deps.FlowTeachers.IsFlowTeacher(ctx, isu) },
		func() (bool, error) { return hasCopies, nil },
		func() (bool, error) { return s.store.publishedFor(ctx, isu) },
	}
	for _, check := range checks {
		if ok, err := check(); err != nil || ok {
			return ok, err
		}
	}
	return false, nil
}

// hints is what the review editor offers for the teacher, from stored data only: the subjects of the teacher's
// academic pairs, most recently taught first, after the sport subject when the teacher is a coach of the sport
// catalog.
func (s *service) hints(ctx context.Context, isu int) (wire.TeacherReviewHints, error) {
	if isu <= 0 {
		return wire.TeacherReviewHints{}, apierr.InvalidRequestDataf("ISU must be positive")
	}
	var out wire.TeacherReviewHints
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		coach, err := s.deps.Coaches.IsCoach(ctx, int64(isu))
		if err != nil {
			return err
		}
		taught, err := s.deps.Lessons.TeacherSubjects(ctx, int64(isu), maxHintSubjects)
		if err != nil {
			return err
		}
		subjects := append([]string{}, taught...)
		if coach {
			subjects = distinct(append([]string{sportSubject}, taught...))
			if len(subjects) > maxHintSubjects {
				subjects = subjects[:maxHintSubjects]
			}
		}
		out = wire.TeacherReviewHints{TeacherISU: isu, Coach: coach, Subjects: subjects}
		return nil
	})
	return out, err
}

// summaryLevels are the levels of up to 50 teachers for the dots next to their names; repeats are ignored.
func (s *service) summaryLevels(ctx context.Context, isus []int) ([]wire.TeacherSummaryLevel, error) {
	unique := distinct(isus)
	if len(unique) == 0 || len(unique) > maxLevelTeachers || slices.ContainsFunc(unique, func(isu int) bool { return !isTeacherISU(isu) }) {
		return nil, apierr.InvalidRequestDataf("Invalid teacher ISU list")
	}
	var out []wire.TeacherSummaryLevel
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		var err error
		out, err = s.deps.Summaries.Levels(ctx, unique)
		return err
	})
	if out == nil {
		out = []wire.TeacherSummaryLevel{}
	}
	return out, err
}

func distinct[T comparable](values []T) []T {
	seen := make(map[T]bool, len(values))
	out := make([]T, 0, len(values))
	for _, v := range values {
		if !seen[v] {
			seen[v] = true
			out = append(out, v)
		}
	}
	return out
}

// content is a checked and normalized save request.
type content struct {
	subjectTitle *string
	text         string
	flowIDs      []int64
}

// contentOf checks the request: lengths are code points, as char_length counts them in PostgreSQL.
func contentOf(r wire.SaveTeacherReviewRequest) (content, error) {
	text := trimJava(strings.ReplaceAll(r.Text, "\r\n", "\n"))
	if n := utf8.RuneCountInString(text); n < minText || n > maxText {
		return content{}, apierr.InvalidRequestDataf("Review text must be %d to %d characters", minText, maxText)
	}
	for _, c := range text {
		if unicode.Is(unicode.Cc, c) && c != '\n' && c != '\t' {
			return content{}, apierr.InvalidRequestDataf("Review text contains control characters")
		}
	}
	var subject *string
	if r.SubjectTitle != nil {
		if t := trimJava(*r.SubjectTitle); t != "" {
			if utf8.RuneCountInString(t) > maxSubject {
				return content{}, apierr.InvalidRequestDataf("Subject title is too long")
			}
			subject = &t
		}
	}
	if len(r.FlowIDs) > maxFlows || slices.ContainsFunc(r.FlowIDs, func(id int64) bool { return id <= 0 }) {
		return content{}, apierr.InvalidRequestDataf("Invalid flows")
	}
	return content{subjectTitle: subject, text: text, flowIDs: distinct(r.FlowIDs)}, nil
}

// trimJava is Kotlin's String.trim(): it drops at both ends what Char.isWhitespace names, the ASCII whitespace and
// the information separators U+001C..U+001F (Character.isWhitespace) and every space, line and paragraph separator
// (Character.isSpaceChar, so also the no-break spaces). U+0085 is not one of them, unlike in unicode.IsSpace.
func trimJava(s string) string {
	return strings.TrimFunc(s, func(r rune) bool {
		switch {
		case r == ' ', r >= '\t' && r <= '\r', r >= 0x1C && r <= 0x1F:
			return true
		default:
			return unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp)
		}
	})
}

func sameText(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// save creates or edits the caller's review of the teacher; a content change becomes a pending revision.
func (s *service) save(ctx context.Context, viewerID uuid.UUID, isu int, request wire.SaveTeacherReviewRequest) (wire.TeacherReviewsResponse, error) {
	if !isTeacherISU(isu) {
		return wire.TeacherReviewsResponse{}, apierr.InvalidRequestDataf("Invalid teacher ISU")
	}
	c, err := contentOf(request)
	if err != nil {
		return wire.TeacherReviewsResponse{}, err
	}
	var out wire.TeacherReviewsResponse
	err = s.db.InTx(ctx, func(ctx context.Context) error {
		viewer, err := s.user(ctx, viewerID)
		if err != nil {
			return err
		}
		if viewer.ISU == isu {
			return apierr.InvalidRequestDataf("Own reviews are not allowed")
		}
		if err := s.deps.Cases.Lock(ctx, targetType); err != nil {
			return err
		}
		if ok, err := s.deps.Locker.LockByID(ctx, viewerID); err != nil {
			return err
		} else if !ok {
			return apierr.NotFoundf("User not found")
		}
		if _, err := s.store.lockOf(ctx, viewerID, isu); err != nil {
			return err
		}
		existing, err := s.store.reviewOf(ctx, viewerID, isu)
		if err != nil {
			return err
		}
		changed := existing == nil || !sameText(existing.SubjectTitle, c.subjectTitle) || existing.Text != c.text
		now := s.clock.Now()
		if changed {
			if err := s.deps.Restrictions.Require(ctx, viewerID, wire.RestrictionCapabilityWriteReviews); err != nil {
				return err
			}
			sent, err := s.store.countByAuthorSince(ctx, viewerID, now.Add(-day))
			if err != nil {
				return err
			}
			policy, err := s.deps.Policies.Policy(ctx, targetType)
			if err != nil {
				return err
			}
			if sent >= int64(policy.DailySubmissionLimit) {
				return apierr.BusinessRulef("Daily submission limit reached")
			}
		}
		r := existing
		if r == nil {
			due := now
			r = &review{
				ID: uuid.New(), AuthorID: viewerID, AuthorISU: viewer.ISU, TeacherISU: isu,
				SubjectTitle: c.subjectTitle, Text: c.text, Verification: wire.ReviewVerificationPending,
				VerificationDueAt: &due, CreatedAt: now, UpdatedAt: now,
			}
		}
		r.Anonymous = bool(request.Anonymous)
		if r.Verification == wire.ReviewVerificationUnverified {
			due := now
			r.Verification, r.VerificationDueAt, r.VerificationAttempts = wire.ReviewVerificationPending, &due, 0
		}
		if r.Verification == wire.ReviewVerificationPending {
			coach, err := s.deps.Coaches.IsCoach(ctx, int64(isu))
			if err != nil {
				return err
			}
			if coach {
				checked, basis := now, wire.ReviewVerificationBasisSportTeacher
				r.Verification, r.VerifiedBasis, r.VerificationDueAt, r.VerificationCheckedAt = wire.ReviewVerificationVerified, &basis, nil, &checked
			}
		}
		if changed {
			r.SubjectTitle, r.Text, r.UpdatedAt = c.subjectTitle, c.text, now
		}
		if existing == nil {
			err = s.store.insertReview(ctx, r)
		} else {
			err = s.store.updateReview(ctx, r)
		}
		if err != nil {
			return err
		}
		if err := s.store.replaceFlows(ctx, r.ID, c.flowIDs); err != nil {
			return err
		}
		if changed {
			if err := s.submit(ctx, r, now); err != nil {
				return err
			}
		}
		s.kickAfterCommit(ctx)
		out, err = s.response(ctx, viewerID, isu)
		return err
	})
	return out, err
}

// submit sends the review's current content as a new pending revision, withdrawing the pending one, and opens its
// SUBMISSION case.
func (s *service) submit(ctx context.Context, r *review, now time.Time) error {
	pending, err := s.store.pending(ctx, r.ID)
	if err != nil {
		return err
	}
	if pending != nil {
		decided := now
		pending.Status, pending.DecidedAt = wire.ReviewRevisionStatusWithdrawn, &decided
		if err := s.store.setOutcome(ctx, pending); err != nil {
			return err
		}
		if err := s.deps.Cases.Withdraw(ctx, targetType, pending.ID, nil); err != nil {
			return err
		}
	}
	latest, err := s.store.latest(ctx, r.ID)
	if err != nil {
		return err
	}
	number := 1
	if latest != nil {
		number = latest.Number + 1
	}
	x := &revision{ID: uuid.New(), ReviewID: r.ID, Number: number, SubjectTitle: r.SubjectTitle, Text: r.Text,
		Status: wire.ReviewRevisionStatusPending, SubmittedAt: now}
	if err := s.store.insertRevision(ctx, x); err != nil {
		return err
	}
	_, err = s.deps.Cases.OpenCase(ctx, targetType, x.ID, wire.ModerationCaseReasonSubmission)
	return err
}

// kickAfterCommit queues the ISU check once the save has committed; a failed kick is only logged, the next run of
// the job picks the review up anyway.
func (s *service) kickAfterCommit(ctx context.Context) {
	kick := s.deps.Kick
	if kick == nil {
		return
	}
	detached := context.WithoutCancel(ctx)
	db.AfterCommit(ctx, func() {
		if err := kick.Kick(db.NoTx(detached)); err != nil {
			s.log.Warn("Review verification enqueue failed", "cause", apierr.Describe(err))
		}
	})
}

// delete deletes the caller's review: open cases are withdrawn, reports and revisions removed; votes and flows
// cascade.
func (s *service) delete(ctx context.Context, viewerID uuid.UUID, isu int) (wire.TeacherReviewsResponse, error) {
	if isu <= 0 {
		return wire.TeacherReviewsResponse{}, apierr.InvalidRequestDataf("ISU must be positive")
	}
	var out wire.TeacherReviewsResponse
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.deps.Cases.Lock(ctx, targetType); err != nil {
			return err
		}
		locked, err := s.store.lockOf(ctx, viewerID, isu)
		if err != nil {
			return err
		}
		if locked {
			r, err := s.store.reviewOf(ctx, viewerID, isu)
			if err != nil {
				return err
			}
			if r != nil {
				if err := s.remove(ctx, r); err != nil {
					return err
				}
			}
		}
		out, err = s.response(ctx, viewerID, isu)
		return err
	})
	return out, err
}

func (s *service) remove(ctx context.Context, r *review) error {
	history, err := s.store.revisionsOf(ctx, r.ID)
	if err != nil {
		return err
	}
	for _, x := range history {
		if err := s.deps.Cases.Withdraw(ctx, targetType, x.ID, nil); err != nil {
			return err
		}
		if err := s.deps.Reports.DeleteAllFor(ctx, targetType, x.ID); err != nil {
			return err
		}
	}
	if err := s.store.deleteRevisions(ctx, r.ID); err != nil {
		return err
	}
	return s.store.deleteReview(ctx, r.ID)
}

// vote: -1 or 1 replaces the caller's vote, 0 removes it, on another author's published review or an active Reviews
// copy. A low score opens a VOTES case on the shown revision of an own review only.
func (s *service) vote(ctx context.Context, viewerID, id uuid.UUID, value int) (wire.TeacherReviewsResponse, error) {
	if value < -1 || value > 1 {
		return wire.TeacherReviewsResponse{}, apierr.InvalidRequestDataf("Vote must be -1, 0 or 1")
	}
	var out wire.TeacherReviewsResponse
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		if err := s.deps.Restrictions.Require(ctx, viewerID, wire.RestrictionCapabilityVote); err != nil {
			return err
		}
		if err := s.deps.Cases.Lock(ctx, targetType); err != nil {
			return err
		}
		viewer, err := s.user(ctx, viewerID)
		if err != nil {
			return err
		}
		locked, err := s.store.lockByID(ctx, id)
		if err != nil {
			return err
		}
		var teacher int
		if locked {
			teacher, err = s.voteOwn(ctx, viewer, id, value)
		} else {
			teacher, err = s.voteCopy(ctx, viewer, id, value)
		}
		if err != nil {
			return err
		}
		out, err = s.response(ctx, viewerID, teacher)
		return err
	})
	return out, err
}

func (s *service) voteOwn(ctx context.Context, viewer ports.User, id uuid.UUID, value int) (int, error) {
	r, err := s.store.reviewByID(ctx, id)
	if err != nil {
		return 0, err
	}
	if r == nil {
		return 0, apierr.NotFoundf("Review not found")
	}
	shown, err := s.othersReview(ctx, viewer, r)
	if err != nil {
		return 0, err
	}
	if err := s.store.castVote(ctx, ownVotes, id, viewer.ID, value, s.clock.Now()); err != nil {
		return 0, err
	}
	score, err := s.store.voteSum(ctx, ownVotes, id)
	if err != nil {
		return 0, err
	}
	if err := s.store.setScore(ctx, id, score); err != nil {
		return 0, err
	}
	policy, err := s.deps.Policies.Policy(ctx, targetType)
	if err != nil {
		return 0, err
	}
	if score <= policy.VoteThreshold {
		if _, err := s.deps.Cases.OpenCase(ctx, targetType, shown.ID, wire.ModerationCaseReasonVotes); err != nil {
			return 0, err
		}
	}
	return r.TeacherISU, nil
}

func (s *service) voteCopy(ctx context.Context, viewer ports.User, id uuid.UUID, value int) (int, error) {
	copy, err := s.deps.Copies.ActiveCopy(ctx, id)
	if err != nil {
		return 0, err
	}
	if copy == nil {
		return 0, apierr.NotFoundf("Review not found")
	}
	if viewer.ISU == copy.TeacherISU {
		return 0, apierr.BusinessRulef("Not allowed on reviews about yourself")
	}
	if err := s.store.castVote(ctx, copyVotes, id, viewer.ID, value, s.clock.Now()); err != nil {
		return 0, err
	}
	score, err := s.store.voteSum(ctx, copyVotes, id)
	if err != nil {
		return 0, err
	}
	if err := s.deps.Copies.SetScore(ctx, id, score); err != nil {
		return 0, err
	}
	return copy.TeacherISU, nil
}

// othersReview is the shown revision of another author's review; own reviews and reviews about the viewer are
// refused.
func (s *service) othersReview(ctx context.Context, viewer ports.User, r *review) (*revision, error) {
	if r.AuthorID == viewer.ID {
		return nil, apierr.BusinessRulef("Not allowed on own reviews")
	}
	if r.TeacherISU == viewer.ISU {
		return nil, apierr.BusinessRulef("Not allowed on reviews about yourself")
	}
	shown, err := s.shown(ctx, r)
	if err != nil {
		return nil, err
	}
	if shown == nil {
		return nil, apierr.NotFoundf("Review not found")
	}
	return shown, nil
}

// report reports the revision the caller currently sees; Reviews copies cannot be reported.
func (s *service) report(ctx context.Context, viewerID, id uuid.UUID, request wire.ModerationReportRequest) (wire.TeacherReviewsResponse, error) {
	var out wire.TeacherReviewsResponse
	err := s.db.InTx(ctx, func(ctx context.Context) error {
		r, err := s.store.reviewByID(ctx, id)
		if err != nil {
			return err
		}
		if r == nil {
			copy, err := s.deps.Copies.ActiveCopy(ctx, id)
			if err != nil {
				return err
			}
			if copy != nil {
				return apierr.BusinessRulef("Copied reviews cannot be reported")
			}
			return apierr.NotFoundf("Review not found")
		}
		if r.AuthorID == viewerID {
			return apierr.BusinessRulef("Not allowed on own reviews")
		}
		shown, err := s.shown(ctx, r)
		if err != nil {
			return err
		}
		if shown == nil {
			return apierr.NotFoundf("Review not found")
		}
		if _, err := s.deps.Reports.Report(ctx, viewerID, targetType, shown.ID, request); err != nil {
			return err
		}
		out, err = s.response(ctx, viewerID, r.TeacherISU)
		return err
	})
	return out, err
}
