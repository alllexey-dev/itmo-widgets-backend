package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestReviewsFixtures(t *testing.T) {
	contract.RoundTripHTTP[[]wire.TeacherSummaryLevel](t, "http/reviews/teacherSummaryLevels.json")
	contract.RoundTripHTTP[wire.TeacherReviewsResponse](t, "http/reviews/teacherReviews.json")
	contract.RoundTripHTTP[wire.TeacherReviewHints](t, "http/reviews/teacherReviewHints.json")
	contract.RoundTripHTTP[wire.TeacherReviewsResponse](t, "http/reviews/saveMyTeacherReview.json")
	contract.RoundTripHTTP[wire.TeacherReviewsResponse](t, "http/reviews/deleteMyTeacherReview.json")
	contract.RoundTripHTTP[wire.TeacherReviewsResponse](t, "http/reviews/voteTeacherReview.json")
	contract.RoundTripHTTP[wire.TeacherReviewsResponse](t, "http/reviews/reportTeacherReview.json")
}

func TestReviewsRequests(t *testing.T) {
	save := contract.Request[wire.SaveTeacherReviewRequest](t, "requests/SaveTeacherReviewRequest.json")
	if save.Anonymous || len(save.FlowIDs) != 2 {
		t.Errorf("SaveTeacherReviewRequest: anonymous %t, flowIds %v", save.Anonymous, save.FlowIDs)
	}
}

func TestSaveTeacherReviewRequestDefaultsAndStrictBoolean(t *testing.T) {
	var request wire.SaveTeacherReviewRequest
	if err := jsonx.Unmarshal([]byte(`{"text":"t"}`), &request); err != nil {
		t.Fatal(err)
	}
	if !request.Anonymous || request.SubjectTitle != nil || len(request.FlowIDs) != 0 {
		t.Errorf("defaults: %+v", request)
	}
	for _, body := range []string{
		`{"text":"t","anonymous":0}`,
		`{"text":"t","anonymous":"false"}`,
		`{"text":"t","anonymous":null}`,
		`{"anonymous":false}`,
	} {
		if err := jsonx.Unmarshal([]byte(body), &wire.SaveTeacherReviewRequest{}); err == nil {
			t.Errorf("%s was read", body)
		}
	}
}
