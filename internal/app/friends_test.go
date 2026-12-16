package app

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
)

// The users and social modules together on a real database: enrollment through the real identity, a friend request
// and its acceptance, and the profiles both sides see afterwards.
func TestFriendshipThroughUsersAndSocial(t *testing.T) {
	w := newWorld(t)
	cfg := testConfig(t, pgtest.URL(t), "n-friends")
	opt := w.options(cfg, Options{})
	opt.Ports.Users = nil
	h := build(t, cfg, opt).Handler()
	do := func(isu int, method, path, body string) (int, map[string]any) {
		t.Helper()
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.Header.Set("Authorization", w.realm.Bearer(t, isu, "phone"))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		var out map[string]any
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("%s %s: %d %s", method, path, rec.Code, rec.Body)
		}
		return rec.Code, out
	}
	const a, b = 971001, 971002
	if status, _ := do(a, http.MethodGet, "/api/users/me/data", ""); status != http.StatusForbidden {
		t.Fatalf("before consent: %d", status)
	}
	for _, isu := range []int{a, b} {
		if status, body := do(isu, http.MethodPut, "/api/users/me/consent", `{"version":1}`); status != 200 {
			t.Fatalf("consent %d: %d %v", isu, status, body)
		}
	}
	relationship := func(body map[string]any) string {
		return fmt.Sprint(body["data"].(map[string]any)["relationship"])
	}
	if status, body := do(a, http.MethodPost, fmt.Sprintf("/api/friends/%d/request", b), ""); status != 200 || relationship(body) != "OUTGOING" {
		t.Fatalf("request: %d %v", status, body)
	}
	if status, body := do(b, http.MethodGet, "/api/friends/requests/incoming", ""); status != 200 || len(body["data"].([]any)) != 1 {
		t.Fatalf("incoming: %d %v", status, body)
	}
	if status, body := do(b, http.MethodPost, fmt.Sprintf("/api/friends/%d/accept", a), ""); status != 200 || relationship(body) != "FRIENDS" {
		t.Fatalf("accept: %d %v", status, body)
	}
	if status, body := do(a, http.MethodPost, fmt.Sprintf("/api/friends/%d/accept", b), ""); status != 200 || relationship(body) != "FRIENDS" {
		t.Fatalf("accept again: %d %v", status, body)
	}
	if status, body := do(a, http.MethodGet, fmt.Sprintf("/api/users/%d", b), ""); status != 200 || relationship(body) != "FRIENDS" {
		t.Fatalf("profile: %d %v", status, body)
	}
	if status, body := do(b, http.MethodGet, fmt.Sprintf("/api/users/%d/friends", a), ""); status != 200 || len(body["data"].([]any)) != 1 {
		t.Fatalf("friends of a: %d %v", status, body)
	}
	if status, body := do(a, http.MethodPost, fmt.Sprintf("/api/friends/%d/request", a), ""); status != 400 {
		t.Fatalf("self: %d %v", status, body)
	}
	if status, body := do(a, http.MethodDelete, fmt.Sprintf("/api/friends/%d", b), ""); status != 200 || relationship(body) != "NONE" {
		t.Fatalf("remove: %d %v", status, body)
	}
	if status, body := do(a, http.MethodPost, "/api/friends/971009/request", ""); status != 404 {
		t.Fatalf("unknown: %d %v", status, body)
	}
}
