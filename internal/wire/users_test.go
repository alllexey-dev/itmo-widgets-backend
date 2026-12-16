package wire_test

import (
	"errors"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestUsersFixtures(t *testing.T) {
	contract.RoundTripHTTP[wire.UserData](t, "http/users/myUserData.json")
	contract.RoundTripHTTP[wire.UserProfile](t, "http/users/userProfile.json")
	contract.RoundTripHTTP[[]wire.UserProfile](t, "http/users/userFriends.json")
	contract.RoundTripHTTP[wire.UserLookupResponse](t, "http/users/lookupUsers.json")
	contract.RoundTripHTTP[[]wire.UserRestriction](t, "http/users/myRestrictions.json")
	contract.RoundTripHTTP[[]wire.UserRole](t, "http/users/myRoles.json")
	contract.RoundTripHTTP[string](t, "http/users/updateIdTokenData.json")
	contract.RoundTripHTTP[struct{}](t, "http/users/updateConsent.json")
	contract.RoundTripHTTP[string](t, "http/users/deleteMyAccount.json")

	if got := contract.RoundTripHTTP[wire.UserPrivacySettings](t, "http/users/myPrivacySettings.json"); got.BirthdayVisibility != nil {
		t.Errorf("myPrivacySettings: birthdayVisibility = %v, want null", *got.BirthdayVisibility)
	}
	contract.RoundTripHTTP[wire.UserPrivacySettings](t, "http/users/updateMyPrivacySettings.json")
	got := contract.RoundTripHTTP[wire.UserPrivacySettings](t, "http/users/updateMyPrivacySettingsBirthday.json")
	if got.BirthdayVisibility == nil || *got.BirthdayVisibility != wire.SharingVisibilityFriends {
		t.Errorf("updateMyPrivacySettingsBirthday: birthdayVisibility = %v, want FRIENDS", got.BirthdayVisibility)
	}
}

func TestUsersRequests(t *testing.T) {
	if got := contract.Request[wire.IdTokenRequest](t, "requests/IdTokenRequest.json"); got.IDToken != "synthetic.id.token" {
		t.Errorf("IdTokenRequest: idToken = %q", got.IDToken)
	}
	lookup := contract.Request[wire.UserLookupRequest](t, "requests/UserLookupRequest.json")
	if want := []int{100002, 100004, 999999}; !reflect.DeepEqual(lookup.ISUs, want) {
		t.Errorf("UserLookupRequest: isus = %v, want %v", lookup.ISUs, want)
	}
	if got := contract.Request[wire.UserPrivacyUpdate](t, "requests/UserPrivacySettings.json"); got.BirthdayVisibility != nil {
		t.Errorf("UserPrivacySettings: an absent birthdayVisibility reads as %v, want null", *got.BirthdayVisibility)
	}
	birthday := contract.Request[wire.UserPrivacyUpdate](t, "requests/UserPrivacySettingsBirthday.json")
	if birthday.BirthdayVisibility == nil || *birthday.BirthdayVisibility != wire.SharingVisibilityFriends {
		t.Errorf("UserPrivacySettingsBirthday: birthdayVisibility = %v, want FRIENDS", birthday.BirthdayVisibility)
	}
}

func TestUserLookupRequestRule(t *testing.T) {
	isus := func(n int) string { return `{"isus":[` + strings.TrimSuffix(strings.Repeat("7,", n), ",") + `]}` }

	accepted := map[string]int{
		`{"isus":[]}`:                  0,
		`{"isus":[1]}`:                 1,
		`{"isus":[2147483647]}`:        1,
		`{"isus":[1,1],"other":true}`:  2,
		`{"isus":"first","isus":[5]}`:  1,
		` { "isus" : [ 1 , 2 , 3 ] } `: 3,
		isus(50):                       50,
	}
	for body, want := range accepted {
		var r wire.UserLookupRequest
		if err := jsonx.Unmarshal([]byte(body), &r); err != nil {
			t.Errorf("%s: %v", body, err)
		} else if len(r.ISUs) != want {
			t.Errorf("%s: read %d ISUs, want %d", body, len(r.ISUs), want)
		} else if err := r.Validate(); err != nil {
			t.Errorf("%s: Validate: %v", body, err)
		}
	}

	refused := []string{
		`{}`, `[]`, `[1]`, `"isus"`, `12`,
		`{"isus":null}`, `{"isus":"1"}`, `{"isus":1}`, `{"isus":{"0":1}}`,
		`{"isus":[0]}`, `{"isus":[-1]}`, `{"isus":[1.0]}`, `{"isus":[1e2]}`, `{"isus":["1"]}`, `{"isus":[null]}`,
		`{"isus":[true]}`, `{"isus":[[1]]}`, `{"isus":[2147483648]}`, `{"isus":[1,0]}`,
		isus(51),
	}
	for _, body := range refused {
		var r wire.UserLookupRequest
		err := jsonx.Unmarshal([]byte(body), &r)
		var ae *apierr.Error
		if !errors.As(err, &ae) {
			t.Errorf("%s: error = %v, want an apierr.Error", body, err)
			continue
		}
		if ae.Status != http.StatusBadRequest || ae.Code != apierr.InvalidRequestData ||
			ae.Message != "Lookup requires at most 50 positive ISUs" {
			t.Errorf("%s: error = %v", body, ae)
		}
	}

	for _, r := range []wire.UserLookupRequest{{ISUs: []int{1, 0}}, {ISUs: []int{-3}}, {ISUs: make([]int, 51)}} {
		var ae *apierr.Error
		if err := r.Validate(); !errors.As(err, &ae) || ae.Code != apierr.InvalidRequestData {
			t.Errorf("Validate(%d ISUs) = %v, want invalid_request_data", len(r.ISUs), err)
		}
	}
}

func TestUserPrivacyUpdateRules(t *testing.T) {
	refused := map[string]string{
		"a numeric ordinal":          `{"scheduleVisibility":0,"sportVisibility":"ALL","friendsVisibility":"ALL"}`,
		"an unknown name":            `{"scheduleVisibility":"all","sportVisibility":"ALL","friendsVisibility":"ALL"}`,
		"a null audience":            `{"scheduleVisibility":null,"sportVisibility":"ALL","friendsVisibility":"ALL"}`,
		"an absent audience":         `{"scheduleVisibility":"ALL","sportVisibility":"ALL"}`,
		"a numeric birthday ordinal": `{"scheduleVisibility":"ALL","sportVisibility":"ALL","friendsVisibility":"ALL","birthdayVisibility":1}`,
	}
	for name, body := range refused {
		var u wire.UserPrivacyUpdate
		if err := jsonx.Unmarshal([]byte(body), &u); err == nil {
			t.Errorf("%s was read: %+v", name, u)
		}
	}

	var u wire.UserPrivacyUpdate
	body := `{"scheduleVisibility":"ALL","sportVisibility":"FRIENDS","friendsVisibility":"NOBODY","birthdayVisibility":null}`
	if err := jsonx.Unmarshal([]byte(body), &u); err != nil {
		t.Fatal(err)
	}
	if u.BirthdayVisibility != nil {
		t.Errorf("a null birthdayVisibility reads as %v", *u.BirthdayVisibility)
	}
}

func TestIdTokenAndConsentRequestRules(t *testing.T) {
	for _, body := range []string{`{}`, `{"idToken":null}`} {
		var r wire.IdTokenRequest
		if err := jsonx.Unmarshal([]byte(body), &r); err == nil {
			t.Errorf("%s was read", body)
		}
	}
	// A JVM primitive is never required: an absent or null version reads as 0, which the route refuses.
	for _, body := range []string{`{}`, `{"version":null}`} {
		r := wire.ConsentRequest{Version: 7}
		if err := jsonx.Unmarshal([]byte(body), &r); err != nil {
			t.Errorf("%s: %v", body, err)
		}
	}
	// Jackson refuses a version past Int; jsonx refuses it too instead of handing it to the database.
	for _, body := range []string{`{"version":2147483648}`, `{"version":99999999999}`, `{"version":-2147483649}`} {
		var r wire.ConsentRequest
		if err := jsonx.Unmarshal([]byte(body), &r); err == nil {
			t.Errorf("%s was read as %d", body, r.Version)
		}
	}
}
