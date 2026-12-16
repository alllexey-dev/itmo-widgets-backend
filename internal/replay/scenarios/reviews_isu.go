package scenarios

import (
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
	isuRevIsuAdmin    = 320535
	isuRevIsuMember   = 320536 // a member of flow 3205001, taught by 320540
	isuRevIsuStranger = 320537 // in no flow of 320540
	isuRevIsuDown     = 320538 // the schedule of the candidate flow answers 503
	isuRevIsuPaged    = 320539 // on the second report page of flow 3205006
	isuRevIsuMapping  = 320544 // the members page has no report
	isuRevIsuLate     = 320545 // writes after the cookie expired

	isuRevIsuTeacher  = 320540
	isuRevIsuDownT    = 320541
	isuRevIsuMappingT = 320542
	isuRevIsuPagedT   = 320543
)

// The job waits 2 s between two ISU requests, and a run reads up to two pages per candidate flow.
const revIsuWait = 90 * time.Second

var revIsuHosts = []string{"isu.ifmo.ru", "id.itmo.ru"}

func init() {
	replay.Register(replay.Scenario{Name: "reviews/isu-verification", Run: revIsuVerification})
}

// revField is a check of Await: the text at path of the answer is want.
func revField(path, want string) func(*replay.Resp) bool {
	return func(r *replay.Resp) bool {
		if r == nil || r.JSON == nil {
			return false
		}
		n := r.JSON.At(path)
		return n != nil && n.Text == want
	}
}

