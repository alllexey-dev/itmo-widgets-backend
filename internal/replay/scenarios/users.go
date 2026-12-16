package scenarios

import (
	"fmt"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Made-up ISU numbers of this file: 3101xx.
const (
	isuFirst   = 310101
	isuOther   = 310102
	isuDeleted = 310103
	isuNoGroup = 310104
	isuViewer  = 310105
)

func init() {
	replay.Register(
		replay.Scenario{Name: "users/first-sign-in", Run: firstSignIn},
		replay.Scenario{Name: "users/profile", Run: profile},
		replay.Scenario{Name: "users/delete-account", Run: deleteAccount},
	)
}

func firstSignIn(s *replay.S) {
	u := s.User(isuFirst)
	b := u.Bearer()
	s.Step("data before consent", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: b, Want: 403})
	s.Step("id-token before consent", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b,
		JSON: map[string]any{"idToken": u.IDToken(nil)}, Want: 403})
	s.Step("consent version 0", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: b, JSON: map[string]any{"version": 0}, Want: 400})
	s.Step("consent as a string", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: b, JSON: map[string]any{"version": "1"}})
	s.Step("consent", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: b, JSON: map[string]any{"version": 1}, Want: 200})
	s.Step("data after consent, before the id token", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: b, Want: 200})
	s.Step("id-token of another user", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b,
		JSON: map[string]any{"idToken": s.User(isuOther).IDToken(nil)}, Want: 409})
	s.Step("id-token that is not a JWT", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b,
		JSON: map[string]any{"idToken": "not-a-token"}})
	s.Step("id-token without isu", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b,
		JSON: map[string]any{"idToken": u.IDToken(func(c map[string]any) { delete(c, "isu") })}, Want: 409})
	s.Step("id-token with isu as a string", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b,
		JSON: map[string]any{"idToken": u.IDToken(func(c map[string]any) { c["isu"] = fmt.Sprint(isuFirst) })}})
	s.Step("id-token without a body field", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b, JSON: map[string]any{}, Want: 400})
	s.Step("id-token", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b,
		Header: map[string]string{"X-Client": "kind=android; version=2.3.9; install=1d2c3b4a-5e6f-4a7b-8c9d-0e1f2a3b4c5d"},
		JSON:   map[string]any{"idToken": u.IDToken(nil)}, Want: 200})
	s.Step("data", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: b, Want: 200})
	s.Step("consent again, newer version", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: b, JSON: map[string]any{"version": 2}, Want: 200})
	s.Step("id-token with a malformed groups claim", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b,
		JSON: map[string]any{"idToken": u.IDToken(func(c map[string]any) { c["groups"] = "R3999" })}, Want: 200})
	s.Step("data keeps the groups", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: b, Want: 200})
	s.Step("id-token with partial names and a bad birthdate", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b,
		JSON: map[string]any{"idToken": u.IDToken(func(c map[string]any) {
			delete(c, "given_name")
			c["family_name"] = "  "
			c["birthdate"] = "2004-02-30"
			c["groups"] = []any{}
		})}, Want: 200})
	s.Step("data after partial names", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: b, Want: 200})
	s.Step("id-token again", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b,
		JSON: map[string]any{"idToken": u.IDToken(nil)}, Want: 200})
	s.Step("roles", replay.Req{Method: "GET", Path: "/api/users/me/roles", Auth: b, Want: 200})
	s.Step("restrictions", replay.Req{Method: "GET", Path: "/api/users/me/restrictions", Auth: b, Want: 200})
	s.Step("moderation notices", replay.Req{Method: "GET", Path: "/api/users/me/moderation-notices", Auth: b, Want: 200})
	s.Step("devices", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: b, Want: 200})
}

