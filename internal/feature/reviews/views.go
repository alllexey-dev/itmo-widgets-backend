package reviews

import (
	"cmp"
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The viewer-scoped DTOs of teacher reviews (Kotlin TeacherReviewViews). Callers hold the transaction.

// dateOf is the Europe/Moscow date of an instant, the zone of the clock.
func dateOf(t time.Time) jsonx.LocalDate { return jsonx.DateOf(t.In(clock.Moscow)) }

// shown is the approved revision others see: none for a hidden review or one never approved.
func (s *service) shown(ctx context.Context, r *review) (*revision, error) {
	if r.HiddenAt != nil {
		return nil, nil
	}
	return s.store.latestApproved(ctx, r.ID)
}

// published is the published content of reviews as viewer sees it; the author's name only on reviews written under
// it. reviews are the ones that are not hidden.
func (s *service) published(ctx context.Context, viewer ports.User, reviews []review) ([]wire.TeacherReview, error) {
	if len(reviews) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(reviews))
	for i, r := range reviews {
		ids[i] = r.ID
	}
	approved, err := s.store.latestApprovedIn(ctx, ids)
	if err != nil || len(approved) == 0 {
		return nil, err
	}
	myVotes, err := s.store.votesOf(ctx, ownVotes, viewer.ID, ids)
	if err != nil {
		return nil, err
	}
	shownIDs := make([]uuid.UUID, 0, len(approved))
	for _, x := range approved {
		shownIDs = append(shownIDs, x.ID)
	}
	reported, err := s.deps.Reports.ReportedTargetIDs(ctx, targetType, shownIDs, viewer.ID)
	if err != nil {
		return nil, err
	}
	authors, err := s.authorsOf(ctx, viewer, reviews, approved)
	if err != nil {
		return nil, err
	}
	out := make([]wire.TeacherReview, 0, len(approved))
	for _, r := range reviews {
		x, ok := approved[r.ID]
		if !ok {
			continue
		}
		written := dateOf(x.SubmittedAt)
		var author *wire.UserData
		if !r.Anonymous {
			data := authors[r.AuthorID]
			author = &data
		}
		out = append(out, wire.TeacherReview{
			ID:           r.ID,
			Kind:         wire.TeacherReviewKindCommunity,
			SubjectTitle: x.SubjectTitle,
			WrittenOn:    &written,
			Text:         x.Text,
			Score:        r.Score,
			MyVote:       myVotes[r.ID],
			Verified:     r.Verification == wire.ReviewVerificationVerified,
			ReportedByMe: slices.Contains(reported, x.ID),
			Author:       author,
		})
	}
	return out, nil
}

// authorsOf are the named authors of the published reviews as viewer may see them, read once per author.
func (s *service) authorsOf(ctx context.Context, viewer ports.User, reviews []review, approved map[uuid.UUID]revision) (map[uuid.UUID]wire.UserData, error) {
	var isus []int
	seen := map[int]bool{}
	for _, r := range reviews {
		if _, ok := approved[r.ID]; ok && !r.Anonymous && !seen[r.AuthorISU] {
			seen[r.AuthorISU] = true
			isus = append(isus, r.AuthorISU)
		}
	}
	out := map[uuid.UUID]wire.UserData{}
	if len(isus) == 0 {
		return out, nil
	}
	users, err := s.deps.Users.UsersByISUs(ctx, isus)
	if err != nil {
		return nil, err
	}
	for _, u := range users {
		data, err := s.deps.Privacy.UserDataFor(ctx, viewer, u)
		if err != nil {
			return nil, err
		}
		out[u.ID] = data
	}
	return out, nil
}

// external are active Reviews copies: anonymous, never verified and never reportable.
func (s *service) external(ctx context.Context, viewer ports.User, rows []ports.ExternalReview) ([]wire.TeacherReview, error) {
	if len(rows) == 0 {
		return nil, nil
	}
	ids := make([]uuid.UUID, len(rows))
	for i, row := range rows {
		ids[i] = row.ID
	}
	myVotes, err := s.store.votesOf(ctx, copyVotes, viewer.ID, ids)
	if err != nil {
		return nil, err
	}
	out := make([]wire.TeacherReview, len(rows))
	for i, row := range rows {
		out[i] = wire.TeacherReview{
			ID:                row.ID,
			Kind:              wire.TeacherReviewKindReviews,
			SubjectTitle:      row.SubjectTitle,
			WrittenOn:         row.WrittenOn,
			WrittenBeforeYear: row.WrittenBeforeYear,
			Text:              row.Text,
			Score:             row.Score,
			MyVote:            myVotes[row.ID],
			SourceTitle:       row.SourceTitle,
			SourceLink:        row.SourceLink,
		}
	}
	return out, nil
}

