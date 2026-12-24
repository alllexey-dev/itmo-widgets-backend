package wire_test

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// enumKeys checks the keys of an enum-keyed count map, which jsonx reads without looking at them: every key is a
// constant of the enum, and with every set the map has all of them, as the Kotlin answers that fill their maps do.
func enumKeys[K interface {
	~string
	EnumValues() []string
}](t *testing.T, name string, m map[K]int64, every bool) {
	t.Helper()
	var zero K
	values := zero.EnumValues()
	for k := range m {
		if !slices.Contains(values, string(k)) {
			t.Errorf("%s: key %q is not a constant of the enum", name, k)
		}
	}
	if every && len(m) != len(values) {
		t.Errorf("%s: %d keys, want every one of %v", name, len(m), values)
	}
}

func TestAdminFixtures(t *testing.T) {
	t.Run("audit", func(t *testing.T) {
		page := contract.RoundTripHTTP[wire.AdminPage[wire.AdminAuditEntry]](t, "http/admin/adminAudit_audit.json")
		actions := wire.AdminAuditAction("").EnumValues()
		for _, entry := range page.Items {
			if !slices.Contains(actions, entry.Action) {
				t.Errorf("audit entry %s: action %q is not an AdminAuditAction", entry.ID, entry.Action)
			}
		}
		if len(page.Items) != 2 || page.Size != wire.AdminPageDefaultSize || page.Total != 2 {
			t.Errorf("audit page: %d items, size %d, total %d", len(page.Items), page.Size, page.Total)
		}
	})

	t.Run("connection clients", func(t *testing.T) {
		clients := contract.RoundTripHTTP[[]wire.ConnectionClientAdmin](t, "http/admin/adminConnectionClients_list.json")
		contract.RoundTripHTTP[wire.ConnectionClientAdmin](t, "http/admin/adminConnectionClients_update.json")
		if len(clients) != 2 || len(clients[0].Keys) != 0 || len(clients[1].Keys) != 1 ||
			clients[1].MaxPerUser == nil || *clients[1].MaxPerUser != 2 {
			t.Errorf("connection clients: %+v", clients)
		}
	})

	t.Run("dashboard", func(t *testing.T) {
		dashboard := contract.RoundTripHTTP[wire.AdminDashboard](t, "http/admin/adminDashboard_dashboard.json")
		enumKeys(t, "devicesByPlatform", dashboard.Totals.DevicesByPlatform, true)
		enumKeys(t, "links", dashboard.Totals.Links, true)
	})

	t.Run("friends", func(t *testing.T) {
		graph := contract.RoundTripHTTP[wire.AdminFriendsGraph](t, "http/admin/adminFriends_graph.json")
		if len(graph.Users) != 4 || graph.Users[0].Group != nil || graph.Users[1].Group == nil {
			t.Errorf("friends graph users: %+v", graph.Users)
		}
	})

	t.Run("moderation", func(t *testing.T) {
		cases := contract.RoundTripHTTP[wire.AdminPage[wire.AdminCaseItem]](t, "http/admin/adminModeration_cases.json")
		contract.RoundTripHTTP[wire.ModerationCase](t, "http/admin/adminModeration_case.json")
		contract.RoundTripHTTP[wire.ModerationCase](t, "http/admin/adminModeration_decide.json")
		contract.RoundTripHTTP[wire.ModerationCase](t, "http/admin/adminModeration_revert.json")
		restrictions := contract.RoundTripHTTP[wire.AdminPage[wire.AdminRestriction]](t, "http/admin/adminModeration_restrictions.json")
		contract.RoundTripHTTP[struct{}](t, "http/admin/adminModeration_revoke.json")
		contract.RoundTripHTTP[wire.ModerationSettings](t, "http/admin/adminModeration_settings.json")
		contract.RoundTripHTTP[wire.ModerationSettings](t, "http/admin/adminModeration_updateSettings.json")

		// A subject link row, a teacher review row and a row of a deleted target are read.
		var links, reviews, deleted int
		for _, item := range cases.Items {
			switch {
			case item.Revision != nil && item.Link != nil && item.Review == nil:
				links++
			case item.Review != nil && item.Revision == nil && item.Link == nil:
				reviews++
			case item.Revision == nil && item.Link == nil && item.Review == nil && item.Author == nil:
				deleted++
			default:
				t.Errorf("case %s: revision %v, link %v, review %v", item.ID, item.Revision, item.Link, item.Review)
			}
		}
		if links != 1 || reviews != 1 || deleted != 1 {
			t.Errorf("the queue carries %d link rows, %d review rows and %d deleted rows", links, reviews, deleted)
		}
		if len(restrictions.Items) != 2 || !restrictions.Items[0].Active || restrictions.Items[1].RevokedByISU == nil {
			t.Errorf("restrictions: %+v", restrictions.Items)
		}
	})

	t.Run("reviews", func(t *testing.T) {
		contract.RoundTripHTTP[wire.AdminReviewsSync](t, "http/admin/adminReviews_sync.json")
		contract.RoundTripHTTP[wire.AdminReviewsSync](t, "http/admin/adminReviews_startSync.json")
		contract.RoundTripHTTP[wire.AdminReviewVerification](t, "http/admin/adminReviews_verification.json")
		contract.RoundTripHTTP[wire.AdminAiSummaries](t, "http/admin/adminReviews_summaries.json")
		contract.RoundTripHTTP[wire.AdminAiSummaries](t, "http/admin/adminReviews_runSummaries.json")
		teachers := contract.RoundTripHTTP[wire.AdminPage[wire.AdminTeacherSummary]](t, "http/admin/adminReviews_summaryTeachers.json")
		hidden := contract.RoundTripHTTP[wire.AdminTeacherSummary](t, "http/admin/adminReviews_setSummaryHidden.json")
		contract.RoundTripHTTP[wire.AdminTeacherSummary](t, "http/admin/adminReviews_regenerateSummary.json")

		if len(teachers.Items) != 2 || teachers.Items[0].Summary == nil || teachers.Items[1].Summary != nil {
			t.Errorf("summary teachers: %+v", teachers.Items)
		}
		if hidden.Status != wire.AdminSummaryStatusHidden || !hidden.Hidden || hidden.Summary == nil {
			t.Errorf("a hidden summary: status %s, hidden %t, summary %v", hidden.Status, hidden.Hidden, hidden.Summary)
		}
	})

	t.Run("services", func(t *testing.T) {
		contract.RoundTripHTTP[[]wire.AdminService](t, "http/admin/adminServices_list.json")
		saved := contract.RoundTripHTTP[wire.AdminServiceSaved](t, "http/admin/adminServices_save.json")
		contract.RoundTripHTTP[wire.AdminServiceSecret](t, "http/admin/adminServices_replaceSecret.json")
		access := contract.RoundTripHTTP[[]wire.AdminServiceAccess](t, "http/admin/adminServices_access.json")
		contract.RoundTripHTTP[wire.AdminServiceAccess](t, "http/admin/adminServices_grant.json")
		contract.RoundTripHTTP[wire.AdminServiceRevocation](t, "http/admin/adminServices_revoke.json")

		if saved.Service.Visibility != wire.ServiceVisibilityClosed || len(access) == 0 {
			t.Errorf("service %+v, access %+v", saved.Service, access)
		}
	})

	t.Run("stats", func(t *testing.T) {
		sport := contract.RoundTripHTTP[wire.AdminSportStats](t, "http/admin/adminStats_sport.json")
		enumKeys(t, "autoSign.outcomes", sport.AutoSign.Outcomes, true)
		enumKeys(t, "freeSign.outcomes", sport.FreeSign.Outcomes, true)
		enumKeys(t, "subscriptions.stopped", sport.Subscriptions.Stopped, false)
		enumKeys(t, "subscriptions.occurrences", sport.Subscriptions.Occurrences, false)

		contract.RoundTripHTTP[wire.AdminModerationStats](t, "http/admin/adminStats_moderation.json")

		features := contract.RoundTripHTTP[wire.AdminFeatureStats](t, "http/admin/adminStats_features.json")
		for _, day := range features.Days {
			enumKeys(t, "connectionsCreated", day.ConnectionsCreated, false)
			enumKeys(t, "connectionsRevoked", day.ConnectionsRevoked, false)
		}
		enumKeys(t, "privacy.schedule", features.Privacy.Schedule, true)
		enumKeys(t, "privacy.sport", features.Privacy.Sport, true)
		enumKeys(t, "privacy.friends", features.Privacy.Friends, true)

		audience := contract.RoundTripHTTP[wire.AdminAudienceStats](t, "http/admin/adminStats_audience.json")
		// A week before the collection is null inside the list.
		if classic := audience.RetentionClassic; len(classic) != 2 || len(classic[0].Active) != 2 ||
			classic[0].Active[0] != nil || classic[0].Active[1] == nil || *classic[0].Active[1] != 44 {
			t.Errorf("retentionClassic: %+v", classic)
		}

		server := contract.RoundTripHTTP[wire.AdminServerStats](t, "http/admin/adminStats_server.json")
		for _, upstream := range server.MyItmo {
			enumKeys(t, "myItmo.failures", upstream.Failures, true)
		}
	})

	t.Run("system", func(t *testing.T) {
		sport := contract.RoundTripHTTP[wire.AdminSportStatus](t, "http/admin/adminSystem_sport.json")
		enumKeys(t, "outcomes7d", sport.Outcomes7d, true)
		enumKeys(t, "errors7d", sport.Errors7d, true)
		contract.RoundTripHTTP[wire.AdminSportSettings](t, "http/admin/adminSystem_sportSettings.json")
		contract.RoundTripHTTP[wire.AdminSportSettings](t, "http/admin/adminSystem_updateSportSettings.json")
		contract.RoundTripHTTP[wire.AdminRecapSettings](t, "http/admin/adminSystem_recapSettings.json")
		contract.RoundTripHTTP[wire.AdminRecapSettings](t, "http/admin/adminSystem_updateRecapSettings.json")
		contract.RoundTripHTTP[wire.AdminAppVersion](t, "http/admin/adminSystem_appVersion.json")
		contract.RoundTripHTTP[wire.AdminAppVersion](t, "http/admin/adminSystem_updateAppVersion.json")
		contract.RoundTripHTTP[wire.AdminClientVersions](t, "http/admin/adminSystem_clientVersions.json")
		clients := contract.RoundTripHTTP[wire.AdminClients](t, "http/admin/adminSystem_clients.json")
		if len(clients.Kinds) != 2 || clients.Kinds[0].Kind != client.ClientKindAndroid || clients.Kinds[1].Kind != client.ClientKindWeb {
			t.Errorf("clients: %+v", clients.Kinds)
		}
		rules := contract.RoundTripHTTP[wire.AdminSheetRules](t, "http/admin/adminSystem_sheetRules.json")
		enumKeys(t, "statuses", rules.Statuses, true)

		// The list has one row per ServiceCredential, in the order of the enum.
		keys := wire.ServiceCredential("").EnumValues()
		credentials := contract.RoundTripHTTP[[]wire.AdminServiceCredential](t, "http/admin/adminSystem_credentials.json")
		replaced := contract.RoundTripHTTP[[]wire.AdminServiceCredential](t, "http/admin/adminSystem_replaceCredential.json")
		for name, list := range map[string][]wire.AdminServiceCredential{"credentials": credentials, "replaceCredential": replaced} {
			var got []string
			for _, credential := range list {
				got = append(got, string(credential.Key))
			}
			if !slices.Equal(got, keys) {
				t.Errorf("%s: keys %v, want %v", name, got, keys)
			}
		}
	})

	t.Run("users", func(t *testing.T) {
		contract.RoundTripHTTP[wire.AdminPage[wire.AdminUserItem]](t, "http/admin/adminUsers_search.json")
		detail := contract.RoundTripHTTP[wire.AdminUserDetail](t, "http/admin/adminUsers_detail.json")
		granted := contract.RoundTripHTTP[[]string](t, "http/admin/adminUsers_grant.json")
		revoked := contract.RoundTripHTTP[[]string](t, "http/admin/adminUsers_revoke.json")
		access := contract.RoundTripHTTP[wire.AdminAgentAccess](t, "http/admin/adminUsers_setAgentAccess.json")

		// A device that never reported a build has every `app*` field null and still its platform.
		if devices := detail.Devices; len(devices) != 3 || devices[0].AppPlatform == nil || devices[2].AppVersion != nil ||
			devices[2].AppPlatform != nil || devices[1].Platform != wire.AppPlatformIOS {
			t.Errorf("devices: %+v", devices)
		}
		if len(detail.Clients) != 3 || len(detail.Restrictions) != 1 || !detail.AgentAccess {
			t.Errorf("detail: %d clients, %d restrictions, agentAccess %t", len(detail.Clients), len(detail.Restrictions), detail.AgentAccess)
		}
		if !slices.Equal(granted, []string{string(wire.UserRoleModerator)}) || len(revoked) != 0 || !access.Enabled {
			t.Errorf("granted %v, revoked %v, agent access %t", granted, revoked, access.Enabled)
		}
	})

	// Every http/admin fixture of the index was read above.
	for _, file := range contract.Uncovered(t) {
		if strings.HasPrefix(file, "http/admin/") {
			t.Errorf("%s is not read", file)
		}
	}
}

