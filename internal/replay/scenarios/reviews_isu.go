package scenarios

import (
	"strconv"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
)

// The "taught the author" check of own reviews through ISU (docs/ops/isu-verification.md) against the canned pages of
// fake/isu_reviews.go: a verified author, one who is not in the flow, a flow over two report pages, a members page
// without the report, ISU answering 503, and the cookie that no longer signs in. The job runs on both sides after
// each save; Await compares what each side asked ISU and the realm.
//
// Made-up ISU numbers of this file: 320535-320549 (the flows' other members 320590-320599).
const (
	reviewsIsuIsuAdmin    = 320535
	reviewsIsuIsuMember   = 320536 // a member of flow 3205001, taught by 320540
	reviewsIsuIsuStranger = 320537 // in no flow of 320540
	reviewsIsuIsuDown     = 320538 // the schedule of the candidate flow answers 503
	reviewsIsuIsuPaged    = 320539 // on the second report page of flow 3205006
	reviewsIsuIsuMapping  = 320544 // the members page has no report
	reviewsIsuIsuLate     = 320545 // writes after the cookie expired

	reviewsIsuIsuTeacher  = 320540
	reviewsIsuIsuDownT    = 320541
	reviewsIsuIsuMappingT = 320542
	reviewsIsuIsuPagedT   = 320543
)

// The job waits 2 s between two ISU requests, and a run reads up to two pages per candidate flow.
const reviewsIsuWait = 90 * time.Second

var reviewsIsuHosts = []string{"isu.ifmo.ru", "id.itmo.ru"}

func init() {
	replay.Register(replay.Scenario{Name: "reviews/isu-verification", Run: reviewsIsuVerification})
}

// reviewsField is a check of Await: the text at path of the answer is want.
func reviewsField(path, want string) func(*replay.Resp) bool {
	return func(r *replay.Resp) bool {
		if r == nil || r.JSON == nil {
			return false
		}
		n := r.JSON.At(path)
		return n != nil && n.Text == want
	}
}

// reviewsFieldFrom is a check of Await: the number at path is the Kotlin answer of base plus delta. The sides' base
// answers are compared by their own step; a base that differs fails the scenario here too.
func reviewsFieldFrom(s *replay.S, base *replay.Result, path string, delta int) func(*replay.Resp) bool {
	k, g := base.Str(replay.Kotlin, path), base.Str(replay.Go, path)
	if k != g {
		s.Failf("%s: kotlin %s, go %s before", path, k, g)
	}
	n, err := strconv.Atoi(k)
	if err != nil {
		s.Failf("%s: %q is not a number", path, k)
	}
	return reviewsField(path, strconv.Itoa(n+delta))
}

// reviewsItemField is a check of Await: the item of the array at list whose key has the text keyValue has field = want.
func reviewsItemField(list, key, keyValue, field, want string) func(*replay.Resp) bool {
	return func(r *replay.Resp) bool {
		if r == nil || r.JSON == nil {
			return false
		}
		arr := r.JSON.At(list)
		if arr == nil {
			return false
		}
		for _, it := range arr.Items {
			if k := it.At(key); k != nil && k.Text == keyValue {
				f := it.At(field)
				return f != nil && f.Text == want
			}
		}
		return false
	}
}