func profile(s *replay.S) {
	me := s.User(isuOther)
	me.Enroll()
	other := s.User(isuFirst) // enrolled by users/first-sign-in, or by this scenario when run alone
	other.Enroll()
	noGroup := s.User(isuNoGroup)
	noGroup.Groups = nil
	noGroup.Enroll()
	b := me.Bearer()

	s.Step("privacy", replay.Req{Method: "GET", Path: "/api/users/me/privacy", Auth: b, Want: 200})
	s.Step("privacy update", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: b, Want: 200,
		JSON: map[string]any{"scheduleVisibility": "NOBODY", "sportVisibility": "FRIENDS", "friendsVisibility": "NOBODY"}})
	s.Step("privacy update with birthday", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: b, Want: 200,
		JSON: map[string]any{"scheduleVisibility": "FRIENDS", "sportVisibility": "FRIENDS", "friendsVisibility": "FRIENDS",
			"birthdayVisibility": "FRIENDS"}})
	s.Step("privacy update to ALL", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: b,
		JSON: map[string]any{"scheduleVisibility": "ALL", "sportVisibility": "FRIENDS", "friendsVisibility": "FRIENDS"}})
	s.Step("privacy update missing a value", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: b, Want: 400,
		JSON: map[string]any{"scheduleVisibility": "FRIENDS", "sportVisibility": "FRIENDS"}})
	s.Step("privacy update with an unknown value", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: b, Want: 400,
		JSON: map[string]any{"scheduleVisibility": "EVERYONE", "sportVisibility": "FRIENDS", "friendsVisibility": "FRIENDS"}})
	s.Step("privacy update with an ordinal", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: b, Want: 400,
		JSON: map[string]any{"scheduleVisibility": 1, "sportVisibility": "FRIENDS", "friendsVisibility": "FRIENDS"}})
	s.Step("privacy after updates", replay.Req{Method: "GET", Path: "/api/users/me/privacy", Auth: b, Want: 200})
	s.Step("data", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: b, Want: 200})

	s.Step("own profile", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuOther), Auth: b, Want: 200})
	s.Step("profile of a stranger", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuFirst), Auth: b})
	s.Step("profile of a user without groups", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuNoGroup), Auth: b})
	s.Step("profile of nobody", replay.Req{Method: "GET", Path: "/api/users/999998", Auth: b, Want: 404})
	s.Step("profile of ISU 0", replay.Req{Method: "GET", Path: "/api/users/0", Auth: b})
	s.Step("profile of a negative ISU", replay.Req{Method: "GET", Path: "/api/users/-5", Auth: b})
	s.Step("friends of self", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d/friends", isuOther), Auth: b})
	s.Step("friends of a stranger", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d/friends", isuFirst), Auth: b})
	s.Step("friends of nobody", replay.Req{Method: "GET", Path: "/api/users/999998/friends", Auth: b})

	s.Step("lookup", replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: b, Want: 200,
		JSON: map[string]any{"isus": []int{isuFirst, isuNoGroup, 999998, isuOther}}})
	s.Step("lookup, empty", replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: b, JSON: map[string]any{"isus": []int{}}})
	s.Step("lookup, duplicates", replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: b, JSON: map[string]any{"isus": []int{isuFirst, isuFirst}}})
	s.Step("lookup, zero", replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: b, Want: 400, JSON: map[string]any{"isus": []int{0}}})
	s.Step("lookup, a fraction", replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: b, Want: 400, Body: `{"isus":[1.5]}`})
	s.Step("lookup, not a list", replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: b, Want: 400, Body: `{"isus":5}`})
	many := make([]int, 51)
	for i := range many {
		many[i] = 100000 + i
	}
	s.Step("lookup, 51", replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: b, Want: 400, JSON: map[string]any{"isus": many}})
}

func deleteAccount(s *replay.S) {
	u := s.User(isuDeleted)
	u.Enroll()
	viewer := s.User(isuViewer)
	viewer.Enroll()
	s.Step("delete with an old sign-in", replay.Req{Method: "DELETE", Path: "/api/users/me", Auth: u.Bearer(), Want: 403})
	s.Step("delete without auth_time", replay.Req{Method: "DELETE", Path: "/api/users/me", Want: 403,
		Auth: u.BearerWith("no auth_time", func(c map[string]any) { delete(c, "auth_time") })})
	s.Step("delete", replay.Req{Method: "DELETE", Path: "/api/users/me", Auth: u.FreshBearer(), Want: 200})
	s.Step("data after delete", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: u.Bearer()})
	s.Step("profile after delete", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuDeleted), Auth: viewer.Bearer()})
	s.Step("delete again", replay.Req{Method: "DELETE", Path: "/api/users/me", Auth: u.FreshBearer()})
	s.Step("consent after delete", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: u.Bearer(), JSON: map[string]any{"version": 1}})
}
