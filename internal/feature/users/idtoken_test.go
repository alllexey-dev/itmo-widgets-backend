package users

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
)

const tokenISU = 961101

func (f *fixture) upload(t *testing.T, raw string, with ...apitest.With) *apitest.Result {
	t.Helper()
	return f.srv.Do(t, http.MethodPut, "/api/users/me/id-token", `{"idToken":"`+raw+`"}`, append(with, apitest.Bearer(tokenISU))...)
}

func (f *fixture) uploadOK(t *testing.T, claims map[string]any) {
	t.Helper()
	res := f.upload(t, f.signIDToken(t, tokenISU, claims))
	if res.Status != http.StatusOK || !strings.Contains(string(res.Body), `"data":"Successfully updated"`) {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}

func (f *fixture) column(t *testing.T, id uuid.UUID, column string) *string {
	t.Helper()
	var v *string
	f.scalar(t, &v, `SELECT `+column+` FROM users WHERE id = $1`, id)
	return v
}

func value(s *string) string {
	if s == nil {
		return "<nil>"
	}
	return *s
}

// group is one element of the ITMO.ID groups claim.
func group(name string, course int, faculty int64, shortName string) map[string]any {
	return map[string]any{
		"qualification": map[string]any{"code": 90301, "name": "Synthetic qualification"},
		"name":          name,
		"course":        course,
		"faculty":       map[string]any{"name": "Synthetic faculty " + shortName, "short_name": shortName, "id": faculty},
	}
}

func (f *fixture) groupNames(t *testing.T, id uuid.UUID) string {
	t.Helper()
	u, err := f.s.User(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(u.Groups))
	for i, g := range u.Groups {
		names[i] = g.Name
	}
	return strings.Join(names, ",")
}

func TestIDTokenDataReachesTheRow(t *testing.T) {
	f := setup(t)
	id := f.insert(t, tokenISU, userOpts{name: "Synthetic before"})
	f.uploadOK(t, map[string]any{"name": "Synthetic after", "email": "synthetic@example.test", "gender": "male",
		"picture": "https://example.org/avatars/961101.jpg"})
	for column, want := range map[string]string{"name": "Synthetic after", "email": "synthetic@example.test", "gender": "male",
		"picture_url": "https://example.org/avatars/961101.jpg", "family_name": "<nil>", "given_name": "<nil>", "birthday": "<nil>"} {
		if got := value(f.column(t, id, column)); got != want {
			t.Errorf("%s: %s", column, got)
		}
	}
	// A claim of another JSON type is absent.
	f.uploadOK(t, map[string]any{"name": 7, "email": true})
	if f.column(t, id, "name") != nil || f.column(t, id, "email") != nil {
		t.Fatal("non-string claims stored")
	}
}

func TestTheNameIsFamilyThenGivenNameWhenTheTokenHasBothParts(t *testing.T) {
	f := setup(t)
	id := f.insert(t, tokenISU, userOpts{})
	f.uploadOK(t, map[string]any{"name": "Тест Синтетический", "family_name": " Синтетический ", "given_name": "Тест"})
	if value(f.column(t, id, "name")) != "Синтетический Тест" || value(f.column(t, id, "family_name")) != "Синтетический" ||
		value(f.column(t, id, "given_name")) != "Тест" {
		t.Fatal(value(f.column(t, id, "name")))
	}
	// A blank part is no part: the name claim stays as ITMO.ID sends it.
	f.uploadOK(t, map[string]any{"name": "Тест Синтетический", "family_name": "  ", "given_name": "Тест"})
	if value(f.column(t, id, "name")) != "Тест Синтетический" || f.column(t, id, "family_name") != nil {
		t.Fatal(value(f.column(t, id, "name")))
	}
}

func TestTheBirthdayIsTheDayAndMonthOfTheBirthdateAndATokenWithoutItClearsIt(t *testing.T) {
	f := setup(t)
	id := f.insert(t, tokenISU, userOpts{})
	for _, c := range []struct {
		birthdate any
		want      string
	}{
		{"2004-02-29", "02-29"},
		{"not a date", "<nil>"},
		{"1999-12-07", "12-07"},
		{nil, "<nil>"},
	} {
		claims := map[string]any{"name": "Synthetic after"}
		if c.birthdate != nil {
			claims["birthdate"] = c.birthdate
		}
		f.uploadOK(t, claims)
		if got := value(f.column(t, id, "birthday")); got != c.want {
			t.Errorf("%v: %s", c.birthdate, got)
		}
	}
}

func TestGroupsOfTheTokenReplaceTheStoredOnes(t *testing.T) {
	f := setup(t)
	id := f.insert(t, tokenISU, userOpts{})
	f.uploadOK(t, map[string]any{"groups": []any{group("K3221", 2, 90001, "SYN"), group("K3121c", 3, 90002, "SYN2")}})
	if got := f.groupNames(t, id); got != "K3121c,K3221" {
		t.Fatalf("%s", got)
	}
	var groupID uuid.UUID
	f.scalar(t, &groupID, `SELECT id FROM study_groups WHERE name = 'K3221'`)
	if groupID != nameUUIDFromBytes([]byte("K3221")) {
		t.Fatalf("%s", groupID)
	}
	// A second student of the same group upserts the same rows.
	other := f.insert(t, 961102, userOpts{})
	raw := f.signIDToken(t, 961102, map[string]any{"groups": []any{group("K3221", 2, 90001, "SYN")}})
	if res := f.srv.Do(t, http.MethodPut, "/api/users/me/id-token", `{"idToken":"`+raw+`"}`, apitest.Bearer(961102)); res.Status != 200 {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	if got := f.groupNames(t, other); got != "K3221" {
		t.Fatalf("%s", got)
	}
	var groups int
	f.scalar(t, &groups, `SELECT count(*) FROM study_groups`)
	if groups != 2 {
		t.Fatalf("%d groups", groups)
	}
	// One group less unlinks it; the group row stays for its other students.
	f.uploadOK(t, map[string]any{"groups": []any{group("K3221", 2, 90001, "SYN")}})
	if got := f.groupNames(t, id); got != "K3221" {
		t.Fatalf("%s", got)
	}
	// An unreadable claim keeps the stored groups.
	for _, claim := range []any{"not a list", nil, []any{map[string]any{"name": "K3221"}}, []any{group("K3221", 2, 90001, "SYN"), 7}} {
		f.uploadOK(t, map[string]any{"groups": claim})
		if got := f.groupNames(t, id); got != "K3221" {
			t.Fatalf("%v: %s", claim, got)
		}
	}
	// A token without the claim clears them.
	f.uploadOK(t, map[string]any{})
	if got := f.groupNames(t, id); got != "" {
		t.Fatalf("%s", got)
	}
}

func TestATokenOfAnotherISUOrWithoutOneChangesNothing(t *testing.T) {
	f := setup(t)
	id := f.insert(t, tokenISU, userOpts{name: "Synthetic before"})
	for _, c := range []struct {
		raw     string
		status  int
		message string
	}{
		{f.signIDToken(t, 961102, map[string]any{"name": "Other"}), 409, "User isu didn't match isu in idToken"},
		{f.signIDToken(t, nil, map[string]any{"name": "Other"}), 409, "Not found isu in idToken"},
		{f.signIDToken(t, "961101", map[string]any{"name": "Other"}), 409, "Not found isu in idToken"},
		// Not Backend's fault: a token that does not verify, an expired one above all, asks the app for a new one.
		{"broken.id.token", 400, "The ID token does not verify"},
		{f.signIDToken(t, viewerISU, map[string]any{"exp": time.Now().Add(-time.Hour).Unix()}), 400, "The ID token does not verify"},
	} {
		res := f.upload(t, c.raw)
		if res.Status != c.status || !strings.Contains(string(res.Body), c.message) {
			t.Errorf("%s: %d %s", c.message, res.Status, res.Body)
		}
	}
	if value(f.column(t, id, "name")) != "Synthetic before" {
		t.Fatal("changed")
	}
	if res := f.srv.Do(t, http.MethodPut, "/api/users/me/id-token", `{}`, apitest.Bearer(tokenISU)); res.Status != 400 {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}

func TestTheSessionOfTheTokenIsRecordedForTheCallingInstall(t *testing.T) {
	f := setup(t)
	id := f.insert(t, tokenISU, userOpts{})
	install := uuid.New()
	res := f.upload(t, f.signIDToken(t, tokenISU, map[string]any{"sid": "synthetic-sid"}),
		apitest.Header(client.HeaderXClient, "kind=android; version=2.3.0; install="+install.String()))
	if res.Status != 200 || len(f.sessions.calls) != 1 {
		t.Fatalf("%d %s %+v", res.Status, res.Body, f.sessions.calls)
	}
	call := f.sessions.calls[0]
	if call.user != id || call.sid != "synthetic-sid" || call.header == nil || call.header.Install == nil || *call.header.Install != install {
		t.Fatalf("%+v", call)
	}
	// Without a sid nothing is recorded.
	f.uploadOK(t, map[string]any{})
	if len(f.sessions.calls) != 1 {
		t.Fatalf("%+v", f.sessions.calls)
	}
}

func TestBirthdayOf(t *testing.T) {
	for in, want := range map[string]string{"2005-03-12": "03-12", " 1999-12-07 ": "12-07", "2004-02-29": "02-29", "2005-02-29": "02-29"} {
		if got := birthdayOf(&in); got == nil || *got != want {
			t.Errorf("%q: %v", in, got)
		}
	}
	for _, in := range []string{"", "2005", "2005-03", "12.03.2005", "2005-13-01", "2005-00-10", "2005-02-30", "2005-04-31",
		"2005-03-12T00:00:00Z", "2005-03-00"} {
		if got := birthdayOf(&in); got != nil {
			t.Errorf("%q: %s", in, *got)
		}
	}
	if birthdayOf(nil) != nil {
		t.Error("nil")
	}
}

func TestNameUUIDFromBytesIsJavas(t *testing.T) {
	// UUID.nameUUIDFromBytes(new byte[0]) in Java.
	if got := nameUUIDFromBytes(nil).String(); got != "d41d8cd9-8f00-3204-a980-0998ecf8427e" {
		t.Fatal(got)
	}
}
