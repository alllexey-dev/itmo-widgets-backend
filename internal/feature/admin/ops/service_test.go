package ops

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The Kotlin Admin*ServiceTest scenarios of this half, through the routes.

// adminWorld is a world with an admin and a moderator, served.
func adminWorld(t *testing.T) (*world, uuid.UUID) {
	w := newWorld(t)
	admin := w.user(t, adminISU, wire.UserRoleAdmin)
	w.user(t, moderatorISU, wire.UserRoleModerator)
	w.serve(t)
	return w, admin
}

func TestUserSearchMatchesAnISUPrefixANamePartAndAStoredGroupNewestFirst(t *testing.T) {
	w, _ := adminWorld(t)
	older := w.user(t, 975401)
	w.user(t, 975402, wire.UserRoleModerator)
	w.group(t, older, "P3215", 3)
	w.group(t, older, "K3221", 3)
	w.group(t, older, "M4100", 4)
	isus := func(path string) ([]int, int64) {
		t.Helper()
		var page wire.AdminPage[wire.AdminUserItem]
		w.ok(t, adminISU, "GET", path, nil, &page)
		out := make([]int, len(page.Items))
		for i, u := range page.Items {
			out[i] = u.ISU
		}
		return out, page.Total
	}
	if got, total := isus("/api/admin/users?query=%209754%20"); !slices.Equal(got, []int{975402, 975401}) || total != 2 {
		t.Fatalf("ISU prefix: %v %d", got, total)
	}
	if got, _ := isus("/api/admin/users?query=USER%20975401"); !slices.Equal(got, []int{975401}) {
		t.Fatalf("name: %v", got)
	}
	if got, _ := isus("/api/admin/users?query=k32"); !slices.Equal(got, []int{975401}) {
		t.Fatalf("group: %v", got)
	}
	if got, _ := isus("/api/admin/users?query=%25"); len(got) != 0 {
		t.Fatalf("a literal percent: %v", got)
	}
	if got, total := isus("/api/admin/users?role=MODERATOR"); !slices.Equal(got, []int{975402, moderatorISU}) || total != 2 {
		t.Fatalf("role: %v %d", got, total)
	}
	if got, total := isus("/api/admin/users?restricted=true"); len(got) != 0 || total != 0 {
		t.Fatalf("restricted: %v %d", got, total)
	}
	if got, total := isus("/api/admin/users?restricted=false&size=2&page=1"); !slices.Equal(got, []int{adminISU, moderatorISU}) || total != 4 {
		t.Fatalf("not restricted: %v %d", got, total)
	}

	var page wire.AdminPage[wire.AdminUserItem]
	w.ok(t, adminISU, "GET", "/api/admin/users?query=9754", nil, &page)
	if page.Page != 0 || page.Size != 20 || page.Total != 2 {
		t.Fatalf("%+v", page)
	}
	first, second := page.Items[0], page.Items[1]
	if first.Name != "Synthetic User 975402" || !slices.Equal(first.Roles, []string{"MODERATOR"}) || len(first.Groups) != 0 ||
		first.ActiveRestrictions != 0 {
		t.Fatalf("%+v", first)
	}
	var groups []string
	for _, g := range second.Groups {
		groups = append(groups, g.Name)
	}
	if !slices.Equal(groups, []string{"M4100", "K3221", "P3215"}) || len(second.Roles) != 0 || second.Roles == nil {
		t.Fatalf("%+v", second)
	}
}

