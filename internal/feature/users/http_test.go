package users

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	viewerISU = 100001
	ownerISU  = 100002
)

var (
	sent      = time.Date(2026, 9, 15, 9, 0, 0, 0, time.UTC)
	audiences = []wire.SharingVisibility{wire.SharingVisibilityAll, wire.SharingVisibilityFriends, wire.SharingVisibilityNobody}
	relations = []wire.RelationshipState{wire.RelationshipStateNone, wire.RelationshipStateOutgoing, wire.RelationshipStateIncoming, wire.RelationshipStateFriends}
	sentWire  = "2026-09-15T09:00:00Z"
	nowWire   = "2026-09-15T10:00:00Z"
)

func visible(audience wire.SharingVisibility, state wire.RelationshipState) bool {
	return audience == wire.SharingVisibilityAll || (audience == wire.SharingVisibilityFriends && state == wire.RelationshipStateFriends)
}

// object is the response's data decoded loosely, to check which keys a body has.
func object(t *testing.T, res *apitest.Result) map[string]any {
	t.Helper()
	var body struct {
		Data map[string]any `json:"data"`
	}
	res.Decode(t, &body)
	return body.Data
}

func (f *fixture) get(t *testing.T, path string) *apitest.Result {
	t.Helper()
	return f.srv.Do(t, http.MethodGet, path, nil, apitest.Bearer(viewerISU))
}

func (f *fixture) profile(t *testing.T, isu int) wire.UserProfile {
	t.Helper()
	res := f.get(t, fmt.Sprintf("/api/users/%d", isu))
	if res.Status != http.StatusOK {
		t.Fatalf("profile %d: %d %s", isu, res.Status, res.Body)
	}
	var p wire.UserProfile
	res.Data(t, &p)
	return p
}

func (f *fixture) setAudiences(t *testing.T, id uuid.UUID, schedule, sport, friends wire.SharingVisibility) {
	t.Helper()
	f.exec(t, `UPDATE user_settings SET schedule_visibility = $2, sport_visibility = $3, friends_visibility = $4 WHERE user_id = $1`,
		id, string(schedule), string(sport), string(friends))
}

func (f *fixture) users(t *testing.T) int {
	t.Helper()
	var n int
	f.scalar(t, &n, `SELECT count(*) FROM users`)
	return n
}

func requestedAt(p wire.UserProfile) string {
	if p.RequestedAt == nil {
		return ""
	}
	return p.RequestedAt.UTC().Format(time.RFC3339)
}

func wantRequestedAt(state wire.RelationshipState) string {
	if state == wire.RelationshipStateOutgoing || state == wire.RelationshipStateIncoming {
		return sentWire
	}
	return ""
}

func TestProfileCapabilitiesFollowTheOwnersAudienceAndTheRelationNotTheViewers(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{schedule: wire.SharingVisibilityNobody, sport: wire.SharingVisibilityNobody})
	owner := f.insert(t, ownerISU, userOpts{name: "Synthetic user"})
	for _, state := range relations {
		f.social.set(viewerISU, ownerISU, state, sent)
		for _, schedule := range audiences {
			for _, sport := range audiences {
				f.setAudiences(t, owner, schedule, sport, wire.SharingVisibilityFriends)
				res := f.get(t, fmt.Sprintf("/api/users/%d", ownerISU))
				var p wire.UserProfile
				res.Data(t, &p)
				if p.Relationship != state || requestedAt(p) != wantRequestedAt(state) || p.User.ISU != ownerISU ||
					p.User.Capabilities.CanViewSchedule != visible(schedule, state) || p.User.Capabilities.CanViewSport != visible(sport, state) {
					t.Fatalf("%s %s %s: %s", state, schedule, sport, res.Body)
				}
				user := object(t, res)["user"].(map[string]any)
				for _, key := range []string{"settings", "id", "scheduleVisibility", "sportVisibility", "friendsVisibility", "email"} {
					if _, ok := user[key]; ok {
						t.Fatalf("%s leaks: %s", key, res.Body)
					}
				}
			}
		}
	}
}

func TestSelfProfileKeepsSelfAccessButIsNeverAFriend(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{schedule: wire.SharingVisibilityNobody, sport: wire.SharingVisibilityNobody, friends: wire.SharingVisibilityNobody})
	p := f.profile(t, viewerISU)
	if p.Relationship != wire.RelationshipStateNone || p.RequestedAt != nil ||
		p.User.Capabilities != (wire.UserCapabilities{CanViewSchedule: true, CanViewSport: true, CanViewFriends: true}) {
		t.Fatalf("%+v", p)
	}
}