func TestAdminPageWritesAnEmptyList(t *testing.T) {
	got, err := jsonx.Marshal(wire.AdminPage[wire.AdminUserItem]{Size: wire.AdminPageDefaultSize})
	if err != nil {
		t.Fatal(err)
	}
	if want := `{"items":[],"page":0,"size":20,"total":0}`; string(got) != want {
		t.Errorf("an empty page is %s, want %s", got, want)
	}
}

func TestConnectionClientAdminReading(t *testing.T) {
	// The body of the PUT is the shape the list answers: a fixture entry reads as a request too.
	body := `{"id":"synthetic-service","kind":"app","name":"Synthetic service","deployment":"hosted",` +
		`"auth":"confidential","status":"suspended","maxPerUser":2,` +
		`"grants":[{"id":"identity","required":true,"requestedByDefault":true,"purpose":"p"},{"id":"widgets:links:read"}],` +
		`"keys":[{"kid":"2026-11","publicKey":"ebVWLo_mVPlAeLES6KmLp5AfhTrmlb7X4OORC60ElmQ"}],"extra":1}`
	var request wire.ConnectionClientAdmin
	if err := jsonx.Unmarshal([]byte(body), &request); err != nil {
		t.Fatal(err)
	}
	if request.Kind != wire.ClientTypeApp || request.Auth != wire.ClientAuthConfidential || request.Homepage != nil ||
		len(request.Grants) != 2 || request.Grants[1].Required || request.Grants[1].Purpose != nil || len(request.Keys) != 1 {
		t.Errorf("request: %+v", request)
	}

	// Every non-null reference parameter is required, also inside a grant and a key.
	for _, member := range []string{"id", "kind", "name", "deployment", "auth", "status", "grants", "keys"} {
		for _, replacement := range []string{`"absent":`, `"` + member + `":null,"absent":`} {
			broken := strings.Replace(body, `"`+member+`":`, replacement, 1)
			if err := jsonx.Unmarshal([]byte(broken), &wire.ConnectionClientAdmin{}); err == nil {
				t.Errorf("a body with %s for %s was read", replacement, member)
			}
		}
	}
	for _, broken := range []string{
		strings.Replace(body, `{"id":"widgets:links:read"}`, `{"required":true}`, 1),
		strings.Replace(body, `"kid":"2026-11",`, ``, 1),
		strings.Replace(body, `,"publicKey":"ebVWLo_mVPlAeLES6KmLp5AfhTrmlb7X4OORC60ElmQ"`, ``, 1),
		strings.Replace(body, `"kind":"app"`, `"kind":"APP"`, 1),
		strings.Replace(body, `"status":"suspended"`, `"status":"gone"`, 1),
	} {
		if err := jsonx.Unmarshal([]byte(broken), &wire.ConnectionClientAdmin{}); err == nil {
			t.Errorf("%s was read", broken)
		}
	}
}