func TestUserDetailJoinsRolesDevicesFriendsLinksActivityAndClients(t *testing.T) {
	w, _ := adminWorld(t)
	w.fails(t, adminISU, "GET", "/api/admin/users/975499", nil, http.StatusNotFound, "not_found", "User not found")
	user := w.user(t, 975401, wire.UserRoleModerator)
	w.group(t, user, "P3215", 3)
	seen := start.Add(-time.Hour)
	w.lastSeen[user] = seen
	w.friends[user] = 3
	w.links[user] = 2
	w.agents[user] = true
	w.devices[user] = []wire.AdminDevice{{Name: "Synthetic phone", LastLogin: jsonx.NewInstant(seen), Platform: wire.AppPlatformAndroid}}
	mcp, web := uuid.New(), uuid.New()
	w.names[mcp] = "Synthetic agent"
	w.installs[user] = []ports.ClientInstall{
		{Kind: client.ClientKindMcp, InstanceID: mcp, Version: "1.0", FirstSeenAt: seen, LastSeenAt: start},
		{Kind: client.ClientKindAndroid, InstanceID: uuid.New(), Version: "2.3.0", FirstSeenAt: seen, LastSeenAt: seen},
		{Kind: client.ClientKindWeb, InstanceID: web, Version: "abc123", FirstSeenAt: seen, LastSeenAt: seen},
	}
	var d wire.AdminUserDetail
	w.ok(t, adminISU, "GET", "/api/admin/users/975401", nil, &d)
	if d.User.ISU != 975401 || d.User.Name != "Synthetic User 975401" || !slices.Equal(d.Roles, []string{"MODERATOR"}) ||
		len(d.Groups) != 1 || d.Groups[0].Name != "P3215" || d.FriendsCount != 3 || d.LinksCount != 2 || !d.AgentAccess ||
		d.LastSeen == nil || !d.LastSeen.Time.Equal(seen) || len(d.Devices) != 1 || len(d.Restrictions) != 0 {
		t.Fatalf("%+v", d)
	}
	if len(d.Clients) != 3 || d.Clients[0].Name == nil || *d.Clients[0].Name != "Synthetic agent" || d.Clients[1].Name != nil ||
		d.Clients[2].Name != nil || d.Clients[0].Kind != client.ClientKindMcp {
		t.Fatalf("%+v", d.Clients)
	}

	// Without devices, clients or activity the lists are empty and lastSeen null.
	w.user(t, 975402)
	res := w.do(t, adminISU, "GET", "/api/admin/users/975402", nil)
	for _, part := range []string{`"devices":[]`, `"restrictions":[]`, `"clients":[]`, `"lastSeen":null`, `"roles":[]`} {
		if !strings.Contains(string(res.Body), part) {
			t.Fatalf("no %s: %s", part, res.Body)
		}
	}
}

func TestTheModeratorRoleIsIdempotentAndAuditedOncePerChange(t *testing.T) {
	w, _ := adminWorld(t)
	w.user(t, 975401)
	path := "/api/admin/users/975401/roles/MODERATOR"
	var roles []string
	w.ok(t, adminISU, "PUT", path, nil, &roles)
	if !slices.Equal(roles, []string{"MODERATOR"}) {
		t.Fatal(roles)
	}
	w.ok(t, adminISU, "PUT", path, nil, &roles)
	w.ok(t, adminISU, "DELETE", path, nil, &roles)
	if roles == nil || len(roles) != 0 {
		t.Fatal(roles)
	}
	w.ok(t, adminISU, "DELETE", path, nil, nil)
	w.wantAudits(t, "ROLE_GRANTED user:975401 role MODERATOR", "ROLE_REVOKED user:975401 role MODERATOR")

	// ADMIN is granted only by SQL; unknown users are 404; an admin's roles come in enum order.
	w.fails(t, adminISU, "PUT", "/api/admin/users/975401/roles/ADMIN", nil, http.StatusBadRequest, "invalid_request_data", "")
	w.fails(t, adminISU, "PUT", "/api/admin/users/975499/roles/MODERATOR", nil, http.StatusNotFound, "not_found", "User not found")
	w.ok(t, adminISU, "PUT", fmt.Sprintf("/api/admin/users/%d/roles/MODERATOR", adminISU), nil, &roles)
	if !slices.Equal(roles, []string{"MODERATOR", "ADMIN"}) {
		t.Fatal(roles)
	}
}

func TestAgentAccessIsAuditedOncePerChange(t *testing.T) {
	w, _ := adminWorld(t)
	user := w.user(t, 975401)
	path := "/api/admin/users/975401/agent-access"
	var got wire.AdminAgentAccess
	w.ok(t, adminISU, "PUT", path, `{"enabled":true}`, &got)
	if !got.Enabled || !w.agents[user] {
		t.Fatal(got)
	}
	w.ok(t, adminISU, "PUT", path, `{"enabled":true}`, nil)
	w.ok(t, adminISU, "PUT", path, `{"enabled":false}`, &got)
	if got.Enabled || w.agents[user] {
		t.Fatal(got)
	}
	w.wantAudits(t, "AGENT_ACCESS_GRANTED user:975401 -", "AGENT_ACCESS_REVOKED user:975401 -")
	w.fails(t, adminISU, "PUT", "/api/admin/users/975499/agent-access", `{"enabled":true}`, http.StatusNotFound, "not_found", "")
}

