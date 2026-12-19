package links

import (
	"encoding/json"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The HTTP boundary of the links routes (Kotlin SubjectLinkControllerSecurityTest).

const saveBody = `{"subjectId":42,"subjectName":"Предмет","periodKey":"2026-1","category":"CHAT","url":"https://t.me/chat","visibility":"ALL"}`

var (
	audienceKeys = []string{"flowId", "label", "typeId", "depth"}
	responseKeys = []string{"mine", "shared", "previous", "pinnedId", "audiences", "premoderation"}
	linkKeys     = []string{"id", "subjectId", "subjectName", "periodKey", "category", "url", "title", "visibility", "flowId",
		"audienceLabel", "status", "reviewNote", "score", "myVote", "isMine", "reportedByMe", "author", "updatedAt"}
)

func securityLink(id uuid.UUID, mine bool) wire.SubjectLink {
	l := wire.SubjectLink{ID: id, SubjectID: 42, SubjectName: "Предмет", PeriodKey: "2026-1", Category: wire.LinkCategoryMaterials,
		URL: "https://example.org/materials", Visibility: wire.LinkVisibilityAll, Status: wire.SubjectLinkStatusPublished,
		Score: 1, IsMine: mine, UpdatedAt: jsonx.NewInstant(testNow)}
	if mine {
		l.Visibility, l.FlowID, l.AudienceLabel = wire.LinkVisibilityFlow, ptr(int64(7103)), ptr("ФИЗ ПИИКТ 3.2.1")
	} else {
		l.Author = &wire.UserData{ISU: 970001, Name: "Synthetic user",
			Groups: []wire.GroupData{{Name: "P3119", Course: 1, FacultyShortName: "ФПИиКТ"}}}
	}
	return l
}

func securityResponse(id uuid.UUID) wire.SubjectLinksResponse {
	return wire.SubjectLinksResponse{Mine: []wire.SubjectLink{securityLink(id, true)}, Shared: []wire.SubjectLink{securityLink(id, false)},
		Previous: []wire.SubjectLink{}, PinnedID: &id,
		Audiences: []wire.LinkAudience{{FlowID: 7103, Label: "ФИЗ ПИИКТ 3.2.1", TypeID: 2, Depth: 3}}, Premoderation: true}
}

func data(t *testing.T, res *apitest.Result) map[string]json.RawMessage {
	t.Helper()
	if res.Status != http.StatusOK {
		t.Fatalf("status %d: %s", res.Status, res.Body)
	}
	var env struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(res.Body, &env); err != nil {
		t.Fatal(err)
	}
	return env.Data
}

func keysOf(m map[string]json.RawMessage) []string {
	out := []string{}
	for k := range m {
		out = append(out, k)
	}
	return out
}

func object(t *testing.T, raw json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

func first(t *testing.T, raw json.RawMessage) map[string]json.RawMessage {
	t.Helper()
	var list []json.RawMessage
	if err := json.Unmarshal(raw, &list); err != nil || len(list) == 0 {
		t.Fatalf("not a list: %s", raw)
	}
	return object(t, list[0])
}

func TestLinksEveryRouteRejectsAnonymousCallersBeforeTheService(t *testing.T) {
	f := &fakeAPI{}
	s, _ := fakeServer(t, f)
	id := uuid.New()
	for _, r := range []struct{ method, path, body string }{
		{"GET", "/api/subjects/42/links?period=2026-1", ""},
		{"POST", "/api/links/match", saveBody},
		{"PUT", "/api/links/" + id.String(), saveBody},
		{"DELETE", "/api/links/" + id.String(), ""},
		{"PUT", "/api/subjects/42/links/pin", `{"periodKey":"2026-1","linkId":"` + id.String() + `"}`},
		{"PUT", "/api/links/" + id.String() + "/vote", `{"value":1}`},
		{"POST", "/api/links/" + id.String() + "/report", `{"reason":"BROKEN"}`},
	} {
		var body any
		if r.body != "" {
			body = []byte(r.body)
		}
		if res := s.Do(t, r.method, r.path, body); res.Status != http.StatusUnauthorized {
			t.Fatalf("%s %s: %d", r.method, r.path, res.Status)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls %q", f.calls)
	}
}

func TestLinksResponseHasTheExactWireKeysAndAuthorsCarryStoredGroups(t *testing.T) {
	id := uuid.New()
	f := &fakeAPI{response: securityResponse(id)}
	s, _ := fakeServer(t, f)
	d := data(t, s.Do(t, "GET", "/api/subjects/42/links?period=2026-1", nil, apitest.Bearer(viewerISU)))

	if !sameSet(keysOf(d), responseKeys) {
		t.Fatalf("keys %v", keysOf(d))
	}
	shared, mine, audience := first(t, d["shared"]), first(t, d["mine"]), first(t, d["audiences"])
	if !sameSet(keysOf(shared), linkKeys) || !sameSet(keysOf(mine), linkKeys) || !sameSet(keysOf(audience), audienceKeys) {
		t.Fatalf("keys %v %v %v", keysOf(shared), keysOf(mine), keysOf(audience))
	}
	for _, c := range []struct {
		got  json.RawMessage
		want string
	}{
		{audience["flowId"], `7103`}, {audience["label"], `"ФИЗ ПИИКТ 3.2.1"`}, {audience["typeId"], `2`}, {audience["depth"], `3`},
		{mine["visibility"], `"FLOW"`}, {mine["flowId"], `7103`}, {mine["audienceLabel"], `"ФИЗ ПИИКТ 3.2.1"`},
		{shared["flowId"], `null`}, {mine["isMine"], `true`}, {shared["status"], `"PUBLISHED"`},
		{shared["category"], `"MATERIALS"`}, {shared["updatedAt"], `"2026-09-22T09:00:00Z"`}, {mine["author"], `null`},
		{d["pinnedId"], `"` + id.String() + `"`},
	} {
		if string(c.got) != c.want {
			t.Fatalf("got %s, want %s", c.got, c.want)
		}
	}
	groups := first(t, object(t, shared["author"])["groups"])
	if string(groups["name"]) != `"P3119"` {
		t.Fatalf("group %s", groups["name"])
	}
}

func TestLinksSaveSendsTheParsedBodyAndAMissingTitleAndFlowAreAccepted(t *testing.T) {
	id := uuid.New()
	f := &fakeAPI{link: securityLink(id, true)}
	s, viewer := fakeServer(t, f)
	path := "/api/links/" + id.String()

	if d := data(t, s.Do(t, "PUT", path, []byte(saveBody), apitest.Bearer(viewerISU))); !sameSet(keysOf(d), linkKeys) {
		t.Fatalf("keys %v", keysOf(d))
	}
	flow := strings.Replace(saveBody, `"ALL"}`, `"FLOW","flowId":7103}`, 1)
	data(t, s.Do(t, "PUT", path, []byte(flow), apitest.Bearer(viewerISU)))
	option := `{"flowId":7103,"label":"P3119","typeId":3,"depth":1}`
	withOptions := strings.Replace(saveBody, `"ALL"}`, `"FLOW","flowId":7103,"flowOptions":[`+option+`]}`, 1)
	data(t, s.Do(t, "PUT", path, []byte(withOptions), apitest.Bearer(viewerISU)))

	prefix := "save " + viewer.String() + " " + id.String() + " 42 Предмет 2026-1 CHAT https://t.me/chat nil "
	want := []string{prefix + "ALL nil nil", prefix + "FLOW 7103 nil", prefix + "FLOW 7103 [{7103 P3119 3 1}]"}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("calls %q", f.calls)
	}
}

func TestLinksMalformedBodiesAndParametersAreRejectedBeforeTheService(t *testing.T) {
	f := &fakeAPI{}
	s, _ := fakeServer(t, f)
	path := "/api/links/" + uuid.NewString()
	bodies := []string{
		strings.Replace(saveBody, `"ALL"`, `2`, 1),
		strings.Replace(saveBody, `"ALL"`, `"FRIENDS"`, 1),
		strings.Replace(saveBody, `"ALL"`, `"GROUP"`, 1),
		strings.Replace(saveBody, `"CHAT"`, `"UNKNOWN"`, 1),
		strings.Replace(saveBody, `,"visibility":"ALL"`, ``, 1),
	}
	for _, option := range []string{`{"flowId":7103}`, `{"flowId":7103,"label":null,"typeId":3,"depth":1}`, `7103`} {
		bodies = append(bodies, strings.Replace(saveBody, `"ALL"}`, `"FLOW","flowId":7103,"flowOptions":[`+option+`]}`, 1))
	}
	for _, body := range bodies {
		if res := s.Do(t, "PUT", path, []byte(body), apitest.Bearer(viewerISU)); res.Status != http.StatusBadRequest {
			t.Fatalf("%s: %d %s", body, res.Status, res.Body)
		}
	}
	for _, r := range []struct{ method, path, body string }{
		{"POST", "/api/links/match", `{"subjectId":42,"periodKey":"2026-1"}`},
		{"PUT", "/api/links/not-a-uuid", saveBody},
		{"GET", "/api/subjects/42/links", ""},
		{"GET", "/api/subjects/x/links?period=2026-1", ""},
		{"PUT", "/api/links/" + uuid.NewString() + "/vote", `{"value":"x"}`},
	} {
		var body any
		if r.body != "" {
			body = []byte(r.body)
		}
		if res := s.Do(t, r.method, r.path, body, apitest.Bearer(viewerISU)); res.Status != http.StatusBadRequest {
			t.Fatalf("%s %s: %d", r.method, r.path, res.Status)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls %q", f.calls)
	}
}

// `[null]` options are a body error: Jackson's Kotlin module refuses a null element of List<LinkAudience> while
// binding (the replay stand showed Kotlin's 400 "Invalid request body"), so the service never sees them.
func TestLinksNullFlowOptionIsABodyError(t *testing.T) {
	f := &fakeAPI{link: securityLink(uuid.New(), true)}
	s, _ := fakeServer(t, f)
	for _, options := range []string{`[null]`, `[{"flowId":7103,"label":"P3119","typeId":3,"depth":1},null]`} {
		body := strings.Replace(saveBody, `"ALL"}`, `"FLOW","flowId":7103,"flowOptions":`+options+`}`, 1)
		res := s.Do(t, "PUT", "/api/links/"+uuid.NewString(), []byte(body), apitest.Bearer(viewerISU))
		if res.Status != 400 || !strings.Contains(string(res.Body), `"Invalid request body","code":"invalid_request"`) {
			t.Fatalf("%s: %d %s", options, res.Status, res.Body)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("calls %q", f.calls)
	}
}

func TestLinksPinVoteReportAndDeletePassTheirBodies(t *testing.T) {
	id := uuid.New()
	f := &fakeAPI{response: securityResponse(id), link: securityLink(id, false)}
	s, viewer := fakeServer(t, f)

	if d := data(t, s.Do(t, "PUT", "/api/subjects/42/links/pin", []byte(`{"periodKey":"2026-1"}`), apitest.Bearer(viewerISU))); !sameSet(keysOf(d), responseKeys) {
		t.Fatal(keysOf(d))
	}
	if d := data(t, s.Do(t, "PUT", "/api/links/"+id.String()+"/vote", []byte(`{"value":-1}`), apitest.Bearer(viewerISU))); !sameSet(keysOf(d), linkKeys) {
		t.Fatal(keysOf(d))
	}
	if d := data(t, s.Do(t, "POST", "/api/links/"+id.String()+"/report", []byte(`{"reason":"BROKEN"}`), apitest.Bearer(viewerISU))); !sameSet(keysOf(d), linkKeys) {
		t.Fatal(keysOf(d))
	}
	if d := data(t, s.Do(t, "DELETE", "/api/links/"+id.String(), nil, apitest.Bearer(viewerISU))); len(d) != 0 {
		t.Fatal(d)
	}
	v := viewer.String()
	want := []string{"pin " + v + " 42 2026-1 nil", "vote " + v + " " + id.String() + " -1",
		"report " + v + " " + id.String() + " BROKEN nil", "delete " + v + " " + id.String()}
	if !slices.Equal(f.calls, want) {
		t.Fatalf("calls %q", f.calls)
	}
}

func TestLinksRemovedSavedRouteIsNotFound(t *testing.T) {
	f := &fakeAPI{}
	s, _ := fakeServer(t, f)
	res := s.Do(t, "PUT", "/api/links/"+uuid.NewString()+"/saved", []byte(`{"saved":true}`), apitest.Bearer(viewerISU))
	if res.Status != http.StatusNotFound || len(f.calls) != 0 {
		t.Fatalf("status %d, calls %q", res.Status, f.calls)
	}
}

func TestLinksUnavailableAudienceIsABadRequestWithItsReason(t *testing.T) {
	f := &fakeAPI{err: apierr.InvalidRequestDataf("audience_unavailable")}
	s, _ := fakeServer(t, f)
	res := s.Do(t, "PUT", "/api/links/"+uuid.NewString(), []byte(saveBody), apitest.Bearer(viewerISU))
	var env struct {
		Error struct{ Code, Message string } `json:"error"`
	}
	_ = json.Unmarshal(res.Body, &env)
	if res.Status != http.StatusBadRequest || env.Error.Code != "invalid_request_data" || env.Error.Message != "audience_unavailable" {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	if len(f.calls) != 1 || !strings.HasPrefix(f.calls[0], "save ") {
		t.Fatalf("calls %q", f.calls)
	}
}