func reviewsIsuVerification(s *replay.S) {
	admin := reviewsAdmin(s, reviewsIsuIsuAdmin)
	ab := admin.Bearer()
	users := map[int]*replay.Actor{}
	for _, isu := range []int{reviewsIsuIsuMember, reviewsIsuIsuStranger, reviewsIsuIsuDown, reviewsIsuIsuPaged, reviewsIsuIsuMapping, reviewsIsuIsuLate} {
		users[isu] = s.User(isu)
		users[isu].Enroll()
	}
	credentials := replay.Req{Method: "GET", Path: "/api/admin/system/credentials", Auth: ab, Want: 200}
	counters := replay.Req{Method: "GET", Path: "/api/admin/reviews/verification", Auth: ab, Want: 200}
	// The counters cover every review of the stand, earlier scenarios' too, so the checks below count from here.
	before := s.Step("counters before", counters)
	s.Step("the cookie before", credentials)

	s.Step("a review before the cookie is there", replay.Req{Method: "PUT", Path: reviewsPath(reviewsIsuIsuTeacher, "/mine"),
		Auth: users[reviewsIsuIsuMember].Bearer(), Want: 200, JSON: reviewsSave("Алгоритмы", reviewsText("ведёт алгоритмы"), true, 3205003, 3205001)})
	s.Await("without a cookie the check waits", counters, reviewsIsuWait, reviewsFieldFrom(s, before, "data.pending", 1), reviewsIsuHosts...)

	s.Step("an admin stores the cookie", replay.Req{Method: "PUT", Path: "/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY",
		Auth: ab, JSON: map[string]any{"value": fake.IsuReviewsCookie}, Want: 200})
	s.Await("the new cookie signs in", credentials, reviewsIsuWait,
		reviewsItemField("data", "key", "ISU_KEYCLOAK_IDENTITY", "status", "OK"), reviewsIsuHosts...)
	// The postponed review is due again only in 6 hours; a save by its author makes it due at once.
	s.Step("the author saves again", replay.Req{Method: "PUT", Path: reviewsPath(reviewsIsuIsuTeacher, "/mine"),
		Auth: users[reviewsIsuIsuMember].Bearer(), Want: 200, JSON: reviewsSave("Алгоритмы", reviewsText("ведёт алгоритмы"), false, 3205003, 3205001)})
	s.Step("a review by an author of no flow of the teacher", replay.Req{Method: "PUT", Path: reviewsPath(reviewsIsuIsuTeacher, "/mine"),
		Auth: users[reviewsIsuIsuStranger].Bearer(), Want: 200, JSON: reviewsSave(nil, reviewsText("ведёт алгоритмы у соседнего потока"), true, 3205002, 3205003)})
	s.Step("a review whose author is on the second report page", replay.Req{Method: "PUT", Path: reviewsPath(reviewsIsuIsuPagedT, "/mine"),
		Auth: users[reviewsIsuIsuPaged].Bearer(), Want: 200, JSON: reviewsSave(nil, reviewsText("ведёт большой поток"), true, 3205006)})
	s.Await("verified and unverified", counters, reviewsIsuWait, reviewsFieldFrom(s, before, "data.verified", 2), reviewsIsuHosts...)
	verified := s.Step("counters", counters)
	s.Step("the verified author's view", replay.Req{Method: "GET", Path: reviewsPath(reviewsIsuIsuTeacher, ""), Auth: users[reviewsIsuIsuMember].Bearer(), Want: 200})
	s.Step("the unverified author's view", replay.Req{Method: "GET", Path: reviewsPath(reviewsIsuIsuTeacher, ""), Auth: users[reviewsIsuIsuStranger].Bearer(), Want: 200})
	s.Step("the moderator sees the state of the check", replay.Req{Method: "GET", Path: "/api/moderation/cases", Auth: ab, Want: 200})
	s.Step("the teacher is known through the flow cache", replay.Req{Method: "GET", Path: reviewsPath(reviewsIsuIsuDownT, ""), Auth: ab, Want: 200})

	// An edit of an unverified review makes it due again; the flow pages come from the cache this time.
	s.Step("the unverified author edits", replay.Req{Method: "PUT", Path: reviewsPath(reviewsIsuIsuTeacher, "/mine"),
		Auth: users[reviewsIsuIsuStranger].Bearer(), Want: 200, JSON: reviewsSave(nil, reviewsText("ведёт алгоритмы у соседнего потока, правка"), true, 3205002)})
	s.Await("unverified again", counters, reviewsIsuWait, reviewsFieldFrom(s, verified, "data.unverified", 0), reviewsIsuHosts...)

	s.Step("a members page without the report", replay.Req{Method: "PUT", Path: reviewsPath(reviewsIsuIsuMappingT, "/mine"),
		Auth: users[reviewsIsuIsuMapping].Bearer(), Want: 200, JSON: reviewsSave(nil, reviewsText("ведёт поток без списка"), true, 3205005)})
	s.Await("the mapping failure is recorded", credentials, reviewsIsuWait,
		reviewsItemField("data", "key", "ISU_KEYCLOAK_IDENTITY", "lastError", "MAPPING members/3205005 no-report"), reviewsIsuHosts...)
	s.Step("ISU answers 503", replay.Req{Method: "PUT", Path: reviewsPath(reviewsIsuIsuDownT, "/mine"),
		Auth: users[reviewsIsuIsuDown].Bearer(), Want: 200, JSON: reviewsSave(nil, reviewsText("ведёт поток, который ИСУ не отдаёт"), true, 3205004)})
	s.Await("the HTTP failure is recorded", credentials, reviewsIsuWait,
		reviewsItemField("data", "key", "ISU_KEYCLOAK_IDENTITY", "lastError", "HTTP 503 teachers/3205004"), reviewsIsuHosts...)
	s.Step("counters after the failures", counters)

	s.Step("an admin stores a cookie that no longer signs in", replay.Req{Method: "PUT", Path: "/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY",
		Auth: ab, JSON: map[string]any{"value": fake.IsuReviewsExpiredCookie}, Want: 200})
	s.Await("the cookie expired", credentials, reviewsIsuWait,
		reviewsItemField("data", "key", "ISU_KEYCLOAK_IDENTITY", "status", "EXPIRED"), reviewsIsuHosts...)
	s.Step("a review after the cookie expired", replay.Req{Method: "PUT", Path: reviewsPath(reviewsIsuIsuTeacher, "/mine"),
		Auth: users[reviewsIsuIsuLate].Bearer(), Want: 200, JSON: reviewsSave(nil, reviewsText("ведёт алгоритмы, отзыв после смены куки"), true, 3205001)})
	s.Await("it waits for a new cookie", counters, reviewsIsuWait, reviewsField("data.pending", "3"), reviewsIsuHosts...)
	s.Step("the expired cookie", credentials)
}