func TestTheGraphListsEveryUserAndSplitsFriendshipsFromRequests(t *testing.T) {
	w, _ := adminWorld(t)
	user := w.user(t, 975401)
	w.group(t, user, "P3215", 3)
	w.group(t, user, "M4100", 4)
	w.exec(t, `UPDATE users SET name = NULL WHERE isu = $1`, moderatorISU)
	w.graph = []ports.GraphLinkRow{
		{RequesterISU: 975401, AddresseeISU: adminISU, Status: ports.FriendshipStatusAccepted},
		{RequesterISU: moderatorISU, AddresseeISU: 975401, Status: ports.FriendshipStatusPending},
	}
	var g wire.AdminFriendsGraph
	w.ok(t, adminISU, "GET", "/api/admin/friends/graph", nil, &g)
	if len(g.Users) != 3 || len(g.Friendships) != 1 || len(g.Requests) != 1 || g.Friendships[0].From != 975401 ||
		g.Requests[0].To != 975401 {
		t.Fatalf("%+v", g)
	}
	byISU := map[int]wire.AdminGraphUser{}
	for _, u := range g.Users {
		byISU[u.ISU] = u
	}
	if u := byISU[975401]; u.Group == nil || u.Group.Name != "M4100" {
		t.Fatalf("%+v", u)
	}
	if u := byISU[moderatorISU]; u.Group != nil || u.Name != "" {
		t.Fatalf("%+v", u)
	}
}

func TestTheAutoSignLimitIsAuditedOncePerChange(t *testing.T) {
	w, _ := adminWorld(t)
	var s wire.AdminSportSettings
	w.ok(t, adminISU, "GET", "/api/admin/system/sport/settings", nil, &s)
	if s.AutoSignLimit != 10 || s.Overridden || s.UpdatedAt != nil {
		t.Fatalf("%+v", s)
	}
	w.ok(t, adminISU, "PUT", "/api/admin/system/sport/settings", `{"autoSignLimit":25}`, &s)
	if s.AutoSignLimit != 25 || !s.Overridden || s.UpdatedAt == nil || !s.UpdatedAt.Time.Equal(start) {
		t.Fatalf("%+v", s)
	}
	w.ok(t, adminISU, "PUT", "/api/admin/system/sport/settings", `{"autoSignLimit":25}`, nil)
	w.ok(t, adminISU, "PUT", "/api/admin/system/sport/settings", `{"autoSignLimit":0}`, nil)
	w.wantAudits(t, "SPORT_SETTINGS_CHANGED sport-settings autoSignLimit 10 -> 25",
		"SPORT_SETTINGS_CHANGED sport-settings autoSignLimit 25 -> 0")
}

// Kotlin's field is an Int: a value past 32 bits fails reading the body, before the range check.
func TestAnAutoSignLimitPast32BitsIsAnUnreadableBody(t *testing.T) {
	w, _ := adminWorld(t)
	for _, body := range []string{`{"autoSignLimit":3000000000}`, `{"autoSignLimit":-2147483649}`} {
		w.fails(t, adminISU, "PUT", "/api/admin/system/sport/settings", body, http.StatusBadRequest,
			"invalid_request", "Invalid request body")
	}
	w.wantAudits(t)
}

