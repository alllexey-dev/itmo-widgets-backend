package app

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

// The way of a web service through the real process (ITMO.Widgets ADR 0052): the admin registers it and grants a role
// in the cabinet, the browser's iw_sso cookie opens it at once, a revocation closes it on the next request and ends
// the connections of its client. The ids are made up.

const serviceIcon = "data:image/svg+xml,%3Csvg/%3E"

// cookieOf is the value a reply sets for a cookie, "" for none.
func cookieOf(r reply, name string) string {
	for _, c := range (&http.Response{Header: r.header}).Cookies() {
		if c.Name == name {
			return c.Value
		}
	}
	return ""
}

func dataOf(t *testing.T, r reply, v any) {
	t.Helper()
	body := struct{ Data any }{Data: v}
	if err := json.Unmarshal([]byte(r.body), &body); err != nil {
		t.Fatalf("%v: %s", err, r.body)
	}
}

type serviceWorld struct {
	*process
	admin, member uuid.UUID
	// adminWeb are the headers of the admin's cabinet.
	adminWeb []string
}

func newServiceWorld(t *testing.T) *serviceWorld {
	o := newOutside(t)
	w := &serviceWorld{process: startProcess(t, o, pgtest.URL(t), nil)}
	w.admin, w.member = enroll(t, w.d, moderatorISU), enroll(t, w.d, friendISU)
	exec(t, w.d, `INSERT INTO user_roles (user_id, role, granted_at) VALUES ($1, 'ADMIN', now())`, w.admin)
	w.adminWeb = []string{"Cookie: iw_client=" + w.browser(t, w.admin), "X-Web-Request: 1"}
	return w
}

// browser connects a web connection of the user and returns its iw_client token.
func (w *serviceWorld) browser(t *testing.T, user uuid.UUID) string {
	t.Helper()
	token, hash := connectionToken(string(rune('a' + w.count(t, `SELECT count(*) FROM connections`))))
	exec(t, w.d, `INSERT INTO connections (id, user_id, client, name, scopes, token_hash, created_at, approved_at)
		VALUES ($1, $2, 'WEB', 'Synthetic browser', 'user', $3, now(), now())`, uuid.New(), user, hash)
	return token
}

// sso asks the iw_sso cookie for a connected browser.
func (w *serviceWorld) sso(t *testing.T, client string) string {
	t.Helper()
	r := w.http.do("POST", "/api/client/sso", "", "Cookie: iw_client="+client, "X-Web-Request: 1").expect(t, "sso", 200, "")
	token := cookieOf(r, "iw_sso")
	if !strings.HasPrefix(token, "iws_") {
		t.Fatalf("no iw_sso: %v", r.header)
	}
	return token
}

func (w *serviceWorld) authz(service, sso string, headers ...string) reply {
	if sso != "" {
		headers = append(headers, "Cookie: iw_sso="+sso)
	}
	return w.http.do("GET", "/internal/authz?service="+service, "", append(headers, "X-Forwarded-Method: GET")...)
}

func (w *serviceWorld) save(t *testing.T, id, visibility string, client *string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"path": "/" + id, "name": "Сервис " + id, "icon": serviceIcon, "visibility": visibility,
		"roles": []string{"member", "admin"}, "clientId": client})
	if err != nil {
		t.Fatal(err)
	}
	var saved struct{ Secret *string }
	dataOf(t, w.http.do("PUT", "/api/admin/services/"+id, string(body), w.adminWeb...).expect(t, "save "+id, 200, ""), &saved)
	if saved.Secret == nil {
		return ""
	}
	return *saved.Secret
}

func (w *serviceWorld) access(t *testing.T, method, id string, isu int, body string) reply {
	t.Helper()
	return w.http.do(method, fmt.Sprintf("/api/admin/services/%s/access/%d", id, isu), body, w.adminWeb...).
		expect(t, method+" access", 200, "")
}

func (w *serviceWorld) navIDs(t *testing.T, headers ...string) []string {
	t.Helper()
	var nav struct {
		User     *struct{ ISU int }
		Services []struct{ ID string }
	}
	dataOf(t, w.http.do("GET", "/api/nav", "", headers...).expect(t, "nav", 200, ""), &nav)
	out := []string{}
	if nav.User != nil {
		out = append(out, fmt.Sprint(nav.User.ISU))
	}
	for _, s := range nav.Services {
		out = append(out, s.ID)
	}
	return out
}

