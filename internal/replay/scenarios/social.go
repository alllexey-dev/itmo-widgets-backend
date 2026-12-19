package scenarios

import (
	"fmt"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Friendships, privacy audiences, ID token claims and account deletion as several users see them: the users and
// social area. Each scenario builds its own users, so any one of them runs alone.
//
// Made-up ISU numbers of the social files: 3201xx.
const (
	// social/transitions
	isuSocA     = 320101
	isuSocB     = 320102
	isuSocC     = 320103
	isuSocD     = 320104
	isuSocLurk  = 320105 // consented, never sent the ID token
	isuSocNever = 320106 // never enrolled: an ISU the backends do not know

	// social/audiences
	isuAudOwner    = 320111
	isuAudFriend   = 320112
	isuAudStranger = 320113
	isuAudPending  = 320114 // the owner's request to them is pending

	// social/id-token-claims
	isuClaimsOwner  = 320121
	isuClaimsFriend = 320122
	isuClaimsOther  = 320123

	// social/account-deletion
	isuDelGone    = 320131
	isuDelFriend  = 320132
	isuDelAsked   = 320133 // the deleted user's outgoing request goes to them
	isuDelAsking  = 320134 // they asked the deleted user
	isuDelWeb     = 320135
	isuDelWebPeer = 320136

	// social/friendship-events
	isuEvAgentOwner = 320141
	isuEvActor      = 320142
)

func init() {
	replay.Register(
		replay.Scenario{Name: "social/transitions", Run: socialTransitions},
		replay.Scenario{Name: "social/audiences", Run: socialAudiences},
		replay.Scenario{Name: "social/id-token-claims", Run: socialIDTokenClaims},
		replay.Scenario{Name: "social/account-deletion", Run: socialAccountDeletion},
		replay.Scenario{Name: "social/friendship-events", Run: socialFriendshipEvents},
	)
}

func friendPath(isu int, action string) string {
	if action == "" {
		return fmt.Sprintf("/api/friends/%d", isu)
	}
	return fmt.Sprintf("/api/friends/%d/%s", isu, action)
}

// act is one friend action: request, accept, reject, cancel, or remove (DELETE).
func act(s *replay.S, name string, who *replay.Actor, isu int, action string, want int) *replay.Result {
	if action == "remove" {
		return s.Step(name, replay.Req{Method: "DELETE", Path: friendPath(isu, ""), Auth: who.Bearer(), Want: want})
	}
	return s.Step(name, replay.Req{Method: "POST", Path: friendPath(isu, action), Auth: who.Bearer(), Want: want})
}

// lists reads the three friend lists of a user.
func lists(s *replay.S, label string, who *replay.Actor) {
	s.Step(label+": friends", replay.Req{Method: "GET", Path: "/api/friends", Auth: who.Bearer(), Want: 200})
	s.Step(label+": incoming", replay.Req{Method: "GET", Path: "/api/friends/requests/incoming", Auth: who.Bearer(), Want: 200})
	s.Step(label+": outgoing", replay.Req{Method: "GET", Path: "/api/friends/requests/outgoing", Auth: who.Bearer(), Want: 200})
}

// socialTransitions walks the transition table of docs/contracts/friendships.md: every action from every state of
// the viewer, retries, crossed requests, a request again after each way a row goes, and the invalid targets.
func socialTransitions(s *replay.S) {
	a, b, c, d := s.User(isuSocA), s.User(isuSocB), s.User(isuSocC), s.User(isuSocD)
	for _, u := range []*replay.Actor{a, b, c, d} {
		u.Enroll()
	}
	lurk := s.User(isuSocLurk)
	s.Step("lurker consents only", replay.Req{Method: "PUT", Path: "/api/users/me/consent", Auth: lurk.Bearer(),
		JSON: map[string]any{"version": 1}, Want: 200})

	// NONE: accept is a conflict, reject, cancel and remove leave NONE.
	act(s, "NONE: a accepts b", a, isuSocB, "accept", 409)
	act(s, "NONE: a rejects b", a, isuSocB, "reject", 200)
	act(s, "NONE: a cancels b", a, isuSocB, "cancel", 200)
	act(s, "NONE: a removes b", a, isuSocB, "remove", 200)
	lists(s, "a after NONE actions", a)

	// a -> b: OUTGOING for a, INCOMING for b.
	act(s, "a asks b", a, isuSocB, "request", 200)
	act(s, "OUTGOING: a asks b again", a, isuSocB, "request", 200)
	act(s, "OUTGOING: a accepts b", a, isuSocB, "accept", 409)
	act(s, "OUTGOING: a rejects b", a, isuSocB, "reject", 409)
	act(s, "OUTGOING: a removes b", a, isuSocB, "remove", 409)
	act(s, "INCOMING: b cancels a", b, isuSocA, "cancel", 409)
	act(s, "INCOMING: b removes a", b, isuSocA, "remove", 409)
	lists(s, "a with a request out", a)
	lists(s, "b with a request in", b)
	s.Step("b's profile for a", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuSocB), Auth: a.Bearer(), Want: 200})
	s.Step("a's profile for b", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuSocA), Auth: b.Bearer(), Want: 200})
	s.Step("lookup by a", replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: a.Bearer(), Want: 200,
		JSON: map[string]any{"isus": []int{isuSocB, isuSocC, isuSocA, isuSocLurk, isuSocNever}}})

	// OUTGOING -> NONE by cancel, then a fresh request.
	act(s, "OUTGOING: a cancels b", a, isuSocB, "cancel", 200)
	act(s, "NONE again: a cancels b", a, isuSocB, "cancel", 200)
	lists(s, "b after the cancel", b)
	act(s, "a asks b anew", a, isuSocB, "request", 200)
	// INCOMING -> NONE by reject, then b asks a: the direction turns.
	act(s, "INCOMING: b rejects a", b, isuSocA, "reject", 200)
	lists(s, "a after the reject", a)
	act(s, "b asks a", b, isuSocA, "request", 200)
	// INCOMING for a: a's request crosses it and accepts.
	act(s, "INCOMING: a asks b (crossed)", a, isuSocB, "request", 200)
	lists(s, "a with a friend", a)
	lists(s, "b with a friend", b)

	// FRIENDS: request and accept are retries, reject and cancel conflicts, remove ends it.
	act(s, "FRIENDS: a asks b", a, isuSocB, "request", 200)
	act(s, "FRIENDS: b accepts a", b, isuSocA, "accept", 200)
	act(s, "FRIENDS: a rejects b", a, isuSocB, "reject", 409)
	act(s, "FRIENDS: b cancels a", b, isuSocA, "cancel", 409)
	s.Step("a's friends list seen by c", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d/friends", isuSocA), Auth: c.Bearer(), Want: 200})
	act(s, "FRIENDS: b removes a", b, isuSocA, "remove", 200)
	act(s, "NONE: b removes a again", b, isuSocA, "remove", 200)
	lists(s, "a after the removal", a)
	act(s, "a asks b after the removal", a, isuSocB, "request", 200)
	act(s, "b accepts", b, isuSocA, "accept", 200)

	// Several at once: a has a friend, an outgoing and an incoming request; the lists keep their order.
	act(s, "a asks c", a, isuSocC, "request", 200)
	act(s, "d asks a", d, isuSocA, "request", 200)
	act(s, "c asks d", c, isuSocD, "request", 200)
	act(s, "d accepts c", d, isuSocC, "accept", 200)
	lists(s, "a with one of each", a)
	lists(s, "d with one of each", d)
	s.Step("a's friends list seen by d", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d/friends", isuSocA), Auth: d.Bearer(), Want: 200})
	s.Step("d's friends list seen by a", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d/friends", isuSocD), Auth: a.Bearer(), Want: 200})
	s.Step("lookup by c", replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: c.Bearer(), Want: 200,
		JSON: map[string]any{"isus": []int{isuSocD, isuSocA, isuSocB, isuSocD}}})

	// Invalid targets: self, zero, negative, unknown, a user without the ID token, not a number.
	for _, action := range []string{"request", "accept", "reject", "cancel", "remove"} {
		act(s, "self "+action, a, isuSocA, action, 400)
		act(s, "zero "+action, a, 0, action, 400)
		act(s, "unknown "+action, a, isuSocNever, action, 404)
	}
	act(s, "negative request", a, -320101, "request", 400)
	s.Step("not a number", replay.Req{Method: "POST", Path: "/api/friends/abc/request", Auth: a.Bearer(), Want: 400})
	s.Step("too large for an int", replay.Req{Method: "POST", Path: "/api/friends/99999999999/request", Auth: a.Bearer(), Want: 400})
	act(s, "a asks the lurker", a, isuSocLurk, "request", 200)
	act(s, "the lurker accepts", lurk, isuSocA, "accept", 200)
	lists(s, "the lurker", lurk)
	s.Step("the lurker's profile", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuSocLurk), Auth: a.Bearer(), Want: 200})
	s.Step("the unknown profile", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuSocNever), Auth: a.Bearer(), Want: 404})
	act(s, "unknown asks", s.User(isuSocNever), isuSocA, "request", 403)

	// The removed legacy routes and methods.
	s.Step("legacy add", replay.Req{Method: "POST", Path: "/api/friends/add", Auth: a.Bearer(), JSON: map[string]any{"isu": isuSocB}})
	s.Step("legacy get", replay.Req{Method: "GET", Path: "/api/friends/get", Auth: a.Bearer()})
	s.Step("GET on an action", replay.Req{Method: "GET", Path: friendPath(isuSocB, "request"), Auth: a.Bearer()})
	s.Step("anonymous request", replay.Req{Method: "POST", Path: friendPath(isuSocB, "request"), Auth: replay.Anonymous, Want: 401})
}

