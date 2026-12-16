package reviews

import (
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

type ranked struct {
	text   string
	score  int
	on     *jsonx.LocalDate
	before *int
	copy   bool
	id     uuid.UUID
}

func order(rs ...ranked) []string {
	list := make([]wire.TeacherReview, len(rs))
	for i, r := range rs {
		id := r.id
		if id == uuid.Nil {
			id = uuid.New()
		}
		kind := wire.TeacherReviewKindCommunity
		if r.copy {
			kind = wire.TeacherReviewKindReviews
		}
		list[i] = wire.TeacherReview{ID: id, Kind: kind, WrittenOn: r.on, WrittenBeforeYear: r.before, Text: r.text, Score: r.score}
	}
	rank(list)
	out := make([]string, len(list))
	for i, r := range list {
		out[i] = r.Text
	}
	return out
}

func on(s string) *jsonx.LocalDate { return ptr(date(s)) }

func TestRankedOrder(t *testing.T) {
	for _, c := range []struct {
		name string
		in   []ranked
		want []string
	}{
		{"a higher score comes before a newer date", []ranked{
			{text: "3", score: -1, on: on("2026-09-20")}, {text: "2", on: on("2026-09-01")}, {text: "1", score: 2, on: on("2023-12-31")},
		}, []string{"1", "2", "3"}},
		{"equal scores go newest first", []ranked{
			{text: "3", on: on("2023-12-31")}, {text: "1", on: on("2025-01-25")}, {text: "2", on: on("2024-06-15")},
		}, []string{"1", "2", "3"}},
		{"a real date, then the same before year, then the previous year", []ranked{
			{text: "3", on: on("2023-12-31")}, {text: "2", before: ptr(2024), copy: true}, {text: "1", on: on("2024-01-01"), copy: true},
		}, []string{"1", "2", "3"}},
		{"undated reviews follow dated ones", []ranked{
			{text: "3", copy: true}, {text: "1", on: on("2025-01-25")}, {text: "2", before: ptr(2024), copy: true},
		}, []string{"1", "2", "3"}},
		{"own reviews come before copies with equal keys", []ranked{
			{text: "copy", on: on("2025-01-25"), copy: true, id: uuid.MustParse("00000000-0000-0000-0000-000000000001")},
			{text: "own", on: on("2025-01-25"), id: uuid.MustParse("00000000-0000-0000-0000-000000000002")},
		}, []string{"own", "copy"}},
		{"the id as a string breaks the remaining ties", []ranked{
			{text: "b", on: on("2025-01-25"), id: uuid.MustParse("b0000000-0000-0000-0000-000000000000")},
			{text: "a", on: on("2025-01-25"), id: uuid.MustParse("a0000000-0000-0000-0000-000000000000")},
			{text: "1", on: on("2025-01-25"), id: uuid.MustParse("10000000-0000-0000-0000-000000000000")},
		}, []string{"1", "a", "b"}},
	} {
		if got := order(c.in...); !slices.Equal(got, c.want) {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
}