func TestAppVersionsAreValidatedAndAuditedOncePerChangeWithTheirPlatform(t *testing.T) {
	w, _ := adminWorld(t)
	for _, body := range []string{
		`{"latest":"2.1","minimum":"2.2"}`,
		`{"latest":"","minimum":"2.1"}`,
		`{"latest":"2.x","minimum":"2.1"}`,
		`{"latest":"2.10","minimum":"2.9-beta","note":"` + strings.Repeat("x", 501) + `"}`,
		`{"latest":"2.10","minimum":"2.10.1"}`,
		`{"latest":"1.2.3.4.5","minimum":"1"}`,
		`{"latest":"2.3-` + strings.Repeat("a", 21) + `","minimum":"2.1"}`,
	} {
		for _, platform := range []string{"ANDROID", "IOS"} {
			w.fails(t, adminISU, "PUT", "/api/admin/system/app-version?platform="+platform, body, http.StatusBadRequest,
				"invalid_request_data", "Invalid app version")
		}
	}
	w.wantAudits(t)

	var v wire.AdminAppVersion
	w.ok(t, adminISU, "PUT", "/api/admin/system/app-version", `{"latest":" 2.3 ","minimum":"2.1","note":"Новая версия"}`, &v)
	if v.Latest != "2.3" || v.Minimum != "2.1" || v.Note != "Новая версия" {
		t.Fatalf("%+v", v)
	}
	w.ok(t, adminISU, "PUT", "/api/admin/system/app-version", `{"latest":"2.3","minimum":"2.1","note":"Новая версия"}`, nil)
	w.ok(t, adminISU, "PUT", "/api/admin/system/app-version", `{"latest":"2.3","minimum":"2.3","note":"Новая версия"}`, nil)
	w.ok(t, adminISU, "PUT", "/api/admin/system/app-version?platform=IOS", `{"latest":"2.10","minimum":"2.9-beta","note":"Для iOS"}`, nil)
	w.wantAudits(t,
		"APP_VERSION_CHANGED app-version latest 2.2 -> 2.3; note changed",
		"APP_VERSION_CHANGED app-version minimum 2.1 -> 2.3",
		"APP_VERSION_CHANGED app-version IOS: latest 2.2 -> 2.10; minimum 2.2 -> 2.9-beta; note changed")
}

func TestCompareVersions(t *testing.T) {
	for _, c := range []struct {
		a, b string
		want int
	}{
		{"2.10", "2.9", 1}, {"2.9-beta", "2.10", -1}, {"2.2", "2.2.0", 0}, {"2.2-beta", "2.2", 0}, {"3", "2.99.99", 1},
	} {
		if got := compareVersions(c.a, c.b); got != c.want {
			t.Fatalf("%s %s: %d", c.a, c.b, got)
		}
	}
}

func TestCredentialsListEveryKeyAndWhoReplacedIt(t *testing.T) {
	w, admin := adminWorld(t)
	soon, later := start.Add(23*time.Hour), start.Add(15*24*time.Hour)
	refresh := w.creds[wire.ServiceCredentialMyItmoRefreshToken]
	refresh.ExpiresAt = &soon
	w.creds[wire.ServiceCredentialMyItmoRefreshToken] = refresh
	cookie := w.creds[wire.ServiceCredentialIsuKeycloakIdentity]
	cookie.ExpiresAt = &later
	w.creds[wire.ServiceCredentialIsuKeycloakIdentity] = cookie
	access := w.creds[wire.ServiceCredentialMyItmoAccessToken]
	access.ExpiresAt = &soon
	w.creds[wire.ServiceCredentialMyItmoAccessToken] = access

	var list []wire.AdminServiceCredential
	w.ok(t, adminISU, "GET", "/api/admin/system/credentials", nil, &list)
	var keys []string
	for _, c := range list {
		keys = append(keys, string(c.Key))
	}
	if !slices.Equal(keys, wire.ServiceCredential("").EnumValues()) {
		t.Fatal(keys)
	}
	if !list[0].ExpiresSoon || list[1].ExpiresSoon || list[3].ExpiresSoon || list[1].Replaceable || !list[4].Replaceable {
		t.Fatalf("%+v", list)
	}

	w.ok(t, adminISU, "PUT", "/api/admin/system/credentials/GEMINI_API_KEY", `{"value":"`+goodCredential+`"}`, &list)
	gemini := list[4]
	if !gemini.Present || gemini.UpdatedByISU == nil || *gemini.UpdatedByISU != adminISU || gemini.UpdatedByName == nil ||
		*gemini.UpdatedByName != fmt.Sprintf("Synthetic User %d", adminISU) {
		t.Fatalf("%+v", gemini)
	}
	if w.replaced[wire.ServiceCredentialGeminiApiKey] != goodCredential || *w.creds[wire.ServiceCredentialGeminiApiKey].UpdatedBy != admin {
		t.Fatal(w.replaced)
	}
}