func privacyBody(schedule, sport, friends string, birthday any) map[string]any {
	m := map[string]any{"scheduleVisibility": schedule, "sportVisibility": sport, "friendsVisibility": friends}
	if birthday != "" {
		m["birthdayVisibility"] = birthday
	}
	return m
}

// socialAudiences: what a friend, a stranger, someone with a pending request and the owner see of the owner under
// each audience, in the profile, the friend list, the lookup and the lists of the friend.
func socialAudiences(s *replay.S) {
	owner, friend, stranger, pending := s.User(isuAudOwner), s.User(isuAudFriend), s.User(isuAudStranger), s.User(isuAudPending)
	for _, u := range []*replay.Actor{owner, friend, stranger, pending} {
		u.Enroll()
	}
	act(s, "owner asks friend", owner, isuAudFriend, "request", 200)
	act(s, "friend accepts", friend, isuAudOwner, "accept", 200)
	act(s, "owner asks pending", owner, isuAudPending, "request", 200)
	act(s, "stranger asks friend", stranger, isuAudFriend, "request", 200)
	act(s, "friend accepts stranger", friend, isuAudStranger, "accept", 200)

	views := func(label string) {
		for _, v := range []struct {
			who  *replay.Actor
			name string
		}{{owner, "owner"}, {friend, "friend"}, {stranger, "stranger"}, {pending, "pending"}} {
			s.Step(label+": profile for "+v.name, replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuAudOwner), Auth: v.who.Bearer(), Want: 200})
			s.Step(label+": friend list for "+v.name, replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d/friends", isuAudOwner), Auth: v.who.Bearer()})
			s.Step(label+": lookup for "+v.name, replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: v.who.Bearer(), Want: 200,
				JSON: map[string]any{"isus": []int{isuAudOwner, isuAudFriend}}})
			s.Step(label+": sport bookings for "+v.name, replay.Req{Method: "GET", Path: fmt.Sprintf("/api/sport/users/%d/bookings", isuAudOwner), Auth: v.who.Bearer()})
		}
		s.Step(label+": friend's friends", replay.Req{Method: "GET", Path: "/api/friends", Auth: friend.Bearer(), Want: 200})
		s.Step(label+": the friend's own list seen by the owner", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d/friends", isuAudFriend), Auth: owner.Bearer()})
		s.Step(label+": pending's incoming", replay.Req{Method: "GET", Path: "/api/friends/requests/incoming", Auth: pending.Bearer(), Want: 200})
	}

	s.Step("defaults", replay.Req{Method: "GET", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 200})
	views("defaults")

	s.Step("everything to ALL, birthday to friends", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 200,
		JSON: privacyBody("ALL", "ALL", "ALL", "FRIENDS")})
	views("ALL")

	s.Step("everything to NOBODY", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 200,
		JSON: privacyBody("NOBODY", "NOBODY", "NOBODY", "NOBODY")})
	views("NOBODY")

	s.Step("FRIENDS, birthday null keeps NOBODY", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 200,
		JSON: privacyBody("FRIENDS", "FRIENDS", "FRIENDS", nil)})
	s.Step("birthday absent keeps it too", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 200,
		JSON: privacyBody("FRIENDS", "FRIENDS", "FRIENDS", "")})
	s.Step("birthday back to FRIENDS", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 200,
		JSON: privacyBody("FRIENDS", "FRIENDS", "FRIENDS", "FRIENDS")})
	views("FRIENDS")

	// Mixed: the friends audience apart from the others.
	s.Step("schedule ALL, sport NOBODY, friends NOBODY", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 200,
		JSON: privacyBody("ALL", "NOBODY", "NOBODY", "")})
	views("mixed")

	// Refused updates change nothing.
	s.Step("birthday ALL", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 400,
		JSON: privacyBody("FRIENDS", "FRIENDS", "FRIENDS", "ALL")})
	s.Step("birthday unknown", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 400,
		JSON: privacyBody("FRIENDS", "FRIENDS", "FRIENDS", "SOMEONE")})
	s.Step("birthday lower case", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 400,
		JSON: privacyBody("FRIENDS", "FRIENDS", "FRIENDS", "friends")})
	s.Step("schedule null", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 400,
		JSON: map[string]any{"scheduleVisibility": nil, "sportVisibility": "ALL", "friendsVisibility": "ALL"}})
	s.Step("sport lower case", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 400,
		JSON: privacyBody("ALL", "all", "ALL", "")})
	s.Step("not an object", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 400, Body: `["ALL"]`})
	s.Step("broken JSON", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 400, Body: `{"scheduleVisibility":`})
	s.Step("extra fields are ignored", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(),
		JSON: map[string]any{"scheduleVisibility": "FRIENDS", "sportVisibility": "FRIENDS", "friendsVisibility": "ALL", "colour": "red"}})
	s.Step("after the refused updates", replay.Req{Method: "GET", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 200})
	s.Step("own data keeps every capability", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: owner.Bearer(), Want: 200})

	// The friendship ends: the former friend is a stranger again.
	act(s, "owner removes friend", owner, isuAudFriend, "remove", 200)
	views("after the removal")
}