func TestAdminRequestsReading(t *testing.T) {
	var version wire.AdminAppVersionRequest
	if err := jsonx.Unmarshal([]byte(`{"latest":"2.2.1","minimum":"2.1"}`), &version); err != nil {
		t.Fatal(err)
	}
	if version != (wire.AdminAppVersionRequest{Latest: "2.2.1", Minimum: "2.1"}) {
		t.Errorf("an absent note is not empty: %+v", version)
	}
	for _, body := range []string{`{"minimum":"2.1"}`, `{"latest":"2.2.1"}`, `{"latest":"2.2.1","minimum":"2.1","note":null}`} {
		if err := jsonx.Unmarshal([]byte(body), &wire.AdminAppVersionRequest{}); err == nil {
			t.Errorf("AdminAppVersionRequest: %s was read", body)
		}
	}

	var settings wire.AdminSportSettingsRequest
	if err := jsonx.Unmarshal([]byte(`{"autoSignLimit":15}`), &settings); err != nil || settings.AutoSignLimit != 15 {
		t.Errorf("AdminSportSettingsRequest: %+v, %v", settings, err)
	}

	var hidden wire.AdminSummaryHiddenRequest
	if err := jsonx.Unmarshal([]byte(`{"hidden":true}`), &hidden); err != nil || !hidden.Hidden {
		t.Errorf("AdminSummaryHiddenRequest: %+v, %v", hidden, err)
	}
	for _, body := range []string{`{"hidden":"true"}`, `{"hidden":1}`, `{"hidden":null}`} {
		if err := jsonx.Unmarshal([]byte(body), &wire.AdminSummaryHiddenRequest{}); err == nil {
			t.Errorf("AdminSummaryHiddenRequest: %s was read", body)
		}
	}

	var access wire.AdminAgentAccess
	if err := jsonx.Unmarshal([]byte(`{"enabled":true}`), &access); err != nil || !access.Enabled {
		t.Errorf("AdminAgentAccess: %+v, %v", access, err)
	}
}