func TestConnectionClientWritesAreAuditedOncePerChange(t *testing.T) {
	w, _ := adminWorld(t)
	entry := `{"id":"synthetic-mcp","kind":"mcp","name":"Synthetic MCP","homepage":"https://example.org","iconUrl":null,` +
		`"deployment":"self_hosted","auth":"public","status":"%s","maxPerUser":null,` +
		`"grants":[{"id":"sport","required":false,"requestedByDefault":true,"purpose":"Синтетическая цель"}],` +
		`"returnUrl":null,"keys":[%s]}`
	path := "/api/admin/connection-clients/synthetic-mcp"
	w.fails(t, adminISU, "PUT", "/api/admin/connection-clients/other", fmt.Sprintf(entry, "active", ""), http.StatusBadRequest,
		"invalid_request_data", "The body's id must be the path's")
	var got wire.ConnectionClientAdmin
	w.ok(t, adminISU, "PUT", path, fmt.Sprintf(entry, "active", ""), &got)
	if got.ID != "synthetic-mcp" || got.Status != wire.ClientStatusActive || len(got.Grants) != 1 || got.Keys == nil {
		t.Fatalf("%+v", got)
	}
	w.ok(t, adminISU, "PUT", path, fmt.Sprintf(entry, "active", ""), nil)
	w.ok(t, adminISU, "PUT", path, fmt.Sprintf(entry, "active", `{"kid":"k1","publicKey":"synthetic-key-1"},{"kid":"k2","publicKey":"synthetic-key-2"}`), nil)
	w.revokedOnce = 2
	w.ok(t, adminISU, "PUT", path, fmt.Sprintf(entry, "suspended", ""), &got)
	if got.Status != wire.ClientStatusSuspended {
		t.Fatalf("%+v", got)
	}
	var list []wire.ConnectionClientAdmin
	w.ok(t, adminISU, "GET", "/api/admin/connection-clients", nil, &list)
	if len(list) != 1 || list[0].Status != wire.ClientStatusSuspended {
		t.Fatalf("%+v", list)
	}
	w.wantAudits(t,
		"CONNECTION_CLIENT_CHANGED connection-client:synthetic-mcp created, status active",
		"CONNECTION_CLIENT_CHANGED connection-client:synthetic-mcp updated, status active, keys k1 k2",
		"CONNECTION_CLIENT_CHANGED connection-client:synthetic-mcp updated, status suspended, 2 connections revoked")
}

func TestReviewsSyncAndVerification(t *testing.T) {
	w, _ := adminWorld(t)
	w.verify[wire.ReviewVerificationPending] = 2
	w.verify[wire.ReviewVerificationVerified] = 5
	var v wire.AdminReviewVerification
	w.ok(t, adminISU, "GET", "/api/admin/reviews/verification", nil, &v)
	if v.Pending != 2 || v.Verified != 5 || v.Unverified != 0 {
		t.Fatalf("%+v", v)
	}
	var s wire.AdminReviewsSync
	w.ok(t, adminISU, "GET", "/api/admin/reviews/sync", nil, &s)
	if !s.Enabled || s.Running {
		t.Fatalf("%+v", s)
	}
	w.ok(t, adminISU, "POST", "/api/admin/reviews/sync", nil, &s)
	if !s.Running || s.RunningSince == nil || w.syncStarts != 1 {
		t.Fatalf("%+v", s)
	}
}

func TestSummaryStateCountsByStatusAndTodaysBudget(t *testing.T) {
	w, _ := adminWorld(t)
	hash, other := "synthetic-a", "synthetic-b"
	hidden := start
	w.summaries[975301] = ports.TeacherSummaryRow{TeacherISU: 975301, InputHash: &hash, ContentHash: &hash}
	w.summaries[975302] = ports.TeacherSummaryRow{TeacherISU: 975302, InputHash: &hash, ContentHash: &other, Attempts: 2}
	w.summaries[975303] = ports.TeacherSummaryRow{TeacherISU: 975303, InputHash: &hash}
	w.summaries[975304] = ports.TeacherSummaryRow{TeacherISU: 975304, InputHash: &hash, HiddenAt: &hidden}
	// 07:00 UTC is already the 24th in Moscow; a budget day of the 23rd counts nothing today.
	today := jsonx.DateOf(start.In(time.FixedZone("MSK", 3*3600)))
	w.sumState = ports.SummaryRunState{BudgetDay: &today, BudgetUsed: 7}
	key := w.creds[wire.ServiceCredentialGeminiApiKey]
	key.Status = wire.ServiceCredentialStatusOk
	w.creds[wire.ServiceCredentialGeminiApiKey] = key
	var s wire.AdminAiSummaries
	w.ok(t, adminISU, "GET", "/api/admin/reviews/summaries", nil, &s)
	if s.Ready != 1 || s.Failed != 1 || s.Pending != 1 || s.Hidden != 1 || s.BudgetUsed != 7 || s.BudgetDay != today ||
		s.DailyBudget != 100 || !s.Enabled || s.Model == nil || *s.Model != "synthetic-model" ||
		s.KeyStatus != wire.ServiceCredentialStatusOk {
		t.Fatalf("%+v", s)
	}
	yesterday := today.AddDays(-1)
	w.sumState.BudgetDay = &yesterday
	w.ok(t, adminISU, "POST", "/api/admin/reviews/summaries/run", nil, &s)
	if s.BudgetUsed != 0 || s.BudgetDay != today || w.sumStarts != 1 {
		t.Fatalf("%+v", s)
	}
}