func TestADeletedAccountPlaceholderAnswersWithEveryCapabilityOff(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{})
	f.insert(t, -7, userOpts{schedule: wire.SharingVisibilityNobody, sport: wire.SharingVisibilityNobody, friends: wire.SharingVisibilityNobody})
	p := f.profile(t, -7)
	if p.User.ISU != -7 || p.User.Capabilities != (wire.UserCapabilities{}) || p.User.Name != "" {
		t.Fatalf("%+v", p)
	}
}

func TestUnknownAndInvalidTargetProfilesCreateNoUser(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{})
	for _, c := range []struct {
		path    string
		status  int
		code    apierr.Code
		message string
	}{
		{"/api/users/999999", 404, apierr.NotFound, "User not found with isu: 999999"},
		{"/api/users/0", 400, apierr.InvalidRequestData, "ISU must not be zero"},
		{"/api/users/abc", 400, apierr.InvalidRequest, ""},
		{"/api/users/999999/friends", 404, apierr.NotFound, "User not found with isu: 999999"},
		{"/api/users/0/friends", 400, apierr.InvalidRequestData, "ISU must be positive"},
		{"/api/users/-7/friends", 400, apierr.InvalidRequestData, "ISU must be positive"},
	} {
		res := f.get(t, c.path)
		if res.Status != c.status || res.ErrorCode(t) != string(c.code) || (c.message != "" && !strings.Contains(string(res.Body), c.message)) {
			t.Errorf("%s: %d %s", c.path, res.Status, res.Body)
		}
	}
	if n := f.users(t); n != 1 {
		t.Fatalf("%d users", n)
	}
}

func (f *fixture) lookup(t *testing.T, body string) *apitest.Result {
	t.Helper()
	return f.srv.Do(t, http.MethodPost, "/api/users/lookup", body, apitest.Bearer(viewerISU))
}

func TestLookupOmitsUnknownISUsDeduplicatesKeepsOrderAndComputesCapabilities(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{schedule: wire.SharingVisibilityNobody})
	f.insert(t, ownerISU, userOpts{})
	f.social.set(viewerISU, ownerISU, wire.RelationshipStateIncoming, sent)
	res := f.lookup(t, `{"isus":[999999,100002,100001,100002]}`)
	var out wire.UserLookupResponse
	res.Data(t, &out)
	if res.Status != 200 || len(out.Users) != 2 || out.Users[0].User.ISU != ownerISU || out.Users[0].Relationship != wire.RelationshipStateIncoming ||
		out.Users[0].User.Capabilities.CanViewSchedule || out.Users[1].User.ISU != viewerISU || !out.Users[1].User.Capabilities.CanViewSport ||
		!out.Users[1].User.Capabilities.CanViewSchedule {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	if n := f.users(t); n != 2 {
		t.Fatalf("%d users", n)
	}
}

func TestAnEmptyLookupSucceedsAndFiftyISUsAreAllowed(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{})
	res := f.lookup(t, `{"isus":[]}`)
	if users, ok := object(t, res)["users"].([]any); res.Status != 200 || !ok || len(users) != 0 {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	isus := make([]string, 50)
	for i := range isus {
		isus[i] = fmt.Sprint(100001 + i)
	}
	res = f.lookup(t, `{"isus":[`+strings.Join(isus, ",")+`]}`)
	var out wire.UserLookupResponse
	res.Data(t, &out)
	if res.Status != 200 || len(out.Users) != 1 {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}

func TestAMalformedLookupFailsBeforeReadingAnyUser(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{})
	invalid := []string{
		"{}", "null", "[]", `{"isus":null}`, `{"isus":[null]}`, `{"isus":[0]}`, `{"isus":[-1]}`, `{"isus":[1.2]}`,
		`{"isus":["100002"]}`, `{"isus":[true]}`, `{"isus":[2147483648]}`, `{"isus":{}}`,
		// The size is checked before the duplicates go.
		`{"isus":[` + strings.TrimSuffix(strings.Repeat("100002,", 51), ",") + `]}`,
	}
	for _, body := range invalid {
		if res := f.lookup(t, body); res.Status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, res.Status, res.Body)
		}
	}
	if len(f.social.reads) != 0 {
		t.Fatalf("%v", f.social.reads)
	}
}

