package schedule

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	viewerISU   = 100001
	otherISU    = 200002
	webToken    = "iwc_web-token"
	agentToken  = "iwc_agent-token"
	mcpToken    = "iwc_mcp-token"
	everyScope  = "sport_read,schedule_read,reviews_read,links_read,profile_read,friends_read,sport_write"
	scheduleAPI = "/api/schedule"
)

type api struct {
	t      *testing.T
	w      *world
	m      *Module
	s      *apitest.Server
	viewer uuid.UUID
}

// newAPI serves the module with the viewer enrolled as a user whose schedule and sport are shared with nobody, and
// the web, agent and MCP connections of the viewer; agent and MCP hold every scope but `user`.
func newAPI(t *testing.T) *api {
	t.Helper()
	w := newWorld(pgtest.New(t))
	m := New(w.deps(clock.Default()))
	s := apitest.New(t, m)
	a := &api{t: t, w: w, m: m, s: s, viewer: s.Enroll(viewerISU)}
	w.personWithID(t, a.viewer, viewerISU, wire.SharingVisibilityNobody)
	s.Connections.Add(webToken, &auth.Connection{UserID: a.viewer, ConnectionID: uuid.New(), Client: "web", Scopes: []string{"user"}})
	for token, client := range map[string]string{agentToken: "agent", mcpToken: "mcp"} {
		s.Connections.Add(token, &auth.Connection{UserID: a.viewer, ConnectionID: uuid.New(), Client: client,
			Scopes: strings.Split(everyScope, ",")})
	}
	return a
}

var (
	from = date("2026-09-08")
	to   = from.AddDays(1)
)

func securityLesson(pairID int64, d jsonx.LocalDate) wire.LessonDto {
	return wire.LessonDto{
		PairID: pairID, Date: d, Start: at("09:00"), End: at("10:30"), Type: "Лекция", TypeID: 1,
		Note: ptr(fmt.Sprintf("Synthetic note %d", pairID)), SubjectName: fmt.Sprintf("Synthetic subject %d", pairID),
		SubjectID: 100 + pairID, GroupName: "M3100", FlowID: 200 + pairID, FlowTypeID: 2, TeacherISU: ptr(int64(300001)),
		TeacherFio: ptr("Synthetic teacher"), Room: ptr("101"), Building: ptr("Synthetic building"), BuildingID: ptr(1),
		MainBuildingID: ptr(13), Format: "Очный", FormatID: 1,
	}
}

func (a *api) do(method, target string, body any, with ...apitest.With) *apitest.Result {
	a.t.Helper()
	return a.s.Do(a.t, method, target, body, with...)
}

func (a *api) asViewer() apitest.With { return apitest.Bearer(viewerISU) }

func (a *api) stored(isu int) []wire.LessonDto {
	a.t.Helper()
	ls, err := a.m.svc.store.lessonsOf(context.Background(), isu, from.AddDays(-30), from.AddDays(60))
	if err != nil {
		a.t.Fatal(err)
	}
	return dtos(ls)
}

func status(t *testing.T, r *apitest.Result, want int, code string) {
	t.Helper()
	if r.Status != want {
		t.Fatalf("status %d, want %d: %s", r.Status, want, r.Body)
	}
	if got := r.ErrorCode(t); got != code {
		t.Fatalf("error code %q, want %q: %s", got, code, r.Body)
	}
}

func sameJSON(t *testing.T, want, got any) {
	t.Helper()
	x, err := jsonx.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	y, err := jsonx.Marshal(got)
	if err != nil {
		t.Fatal(err)
	}
	if err := contract.Equal(x, y); err != nil {
		t.Fatal(err)
	}
}

func TestAnonymousSyncReachesNothing(t *testing.T) {
	a := newAPI(t)
	r := a.do(http.MethodPost, scheduleAPI+"/lessons/sync",
		wire.LessonSyncRequest{Lessons: []wire.LessonDto{securityLesson(50, from)}, From: from, To: to})

	status(t, r, http.StatusUnauthorized, "unauthorized")
	if got := a.stored(viewerISU); len(got) != 0 {
		t.Fatalf("stored %+v", got)
	}
}