func TestServiceAccessEndToEnd(t *testing.T) {
	w := newServiceWorld(t)
	secret := w.save(t, "synthetic-closed", "closed", nil)
	w.save(t, "synthetic-open", "public", nil)
	client := w.browser(t, w.member)
	sso := w.sso(t, client)

	// Without a role the closed service is the same as one that does not exist, for a person and for nobody.
	unknown := w.authz("no-such-service", sso).expect(t, "unknown", 404, "not_found")
	for _, cookie := range []string{"", sso, "iws_" + strings.Repeat("x", 43)} {
		if got := w.authz("synthetic-closed", cookie).expect(t, "no role", 404, "not_found"); got.body != unknown.body {
			t.Fatalf("a closed service answers %s, an unknown one %s", got.body, unknown.body)
		}
	}
	if got := w.navIDs(t, "Cookie: iw_client="+client); strings.Join(got, " ") != fmt.Sprint(friendISU, " synthetic-open") {
		t.Fatalf("nav without a role %q", got)
	}

	// Granted in the cabinet: open on the next request, in the menu and in the service's own list.
	w.access(t, "PUT", "synthetic-closed", friendISU, `{"role":"member"}`)
	got := w.authz("synthetic-closed", sso).expect(t, "with a role", 200, "")
	if got.header.Get("X-IW-User") != fmt.Sprint(friendISU) || got.header.Get("X-IW-Role") != "member" {
		t.Fatalf("headers %v", got.header)
	}
	if got := w.navIDs(t, "Cookie: iw_client="+client); strings.Join(got, " ") != fmt.Sprint(friendISU, " synthetic-closed synthetic-open") {
		t.Fatalf("nav with a role %q", got)
	}
	if got := w.navIDs(t); strings.Join(got, " ") != "synthetic-open" {
		t.Fatalf("anonymous nav %q", got)
	}
	members := w.http.do("GET", "/internal/services/synthetic-closed/access", "", "X-IW-Secret: "+secret).expect(t, "members", 200, "")
	if !strings.Contains(members.body, fmt.Sprintf(`[{"isu":%d,"role":"member"}]`, friendISU)) {
		t.Fatalf("members %s", members.body)
	}

	// Revoked: closed on the next request.
	w.access(t, "DELETE", "synthetic-closed", friendISU, "")
	w.authz("synthetic-closed", sso).expect(t, "revoked", 404, "not_found")

	// The cookie dies with the browser's connection.
	w.access(t, "PUT", "synthetic-closed", friendISU, `{"role":"admin"}`)
	w.authz("synthetic-closed", sso).expect(t, "granted again", 200, "")
	out := w.http.do("DELETE", "/api/client/self", "", "Cookie: iw_client="+client, "X-Web-Request: 1").expect(t, "sign out", 200, "")
	if set := strings.Join(out.header.Values("Set-Cookie"), "\n"); !strings.Contains(set, "iw_client=;") || !strings.Contains(set, "iw_sso=; Path=/;") {
		t.Fatalf("sign out sets %q", set)
	}
	w.authz("synthetic-closed", sso).expect(t, "signed out", 404, "not_found")
}

// pairable registers a client app and gives it to a closed service.
func (w *serviceWorld) pairable(t *testing.T) {
	t.Helper()
	w.http.do("PUT", "/api/admin/connection-clients/synthetic-app", `{"id":"synthetic-app","kind":"app","name":"Synthetic app",
		"homepage":null,"iconUrl":null,"deployment":"hosted","auth":"public","status":"active","maxPerUser":50,"returnUrl":null,"keys":[],
		"grants":[{"id":"widgets:links:read","required":false,"requestedByDefault":true,"purpose":null}]}`, w.adminWeb...).
		expect(t, "client", 200, "")
	client := "synthetic-app"
	w.save(t, "synthetic-closed", "closed", &client)
}

type challenge struct{ ChallengeID, Code, ClaimSecret string }

func (w *serviceWorld) challenge(t *testing.T) challenge {
	t.Helper()
	var c challenge
	dataOf(t, w.http.do("POST", "/api/pair/challenges", `{"kind":"CONNECT","clientId":"synthetic-app","name":"Synthetic","keyCommitment":"`+
		base64.RawURLEncoding.EncodeToString(make([]byte, 32))+`","grants":[{"id":"widgets:links:read"}]}`).expect(t, "challenge", 200, ""), &c)
	return c
}

