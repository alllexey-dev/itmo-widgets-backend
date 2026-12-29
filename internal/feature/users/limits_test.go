package users

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
)

// Copying everybody takes days instead of minutes, and one person's haste leaves the others alone.
func TestPeopleCannotBeCopiedInBulk(t *testing.T) {
	f := setup(t)
	f.insert(t, viewerISU, userOpts{})
	f.insert(t, 100002, userOpts{})
	page := make([]string, 50)
	for i := range page {
		page[i] = fmt.Sprint(300000 + i)
	}
	body := `{"isus":[` + strings.Join(page, ",") + `]}`
	lookup := func(body string) *apitest.Result {
		return f.srv.Do(t, http.MethodPost, "/api/users/lookup", body, apitest.Bearer(viewerISU))
	}
	for range lookupNumbersPerHour / len(page) {
		if res := lookup(body); res.Status != 200 {
			t.Fatalf("within the allowance: %d", res.Status)
		}
	}
	refused := func(res *apitest.Result) {
		t.Helper()
		if res.Status != http.StatusTooManyRequests || res.ErrorCode(t) != "rate_limited" {
			t.Fatalf("over the allowance: %d %s", res.Status, res.Body)
		}
	}
	refused(lookup(`{"isus":[100002]}`))
	if res := lookup(`{"isus":[]}`); res.Status != 200 {
		t.Fatalf("an empty page asks for nobody: %d", res.Status)
	}
	if res := f.srv.Do(t, http.MethodPost, "/api/users/lookup", body, apitest.Bearer(100002)); res.Status != 200 {
		t.Fatalf("another person: %d", res.Status)
	}

	for i := range peopleReadsPerHour {
		if res := f.get(t, []string{"/api/users/100002", "/api/users/100002/friends"}[i%2]); res.Status == http.StatusTooManyRequests {
			t.Fatalf("limited after %d reads", i)
		}
	}
	for _, path := range []string{"/api/users/100002", "/api/users/100002/friends"} {
		refused(f.get(t, path))
	}
	if res := f.get(t, "/api/friends"); res.Status == http.StatusTooManyRequests {
		t.Fatal("one's own friends are limited")
	}

	f.clock.Advance(time.Hour)
	if res := lookup(`{"isus":[100002]}`); res.Status != 200 {
		t.Fatalf("the next hour: %d", res.Status)
	}
}