// revItemField is a check of Await: the item of the array at list whose key has the text keyValue has field = want.
func revItemField(list, key, keyValue, field, want string) func(*replay.Resp) bool {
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

func revIsuVerification(s *replay.S) {
	admin := revAdmin(s, isuRevIsuAdmin)
	ab := admin.Bearer()
	users := map[int]*replay.Actor{}
	for _, isu := range []int{isuRevIsuMember, isuRevIsuStranger, isuRevIsuDown, isuRevIsuPaged, isuRevIsuMapping, isuRevIsuLate} {
		users[isu] = s.User(isu)
		users[isu].Enroll()
	}
	credentials := replay.Req{Method: "GET", Path: "/api/admin/system/credentials", Auth: ab, Want: 200}
	counters := replay.Req{Method: "GET", Path: "/api/admin/reviews/verification", Auth: ab, Want: 200}
	s.Step("counters before", counters)
	s.Step("the cookie before", credentials)

	s.Step("a review before the cookie is there", replay.Req{Method: "PUT", Path: revPath(isuRevIsuTeacher, "/mine"),
		Auth: users[isuRevIsuMember].Bearer(), Want: 200, JSON: revSave("Алгоритмы", revText("ведёт алгоритмы"), true, 3205003, 3205001)})
	s.Await("without a cookie the check waits", counters, revIsuWait, revField("data.pending", "1"), revIsuHosts...)

	s.Step("an admin stores the cookie", replay.Req{Method: "PUT", Path: "/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY",
		Auth: ab, JSON: map[string]any{"value": fake.IsuReviewsCookie}, Want: 200})
	s.Await("the new cookie signs in", credentials, revIsuWait,
		revItemField("data", "key", "ISU_KEYCLOAK_IDENTITY", "status", "OK"), revIsuHosts...)
	// The postponed review is due again only in 6 hours; a save by its author makes it due at once.
	s.Step("the author saves again", replay.Req{Method: "PUT", Path: revPath(isuRevIsuTeacher, "/mine"),
		Auth: users[isuRevIsuMember].Bearer(), Want: 200, JSON: revSave("Алгоритмы", revText("ведёт алгоритмы"), false, 3205003, 3205001)})
	s.Step("a review by an author of no flow of the teacher", replay.Req{Method: "PUT", Path: revPath(isuRevIsuTeacher, "/mine"),
		Auth: users[isuRevIsuStranger].Bearer(), Want: 200, JSON: revSave(nil, revText("ведёт алгоритмы у соседнего потока"), true, 3205002, 3205003)})
	s.Step("a review whose author is on the second report page", replay.Req{Method: "PUT", Path: revPath(isuRevIsuPagedT, "/mine"),
		Auth: users[isuRevIsuPaged].Bearer(), Want: 200, JSON: revSave(nil, revText("ведёт большой поток"), true, 3205006)})
	s.Await("verified and unverified", counters, revIsuWait, revField("data.verified", "2"), revIsuHosts...)
	s.Step("counters", counters)
	s.Step("the verified author's view", replay.Req{Method: "GET", Path: revPath(isuRevIsuTeacher, ""), Auth: users[isuRevIsuMember].Bearer(), Want: 200})
	s.Step("the unverified author's view", replay.Req{Method: "GET", Path: revPath(isuRevIsuTeacher, ""), Auth: users[isuRevIsuStranger].Bearer(), Want: 200})
	s.Step("the moderator sees the state of the check", replay.Req{Method: "GET", Path: "/api/moderation/cases", Auth: ab, Want: 200})
	s.Step("the teacher is known through the flow cache", replay.Req{Method: "GET", Path: revPath(isuRevIsuDownT, ""), Auth: ab, Want: 200})

	// An edit of an unverified review makes it due again; the flow pages come from the cache this time.
	s.Step("the unverified author edits", replay.Req{Method: "PUT", Path: revPath(isuRevIsuTeacher, "/mine"),
		Auth: users[isuRevIsuStranger].Bearer(), Want: 200, JSON: revSave(nil, revText("ведёт алгоритмы у соседнего потока, правка"), true, 3205002)})
	s.Await("unverified again", counters, revIsuWait, revField("data.unverified", "1"), revIsuHosts...)

	s.Step("a members page without the report", replay.Req{Method: "PUT", Path: revPath(isuRevIsuMappingT, "/mine"),
		Auth: users[isuRevIsuMapping].Bearer(), Want: 200, JSON: revSave(nil, revText("ведёт поток без списка"), true, 3205005)})
	s.Await("the mapping failure is recorded", credentials, revIsuWait,
		revItemField("data", "key", "ISU_KEYCLOAK_IDENTITY", "lastError", "MAPPING members/3205005 no-report"), revIsuHosts...)
	s.Step("ISU answers 503", replay.Req{Method: "PUT", Path: revPath(isuRevIsuDownT, "/mine"),
		Auth: users[isuRevIsuDown].Bearer(), Want: 200, JSON: revSave(nil, revText("ведёт поток, который ИСУ не отдаёт"), true, 3205004)})
	s.Await("the HTTP failure is recorded", credentials, revIsuWait,
		revItemField("data", "key", "ISU_KEYCLOAK_IDENTITY", "lastError", "HTTP 503 teachers/3205004"), revIsuHosts...)
	s.Step("counters after the failures", counters)

	s.Step("an admin stores a cookie that no longer signs in", replay.Req{Method: "PUT", Path: "/api/admin/system/credentials/ISU_KEYCLOAK_IDENTITY",
		Auth: ab, JSON: map[string]any{"value": fake.IsuReviewsExpiredCookie}, Want: 200})
	s.Await("the cookie expired", credentials, revIsuWait,
		revItemField("data", "key", "ISU_KEYCLOAK_IDENTITY", "status", "EXPIRED"), revIsuHosts...)
	s.Step("a review after the cookie expired", replay.Req{Method: "PUT", Path: revPath(isuRevIsuTeacher, "/mine"),
		Auth: users[isuRevIsuLate].Bearer(), Want: 200, JSON: revSave(nil, revText("ведёт алгоритмы, отзыв после смены куки"), true, 3205001)})
	s.Await("it waits for a new cookie", counters, revIsuWait, revField("data.pending", "3"), revIsuHosts...)
	s.Step("the expired cookie", credentials)
}
