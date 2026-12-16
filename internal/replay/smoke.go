package replay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/jsontree"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/stand"
)

// Smoke calls the smoke endpoints of docs/ops/deployment.md#environments on one backend at base, then signs a user
// in and reads its data back, which proves the backend reads and writes the database it was started on. It returns
// one line per check and whether every check passed.
func Smoke(base string, realm *stand.Realm, isu int, seen []int) ([]string, bool) {
	client := &http.Client{Timeout: 30 * time.Second}
	ok := true
	var lines []string
	token := realm.Sign(stand.AccessClaims(isu, fmt.Sprintf("smoke-%d", isu), time.Now(), time.Hour))
	idToken := realm.Sign(map[string]any{
		"iss": stand.RealmIssuer, "typ": "ID", "azp": stand.RealmClient, "isu": isu, "sid": fmt.Sprintf("smoke-%d", isu),
		"exp": time.Now().Add(10 * time.Minute).Unix(), "iat": time.Now().Unix(),
		"family_name": "Смоуков", "given_name": "Тест",
	})
	check := func(method, path, body string, auth bool, wants []int, field, value string) {
		req, _ := http.NewRequest(method, base+path, strings.NewReader(body))
		if body != "" {
			req.Header.Set("Content-Type", "application/json")
		}
		if auth {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		status, got := 0, ""
		resp, err := client.Do(req)
		if err == nil {
			b, _ := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			status = resp.StatusCode
			if field != "" {
				if n, err := jsontree.Parse(b); err == nil && n.At(field) != nil {
					got = n.At(field).Text
				}
			}
		}
		pass := slices.Contains(wants, status) && (field == "" || got == value)
		if !pass {
			ok = false
		}
		mark := "ok  "
		if !pass {
			mark = "FAIL"
		}
		line := fmt.Sprintf("%s %s %s -> %d (want %v)", mark, method, path, status, wants)
		if field != "" {
			line += fmt.Sprintf(", %s = %q (want %q)", field, got, value)
		}
		if err != nil {
			line += ": " + err.Error()
		}
		lines = append(lines, line)
	}
	idBody, _ := json.Marshal(map[string]string{"idToken": idToken})
	ok200, no401 := []int{200}, []int{401}
	check("GET", "/api/app/version-info", "", false, ok200, "success", "true")
	check("GET", "/api/friends", "", false, no401, "error.code", "unauthorized")
	// Kotlin answers 400, Go 415: no body and no Content-Type (platform.md "Go differences", "Request bodies").
	check("POST", "/api/pair/challenges", "", false, []int{400, 415}, "", "")
	for _, p := range []string{"/api/admin/dashboard", "/api/admin/reviews/sync", "/api/admin/reviews/verification",
		"/api/admin/system/credentials", "/api/teachers/100001/reviews", "/api/teachers/summary-levels?isu=100001",
		"/api/admin/reviews/summaries"} {
		check("GET", p, "", false, no401, "", "")
	}
	check("PUT", "/api/teachers/100001/reviews/mine", "", false, no401, "", "")
	check("PUT", "/api/users/me/consent", `{"version":1}`, true, ok200, "", "")
	check("PUT", "/api/users/me/id-token", string(bytes.TrimSpace(idBody)), true, ok200, "", "")
	check("GET", "/api/users/me/data", "", true, ok200, "data.isu", fmt.Sprint(isu))
	check("GET", "/api/users/me/data", "", true, ok200, "data.name", "Смоуков Тест")
	// The users of the earlier rehearsal steps, written by the other image, read back.
	for _, earlier := range seen {
		check("GET", fmt.Sprintf("/api/users/%d", earlier), "", true, ok200, "data.user.isu", fmt.Sprint(earlier))
	}
	return lines, ok
}