func TestFriendsAudienceIsCheckedBeforeTheListIsReadAndProfilesUseTheViewersAccess(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{friends: wire.SharingVisibilityNobody})
	owner := f.insert(t, ownerISU, userOpts{})
	f.insert(t, 100003, userOpts{schedule: wire.SharingVisibilityFriends, sport: wire.SharingVisibilityFriends})
	// The owner knows the third user; the viewer does not.
	f.social.set(ownerISU, 100003, wire.RelationshipStateFriends, sent)
	for _, state := range relations {
		f.social.set(viewerISU, ownerISU, state, sent)
		for _, audience := range audiences {
			f.setAudiences(t, owner, wire.SharingVisibilityFriends, wire.SharingVisibilityFriends, audience)
			allowed := visible(audience, state)
			if p := f.profile(t, ownerISU); p.User.Capabilities.CanViewFriends != allowed {
				t.Fatalf("%s %s: %+v", state, audience, p)
			}
			f.social.reads = map[string]int{}
			res := f.get(t, fmt.Sprintf("/api/users/%d/friends", ownerISU))
			if !allowed {
				if res.Status != 403 || res.ErrorCode(t) != string(apierr.PermissionDenied) || !strings.Contains(string(res.Body), "Friends are private") ||
					f.social.reads["Friends"] != 0 {
					t.Fatalf("%s %s: %d %s %v", state, audience, res.Status, res.Body, f.social.reads)
				}
				continue
			}
			var list []wire.UserProfile
			res.Data(t, &list)
			// A friend viewer finds itself in the list too.
			want := 1
			if state == wire.RelationshipStateFriends {
				want = 2
			}
			third := slices.IndexFunc(list, func(p wire.UserProfile) bool { return p.User.ISU == 100003 })
			if res.Status != 200 || len(list) != want || third < 0 || list[third].Relationship != wire.RelationshipStateNone ||
				list[third].User.Capabilities.CanViewSchedule || list[third].User.Capabilities.CanViewSport {
				t.Fatalf("%s %s: %d %s", state, audience, res.Status, res.Body)
			}
		}
	}
}

func TestOwnFriendsListIsOpenToItsOwnerWhateverTheAudience(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{friends: wire.SharingVisibilityNobody})
	res := f.get(t, fmt.Sprintf("/api/users/%d/friends", viewerISU))
	if res.Status != 200 || string(res.Body) == "" || !strings.Contains(string(res.Body), `"data":[]`) {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}

func TestFriendshipListsWrapProfilesForTheViewer(t *testing.T) {
	f := setup(t)
	viewer := f.insert(t, viewerISU, userOpts{})
	f.insert(t, ownerISU, userOpts{})
	ctx := context.Background()
	for _, c := range []struct {
		state wire.RelationshipState
		list  func(context.Context, uuid.UUID) ([]wire.UserProfile, error)
	}{
		{wire.RelationshipStateFriends, f.s.Friends},
		{wire.RelationshipStateIncoming, f.s.Incoming},
		{wire.RelationshipStateOutgoing, f.s.Outgoing},
	} {
		f.social.set(viewerISU, ownerISU, c.state, sent)
		list, err := c.list(ctx, viewer)
		if err != nil || len(list) != 1 || list[0].Relationship != c.state || requestedAt(list[0]) != wantRequestedAt(c.state) ||
			list[0].User.Capabilities.CanViewSport != (c.state == wire.RelationshipStateFriends) {
			t.Fatalf("%s: %+v %v", c.state, list, err)
		}
	}
}

func TestActionsAnswerTheResultingProfile(t *testing.T) {
	f := setup(t)
	viewer := f.insert(t, viewerISU, userOpts{})
	f.insert(t, ownerISU, userOpts{})
	ctx := context.Background()
	act := func(action ports.ProfileAction) (wire.UserProfile, error) {
		return f.s.Act(ctx, viewer, ownerISU, action)
	}
	expect := func(action ports.ProfileAction, state wire.RelationshipState, schedule bool) {
		t.Helper()
		p, err := act(action)
		if err != nil || p.Relationship != state || p.User.ISU != ownerISU || p.User.Capabilities.CanViewSchedule != schedule {
			t.Fatalf("%s: %+v %v", action, p, err)
		}
	}
	conflict := func(action ports.ProfileAction) {
		t.Helper()
		if _, err := act(action); apierr.From(err).Code != apierr.BusinessRule {
			t.Fatalf("%s: %v", action, err)
		}
	}
	expect(ports.ProfileActionRequest, wire.RelationshipStateOutgoing, false)
	conflict(ports.ProfileActionAccept)
	conflict(ports.ProfileActionReject)
	expect(ports.ProfileActionCancel, wire.RelationshipStateNone, false)
	f.social.set(viewerISU, ownerISU, wire.RelationshipStateIncoming, sent)
	expect(ports.ProfileActionReject, wire.RelationshipStateNone, false)
	f.social.set(viewerISU, ownerISU, wire.RelationshipStateIncoming, sent)
	expect(ports.ProfileActionAccept, wire.RelationshipStateFriends, true)
	expect(ports.ProfileActionRemove, wire.RelationshipStateNone, false)
}