func TestTheSummaryTableFiltersByStatusAndNamesTeachers(t *testing.T) {
	w, admin := adminWorld(t)
	hash := "synthetic-a"
	hidden := start
	w.summaries[975301] = ports.TeacherSummaryRow{TeacherISU: 975301, InputHash: &hash, Attempts: 1}
	w.summaries[975302] = ports.TeacherSummaryRow{TeacherISU: 975302, InputHash: &hash, HiddenAt: &hidden, HiddenBy: &admin}
	w.teachers[975302] = "Синтетический преподаватель"
	var page wire.AdminPage[wire.AdminTeacherSummary]
	w.ok(t, adminISU, "GET", "/api/admin/reviews/summaries/teachers?status=HIDDEN", nil, &page)
	if page.Total != 1 || len(page.Items) != 1 {
		t.Fatalf("%+v", page)
	}
	item := page.Items[0]
	if item.TeacherISU != 975302 || item.TeacherName == nil || *item.TeacherName != "Синтетический преподаватель" ||
		item.Status != wire.AdminSummaryStatusHidden || !item.Hidden || item.HiddenByName == nil ||
		*item.HiddenByName != fmt.Sprintf("Synthetic User %d", adminISU) {
		t.Fatalf("%+v", item)
	}
	w.ok(t, adminISU, "GET", "/api/admin/reviews/summaries/teachers?status=FAILED", nil, &page)
	if page.Total != 1 || page.Items[0].TeacherName != nil || page.Items[0].Status != wire.AdminSummaryStatusFailed {
		t.Fatalf("%+v", page)
	}
}

func TestHidingAndShowingAreAuditedOnce(t *testing.T) {
	w, _ := adminWorld(t)
	w.fails(t, adminISU, "PUT", "/api/admin/reviews/summaries/975399/hidden", `{"hidden":true}`, http.StatusNotFound,
		"not_found", "Summary not found")
	hash := "synthetic-a"
	w.summaries[975301] = ports.TeacherSummaryRow{TeacherISU: 975301, InputHash: &hash}
	path := "/api/admin/reviews/summaries/975301/hidden"
	var s wire.AdminTeacherSummary
	w.ok(t, adminISU, "PUT", path, `{"hidden":true}`, &s)
	if !s.Hidden || s.Status != wire.AdminSummaryStatusHidden || s.HiddenAt == nil || !s.HiddenAt.Time.Equal(start) {
		t.Fatalf("%+v", s)
	}
	w.ok(t, adminISU, "PUT", path, `{"hidden":true}`, nil)
	w.ok(t, adminISU, "PUT", path, `{"hidden":false}`, &s)
	if s.Hidden || s.HiddenByName != nil {
		t.Fatalf("%+v", s)
	}
	w.ok(t, adminISU, "PUT", path, `{"hidden":false}`, nil)
	w.wantAudits(t, "AI_SUMMARY_HIDDEN teacher:975301 -", "AI_SUMMARY_SHOWN teacher:975301 -")
}

