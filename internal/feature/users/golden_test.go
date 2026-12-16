package users

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// fixtureData is the data of a response fixture decoded as T: the fixtures are synthetic samples, so the golden
// tests answer them from a fake service and check what the routes make of them on the wire.
func fixtureData[T any](t *testing.T, file string) T {
	t.Helper()
	var body struct {
		Data T `json:"data"`
	}
	if err := json.Unmarshal(contract.Read(t, file), &body); err != nil {
		t.Fatalf("%s: %v", file, err)
	}
	return body.Data
}

// fakeAPI answers every route from the fixtures and records the calls.
type fakeAPI struct {
	t     *testing.T
	calls []string
}

func (f *fakeAPI) call(format string, a ...any) { f.calls = append(f.calls, fmt.Sprintf(format, a...)) }

func (f *fakeAPI) Profile(_ context.Context, viewer uuid.UUID, isu int) (wire.UserProfile, error) {
	f.call("Profile %s %d", viewer, isu)
	return fixtureData[wire.UserProfile](f.t, "http/users/userProfile.json"), nil
}

func (f *fakeAPI) UserFriends(_ context.Context, viewer uuid.UUID, isu int) ([]wire.UserProfile, error) {
	f.call("UserFriends %s %d", viewer, isu)
	return fixtureData[[]wire.UserProfile](f.t, "http/users/userFriends.json"), nil
}

func (f *fakeAPI) Lookup(_ context.Context, viewer uuid.UUID, isus []int) (wire.UserLookupResponse, error) {
	f.call("Lookup %s %v", viewer, isus)
	return fixtureData[wire.UserLookupResponse](f.t, "http/users/lookupUsers.json"), nil
}

func (f *fakeAPI) Restrictions(_ context.Context, viewer uuid.UUID) ([]wire.UserRestriction, error) {
	f.call("Restrictions %s", viewer)
	return fixtureData[[]wire.UserRestriction](f.t, "http/users/myRestrictions.json"), nil
}

func (f *fakeAPI) RolesOf(_ context.Context, viewer uuid.UUID) ([]wire.UserRole, error) {
	f.call("RolesOf %s", viewer)
	return []wire.UserRole{wire.UserRoleModerator, wire.UserRoleAdmin}, nil
}

func (f *fakeAPI) PrivacySettings(_ context.Context, viewer uuid.UUID) (wire.UserPrivacySettings, error) {
	f.call("PrivacySettings %s", viewer)
	return fixtureData[wire.UserPrivacySettings](f.t, "http/users/myPrivacySettings.json"), nil
}

func (f *fakeAPI) UpdatePrivacy(_ context.Context, viewer uuid.UUID, u wire.UserPrivacyUpdate) (wire.UserPrivacySettings, error) {
	birthday := "nil"
	if u.BirthdayVisibility != nil {
		birthday = string(*u.BirthdayVisibility)
	}
	f.call("UpdatePrivacy %s %s %s %s %s", viewer, u.ScheduleVisibility, u.SportVisibility, u.FriendsVisibility, birthday)
	if u.BirthdayVisibility != nil {
		return fixtureData[wire.UserPrivacySettings](f.t, "http/users/updateMyPrivacySettingsBirthday.json"), nil
	}
	return fixtureData[wire.UserPrivacySettings](f.t, "http/users/updateMyPrivacySettings.json"), nil
}

func (f *fakeAPI) UpdateFromIDToken(_ context.Context, viewer uuid.UUID, raw string) (*string, error) {
	f.call("UpdateFromIDToken %s %s", viewer, raw)
	sid := "synthetic-sid"
	return &sid, nil
}

func (f *fakeAPI) RecordItmoSession(_ context.Context, viewer uuid.UUID, header *client.ClientHeader, sid string) error {
	f.call("RecordItmoSession %s %v %s", viewer, header != nil, sid)
	return nil
}

func (f *fakeAPI) Enroll(_ context.Context, viewer uuid.UUID, version *int) error {
	f.call("Enroll %s %d", viewer, *version)
	return nil
}

func (f *fakeAPI) MyData(_ context.Context, viewer uuid.UUID) (wire.UserData, error) {
	f.call("MyData %s", viewer)
	return fixtureData[wire.UserData](f.t, "http/users/myUserData.json"), nil
}

func (f *fakeAPI) ISUOf(_ context.Context, id uuid.UUID) (int, error) {
	f.call("ISUOf %s", id)
	return 100001, nil
}

func (f *fakeAPI) DeleteAccount(_ context.Context, isu int) error {
	f.call("DeleteAccount %d", isu)
	return nil
}

func TestGolden(t *testing.T) {
	api := &fakeAPI{t: t}
	m := New(Deps{Clock: clock.Default(), Log: slog.New(slog.DiscardHandler)})
	m.api = api
	s := apitest.New(t, m)
	viewer := s.Enroll(100001)
	cases := []struct {
		file, method, path, request, body string
		call                              string
	}{
		{"http/users/userProfile.json", http.MethodGet, "/api/users/100002", "", "", "Profile %s 100002"},
		{"http/users/userFriends.json", http.MethodGet, "/api/users/100002/friends", "", "", "UserFriends %s 100002"},
		{"http/users/lookupUsers.json", http.MethodPost, "/api/users/lookup", "requests/UserLookupRequest.json", "", "Lookup %s [100002 100004 999999]"},
		{"http/users/myPrivacySettings.json", http.MethodGet, "/api/users/me/privacy", "", "", "PrivacySettings %s"},
		{"http/users/updateMyPrivacySettings.json", http.MethodPut, "/api/users/me/privacy", "requests/UserPrivacySettings.json", "", "UpdatePrivacy %s ALL NOBODY FRIENDS nil"},
		{"http/users/updateMyPrivacySettingsBirthday.json", http.MethodPut, "/api/users/me/privacy", "requests/UserPrivacySettingsBirthday.json", "", "UpdatePrivacy %s ALL NOBODY FRIENDS FRIENDS"},
		{"http/users/updateIdTokenData.json", http.MethodPut, "/api/users/me/id-token", "requests/IdTokenRequest.json", "", "UpdateFromIDToken %s synthetic.id.token"},
		{"http/users/myUserData.json", http.MethodGet, "/api/users/me/data", "", "", "MyData %s"},
		{"http/users/myRestrictions.json", http.MethodGet, "/api/users/me/restrictions", "", "", "Restrictions %s"},
		{"http/users/myRoles.json", http.MethodGet, "/api/users/me/roles", "", "", "RolesOf %s"},
		{"http/users/updateConsent.json", http.MethodPut, "/api/users/me/consent", "", `{"version":1}`, "Enroll %s 1"},
	}
	for _, c := range cases {
		api.calls = nil
		var body any
		if c.request != "" {
			body = contract.Read(t, c.request)
		} else if c.body != "" {
			body = c.body
		}
		res := s.Do(t, c.method, c.path, body, apitest.Bearer(100001))
		if res.Status != http.StatusOK {
			t.Fatalf("%s: %d %s", c.file, res.Status, res.Body)
		}
		if err := contract.Equal(contract.Read(t, c.file), res.Body); err != nil {
			t.Errorf("%s: %v", c.file, err)
		}
		if len(api.calls) == 0 || api.calls[0] != fmt.Sprintf(c.call, viewer) {
			t.Errorf("%s: %v", c.file, api.calls)
		}
	}
}