func TestARequestSentAgainCarriesTheTimeOfTheNewRequest(t *testing.T) {
	f := setup(t)
	viewer := f.insert(t, viewerISU, userOpts{})
	owner := f.insert(t, ownerISU, userOpts{})
	ctx := context.Background()
	f.social.set(viewerISU, ownerISU, wire.RelationshipStateOutgoing, sent)
	// A retry keeps the pending request and its time.
	if p, _ := f.s.Act(ctx, viewer, ownerISU, ports.ProfileActionRequest); requestedAt(p) != sentWire {
		t.Fatalf("%+v", p)
	}
	if p, _ := f.s.Act(ctx, viewer, ownerISU, ports.ProfileActionCancel); p.Relationship != wire.RelationshipStateNone || p.RequestedAt != nil {
		t.Fatalf("%+v", p)
	}
	if p, _ := f.s.Act(ctx, viewer, ownerISU, ports.ProfileActionRequest); p.Relationship != wire.RelationshipStateOutgoing || requestedAt(p) != nowWire {
		t.Fatalf("%+v", p)
	}
	f.social.set(viewerISU, ownerISU, wire.RelationshipStateIncoming, sent)
	if p, _ := f.s.Act(ctx, viewer, ownerISU, ports.ProfileActionReject); p.RequestedAt != nil {
		t.Fatalf("%+v", p)
	}
	if p, _ := f.s.Act(ctx, owner, viewerISU, ports.ProfileActionRequest); requestedAt(p) != nowWire {
		t.Fatalf("%+v", p)
	}
	if p := f.profile(t, ownerISU); p.Relationship != wire.RelationshipStateIncoming || requestedAt(p) != nowWire {
		t.Fatalf("%+v", p)
	}
}

func TestPushesAreHandedOverOnlyAfterTheCommit(t *testing.T) {
	f := setup(t)
	viewer := f.insert(t, viewerISU, userOpts{})
	f.insert(t, ownerISU, userOpts{})
	ctx := context.Background()
	if _, err := f.s.Act(ctx, viewer, ownerISU, ports.ProfileActionRequest); err != nil {
		t.Fatal(err)
	}
	got := f.delivered()
	if len(got) != 1 || got[0].ActorISU != viewerISU || got[0].Event != wire.FriendshipEventRequestReceived || f.social.inTx[0] {
		t.Fatalf("%+v %v", got, f.social.inTx)
	}
	// A change that rolls back owes nothing: here the target is no user, so the answer fails after the mutation.
	if _, err := f.s.Act(ctx, viewer, 999999, ports.ProfileActionRequest); apierr.From(err).Code != apierr.NotFound {
		t.Fatal(err)
	}
	if got := f.delivered(); len(got) != 1 {
		t.Fatalf("%+v", got)
	}
	// A failed delivery is logged and the change stands.
	f.social.failMu = fmt.Errorf("fcm down")
	f.social.set(viewerISU, ownerISU, wire.RelationshipStateIncoming, sent)
	if p, err := f.s.Act(ctx, viewer, ownerISU, ports.ProfileActionAccept); err != nil || p.Relationship != wire.RelationshipStateFriends {
		t.Fatalf("%+v %v", p, err)
	}
	if got := f.delivered(); len(got) != 2 || got[1].Event != wire.FriendshipEventRequestAccepted {
		t.Fatalf("%+v", got)
	}
}

func TestBirthdayReachesOnlyItsOwnerAndTheFriendsItIsSharedWith(t *testing.T) {
	friends, nobody := wire.SharingVisibilityFriends, wire.SharingVisibilityNobody
	for _, audience := range []*wire.SharingVisibility{&friends, &nobody, nil} {
		for _, relation := range []string{"self", "friend", "stranger"} {
			f := setup(t)
			ownerOpts := userOpts{birthday: str("02-29"), birthdayVisibility: audience, schedule: wire.SharingVisibilityAll}
			isu := ownerISU
			if relation == "self" {
				isu = viewerISU
			} else {
				f.insert(t, viewerISU, userOpts{})
			}
			f.insert(t, isu, ownerOpts)
			if relation == "friend" {
				f.social.set(viewerISU, ownerISU, wire.RelationshipStateFriends, sent)
			}
			res := f.get(t, fmt.Sprintf("/api/users/%d", isu))
			user := object(t, res)["user"].(map[string]any)
			want := any(nil)
			if relation == "self" || (audience != nil && *audience == friends && relation == "friend") {
				want = "02-29"
			}
			got, present := user["birthday"]
			if !present || got != want {
				t.Errorf("%v %s: %s", audience, relation, res.Body)
			}
			if _, ok := user["birthdayVisibility"]; ok {
				t.Errorf("leaks the audience: %s", res.Body)
			}
		}
	}
}