// socialIDTokenClaims: claims that change between two uploads of the ID token (name, groups, birthday, gender,
// picture) and what the owner and a friend see after each.
func socialIDTokenClaims(s *replay.S) {
	owner, friend, other := s.User(isuClaimsOwner), s.User(isuClaimsFriend), s.User(isuClaimsOther)
	for _, u := range []*replay.Actor{owner, friend, other} {
		u.Enroll()
	}
	act(s, "owner asks friend", owner, isuClaimsFriend, "request", 200)
	act(s, "friend accepts", friend, isuClaimsOwner, "accept", 200)
	s.Step("birthday to friends", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: owner.Bearer(), Want: 200,
		JSON: privacyBody("FRIENDS", "FRIENDS", "ALL", "FRIENDS")})

	upload := func(label string, edit func(c map[string]any)) {
		s.Step("id-token: "+label, replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: owner.Bearer(), Want: 200,
			JSON: map[string]any{"idToken": owner.IDToken(edit)}})
		s.Step(label+": own data", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: owner.Bearer(), Want: 200})
		s.Step(label+": friend's view", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuClaimsOwner), Auth: friend.Bearer(), Want: 200})
		s.Step(label+": stranger's lookup", replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: other.Bearer(), Want: 200,
			JSON: map[string]any{"isus": []int{isuClaimsOwner}}})
	}
	group := func(name string, course int, faculty int64, short string) map[string]any {
		return map[string]any{"name": name, "course": course,
			"faculty":       map[string]any{"id": faculty, "name": "Факультет " + short, "short_name": short},
			"qualification": map[string]any{"code": 9000001, "name": "Бакалавр"}}
	}

	upload("the name changes", func(c map[string]any) {
		c["family_name"] = "Переименов"
		c["given_name"] = "Пётр"
		c["name"] = "Пётр Переименов"
	})
	upload("several groups of several courses", func(c map[string]any) {
		c["groups"] = []any{
			group("R3999", 2, 900001, "ФТД"),
			group("M4101", 4, 900002, "ФМТ"),
			group("K3240", 3, 900003, "ФКТ"),
			group("A4100", 4, 900002, "ФМТ"),
			group("Б3100", 4, 900004, "ФБТ"),
		}
	})
	upload("the same group twice", func(c map[string]any) {
		c["groups"] = []any{group("R3999", 2, 900001, "ФТД"), group("R3999", 2, 900001, "ФТД")}
	})
	upload("a group without a faculty", func(c map[string]any) {
		c["groups"] = []any{map[string]any{"name": "N0000", "course": 1}}
	})
	upload("a group of course 0 and a long name", func(c map[string]any) {
		c["groups"] = []any{group("R3999-long-group-name", 0, 900001, "ФТД")}
	})
	upload("no groups claim", func(c map[string]any) { delete(c, "groups") })
	upload("29 February, female, no picture", func(c map[string]any) {
		c["birthdate"] = "2004-02-29"
		c["gender"] = "female"
		delete(c, "picture")
	})
	upload("a birthdate without a year", func(c map[string]any) { c["birthdate"] = "--05-06" })
	upload("a birthdate as a number", func(c map[string]any) { c["birthdate"] = 20040506 })
	upload("a family name only", func(c map[string]any) {
		delete(c, "given_name")
		c["name"] = "Переименов"
	})
	upload("an empty name claim", func(c map[string]any) {
		c["name"] = ""
		delete(c, "family_name")
		delete(c, "given_name")
	})
	upload("a name with spaces around", func(c map[string]any) {
		c["family_name"] = "  Пробелов "
		c["given_name"] = " Иван"
		c["name"] = " Иван   Пробелов "
	})
	upload("an unknown gender and a picture of another shape", func(c map[string]any) {
		c["gender"] = "other"
		c["picture"] = "data:,x"
	})
	upload("back to the original", nil)

	// Refused tokens leave the stored profile as it is.
	s.Step("id-token expired", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: owner.Bearer(),
		JSON: map[string]any{"idToken": owner.IDToken(func(c map[string]any) { c["exp"] = c["iat"].(int64) - 600 })}})
	s.Step("id-token of another issuer", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: owner.Bearer(),
		JSON: map[string]any{"idToken": owner.IDToken(func(c map[string]any) { c["iss"] = "https://id.example.invalid/realms/x" })}})
	s.Step("id-token with isu 0", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: owner.Bearer(),
		JSON: map[string]any{"idToken": owner.IDToken(func(c map[string]any) { c["isu"] = 0 })}})
	// Jackson reads 5 as the text "5", which then fails verification: 500 on both, ported as it is.
	s.Step("id-token as a number", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: owner.Bearer(),
		Body: `{"idToken":5}`})
	s.Step("id-token null", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: owner.Bearer(), Want: 400,
		Body: `{"idToken":null}`})
	s.Step("id-token empty", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: owner.Bearer(),
		JSON: map[string]any{"idToken": ""}})
	s.Step("after the refused tokens", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: owner.Bearer(), Want: 200})
	s.Step("the friend's list after all", replay.Req{Method: "GET", Path: "/api/friends", Auth: friend.Bearer(), Want: 200})
}

