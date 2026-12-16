package replay

import (
	"crypto/rsa"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/stand"
)

// Actor is a user of the stand: an ISU number with the ITMO.ID profile its ID token carries. All data is made up.
type Actor struct {
	s      *S
	ISU    int
	Sid    string
	Family string
	Given  string
	Email  string
	// Groups is the ITMO.ID `groups` claim; nil leaves it out.
	Groups []Group
}

// Group is one entry of the ITMO.ID groups claim.
type Group struct {
	Name          string
	Course        int
	FacultyID     int64
	FacultyName   string
	FacultyShort  string
	Qualification int64
	QualName      string
}

func (g Group) claim() map[string]any {
	return map[string]any{
		"name": g.Name, "course": g.Course,
		"faculty":       map[string]any{"id": g.FacultyID, "name": g.FacultyName, "short_name": g.FacultyShort},
		"qualification": map[string]any{"code": g.Qualification, "name": g.QualName},
	}
}

// DefaultGroup is a made-up group for actors that need one.
var DefaultGroup = Group{Name: "R3999", Course: 2, FacultyID: 900001, FacultyName: "Факультет тестовых данных",
	FacultyShort: "ФТД", Qualification: 9000001, QualName: "Бакалавр"}

// User is an actor with a made-up profile: "Тестов<isu> Тест", one group. A made-up ISU number that a user of the
// snapshot already has stops the scenario: scenarios must never act as a real user (see Existing).
func (s *S) User(isu int) *Actor {
	if slices.Contains(s.r.snapshot, isu) {
		panic(fmt.Sprintf("the made-up ISU number %d belongs to a user of the snapshot; pick another", isu))
	}
	return &Actor{s: s, ISU: isu, Sid: fmt.Sprintf("replay-sid-%d", isu), Family: fmt.Sprintf("Тестов%d", isu),
		Given: "Тест", Email: fmt.Sprintf("u%d@example.invalid", isu), Groups: []Group{DefaultGroup}}
}

// SnapshotUsers are the ISU numbers of the users the snapshot brought, in order; none on the empty snapshot.
func (s *S) SnapshotUsers() []int { return slices.Clone(s.r.snapshot) }

// Existing is a user of the snapshot, for read-only scenarios: only its access tokens are meaningful, the profile
// is empty because the stand has no ID token of a real user.
func (s *S) Existing(isu int) *Actor {
	return &Actor{s: s, ISU: isu, Sid: fmt.Sprintf("replay-sid-%d", isu)}
}

func (a *Actor) access(now time.Time, authAge time.Duration) map[string]any {
	return stand.AccessClaims(a.ISU, a.Sid, now, authAge)
}

// AccessToken is a valid ITMO.ID access token, signed in an hour ago (so not recent enough for account deletion).
func (a *Actor) AccessToken() string {
	return a.s.r.realm.Sign(a.access(time.Now(), time.Hour))
}

// Bearer is AccessToken as a credential.
func (a *Actor) Bearer() Auth { return Bearer(a.AccessToken(), fmt.Sprintf("bearer %d", a.ISU)) }

// FreshBearer is a bearer signed in a minute ago (recent sign-in).
func (a *Actor) FreshBearer() Auth {
	return Bearer(a.s.r.realm.Sign(a.access(time.Now(), time.Minute)), fmt.Sprintf("fresh bearer %d", a.ISU))
}

// BearerWith is a bearer whose claims edit changed (delete a claim, set another typ or azp).
func (a *Actor) BearerWith(label string, edit func(claims map[string]any)) Auth {
	c := maps.Clone(a.access(time.Now(), time.Hour))
	edit(c)
	return Bearer(a.s.r.realm.Sign(c), label)
}

// ExpiredBearer expired five minutes ago, past the 60 s leeway of both backends.
func (a *Actor) ExpiredBearer() Auth {
	now := time.Now()
	c := a.access(now.Add(-20*time.Minute), time.Hour)
	c["exp"] = now.Add(-5 * time.Minute).Unix()
	return Bearer(a.s.r.realm.Sign(c), fmt.Sprintf("expired bearer %d", a.ISU))
}

// WrongKeyBearer is signed with a key the realm does not publish, under the realm's key id.
func (a *Actor) WrongKeyBearer() Auth {
	return Bearer(stand.SignWith(a.s.r.otherKey(), stand.RealmKeyID, a.access(time.Now(), time.Hour)),
		fmt.Sprintf("wrongly signed bearer %d", a.ISU))
}

// IDTokenClaims are the claims of the actor's ITMO.ID ID token (typ ID), as PUT /api/users/me/id-token reads them.
func (a *Actor) IDTokenClaims() map[string]any {
	now := time.Now()
	c := map[string]any{
		"iss": stand.RealmIssuer, "sub": "replay-" + a.Sid, "aud": stand.RealmClient, "typ": "ID",
		"azp": stand.RealmClient, "exp": now.Add(10 * time.Minute).Unix(), "iat": now.Unix(),
		"auth_time": now.Add(-time.Hour).Unix(), "sid": a.Sid, "isu": a.ISU,
		"family_name": a.Family, "given_name": a.Given, "name": a.Given + " " + a.Family, "email": a.Email,
		"gender": "male", "birthdate": "2004-05-06", "picture": "https://example.invalid/p.png",
	}
	if a.Groups != nil {
		var gs []map[string]any
		for _, g := range a.Groups {
			gs = append(gs, g.claim())
		}
		c["groups"] = gs
	}
	return c
}

// IDToken is the actor's signed ID token; edit, when not nil, changes the claims first.
func (a *Actor) IDToken(edit func(claims map[string]any)) string {
	c := a.IDTokenClaims()
	if edit != nil {
		edit(c)
	}
	return a.s.r.realm.Sign(c)
}

// Enroll turns the services on for the actor the way the app does on first start: PUT consent, then PUT id-token.
// Both are steps of the scenario, compared like any other.
func (a *Actor) Enroll() {
	a.s.Step(fmt.Sprintf("enroll %d: consent", a.ISU), Req{Method: "PUT", Path: "/api/users/me/consent", Auth: a.Bearer(),
		JSON: map[string]any{"version": 1}, Want: 200})
	a.s.Step(fmt.Sprintf("enroll %d: id-token", a.ISU), Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: a.Bearer(),
		JSON: map[string]any{"idToken": a.IDToken(nil)}, Want: 200})
}

// otherKey is one RSA key per run that the realm does not publish.
func (r *Runner) otherKey() *rsa.PrivateKey {
	r.otherOnce.Do(func() { r.other = stand.OtherKey() })
	return r.other
}