// own is the author's own review with its current content and review state.
func (s *service) own(ctx context.Context, r *review) (*wire.OwnTeacherReview, error) {
	latest, err := s.store.latest(ctx, r.ID)
	if err != nil {
		return nil, err
	}
	status := ownerStatus(r, latest)
	written := r.UpdatedAt
	if latest != nil {
		written = latest.SubmittedAt
	}
	return &wire.OwnTeacherReview{
		ID:           r.ID,
		SubjectTitle: r.SubjectTitle,
		Text:         r.Text,
		Anonymous:    r.Anonymous,
		Status:       status,
		ReviewNote:   noteOf(status, latest),
		Score:        r.Score,
		Verified:     r.Verification == wire.ReviewVerificationVerified,
		WrittenOn:    dateOf(written),
	}, nil
}

// moderated is the review next to a moderated revision; TeacherName is resolved by the admin layer.
func (s *service) moderated(ctx context.Context, r *review) (wire.ModeratedTeacherReview, error) {
	latest, err := s.store.latest(ctx, r.ID)
	if err != nil {
		return wire.ModeratedTeacherReview{}, err
	}
	approved, err := s.store.latestApproved(ctx, r.ID)
	if err != nil {
		return wire.ModeratedTeacherReview{}, err
	}
	status := ownerStatus(r, latest)
	var shown *wire.TeacherReviewRevision
	if approved != nil {
		x := revisionDTO(*approved)
		shown = &x
	}
	basis := r.VerifiedBasis
	if basis == nil && r.Verification == wire.ReviewVerificationVerified {
		// A row verified before V27 has no basis, only its flow.
		flow := wire.ReviewVerificationBasisISUFlow
		basis = &flow
	}
	return wire.ModeratedTeacherReview{
		ID:             r.ID,
		TeacherISU:     r.TeacherISU,
		Anonymous:      r.Anonymous,
		Status:         status,
		ReviewNote:     noteOf(status, latest),
		Shown:          shown,
		Score:          r.Score,
		Hidden:         r.HiddenAt != nil,
		Verification:   r.Verification,
		VerifiedBasis:  basis,
		VerifiedFlowID: r.VerifiedFlowID,
	}, nil
}

func revisionDTO(x revision) wire.TeacherReviewRevision {
	return wire.TeacherReviewRevision{
		ID:           x.ID,
		ReviewID:     x.ReviewID,
		Number:       x.Number,
		SubjectTitle: x.SubjectTitle,
		Text:         x.Text,
		Status:       x.Status,
		SubmittedAt:  jsonx.NewInstant(x.SubmittedAt),
		DecidedAt:    jsonx.InstantPtr(x.DecidedAt),
		Note:         x.Note,
	}
}

// ownerStatus is the author's status; a pending revision is always the newest one, since a new revision withdraws
// the previous pending one.
func ownerStatus(r *review, latest *revision) wire.TeacherReviewStatus {
	switch {
	case r.HiddenAt != nil:
		return wire.TeacherReviewStatusHidden
	case latest != nil && latest.Status == wire.ReviewRevisionStatusPending:
		return wire.TeacherReviewStatusPending
	case latest != nil && latest.Status == wire.ReviewRevisionStatusRejected:
		return wire.TeacherReviewStatusRejected
	default:
		return wire.TeacherReviewStatusPublished
	}
}

func noteOf(status wire.TeacherReviewStatus, latest *revision) *string {
	if status != wire.TeacherReviewStatusRejected || latest == nil {
		return nil
	}
	return latest.Note
}

// rank sorts own reviews and Reviews copies into one list (Kotlin ReviewOrder.RANKED): score first, then the newest
// date (`до Y` counts as January 1 of Y, undated last), a real date before `до Y`, own reviews before copies, then the
// id as a string. Verification does not affect the order.
func rank(reviews []wire.TeacherReview) {
	slices.SortStableFunc(reviews, func(a, b wire.TeacherReview) int {
		if c := cmp.Compare(b.Score, a.Score); c != 0 {
			return c
		}
		ak, aok := rankDate(a)
		bk, bok := rankDate(b)
		switch {
		case aok && !bok:
			return -1
		case !aok && bok:
			return 1
		case aok && bok:
			if c := bk.Compare(ak); c != 0 {
				return c
			}
		}
		if c := cmp.Compare(boolRank(a.WrittenOn == nil), boolRank(b.WrittenOn == nil)); c != 0 {
			return c
		}
		if c := cmp.Compare(boolRank(a.Kind != wire.TeacherReviewKindCommunity), boolRank(b.Kind != wire.TeacherReviewKindCommunity)); c != 0 {
			return c
		}
		return cmp.Compare(a.ID.String(), b.ID.String())
	})
}

func rankDate(r wire.TeacherReview) (jsonx.LocalDate, bool) {
	if r.WrittenOn != nil {
		return *r.WrittenOn, true
	}
	if r.WrittenBeforeYear != nil {
		return jsonx.LocalDate{Year: *r.WrittenBeforeYear, Month: time.January, Day: 1}, true
	}
	return jsonx.LocalDate{}, false
}

func boolRank(b bool) int {
	if b {
		return 1
	}
	return 0
}