func TestSyncBindsEveryLessonToTheAuthenticatedOwner(t *testing.T) {
	a := newAPI(t)
	a.w.person(t, otherISU, wire.SharingVisibilityAll)
	second := securityLesson(51, to)
	second.TeacherISU, second.TeacherFio, second.Note, second.Room, second.Building = nil, nil, nil, nil, nil
	second.BuildingID, second.MainBuildingID = nil, nil
	lessons := []wire.LessonDto{securityLesson(50, from), second}
	raw, err := jsonx.Marshal(wire.LessonSyncRequest{Lessons: lessons, From: from, To: to})
	if err != nil {
		t.Fatal(err)
	}
	var body map[string]any
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatal(err)
	}
	other := "00000000-0000-0000-0000-000000200002"
	body["isu"], body["userIsu"], body["userId"] = otherISU, otherISU, other
	for _, l := range body["lessons"].([]any) {
		l := l.(map[string]any)
		l["userIsu"], l["isu"], l["userId"] = otherISU, otherISU, other
	}

	r := a.do(http.MethodPost, fmt.Sprintf("%s/lessons/sync?isu=%d&userIsu=%d&userId=%s", scheduleAPI, otherISU, otherISU, other),
		body, a.asViewer())

	status(t, r, http.StatusOK, "")
	sameJSON(t, lessons, a.stored(viewerISU))
	if got := a.stored(otherISU); len(got) != 0 {
		t.Fatalf("the other user got %+v", got)
	}
}

func TestTheOwnerCanSubmitAnEmptySnapshotForTheRange(t *testing.T) {
	a := newAPI(t)
	a.do(http.MethodPost, scheduleAPI+"/lessons/sync",
		wire.LessonSyncRequest{Lessons: []wire.LessonDto{securityLesson(50, from)}, From: from, To: to}, a.asViewer())

	r := a.do(http.MethodPost, scheduleAPI+"/lessons/sync", wire.LessonSyncRequest{Lessons: []wire.LessonDto{}, From: from, To: to},
		a.asViewer())

	status(t, r, http.StatusOK, "")
	if got := a.stored(viewerISU); len(got) != 0 {
		t.Fatalf("stored %+v", got)
	}
}

func TestScheduleReadsUseTheOwnerAudienceAndNeverRequireReciprocalSharing(t *testing.T) {
	for _, vis := range []wire.SharingVisibility{wire.SharingVisibilityAll, wire.SharingVisibilityFriends, wire.SharingVisibilityNobody} {
		for _, relation := range []string{"SELF", "FRIEND", "STRANGER"} {
			t.Run(string(vis)+"/"+relation, func(t *testing.T) {
				a := newAPI(t)
				ownerISU := otherISU
				if relation == "SELF" {
					ownerISU = viewerISU
					a.w.byISU[viewerISU].Privacy.ScheduleVisibility = vis
				} else {
					a.w.person(t, otherISU, vis)
					if relation == "FRIEND" {
						a.w.befriend(viewerISU, otherISU)
					}
				}
				lessons := []wire.LessonDto{securityLesson(50, from), securityLesson(51, to)}
				if err := a.m.svc.syncLessons(context.Background(), ownerISU, from, to,
					[]lesson{{ownerISU, lessons[0]}, {ownerISU, lessons[1]}}); err != nil {
					t.Fatal(err)
				}
				allowed := relation == "SELF" || vis == wire.SharingVisibilityAll ||
					vis == wire.SharingVisibilityFriends && relation == "FRIEND"

				r := a.do(http.MethodGet, fmt.Sprintf("%s/lessons/user/%d?from=%s&to=%s", scheduleAPI, ownerISU, from, to), nil,
					a.asViewer())

				if !allowed {
					status(t, r, http.StatusForbidden, "permission_denied")
					return
				}
				status(t, r, http.StatusOK, "")
				var got []wire.LessonDto
				r.Data(t, &got)
				sameJSON(t, lessons, got)
				if relation != "SELF" && a.w.byISU[viewerISU].Privacy.ScheduleVisibility != wire.SharingVisibilityNobody {
					t.Fatal("the viewer's settings changed")
				}
			})
		}
	}
}