func (w *serviceWorld) openCode(t *testing.T, c challenge) reply {
	t.Helper()
	return w.http.do("POST", "/api/users/me/pair/"+c.Code+"/open?protocol=2", "", bearer(t, w.o, friendISU))
}

func (w *serviceWorld) approve(t *testing.T, c challenge) reply {
	t.Helper()
	return w.http.do("POST", "/api/users/me/pair/"+c.ChallengeID+"/approve", `{"granted":["widgets:links:read"]}`, bearer(t, w.o, friendISU))
}

func TestARoleDecidesThePairingOfTheServicesClient(t *testing.T) {
	w := newServiceWorld(t)
	w.pairable(t)
	live := func() int {
		return w.count(t, `SELECT count(*) FROM connections WHERE client_id = 'synthetic-app' AND revoked_at IS NULL`)
	}

	c := w.challenge(t)
	w.openCode(t, c).expect(t, "open without a role", 403, "permission_denied")

	w.access(t, "PUT", "synthetic-closed", friendISU, `{"role":"member"}`)
	w.openCode(t, c).expect(t, "open", 200, "")
	// Revoked between the open and the approval.
	w.access(t, "DELETE", "synthetic-closed", friendISU, "")
	w.approve(t, c).expect(t, "approve without a role", 403, "permission_denied")
	if live() != 0 {
		t.Fatal("a refused approval left a connection")
	}

	w.access(t, "PUT", "synthetic-closed", friendISU, `{"role":"member"}`)
	w.approve(t, c).expect(t, "approve", 200, "")
	var claimed struct{ Token string }
	dataOf(t, w.http.do("POST", "/api/pair/challenges/"+c.ChallengeID+"/claim", `{"claimSecret":"`+c.ClaimSecret+`"}`).
		expect(t, "claim", 200, ""), &claimed)
	w.http.do("GET", "/api/client/me", "", "Authorization: Bearer "+claimed.Token).expect(t, "connected", 200, "")

	revoked := w.access(t, "DELETE", "synthetic-closed", friendISU, "")
	if !strings.Contains(revoked.body, `"revokedConnections":1`) || live() != 0 {
		t.Fatalf("revocation %s, %d live", revoked.body, live())
	}
	w.http.do("GET", "/api/client/me", "", "Authorization: Bearer "+claimed.Token).expect(t, "disconnected", 401, "unauthorized")
}

// An approval and a revocation at the same time never leave a connection without a role.
func TestApprovalAndRevocationRace(t *testing.T) {
	w := newServiceWorld(t)
	w.pairable(t)
	for range 8 {
		w.access(t, "PUT", "synthetic-closed", friendISU, `{"role":"member"}`)
		c := w.challenge(t)
		w.openCode(t, c).expect(t, "open", 200, "")
		var both sync.WaitGroup
		both.Go(func() { w.approve(t, c) })
		both.Go(func() {
			w.http.do("DELETE", fmt.Sprintf("/api/admin/services/synthetic-closed/access/%d", friendISU), "", w.adminWeb...)
		})
		both.Wait()
		if n := w.count(t, `SELECT count(*) FROM service_access`); n != 0 {
			t.Fatalf("%d roles left", n)
		}
		if n := w.count(t, `SELECT count(*) FROM connections WHERE client_id = 'synthetic-app' AND revoked_at IS NULL`); n != 0 {
			t.Fatalf("%d live connections without a role", n)
		}
		// A free address for the next code: pairing allows ten unclaimed ones per window.
		exec(t, w.d, `DELETE FROM connection_pair_challenges`)
	}
}

// Credentials the proxy forwards never decide on /internal, and a broken one does not turn the answer into a 401.
func TestInternalRoutesIgnoreTheVisitorsCredentials(t *testing.T) {
	w := newServiceWorld(t)
	w.save(t, "synthetic-open", "public", nil)
	client := w.browser(t, w.member)
	for _, header := range []string{"Authorization: Bearer broken", bearer(t, w.o, friendISU), "Cookie: iw_client=" + client} {
		got := w.authz("synthetic-open", "", header).expect(t, header, 200, "")
		if got.header.Get("X-IW-User") != "" {
			t.Fatalf("%s named the visitor", header)
		}
	}
	// iw_sso is no credential of the API.
	w.http.do("GET", "/api/client/me", "", "Cookie: iw_sso="+w.sso(t, client)).expect(t, "iw_sso on the API", 401, "unauthorized")
}