func TestOwnDataReportsSelfAccessAndTheBirthdayWhateverTheAudience(t *testing.T) {
	f := setup(t)
	viewer := f.insert(t, viewerISU, userOpts{schedule: wire.SharingVisibilityNobody, sport: wire.SharingVisibilityNobody, friends: wire.SharingVisibilityNobody})
	res := f.get(t, "/api/users/me/data")
	data := object(t, res)
	if b, ok := data["birthday"]; res.Status != 200 || !ok || b != nil {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	for _, key := range []string{"settings", "scheduleVisibility", "sportVisibility"} {
		if _, ok := data[key]; ok {
			t.Fatalf("%s: %s", key, res.Body)
		}
	}
	var me wire.UserData
	res.Data(t, &me)
	if me.Capabilities != (wire.UserCapabilities{CanViewSchedule: true, CanViewSport: true, CanViewFriends: true}) || me.Groups == nil {
		t.Fatalf("%s", res.Body)
	}
	f.exec(t, `UPDATE users SET birthday = '12-07' WHERE id = $1`, viewer)
	f.exec(t, `UPDATE user_settings SET birthday_visibility = 'NOBODY' WHERE user_id = $1`, viewer)
	if res := f.get(t, "/api/users/me/data"); object(t, res)["birthday"] != "12-07" {
		t.Fatalf("%s", res.Body)
	}
}

func (f *fixture) putPrivacy(t *testing.T, body string) *apitest.Result {
	t.Helper()
	return f.srv.Do(t, http.MethodPut, "/api/users/me/privacy", body, apitest.Bearer(viewerISU))
}

func (f *fixture) privacy(t *testing.T) wire.UserPrivacySettings {
	t.Helper()
	res := f.get(t, "/api/users/me/privacy")
	var p wire.UserPrivacySettings
	res.Data(t, &p)
	return p
}

func TestMissingNullAndUnknownAudiencesFailClosedWithoutChangingSettings(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{})
	bodies := []string{
		"", "{}", "null", `{"scheduleVisibility":"ALL"}`,
		`{"sportVisibility":"ALL","friendsVisibility":"ALL"}`,
		`{"scheduleVisibility":null,"sportVisibility":"ALL","friendsVisibility":"ALL"}`,
		`{"scheduleVisibility":"UNKNOWN","sportVisibility":"ALL","friendsVisibility":"ALL"}`,
		`{"scheduleVisibility":"all","sportVisibility":"ALL","friendsVisibility":"ALL"}`,
		`{"scheduleVisibility":0,"sportVisibility":"NOBODY"}`,
		`{"scheduleVisibility":1,"sportVisibility":"NOBODY"}`,
		`{"scheduleVisibility":0.0,"sportVisibility":"NOBODY"}`,
		`{"scheduleVisibility":true,"sportVisibility":"NOBODY"}`,
		`{"scheduleVisibility":[],"sportVisibility":"NOBODY"}`,
		`{"scheduleVisibility":{},"sportVisibility":"NOBODY"}`,
		`{"scheduleVisibility":"NOBODY","sportVisibility":0}`,
		// The legacy boolean payload.
		`{"scheduleSharing":true,"sportSharing":true}`,
		// An absent, null or invalid friends audience never resets a saved choice.
		`{"scheduleVisibility":"ALL","sportVisibility":"ALL"}`,
		`{"scheduleVisibility":"ALL","sportVisibility":"ALL","friendsVisibility":null}`,
		`{"scheduleVisibility":"ALL","sportVisibility":"ALL","friendsVisibility":"UNKNOWN"}`,
		`{"scheduleVisibility":"ALL","sportVisibility":"ALL","friendsVisibility":true}`,
	}
	for _, value := range []string{`"UNKNOWN"`, `"friends"`, "true", "0", "[]", `"ALL"`} {
		bodies = append(bodies, `{"scheduleVisibility":"ALL","sportVisibility":"ALL","friendsVisibility":"ALL","birthdayVisibility":`+value+`}`)
	}
	for _, body := range bodies {
		if res := f.putPrivacy(t, body); res.Status != http.StatusBadRequest {
			t.Errorf("%s: %d %s", body, res.Status, res.Body)
		}
	}
	// The column defaults: schedule and sport FRIENDS, friends ALL, birthday not chosen.
	want := wire.UserPrivacySettings{ScheduleVisibility: wire.SharingVisibilityFriends, SportVisibility: wire.SharingVisibilityFriends,
		FriendsVisibility: wire.SharingVisibilityAll}
	if got := f.privacy(t); got != want {
		t.Fatalf("%+v", got)
	}
}

func TestBirthdayAudienceAllIsRefusedWithItsMessage(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{})
	res := f.putPrivacy(t, `{"scheduleVisibility":"ALL","sportVisibility":"ALL","friendsVisibility":"ALL","birthdayVisibility":"ALL"}`)
	if res.ErrorCode(t) != string(apierr.InvalidRequestData) || !strings.Contains(string(res.Body), "birthdayVisibility is FRIENDS or NOBODY") {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}