// privateFields are what a friend's user object never carries.
var privateFields = []string{"settings", "scheduleVisibility", "sportVisibility", "userId", "id"}

func TestFriendsOnALessonAreTheViewersAndOmitPrivateFields(t *testing.T) {
	a := newAPI(t)
	friend := a.w.person(t, 300003, wire.SharingVisibilityFriends)
	a.w.befriend(viewerISU, friend.ISU)
	for _, isu := range []int{viewerISU, friend.ISU} {
		addLesson(t, a.w, isu, 50, from, "09:00")
	}

	r := a.do(http.MethodGet, scheduleAPI+"/lessons/50/friends?date="+from.String(), nil, a.asViewer())

	status(t, r, http.StatusOK, "")
	var got []map[string]any
	r.Data(t, &got)
	if len(got) != 1 || got[0]["relationship"] != "FRIENDS" {
		t.Fatalf("friends %s", r.Body)
	}
	user := got[0]["user"].(map[string]any)
	if user["isu"] != float64(friend.ISU) || user["name"] != "Synthetic user" ||
		user["capabilities"].(map[string]any)["canViewSchedule"] != true {
		t.Fatalf("user %v", user)
	}
	for _, f := range privateFields {
		if _, ok := user[f]; ok {
			t.Fatalf("the friend carries %s", f)
		}
	}
}

func TestBadScheduleParameters(t *testing.T) {
	a := newAPI(t)
	for _, c := range []struct {
		target string
		status int
		code   string
	}{
		{"/lessons/50/friends", http.StatusBadRequest, "invalid_request"},
		{"/lessons/50/friends?date=", http.StatusBadRequest, "invalid_request"},
		{"/lessons/50/friends?date=2026-13-01", http.StatusBadRequest, "invalid_request"},
		{"/lessons/x/friends?date=2026-09-08", http.StatusBadRequest, "invalid_request"},
		{"/lessons/user/200002?from=2026-09-08", http.StatusBadRequest, "invalid_request"},
		{"/lessons/user/200002?from=2026-09-08&to=09.09.2026", http.StatusBadRequest, "invalid_request"},
		{"/friends?date=2026-13-01", http.StatusBadRequest, "invalid_request"},
		// The unrestricted participant list no longer exists.
		{"/lessons/50/users", http.StatusNotFound, "not_found"},
	} {
		r := a.do(http.MethodGet, scheduleAPI+c.target, nil, a.asViewer())
		if r.Status != c.status || r.ErrorCode(t) != c.code {
			t.Errorf("%s: %d %s", c.target, r.Status, r.Body)
		}
	}
}

func TestFriendsOfADayReachTheBearerAndTheWebConnection(t *testing.T) {
	a := newAPI(t)
	friend := a.w.person(t, 300003, wire.SharingVisibilityFriends)
	a.w.befriend(viewerISU, friend.ISU)
	addLesson(t, a.w, friend.ISU, 50, from, "09:00")

	r := a.do(http.MethodGet, scheduleAPI+"/friends?date="+from.String(), nil, a.asViewer())

	status(t, r, http.StatusOK, "")
	var got []map[string]any
	r.Data(t, &got)
	if len(got) != 1 {
		t.Fatalf("days %s", r.Body)
	}
	var keys []string
	for k := range got[0] {
		keys = append(keys, k)
	}
	if len(keys) != 2 || got[0]["user"] == nil || got[0]["lessons"] == nil {
		t.Fatalf("day %v", got[0])
	}
	user := got[0]["user"].(map[string]any)
	if user["isu"] != float64(friend.ISU) || got[0]["lessons"].([]any)[0].(map[string]any)["pairId"] != float64(50) {
		t.Fatalf("day %v", got[0])
	}
	for _, f := range privateFields {
		if _, ok := user[f]; ok {
			t.Fatalf("the friend carries %s", f)
		}
	}

	// Today in Moscow is 2026-10-05, a day without lessons.
	r = a.do(http.MethodGet, scheduleAPI+"/friends", nil, apitest.Header("Cookie", auth.CookieName+"="+webToken))
	status(t, r, http.StatusOK, "")
	if !reflect.DeepEqual(r.Body, []byte(`{"success":true,"data":[],"error":null}`)) {
		t.Fatalf("body %s", r.Body)
	}
}

