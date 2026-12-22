package summary

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// MinInput is the fewest reviews a summary is built from.
const MinInput = 3

const fieldSeparator = "\x1f"

// InputReview is one review as the model sees it; Date is `YYYY-MM`, `до YYYY` or nil.
type InputReview struct {
	Kind    wire.TeacherReviewKind
	ID      uuid.UUID
	Subject *string
	Date    *string
	Text    string
}

func (r InputReview) String() string { return fmt.Sprintf("SummaryInputReview(%s, %s)", r.Kind, r.ID) }

// Input is the reviews a teacher's summary is built from, newest first; Hash changes whenever the prompt would.
// Coach: the teacher has lessons in the sport catalog, so the prompt leaves out exam and lab tags.
type Input struct {
	TeacherISU int
	Reviews    []InputReview
	Hash       string
	Coach      bool
}

func (in Input) Count() int { return len(in.Reviews) }

func (in Input) String() string {
	return fmt.Sprintf("TeacherSummaryInput(%d, count=%d)", in.TeacherISU, len(in.Reviews))
}

// Inputs collects the summary input: active Reviews copies and own reviews that passed the ISU check, are not hidden
// and have an approved revision, whose content is used instead of the author's current text. Pending, unverified and
// hidden reviews never go in. Each call reads in one read-only transaction of its own.
type Inputs struct {
	db         *db.DB
	copies     ports.ExternalReviews
	candidates ports.SummaryCandidates
	coaches    ports.SportCoaches
	maxReviews int
	maxChars   int
}

type candidate struct {
	teacherISU int
	review     InputReview
	sortDate   *jsonx.LocalDate
}

// All are the inputs of the eligible teachers.
func (s *Inputs) All(ctx context.Context) (map[int]Input, error) {
	out := map[int]Input{}
	err := s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		copies, err := s.copies.AllActive(ctx)
		if err != nil {
			return err
		}
		own, err := s.candidates.All(ctx)
		if err != nil {
			return err
		}
		coachList, err := s.coaches.CoachISUs(ctx)
		if err != nil {
			return err
		}
		coaches := map[int64]bool{}
		for _, isu := range coachList {
			coaches[isu] = true
		}
		byTeacher := map[int][]candidate{}
		var order []int
		for _, c := range append(fromCopies(copies), fromOwn(own)...) {
			if _, ok := byTeacher[c.teacherISU]; !ok {
				order = append(order, c.teacherISU)
			}
			byTeacher[c.teacherISU] = append(byTeacher[c.teacherISU], c)
		}
		for _, isu := range order {
			if in, ok := s.input(isu, byTeacher[isu], coaches[int64(isu)]); ok {
				out[isu] = in
			}
		}
		return nil
	})
	return out, err
}

// ForTeacher is the input of one teacher; nil when the teacher is not eligible.
func (s *Inputs) ForTeacher(ctx context.Context, isu int) (*Input, error) {
	var out *Input
	err := s.db.InNewReadTx(ctx, func(ctx context.Context) error {
		copies, err := s.copies.ActiveForTeacher(ctx, isu)
		if err != nil {
			return err
		}
		own, err := s.candidates.ForTeacher(ctx, isu)
		if err != nil {
			return err
		}
		coach, err := s.coaches.IsCoach(ctx, int64(isu))
		if err != nil {
			return err
		}
		if in, ok := s.input(isu, append(fromCopies(copies), fromOwn(own)...), coach); ok {
			out = &in
		}
		return nil
	})
	return out, err
}

func fromCopies(rows []ports.ExternalReview) []candidate {
	out := make([]candidate, 0, len(rows))
	for _, r := range rows {
		c := candidate{teacherISU: r.TeacherISU, review: InputReview{
			Kind: wire.TeacherReviewKindReviews, ID: r.ID, Subject: r.SubjectTitle, Text: r.Text,
		}}
		switch {
		case r.WrittenOn != nil:
			d := *r.WrittenOn
			c.sortDate = &d
			c.review.Date = ptr(yearMonth(d))
		case r.WrittenBeforeYear != nil:
			d := jsonx.LocalDate{Year: *r.WrittenBeforeYear, Month: 1, Day: 1}
			c.sortDate = &d
			c.review.Date = ptr("до " + strconv.Itoa(*r.WrittenBeforeYear))
		}
		out = append(out, c)
	}
	return out
}

// fromOwn dates an own review by the Moscow day its approved revision was sent.
func fromOwn(rows []ports.SummaryCandidate) []candidate {
	out := make([]candidate, 0, len(rows))
	for _, r := range rows {
		d := jsonx.DateOf(r.SubmittedAt.In(clock.Moscow))
		out = append(out, candidate{teacherISU: r.TeacherISU, sortDate: &d, review: InputReview{
			Kind: wire.TeacherReviewKindCommunity, ID: r.ReviewID, Subject: r.SubjectTitle, Date: ptr(yearMonth(d)), Text: r.Text,
		}})
	}
	return out
}

func yearMonth(d jsonx.LocalDate) string { return fmt.Sprintf("%04d-%02d", d.Year, int(d.Month)) }

// input takes the newest reviews within the review and character limits; false below MinInput.
func (s *Inputs) input(isu int, candidates []candidate, coach bool) (Input, bool) {
	sorted := slices.Clone(candidates)
	// Newest first and undated last, Reviews copies before own reviews on the same date, then the id.
	slices.SortStableFunc(sorted, func(a, b candidate) int {
		switch {
		case a.sortDate == nil && b.sortDate != nil:
			return 1
		case a.sortDate != nil && b.sortDate == nil:
			return -1
		case a.sortDate != nil && b.sortDate != nil:
			if c := b.sortDate.Compare(*a.sortDate); c != 0 {
				return c
			}
		}
		aOwn, bOwn := a.review.Kind != wire.TeacherReviewKindReviews, b.review.Kind != wire.TeacherReviewKindReviews
		if aOwn != bOwn {
			if aOwn {
				return 1
			}
			return -1
		}
		return strings.Compare(a.review.ID.String(), b.review.ID.String())
	})
	var taken []InputReview
	chars := 0
	for _, c := range sorted {
		length := utf8.RuneCountInString(c.review.Text)
		if len(taken) >= s.maxReviews || chars+length > s.maxChars {
			break
		}
		taken = append(taken, c.review)
		chars += length
	}
	if len(taken) < MinInput {
		return Input{}, false
	}
	return Input{TeacherISU: isu, Reviews: taken, Hash: hashOf(taken, coach), Coach: coach}, true
}

// hashSalt keeps the hashes of the summaries built while the hash still named the model. Neither the provider nor the
// model is part of it: a ready summary stays when they change. PromptVersion rebuilds every summary.
const hashSalt = "gemini-3.5-flash-lite"

func hashOf(taken []InputReview, coach bool) string {
	lines := make([]string, len(taken))
	for i, r := range taken {
		lines[i] = strings.Join([]string{string(r.Kind), r.ID.String(), deref(r.Subject), deref(r.Date), sha(r.Text)}, fieldSeparator)
	}
	// Only coaches get the marker, so the hashes of other teachers stay and their summaries are not rebuilt.
	variant := ""
	if coach {
		variant = "coach\n"
	}
	return sha(strconv.Itoa(PromptVersion) + "\n" + hashSalt + "\n" + variant + strings.Join(lines, "\n"))
}

func sha(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:])
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func ptr[T any](v T) *T { return &v }