func TestOwnPrivacyRoundTripsEveryAudienceIndependently(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{})
	for _, schedule := range audiences {
		for _, sport := range audiences {
			for _, friends := range audiences {
				body := fmt.Sprintf(`{"scheduleVisibility":%q,"sportVisibility":%q,"friendsVisibility":%q}`, schedule, sport, friends)
				res := f.putPrivacy(t, body)
				var got wire.UserPrivacySettings
				res.Data(t, &got)
				want := wire.UserPrivacySettings{ScheduleVisibility: schedule, SportVisibility: sport, FriendsVisibility: friends}
				if res.Status != 200 || got != want || f.privacy(t) != want {
					t.Fatalf("%s: %d %s", body, res.Status, res.Body)
				}
			}
		}
	}
}

func TestNewAccountSharesItsBirthdayWithFriendsEvenForALegacyClient(t *testing.T) {
	f := setup(t)
	enroll := func() {
		t.Helper()
		if res := f.srv.Do(t, http.MethodPut, "/api/users/me/consent", `{"version":1}`, apitest.Bearer(viewerISU)); res.Status != 200 {
			t.Fatalf("consent: %d", res.Status)
		}
	}
	enroll()
	if got := object(t, f.get(t, "/api/users/me/privacy"))["birthdayVisibility"]; got != "FRIENDS" {
		t.Fatalf("new account birthday: %v", got)
	}
	const legacy = `{"scheduleVisibility":"NOBODY","sportVisibility":"FRIENDS","friendsVisibility":"ALL"`
	if got := object(t, f.putPrivacy(t, legacy+"}"))["birthdayVisibility"]; got != "FRIENDS" {
		t.Fatalf("legacy update changed the default: %v", got)
	}
	if got := object(t, f.putPrivacy(t, legacy+`,"birthdayVisibility":"NOBODY"}`))["birthdayVisibility"]; got != "NOBODY" {
		t.Fatalf("explicit opt-out: %v", got)
	}
	enroll()
	if got := object(t, f.get(t, "/api/users/me/privacy"))["birthdayVisibility"]; got != "NOBODY" {
		t.Fatalf("re-enrolling changed the choice: %v", got)
	}
}

func TestExistingUnchosenBirthdayStaysHiddenOnEnrollment(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{notEnrolled: true})
	if res := f.srv.Do(t, http.MethodPut, "/api/users/me/consent", `{"version":1}`, apitest.Bearer(viewerISU)); res.Status != 200 {
		t.Fatalf("consent: %d", res.Status)
	}
	if got, ok := object(t, f.get(t, "/api/users/me/privacy"))["birthdayVisibility"]; !ok || got != nil {
		t.Fatalf("existing birthday audience: %v (present %v)", got, ok)
	}
}

func TestAnExistingBirthdayAudienceIsOptionalAndNullUntilChosen(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{})
	f.exec(t, `UPDATE user_settings SET auto_sign_limit = 4`)
	three := `{"scheduleVisibility":"NOBODY","sportVisibility":"FRIENDS","friendsVisibility":"ALL"`
	for _, field := range []string{"", `,"birthdayVisibility":null`} {
		res := f.putPrivacy(t, three+field+"}")
		if v, ok := object(t, res)["birthdayVisibility"]; res.Status != 200 || !ok || v != nil {
			t.Fatalf("%d %s", res.Status, res.Body)
		}
	}
	res := f.putPrivacy(t, three+`,"birthdayVisibility":"FRIENDS"}`)
	if object(t, res)["birthdayVisibility"] != "FRIENDS" {
		t.Fatalf("%s", res.Body)
	}
	// Absent or null keeps the stored choice.
	for _, field := range []string{"", `,"birthdayVisibility":null`} {
		if res := f.putPrivacy(t, three+field+"}"); object(t, res)["birthdayVisibility"] != "FRIENDS" {
			t.Fatalf("%s", res.Body)
		}
	}
	if res := f.putPrivacy(t, three+`,"birthdayVisibility":"NOBODY"}`); object(t, res)["birthdayVisibility"] != "NOBODY" {
		t.Fatalf("%s", res.Body)
	}
	var autoSign int
	f.scalar(t, &autoSign, `SELECT auto_sign_limit FROM user_settings`)
	if autoSign != 4 {
		t.Fatalf("auto sign limit %d", autoSign)
	}
}

func TestRemovedLegacyRoutesAreNotServed(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{})
	for _, c := range []struct{ method, path string }{
		{http.MethodGet, "/api/users/me/settings"},
		{http.MethodPut, "/api/users/me/settings"},
	} {
		res := f.srv.Do(t, c.method, c.path, `{"scheduleSharing":true,"sportSharing":false}`, apitest.Bearer(viewerISU))
		if res.Status/100 != 4 {
			t.Errorf("%s %s: %d", c.method, c.path, res.Status)
		}
	}
}