func TestFriendsOfADayAreDeniedToAnAgentAndAnMCPServer(t *testing.T) {
	a := newAPI(t)
	for _, token := range []string{agentToken, mcpToken} {
		r := a.do(http.MethodGet, scheduleAPI+"/friends", nil, apitest.Authorization("Bearer "+token))
		status(t, r, http.StatusForbidden, "access_denied")
	}
	if a.w.friendCalls.Load() != 0 {
		t.Fatal("friends were read")
	}
}

func TestAnonymousScheduleReadsReachNothing(t *testing.T) {
	a := newAPI(t)
	for _, target := range []string{
		"/lessons/user/200002?from=2026-09-08&to=2026-09-09",
		"/lessons/50/friends?date=2026-09-08",
		"/friends?date=2026-09-08",
		// Parameters are read after the authentication check.
		"/lessons/x/friends",
	} {
		status(t, a.do(http.MethodGet, scheduleAPI+target, nil), http.StatusUnauthorized, "unauthorized")
	}
	if a.w.friendCalls.Load() != 0 || a.w.usersCalls.Load() != 0 {
		t.Fatal("friends or users were read")
	}
}

// fixtureUsers are the user objects of the friendsOnDay fixture by ISU.
func fixtureUsers(t *testing.T) (map[int]wire.UserData, [][]wire.LessonDto) {
	t.Helper()
	var env struct {
		Data []wire.FriendDay `json:"data"`
	}
	if err := jsonx.Unmarshal(contract.Read(t, "http/schedule/friendsOnDay.json"), &env); err != nil {
		t.Fatal(err)
	}
	users := map[int]wire.UserData{}
	var lessons [][]wire.LessonDto
	for _, d := range env.Data {
		users[d.User.ISU] = d.User
		lessons = append(lessons, d.Lessons)
	}
	return users, lessons
}

func golden(t *testing.T, file string, r *apitest.Result) {
	t.Helper()
	if r.Status != http.StatusOK {
		t.Fatalf("%s: status %d: %s", file, r.Status, r.Body)
	}
	if err := contract.Equal(contract.Read(t, file), r.Body); err != nil {
		t.Fatalf("%s: %v\n%s", file, err, r.Body)
	}
}

func TestGoldenScheduleResponses(t *testing.T) {
	a := newAPI(t)
	users, lessons := fixtureUsers(t)
	for _, isu := range []int{100002, 100003} {
		a.w.personWithID(t, a.s.Enroll(isu), isu, wire.SharingVisibilityFriends)
		a.w.befriend(viewerISU, isu)
		a.w.data[isu] = users[isu]
	}
	request := contract.Read(t, "requests/LessonSyncRequest.json")

	golden(t, "http/schedule/syncLessons.json", a.do(http.MethodPost, scheduleAPI+"/lessons/sync", request, a.asViewer()))
	golden(t, "http/schedule/syncLessons.json", a.do(http.MethodPost, scheduleAPI+"/lessons/sync", request, apitest.Bearer(100002)))
	only := wire.LessonSyncRequest{Lessons: lessons[1], From: date("2026-10-05"), To: date("2026-10-11")}
	golden(t, "http/schedule/syncLessons.json", a.do(http.MethodPost, scheduleAPI+"/lessons/sync", only, apitest.Bearer(100003)))

	golden(t, "http/schedule/userLessons.json",
		a.do(http.MethodGet, scheduleAPI+"/lessons/user/100002?from=2026-10-05&to=2026-10-11", nil, a.asViewer()))
	golden(t, "http/schedule/friendsOnLesson.json",
		a.do(http.MethodGet, scheduleAPI+"/lessons/3000002/friends?date=2026-10-06", nil, a.asViewer()))
	golden(t, "http/schedule/friendsOnDay.json", a.do(http.MethodGet, scheduleAPI+"/friends?date=2026-10-06", nil, a.asViewer()))
}
