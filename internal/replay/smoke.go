package replay

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/jsontree"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/stand"
)

// Smoke calls the smoke endpoints of docs/ops/deployment.md#environments on one backend at base, then signs a user
// in and reads its data back, which proves the backend reads and writes the database it was started on. It returns
// one line per check and whether every check passed.
func Smoke(base string, realm *stand.Realm, isu int) ([]string, bool) {
	client := &http.Client{Timeout: 30 * time.Second}
	ok := true
	var lines []string
	token := realm.Sign(stand.AccessClaims(isu, fmt.Sprintf("smoke-%d", isu), time.Now(), time.Hour))
	idToken := realm.Sign(map[string]any{
		"iss": stand.RealmIssuer, "typ": "ID", "azp": stand.RealmClient, "isu": isu, "sid": fmt.Sprintf("smoke-%d", isu),
		"exp": time.Now().Add(10 * time.Minute).Unix(), "iat": time.Now().Unix(),
		"family_name": "Смоуков", "given_name": "Тест",
	})
	check := func(method, path, body string, auth bool, want int, field, value string) {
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
		pass := status == want && (field == "" || got == value)
		if !pass {
			ok = false
		}
		mark := "ok  "
		if !pass {
			mark = "FAIL"
		}
		line := fmt.Sprintf("%s %s %s -> %d (want %d)", mark, method, path, status, want)
		if field != "" {
			line += fmt.Sprintf(", %s = %q (want %q)", field, got, value)
		}
		if err != nil {
			line += ": " + err.Error()
		}
		lines = append(lines, line)
	}
	idBody, _ := json.Marshal(map[string]string{"idToken": idToken})
	check("GET", "/api/app/version-info", "", false, 200, "success", "true")
	check("GET", "/api/friends", "", false, 401, "error.code", "unauthorized")
	check("POST", "/api/pair/challenges", "", false, 400, "", "")
	for _, p := range []string{"/api/admin/dashboard", "/api/admin/reviews/sync", "/api/admin/reviews/verification",
		"/api/admin/system/credentials", "/api/teachers/100001/reviews", "/api/teachers/summary-levels?isu=100001",
		"/api/admin/reviews/summaries"} {
		check("GET", p, "", false, 401, "", "")
	}
	check("PUT", "/api/teachers/100001/reviews/mine", "", false, 401, "", "")
	check("PUT", "/api/users/me/consent", `{"version":1}`, true, 200, "", "")
	check("PUT", "/api/users/me/id-token", string(bytes.TrimSpace(idBody)), true, 200, "", "")
	check("GET", "/api/users/me/data", "", true, 200, "data.isu", fmt.Sprint(isu))
	check("GET", "/api/users/me/data", "", true, 200, "data.name", "Смоуков Тест")
	return lines, ok
}