// socialAccountDeletion: a user with a friend and requests both ways deletes the account; what the others see, and
// signing in again. The web's recent approval rule with its csrf check comes last.
func socialAccountDeletion(s *replay.S) {
	gone, friend, asked, asking := s.User(isuDelGone), s.User(isuDelFriend), s.User(isuDelAsked), s.User(isuDelAsking)
	for _, u := range []*replay.Actor{gone, friend, asked, asking} {
		u.Enroll()
	}
	act(s, "gone asks friend", gone, isuDelFriend, "request", 200)
	act(s, "friend accepts", friend, isuDelGone, "accept", 200)
	act(s, "gone asks asked", gone, isuDelAsked, "request", 200)
	act(s, "asking asks gone", asking, isuDelGone, "request", 200)
	s.Step("gone's privacy", replay.Req{Method: "PUT", Path: "/api/users/me/privacy", Auth: gone.Bearer(), Want: 200,
		JSON: privacyBody("ALL", "NOBODY", "ALL", "FRIENDS")})

	s.Step("delete without auth", replay.Req{Method: "DELETE", Path: "/api/users/me", Auth: replay.Anonymous, Want: 401})
	s.Step("delete, sign-in 11 minutes ago", replay.Req{Method: "DELETE", Path: "/api/users/me", Want: 403,
		Auth: gone.BearerWith("sign-in 11 min ago", func(c map[string]any) { c["auth_time"] = c["iat"].(int64) - 660 })})
	s.Step("delete, sign-in 9 minutes ago", replay.Req{Method: "DELETE", Path: "/api/users/me", Want: 200,
		Auth: gone.BearerWith("sign-in 9 min ago", func(c map[string]any) { c["auth_time"] = c["iat"].(int64) - 540 })})

	s.Step("friend's profile of gone", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuDelGone), Auth: friend.Bearer(), Want: 404})
	s.Step("friend's list of gone", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d/friends", isuDelGone), Auth: friend.Bearer(), Want: 404})
	lists(s, "friend after the deletion", friend)
	lists(s, "asked after the deletion", asked)
	lists(s, "asking after the deletion", asking)
	s.Step("lookup after the deletion", replay.Req{Method: "POST", Path: "/api/users/lookup", Auth: friend.Bearer(), Want: 200,
		JSON: map[string]any{"isus": []int{isuDelGone, isuDelAsked}}})
	act(s, "friend asks gone", friend, isuDelGone, "request", 404)
	act(s, "friend removes gone", friend, isuDelGone, "remove", 404)
	s.Step("gone's old token reads data", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: gone.Bearer(), Want: 403})
	s.Step("gone's old token asks", replay.Req{Method: "POST", Path: friendPath(isuDelFriend, "request"), Auth: gone.Bearer(), Want: 403})
	s.Step("gone's id-token before consent", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: gone.Bearer(), Want: 403,
		JSON: map[string]any{"idToken": gone.IDToken(nil)}})

	// Signing in again makes a new, empty account: no friends, default audiences, no birthday choice.
	gone.Enroll()
	s.Step("the new account's data", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: gone.Bearer(), Want: 200})
	s.Step("the new account's privacy", replay.Req{Method: "GET", Path: "/api/users/me/privacy", Auth: gone.Bearer(), Want: 200})
	lists(s, "the new account", gone)
	s.Step("friend's profile of the new account", replay.Req{Method: "GET", Path: fmt.Sprintf("/api/users/%d", isuDelGone), Auth: friend.Bearer(), Want: 200})
	act(s, "friend asks the new account", friend, isuDelGone, "request", 200)
	act(s, "the new account accepts", gone, isuDelFriend, "accept", 200)
	s.Step("delete the new account at once", replay.Req{Method: "DELETE", Path: "/api/users/me", Auth: gone.FreshBearer(), Want: 200})
	lists(s, "friend after the second deletion", friend)

	// The web: a cookie write needs X-Web-Request first; the approval just made is the recent sign-in.
	web := s.User(isuDelWeb)
	web.Enroll()
	peer := s.User(isuDelWebPeer)
	peer.Enroll()
	act(s, "web user asks peer", web, isuDelWebPeer, "request", 200)
	cookie := web.ConnectWeb("delweb")
	s.Step("web delete without X-Web-Request", replay.Req{Method: "DELETE", Path: "/api/users/me", Auth: cookie, Want: 403})
	s.Step("web delete", replay.Req{Method: "DELETE", Path: "/api/users/me", Auth: cookie.WithHeader("X-Web-Request", "1"), Want: 200})
	s.Step("web cookie after the deletion", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: cookie, Want: 401})
	lists(s, "peer after the web deletion", peer)
}