func TestRestrictionsAreTheCallersInForce(t *testing.T) {
	f := setup(t)
	viewer := f.insert(t, viewerISU, userOpts{})
	res := f.get(t, "/api/users/me/restrictions")
	if res.Status != 200 || !strings.Contains(string(res.Body), `"data":[]`) {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	f.restrictions.of[viewer] = []wire.UserRestriction{{ID: uuid.New(), Capability: wire.RestrictionCapabilityVote, Reason: "r",
		StartsAt: jsonx.NewInstant(now)}}
	var got []wire.UserRestriction
	f.get(t, "/api/users/me/restrictions").Data(t, &got)
	if len(got) != 1 || got[0].Capability != wire.RestrictionCapabilityVote {
		t.Fatalf("%+v", got)
	}
}

func TestRolesComeOnceInTheEnumOrder(t *testing.T) {
	f := setup(t)
	viewer := f.insert(t, viewerISU, userOpts{})
	other := f.insert(t, ownerISU, userOpts{})
	var roles []wire.UserRole
	f.get(t, "/api/users/me/roles").Data(t, &roles)
	if roles == nil || len(roles) != 0 {
		t.Fatalf("%v", roles)
	}
	ctx := context.Background()
	if err := f.s.RequireModerator(ctx, viewer); apierr.From(err).Code != apierr.PermissionDenied || !strings.Contains(err.Error(), "Moderator role required") {
		t.Fatal(err)
	}
	if err := f.s.RequireAdmin(ctx, viewer); apierr.From(err).Code != apierr.PermissionDenied || !strings.Contains(err.Error(), "Admin role required") {
		t.Fatal(err)
	}
	f.exec(t, `INSERT INTO user_roles (user_id, role, granted_at) VALUES ($1, 'ADMIN', $2), ($1, 'MODERATOR', $2), ($3, 'MODERATOR', $2)`, viewer, now, other)
	f.get(t, "/api/users/me/roles").Data(t, &roles)
	if fmt.Sprint(roles) != "[MODERATOR ADMIN]" {
		t.Fatalf("%v", roles)
	}
	f.exec(t, `DELETE FROM user_roles WHERE user_id = $1 AND role = 'MODERATOR'`, viewer)
	// ADMIN includes every moderator permission.
	if f.s.RequireModerator(ctx, viewer) != nil || f.s.RequireAdmin(ctx, viewer) != nil {
		t.Fatal("admin denied")
	}
	if f.s.RequireModerator(ctx, other) != nil || f.s.RequireAdmin(ctx, other) == nil {
		t.Fatal("moderator")
	}
}

func TestConsentEnrollsOnceAndReplacesTheVersion(t *testing.T) {
	f := setup(t)
	for _, body := range []string{`{"version":0}`, `{"version":-1}`, `{}`} {
		res := f.srv.Do(t, http.MethodPut, "/api/users/me/consent", body, apitest.Bearer(viewerISU))
		if res.Status != 400 || res.ErrorCode(t) != string(apierr.InvalidRequestData) || !strings.Contains(string(res.Body), "version must be positive") {
			t.Fatalf("%s: %d %s", body, res.Status, res.Body)
		}
	}
	// The rejected consents registered the user without enrolling it.
	var enrolled *time.Time
	f.scalar(t, &enrolled, `SELECT enrolled_at FROM users WHERE isu = $1`, viewerISU)
	if enrolled != nil {
		t.Fatalf("%v", enrolled)
	}
	res := f.srv.Do(t, http.MethodPut, "/api/users/me/consent", `{"version":2}`, apitest.Bearer(viewerISU))
	if res.Status != 200 || !strings.Contains(string(res.Body), `"data":{}`) {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	f.clock.Advance(time.Hour)
	f.srv.Do(t, http.MethodPut, "/api/users/me/consent", `{"version":3}`, apitest.Bearer(viewerISU))
	var version int
	f.scalar(t, &enrolled, `SELECT enrolled_at FROM users WHERE isu = $1`, viewerISU)
	f.scalar(t, &version, `SELECT consent_version FROM users WHERE isu = $1`, viewerISU)
	if enrolled == nil || !enrolled.Equal(now) || version != 3 {
		t.Fatalf("%v %d", enrolled, version)
	}
	// Enrolled, the user reaches every route.
	if res := f.get(t, "/api/users/me/privacy"); res.Status != 200 {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}

func TestSecurity(t *testing.T) {
	f := setup(t)
	viewer := f.insert(t, viewerISU, userOpts{})
	f.insert(t, 100003, userOpts{notEnrolled: true})
	f.srv.Connections.Add("iwc_web", &auth.Connection{UserID: viewer, ConnectionID: uuid.New(), Client: "web"})
	privacy := `{"scheduleVisibility":"ALL","sportVisibility":"ALL","friendsVisibility":"ALL"}`
	cases := []struct {
		name         string
		method, path string
		body         string
		with         []apitest.With
		status       int
		code         apierr.Code
	}{
		{"anonymous profile", http.MethodGet, "/api/users/100002", "", nil, 401, apierr.Unauthorized},
		{"anonymous friends", http.MethodGet, "/api/users/100002/friends", "", nil, 401, apierr.Unauthorized},
		{"anonymous lookup", http.MethodPost, "/api/users/lookup", `{"isus":[100002]}`, nil, 401, apierr.Unauthorized},
		{"anonymous privacy", http.MethodGet, "/api/users/me/privacy", "", nil, 401, apierr.Unauthorized},
		{"anonymous privacy write", http.MethodPut, "/api/users/me/privacy", privacy, nil, 401, apierr.Unauthorized},
		{"anonymous data", http.MethodGet, "/api/users/me/data", "", nil, 401, apierr.Unauthorized},
		{"anonymous roles", http.MethodGet, "/api/users/me/roles", "", nil, 401, apierr.Unauthorized},
		{"anonymous restrictions", http.MethodGet, "/api/users/me/restrictions", "", nil, 401, apierr.Unauthorized},
		{"anonymous id token", http.MethodPut, "/api/users/me/id-token", `{"idToken":"x"}`, nil, 401, apierr.Unauthorized},
		{"anonymous consent", http.MethodPut, "/api/users/me/consent", `{"version":1}`, nil, 401, apierr.Unauthorized},
		{"broken bearer", http.MethodGet, "/api/users/me/data", "", []apitest.With{apitest.Authorization("Bearer broken")}, 401, apierr.Unauthorized},
		{"enrolled", http.MethodGet, "/api/users/me/data", "", []apitest.With{apitest.Bearer(viewerISU)}, 200, ""},
		{"registered but not enrolled", http.MethodGet, "/api/users/me/data", "", []apitest.With{apitest.Bearer(100003)}, 403, apierr.NotEnrolled},
		{"unknown and not enrolled", http.MethodGet, "/api/users/me/privacy", "", []apitest.With{apitest.Bearer(100004)}, 403, apierr.NotEnrolled},
		{"consent of a registered user", http.MethodPut, "/api/users/me/consent", `{"version":1}`, []apitest.With{apitest.Bearer(100003)}, 200, ""},
		{"consent of a new user", http.MethodPut, "/api/users/me/consent", `{"version":1}`, []apitest.With{apitest.Bearer(100005)}, 200, ""},
		{"enrolled after consent", http.MethodGet, "/api/users/me/data", "", []apitest.With{apitest.Bearer(100005)}, 200, ""},
		{"unknown route", http.MethodGet, "/api/users/me/unknown", "", []apitest.With{apitest.Bearer(viewerISU)}, 404, apierr.NotFound},
		{"web connection", http.MethodGet, "/api/users/me/roles", "", []apitest.With{apitest.Authorization("Bearer iwc_web")}, 200, ""},
	}
	for _, c := range cases {
		res := f.srv.Do(t, c.method, c.path, c.body, c.with...)
		if res.Status != c.status || res.ErrorCode(t) != string(c.code) {
			t.Errorf("%s: %d %s", c.name, res.Status, res.Body)
		}
	}
	var created, settings int
	f.scalar(t, &created, `SELECT count(*) FROM users WHERE isu = 100005 AND enrolled_at IS NOT NULL AND consent_version = 1`)
	f.scalar(t, &settings, `SELECT count(*) FROM user_settings s JOIN users u ON u.id = s.user_id WHERE u.isu = 100005`)
	if created != 1 || settings != 1 {
		t.Fatalf("%d %d", created, settings)
	}
	// A route that does not enroll never registers anyone.
	var strangers int
	f.scalar(t, &strangers, `SELECT count(*) FROM users WHERE isu = 100004`)
	if strangers != 0 {
		t.Fatalf("%d", strangers)
	}
}

// The answer does not wait for the push: a slow FCM delays the notice, not the friend action.
func TestAFriendActionDoesNotWaitForThePush(t *testing.T) {
	f := setup(t)
	viewer := f.insert(t, viewerISU, userOpts{})
	f.insert(t, ownerISU, userOpts{})
	f.social.hold = make(chan struct{})

	p, err := f.s.Act(context.Background(), viewer, ownerISU, ports.ProfileActionRequest)
	if err != nil || p.Relationship != wire.RelationshipStateOutgoing {
		t.Fatalf("%+v %v", p, err)
	}
	if got := f.social.delivered(); len(got) != 0 {
		t.Fatalf("delivered while FCM is still waiting: %+v", got)
	}
	close(f.social.hold)
	if got := f.delivered(); len(got) != 1 || got[0].Event != wire.FriendshipEventRequestReceived {
		t.Fatalf("%+v", got)
	}
}