func TestRegenerationNeedsAnEligibleShownSummaryAndEnabledSummaries(t *testing.T) {
	w, _ := adminWorld(t)
	hash := "synthetic-a"
	hidden := start
	w.summaries[975301] = ports.TeacherSummaryRow{TeacherISU: 975301}
	w.summaries[975302] = ports.TeacherSummaryRow{TeacherISU: 975302, InputHash: &hash, HiddenAt: &hidden}
	w.summaries[975303] = ports.TeacherSummaryRow{TeacherISU: 975303, InputHash: &hash, Attempts: 3}
	w.fails(t, adminISU, "POST", "/api/admin/reviews/summaries/975399/regenerate", nil, http.StatusNotFound, "not_found", "")
	w.fails(t, adminISU, "POST", "/api/admin/reviews/summaries/975301/regenerate", nil, http.StatusConflict,
		"business_rule_violation", "Not enough reviews")
	w.fails(t, adminISU, "POST", "/api/admin/reviews/summaries/975302/regenerate", nil, http.StatusConflict,
		"business_rule_violation", "Summary is hidden")
	var s wire.AdminTeacherSummary
	w.ok(t, adminISU, "POST", "/api/admin/reviews/summaries/975303/regenerate", nil, &s)
	if s.Attempts != 0 || s.Status != wire.AdminSummaryStatusPending || !slices.Equal(w.requested, []int{975303}) {
		t.Fatalf("%+v %v", s, w.requested)
	}
	w.wantAudits(t, "AI_SUMMARY_REGENERATION_REQUESTED teacher:975303 -")

	off := newWorld(t)
	off.user(t, adminISU, wire.UserRoleAdmin)
	off.deps.AISummary.Enabled = false
	off.provider = &ports.SummaryProvider{Name: "host", Model: " "}
	off.summaries[975303] = ports.TeacherSummaryRow{TeacherISU: 975303, InputHash: &hash}
	off.serve(t)
	off.fails(t, adminISU, "POST", "/api/admin/reviews/summaries/975303/regenerate", nil, http.StatusConflict,
		"business_rule_violation", "AI summaries are disabled")
	var state wire.AdminAiSummaries
	off.ok(t, adminISU, "GET", "/api/admin/reviews/summaries", nil, &state)
	// A provider that signs in on its own has no key to be missing.
	if state.Enabled || state.Model != nil || state.KeyStatus != wire.ServiceCredentialStatusOk {
		t.Fatalf("%+v", state)
	}
	off.wantAudits(t)
}

func TestSportStatusCountsSevenDaysAndKeepsEveryOutcomeAndCategory(t *testing.T) {
	w, _ := adminWorld(t)
	network := wire.SportUpdateErrorCategory("NETWORK")
	w.outcomeRows = []ports.SportOutcomeRow{
		{Outcome: wire.SportUpdateOutcomeSuccess, Count: 2, TotalDurationMillis: 3000},
		{Outcome: wire.SportUpdateOutcome("FAILED"), Count: 1, TotalDurationMillis: 3000},
		{Outcome: wire.SportUpdateOutcome("PARTIAL"), Count: 1, TotalDurationMillis: 2000},
	}
	w.errorRows = []ports.SportErrorRow{{Category: network, Count: 1}}
	last := start.Add(-time.Hour)
	w.sportLastSent = &last
	w.sportLatest = []ports.SportUpdateLog{{ID: 7, UpdateTimestamp: last, Outcome: wire.SportUpdateOutcomeSuccess, DurationMillis: 1000}}
	var s wire.AdminSportStatus
	w.ok(t, adminISU, "GET", "/api/admin/system/sport", nil, &s)
	if len(s.Outcomes7d) != len(wire.SportUpdateOutcome("").EnumValues()) || s.Outcomes7d[wire.SportUpdateOutcomeSuccess] != 2 ||
		len(s.Errors7d) != len(wire.SportUpdateErrorCategory("").EnumValues()) || s.Errors7d[network] != 1 ||
		s.AverageDurationMillis7d == nil || *s.AverageDurationMillis7d != 2000 || s.LastSuccessAt == nil ||
		len(s.Runs) != 1 || s.Runs[0].ID != 7 {
		t.Fatalf("%+v", s)
	}
	w.outcomeRows = nil
	w.ok(t, adminISU, "GET", "/api/admin/system/sport", nil, &s)
	if s.AverageDurationMillis7d != nil || s.Outcomes7d[wire.SportUpdateOutcomeSuccess] != 0 {
		t.Fatalf("%+v", s)
	}
}