// The archived Kotlin image still appends events for a live friends:read
// agent. Exercise REST before the first heartbeat, then poll as sport only.
// TestStartupEndToEnd covers the intentional difference with a live reader.
func socialFriendshipEvents(s *replay.S) {
	owner, actor := s.User(isuEvAgentOwner), s.User(isuEvActor)
	owner.Enroll()
	actor.Enroll()
	agent := owner.ConnectAgent("friendsagent", []string{"friends:read", "sport"})
	historicalFriendRequest(s, isuEvAgentOwner, isuEvActor)
	act(s, "actor asks owner", actor, isuEvAgentOwner, "request", 200)
	act(s, "actor asks again", actor, isuEvAgentOwner, "request", 200)
	act(s, "owner rejects", owner, isuEvActor, "reject", 200)
	act(s, "actor asks once more", actor, isuEvAgentOwner, "request", 200)
	act(s, "actor cancels", actor, isuEvAgentOwner, "cancel", 200)
	act(s, "owner asks actor", owner, isuEvActor, "request", 200)
	act(s, "actor accepts", actor, isuEvAgentOwner, "accept", 200)
	s.Step("agent friends", replay.Req{Method: "GET", Path: "/api/friends", Auth: agent, Want: 200})
	s.Step("agent cannot write", replay.Req{Method: "DELETE", Path: friendPath(isuEvActor, ""), Auth: agent, Want: 403})
	s.Step("agent cannot read privacy", replay.Req{Method: "GET", Path: "/api/users/me/privacy", Auth: agent, Want: 403})
	s.Step("stop reading friends before polling", replay.Req{Method: "PUT", Path: "/api/users/me/connections/{{friendsagent.connectionId}}/scopes", Auth: owner.Bearer(),
		JSON: map[string]any{"scopes": []string{"sport"}}, Want: 200})
	s.Step("agent polls: live for sport", replay.Req{Method: "GET", Path: "/api/client/events?wait=0", Auth: agent, Want: 200})
	s.Step("agent no longer reads friends", replay.Req{Method: "GET", Path: "/api/friends", Auth: agent, Want: 403})
	act(s, "owner asks the actor again (friends)", owner, isuEvActor, "request", 200)
	act(s, "actor removes owner", actor, isuEvAgentOwner, "remove", 200)
	act(s, "owner asks actor anew", owner, isuEvActor, "request", 200)
	act(s, "actor crosses it", actor, isuEvAgentOwner, "request", 200)
	page := s.Step("agent events at the end", replay.Req{Method: "GET", Path: "/api/client/events?wait=0", Auth: agent, Want: 200})
	for _, side := range replay.Sides {
		if page.Str(side, "data.nextCursor") != "1" || page.Str(side, "data.events.0.type") != "" {
			s.Failf("%s: expected only a filtered historical row", side)
		}
	}

	// The owner, with the agent and a phone registered, deletes the account: the connection and its events go.
	s.Step("owner registers the phone", replay.Req{Method: "POST", Path: "/api/device/register-device", Auth: owner.Bearer(), Want: 200,
		Header: map[string]string{"X-App-Version": "2.3.9 (239); android; github"},
		JSON:   map[string]any{"fcmToken": "replay-fcm-320141", "deviceName": "Replay Pixel", "platform": "ANDROID", "alertsAllowed": true}})
	s.Step("owner's devices", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: owner.Bearer(), Want: 200})
	s.Step("owner deletes the account", replay.Req{Method: "DELETE", Path: "/api/users/me", Auth: owner.FreshBearer(), Want: 200})
	s.Step("the agent after the deletion", replay.Req{Method: "GET", Path: "/api/client/events?wait=0", Auth: agent, Want: 401})
	s.Step("the actor's friends after the deletion", replay.Req{Method: "GET", Path: "/api/friends", Auth: actor.Bearer(), Want: 200})
}