func TestServiceCredentialRequestHidesItsValue(t *testing.T) {
	var request wire.ServiceCredentialRequest
	if err := jsonx.Unmarshal([]byte(`{"value":"synthetic-secret"}`), &request); err != nil || request.Value != "synthetic-secret" {
		t.Fatalf("ServiceCredentialRequest: %v", err)
	}
	for _, body := range []string{`{}`, `{"value":null}`} {
		if err := jsonx.Unmarshal([]byte(body), &wire.ServiceCredentialRequest{}); err == nil {
			t.Errorf("ServiceCredentialRequest: %s was read", body)
		}
	}
	for _, format := range []string{"%v", "%+v", "%#v", "%s"} {
		for _, value := range []any{request, &request} {
			if printed := fmt.Sprintf(format, value); strings.Contains(printed, "synthetic-secret") {
				t.Errorf("%s prints the value: %s", format, printed)
			}
		}
	}
}

// TestEnumKeyedCountsInKotlinOrder pins the key order of the admin count maps: Kotlin fills them with
// Enum.entries.associateWith, so Jackson writes them in declaration order (the orders below are Kotlin's).
func TestEnumKeyedCountsInKotlinOrder(t *testing.T) {
	cases := []struct {
		name string
		v    any
		want string
	}{
		{"dashboard links", map[wire.SubjectLinkStatus]int64{"HIDDEN": 1, "PENDING": 1, "PRIVATE": 1, "PUBLISHED": 1, "REJECTED": 1},
			`{"PRIVATE":1,"PENDING":1,"PUBLISHED":1,"REJECTED":1,"HIDDEN":1}`},
		{"connections per client", map[wire.ClientType]int64{"agent": 0, "app": 0, "mcp": 0, "web": 0},
			`{"agent":0,"mcp":0,"web":0,"app":0}`},
		{"sport update outcomes", map[wire.SportUpdateOutcome]int64{"FAILED": 0, "PARTIAL": 0, "SUCCESS": 0},
			`{"SUCCESS":0,"PARTIAL":0,"FAILED":0}`},
		{"sport update errors", map[wire.SportUpdateErrorCategory]int64{"AUTH": 0, "HTTP": 0, "INTERNAL": 0, "MAPPING": 0, "NETWORK": 0, "PERSISTENCE": 0},
			`{"AUTH":0,"NETWORK":0,"HTTP":0,"MAPPING":0,"PERSISTENCE":0,"INTERNAL":0}`},
		{"sheet rule statuses", map[wire.SheetRuleStatus]int64{"FAILED": 0, "INSUFFICIENT": 0, "PENDING": 0, "READY": 0, "RUNNING": 0},
			`{"PENDING":0,"RUNNING":0,"READY":0,"INSUFFICIENT":0,"FAILED":0}`},
		{"My ITMO failures", map[wire.MyItmoFailureKind]int64{"AUTH": 0, "HTTP": 0, "MAPPING": 0, "NETWORK": 0},
			`{"AUTH":0,"HTTP":0,"NETWORK":0,"MAPPING":0}`},
		{"sport entry outcomes", map[wire.SportEntryOutcome]int64{"CANCELLED": 0, "EXPIRED": 0, "GAVE_UP_NOTIFYING": 0, "NOTIFIED": 0, "SATISFIED": 0, "WAITING": 0},
			`{"WAITING":0,"NOTIFIED":0,"SATISFIED":0,"EXPIRED":0,"GAVE_UP_NOTIFYING":0,"CANCELLED":0}`},
		{"section stop reasons", map[wire.SportSectionStopReason]int64{"EXPIRED": 0, "USER": 0}, `{"USER":0,"EXPIRED":0}`},
		{"section occurrences", map[wire.SportSectionOccurrenceState]int64{"LIMIT": 0, "QUEUED": 0, "SKIPPED": 0},
			`{"QUEUED":0,"LIMIT":0,"SKIPPED":0}`},
	}
	for _, c := range cases {
		got, err := jsonx.Marshal(c.v)
		if err != nil {
			t.Fatal(err)
		}
		if string(got) != c.want {
			t.Errorf("%s: got %s, want %s", c.name, got, c.want)
		}
	}
}