func TestClientVersionsCountReportedBuildsAndTheUnreportedApart(t *testing.T) {
	w, _ := adminWorld(t)
	str := func(s string) *string { return &s }
	num := func(n int) *int { return &n }
	github := ports.ClientBuildCount{Platform: str("ANDROID"), Distribution: str("github"), Version: str("2.3.0-beta.1"), Build: num(20291)}
	ios := ports.ClientBuildCount{Platform: str("IOS"), Distribution: str("appstore"), Version: str("2.3.0-beta.1"), Build: num(20291)}
	play := ports.ClientBuildCount{Platform: str("ANDROID"), Distribution: str("play"), Version: str("2.3.0-beta.0"), Build: num(20290)}
	with := func(c ports.ClientBuildCount, n int64) ports.ClientBuildCount { c.Devices = n; return c }
	w.buildsSince = func(since time.Time) []ports.ClientBuildCount {
		if since.Equal(start.Add(-week)) {
			return []ports.ClientBuildCount{with(play, 1), with(ios, 1), with(github, 1), {Devices: 1}}
		}
		return []ports.ClientBuildCount{with(play, 1), with(ios, 1), with(github, 2), {Devices: 2}}
	}
	var v wire.AdminClientVersions
	w.ok(t, adminISU, "GET", "/api/admin/system/client-versions", nil, &v)
	order := func(win wire.AdminClientVersionWindow) string {
		var out []string
		for _, b := range win.Builds {
			out = append(out, fmt.Sprintf("%s/%s/%d", b.Platform, b.Distribution, b.Devices))
		}
		return fmt.Sprintf("%d %d %s", win.ActiveDevices, win.UnknownDevices, strings.Join(out, " "))
	}
	if got := order(v.Last7d); got != "4 1 ANDROID/github/1 IOS/appstore/1 ANDROID/play/1" {
		t.Fatal(got)
	}
	if got := order(v.Last30d); got != "6 2 ANDROID/github/2 IOS/appstore/1 ANDROID/play/1" {
		t.Fatal(got)
	}
}

func TestClientsCountOfficialAndCustomBuildsApartWithPlatformsAndHistory(t *testing.T) {
	w, _ := adminWorld(t)
	str := func(s string) *string { return &s }
	w.kindRows = []ports.ClientKindCount{{Kind: "WEB", Active1d: 1, Active7d: 1, Active30d: 1}, {Kind: "ANDROID", Active1d: 1, Active7d: 2, Active30d: 3}}
	w.groupRows = []ports.ClientBuildGroupCount{
		{Kind: "ANDROID", Custom: true, Version: "2.3.0", Channel: str("custom"), Source: str("someone/ITMO.Widgets"), Active30d: 1},
		{Kind: "ANDROID", Version: "2.3.0", Channel: str("play"), Active7d: 2, Active30d: 2},
	}
	w.platformRows = []ports.ClientPlatformCount{{Kind: "ANDROID", Name: str("35"), Active30d: 1}, {Kind: "ANDROID", Name: str("36"), Active30d: 2},
		{Kind: "WEB", Name: str("chrome/131"), Active30d: 1}}
	day := jsonx.DateOf(start).AddDays(-1)
	w.dailyRows = []ports.ClientDayCount{{Day: day, Kind: "ANDROID", Version: "2.3.0", Active1d: 1}}
	var c wire.AdminClients
	w.ok(t, adminISU, "GET", "/api/admin/system/clients", nil, &c)
	if len(c.Kinds) != 2 || c.Kinds[0].Kind != client.ClientKindAndroid || c.Kinds[1].Kind != client.ClientKindWeb {
		t.Fatalf("%+v", c.Kinds)
	}
	android := c.Kinds[0]
	if len(android.Builds) != 2 || android.Builds[0].Custom || !android.Builds[1].Custom || len(android.Platforms) != 2 ||
		*android.Platforms[0].Name != "36" || len(c.Kinds[1].Builds) != 0 || c.Kinds[1].Builds == nil {
		t.Fatalf("%+v", c.Kinds)
	}
	if len(c.History) != 1 || c.History[0].Day != day || w.dailyFrom != jsonx.DateOf(start).AddDays(-90) {
		t.Fatalf("%+v %v", c.History, w.dailyFrom)
	}
}
