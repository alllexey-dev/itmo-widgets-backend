package reviews

import (
	"context"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// fakeAPI stands in for the service under the routes, as the Kotlin controller tests mock TeacherReviewService: it
// records every call and answers what the test set.
type fakeAPI struct {
	mu       sync.Mutex
	calls    []string
	response wire.TeacherReviewsResponse
	levels   []wire.TeacherSummaryLevel
	hint     wire.TeacherReviewHints
	err      map[string]error
}

func (f *fakeAPI) record(call string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
	for prefix, err := range f.err {
		if strings.HasPrefix(call, prefix) {
			return err
		}
	}
	return nil
}

func (f *fakeAPI) seen() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.calls...)
}

func (f *fakeAPI) reviews(_ context.Context, viewer uuid.UUID, isu int) (wire.TeacherReviewsResponse, error) {
	return f.response, f.record(fmt.Sprintf("reviews %s %d", viewer, isu))
}

func (f *fakeAPI) hints(_ context.Context, isu int) (wire.TeacherReviewHints, error) {
	return f.hint, f.record(fmt.Sprintf("hints %d", isu))
}

func (f *fakeAPI) summaryLevels(_ context.Context, isus []int) ([]wire.TeacherSummaryLevel, error) {
	return f.levels, f.record(fmt.Sprintf("summaryLevels %v", isus))
}

func (f *fakeAPI) save(_ context.Context, viewer uuid.UUID, isu int, r wire.SaveTeacherReviewRequest) (wire.TeacherReviewsResponse, error) {
	subject := "<nil>"
	if r.SubjectTitle != nil {
		subject = *r.SubjectTitle
	}
	return f.response, f.record(fmt.Sprintf("save %s %d %s|%s|%t|%v", viewer, isu, subject, r.Text, bool(r.Anonymous), r.FlowIDs))
}

func (f *fakeAPI) delete(_ context.Context, viewer uuid.UUID, isu int) (wire.TeacherReviewsResponse, error) {
	return f.response, f.record(fmt.Sprintf("delete %s %d", viewer, isu))
}

func (f *fakeAPI) vote(_ context.Context, viewer, id uuid.UUID, value int) (wire.TeacherReviewsResponse, error) {
	return f.response, f.record(fmt.Sprintf("vote %s %s %d", viewer, id, value))
}

func (f *fakeAPI) report(_ context.Context, viewer, id uuid.UUID, r wire.ModerationReportRequest) (wire.TeacherReviewsResponse, error) {
	comment := "<nil>"
	if r.Comment != nil {
		comment = *r.Comment
	}
	return f.response, f.record(fmt.Sprintf("report %s %s %s %s", viewer, id, r.Reason, comment))
}

const (
	viewerISU = 100001
	webToken  = "iwc_web-token"
	saveBody  = `{"subjectTitle":"Математика","text":"` + text + `","anonymous":false,"flowIds":[93724]}`
)

type httpEnv struct {
	t      *testing.T
	api    *fakeAPI
	s      *apitest.Server
	viewer uuid.UUID
}

func newHTTP(t *testing.T) *httpEnv {
	t.Helper()
	m := New(Deps{})
	api := &fakeAPI{err: map[string]error{}}
	m.api = api
	s := apitest.New(t, m)
	h := &httpEnv{t: t, api: api, s: s, viewer: s.Enroll(viewerISU)}
	s.Connections.Add(webToken, &auth.Connection{UserID: h.viewer, ConnectionID: uuid.New(), Client: "web", Scopes: []string{"user"}})
	return h
}

func (h *httpEnv) do(method, target string, body any, with ...apitest.With) *apitest.Result {
	h.t.Helper()
	return h.s.Do(h.t, method, target, body, with...)
}

func (h *httpEnv) asViewer(method, target string, body any) *apitest.Result {
	h.t.Helper()
	return h.do(method, target, body, apitest.Bearer(viewerISU))
}

func expect(t *testing.T, r *apitest.Result, status int, code string) {
	t.Helper()
	if r.Status != status {
		t.Fatalf("status %d, want %d: %s", r.Status, status, r.Body)
	}
	if got := r.ErrorCode(t); got != code {
		t.Fatalf("code %q, want %q: %s", got, code, r.Body)
	}
}

type route struct {
	method, target string
	body           any
}

func routes(named uuid.UUID) []route {
	return []route{
		{http.MethodGet, fmt.Sprintf("/api/teachers/%d/reviews", teacher), nil},
		{http.MethodGet, fmt.Sprintf("/api/teachers/summary-levels?isu=%d", teacher), nil},
		{http.MethodGet, fmt.Sprintf("/api/teachers/%d/reviews/hints", teacher), nil},
		{http.MethodPut, fmt.Sprintf("/api/teachers/%d/reviews/mine", teacher), saveBody},
		{http.MethodDelete, fmt.Sprintf("/api/teachers/%d/reviews/mine", teacher), nil},
		{http.MethodPut, fmt.Sprintf("/api/reviews/%s/vote", named), `{"value":1}`},
		{http.MethodPost, fmt.Sprintf("/api/reviews/%s/report", named), `{"reason":"OFFENSIVE"}`},
	}
}

func TestEveryRouteRejectsAnonymousCallersBeforeTheService(t *testing.T) {
	h := newHTTP(t)
	for _, r := range routes(uuid.New()) {
		expect(t, h.do(r.method, r.target, r.body), http.StatusUnauthorized, "unauthorized")
	}
	if calls := h.api.seen(); len(calls) != 0 {
		t.Fatalf("calls %v", calls)
	}
}

func TestCookieWritesNeedTheWebRequestHeader(t *testing.T) {
	h := newHTTP(t)
	named := uuid.New()
	cookie := apitest.Header("Cookie", auth.CookieName+"="+webToken)
	for _, r := range routes(named)[3:] {
		expect(t, h.do(r.method, r.target, r.body, cookie), http.StatusForbidden, "csrf")
	}
	if calls := h.api.seen(); len(calls) != 0 {
		t.Fatalf("calls %v", calls)
	}

	for _, r := range routes(named) {
		if res := h.do(r.method, r.target, r.body, cookie, apitest.Header(auth.WebRequestHeader, "1")); res.Status != http.StatusOK {
			t.Fatalf("%s %s: %d %s", r.method, r.target, res.Status, res.Body)
		}
	}
	v := h.viewer
	want := []string{
		fmt.Sprintf("reviews %s %d", v, teacher),
		fmt.Sprintf("summaryLevels [%d]", teacher),
		fmt.Sprintf("hints %d", teacher),
		fmt.Sprintf("save %s %d Математика|%s|false|[93724]", v, teacher, text),
		fmt.Sprintf("delete %s %d", v, teacher),
		fmt.Sprintf("vote %s %s 1", v, named),
		fmt.Sprintf("report %s %s OFFENSIVE <nil>", v, named),
	}
	if got := h.api.seen(); !slices.Equal(got, want) {
		t.Fatalf("calls\n%v\nwant\n%v", got, want)
	}
}

func keys(t *testing.T, raw json.RawMessage) []string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatal(err)
	}
	return slices.Sorted(maps.Keys(m))
}

func sorted(s ...string) []string { return slices.Sorted(slices.Values(s)) }

func sampleResponse() wire.TeacherReviewsResponse {
	author := wire.UserData{ISU: 965001, Name: "Stored name", Groups: []wire.GroupData{}}
	return wire.TeacherReviewsResponse{
		TeacherISU:  teacher,
		ProviderURL: siteURL(teacher),
		Reviews: []wire.TeacherReview{
			{ID: uuid.New(), Kind: wire.TeacherReviewKindCommunity, SubjectTitle: ptr("Математика"), WrittenOn: on("2026-09-23"),
				Text: text, Score: 2, MyVote: 1, Verified: true},
			{ID: uuid.New(), Kind: wire.TeacherReviewKindCommunity, WrittenOn: on("2026-09-20"), Text: text, ReportedByMe: true,
				Author: &author},
			{ID: uuid.New(), Kind: wire.TeacherReviewKindReviews, WrittenBeforeYear: ptr(2024), Text: "Synthetic copied review",
				MyVote: -1, SourceTitle: ptr("Synthetic source"), SourceLink: ptr("https://example.org/review")},
		},
		Mine: &wire.OwnTeacherReview{ID: uuid.New(), Text: text, Anonymous: true, Status: wire.TeacherReviewStatusRejected,
			ReviewNote: ptr("Не о преподавателе"), WrittenOn: date("2026-09-23")},
		CanWrite: true, CanVote: true, CanReport: true, KnownTeacher: true,
	}
}

func TestTheResponseHasTheExactWireKeysAndNeverNamesAnAnonymousAuthor(t *testing.T) {
	h := newHTTP(t)
	h.api.response = sampleResponse()

	r := h.asViewer(http.MethodGet, fmt.Sprintf("/api/teachers/%d/reviews", teacher), nil)
	if r.Status != http.StatusOK {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	var env struct {
		Data struct {
			Reviews []json.RawMessage `json:"reviews"`
			Mine    json.RawMessage   `json:"mine"`
		} `json:"data"`
		Raw json.RawMessage `json:"-"`
	}
	if err := json.Unmarshal(r.Body, &env); err != nil {
		t.Fatal(err)
	}
	var data struct {
		Data json.RawMessage `json:"data"`
	}
	_ = json.Unmarshal(r.Body, &data)
	if got := keys(t, data.Data); !slices.Equal(got, sorted("teacherIsu", "providerUrl", "reviews", "mine", "canWrite", "canVote",
		"canReport", "knownTeacher", "summary")) {
		t.Fatalf("keys %v", got)
	}
	for _, review := range env.Data.Reviews {
		if got := keys(t, review); !slices.Equal(got, sorted("id", "kind", "subjectTitle", "writtenOn", "writtenBeforeYear", "text",
			"score", "myVote", "verified", "reportedByMe", "author", "sourceTitle", "sourceLink")) {
			t.Fatalf("review keys %v", got)
		}
	}
	if got := keys(t, env.Data.Mine); !slices.Equal(got, sorted("id", "subjectTitle", "text", "anonymous", "status", "reviewNote",
		"score", "verified", "writtenOn")) {
		t.Fatalf("own keys %v", got)
	}
	var decoded wire.TeacherReviewsResponse
	r.Data(t, &decoded)
	if decoded.Reviews[0].Author != nil || decoded.Reviews[2].Author != nil || decoded.Reviews[1].Author.Name != "Stored name" ||
		*decoded.Reviews[2].WrittenBeforeYear != 2024 || decoded.Mine.Status != wire.TeacherReviewStatusRejected {
		t.Fatalf("decoded %+v", decoded)
	}

	h.api.response.Mine, h.api.response.Reviews = nil, []wire.TeacherReview{}
	r = h.asViewer(http.MethodGet, fmt.Sprintf("/api/teachers/%d/reviews", teacher), nil)
	if !strings.Contains(string(r.Body), `"mine":null`) || !strings.Contains(string(r.Body), `"reviews":[]`) {
		t.Fatalf("empty %s", r.Body)
	}
}

func TestABodyWithoutAnonymousIsAnonymousAndANonBooleanAnonymousIsUnreadable(t *testing.T) {
	h := newHTTP(t)
	target := fmt.Sprintf("/api/teachers/%d/reviews/mine", teacher)
	if r := h.asViewer(http.MethodPut, target, `{"text":"`+text+`"}`); r.Status != http.StatusOK {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
	if got, want := h.api.seen(), []string{fmt.Sprintf("save %s %d <nil>|%s|true|[]", h.viewer, teacher, text)}; !slices.Equal(got, want) {
		t.Fatalf("calls %v", got)
	}

	for _, body := range []string{
		`{"text":"` + text + `","anonymous":1}`,
		`{"text":"` + text + `","anonymous":"true"}`,
		`{"text":"` + text + `","anonymous":null}`,
		`{"subjectTitle":"Математика"}`,
		`{"text":"` + text + `","flowIds":["x"]}`,
		`{"text":"` + text + `","flowIds":7}`,
		`{"text":"` + text + `","flowIds":null}`,
		`{"text":null}`,
	} {
		expect(t, h.asViewer(http.MethodPut, target, body), http.StatusBadRequest, "invalid_request")
	}
	if len(h.api.seen()) != 1 {
		t.Fatalf("calls %v", h.api.seen())
	}
	r := h.do(http.MethodPut, target, saveBody, apitest.Bearer(viewerISU), apitest.Header("Content-Type", "text/plain"))
	if r.Status != http.StatusUnsupportedMediaType {
		t.Fatalf("%d %s", r.Status, r.Body)
	}
}

func TestServiceRefusalsMapToRestrictedConflictAndInvalidData(t *testing.T) {
	h := newHTTP(t)
	named, copyID := uuid.New(), uuid.New()
	h.api.err["save"] = apierr.RestrictedBy(string(wire.RestrictionCapabilityWriteReviews), nil, "Action restricted by moderation")
	h.api.err["vote"] = apierr.BusinessRulef("Not allowed on own reviews")
	h.api.err["report"] = apierr.BusinessRulef("Copied reviews cannot be reported")
	h.api.err[fmt.Sprintf("reviews %s 0", h.viewer)] = apierr.InvalidRequestDataf("ISU must be positive")

	expect(t, h.asViewer(http.MethodPut, fmt.Sprintf("/api/teachers/%d/reviews/mine", teacher), saveBody), http.StatusForbidden, "restricted")
	expect(t, h.asViewer(http.MethodPut, fmt.Sprintf("/api/reviews/%s/vote", named), `{"value":1}`), http.StatusConflict, "business_rule_violation")
	expect(t, h.asViewer(http.MethodPost, fmt.Sprintf("/api/reviews/%s/report", copyID), `{"reason":"SPAM"}`), http.StatusConflict,
		"business_rule_violation")
	expect(t, h.asViewer(http.MethodGet, "/api/teachers/0/reviews", nil), http.StatusBadRequest, "invalid_request_data")
}

func TestMalformedIDsAndBodiesAreRejectedBeforeTheService(t *testing.T) {
	h := newHTTP(t)
	expect(t, h.asViewer(http.MethodPut, "/api/reviews/abc/vote", `{"value":1}`), http.StatusBadRequest, "invalid_request")
	expect(t, h.asViewer(http.MethodPost, "/api/reviews/abc/report", `{"reason":"SPAM"}`), http.StatusBadRequest, "invalid_request")
	expect(t, h.asViewer(http.MethodGet, "/api/teachers/abc/reviews", nil), http.StatusBadRequest, "invalid_request")
	expect(t, h.asViewer(http.MethodGet, "/api/teachers/99999999999/reviews", nil), http.StatusBadRequest, "invalid_request")
	expect(t, h.asViewer(http.MethodPost, fmt.Sprintf("/api/reviews/%s/report", uuid.New()), `{"reason":"UNKNOWN"}`),
		http.StatusBadRequest, "invalid_request")
	expect(t, h.asViewer(http.MethodPost, fmt.Sprintf("/api/reviews/%s/report", uuid.New()), `{}`), http.StatusBadRequest, "invalid_request")
	expect(t, h.asViewer(http.MethodPut, fmt.Sprintf("/api/reviews/%s/vote", uuid.New()), `{"value":"x"}`), http.StatusBadRequest,
		"invalid_request")
	if calls := h.api.seen(); len(calls) != 0 {
		t.Fatalf("calls %v", calls)
	}
}

func TestSummaryLevelsAreListedWithExactKeysAndInvalidListsAreRefused(t *testing.T) {
	h := newHTTP(t)
	h.api.levels = []wire.TeacherSummaryLevel{{TeacherISU: teacher, Level: wire.SummaryLevelPositive},
		{TeacherISU: otherTeacher, Level: wire.SummaryLevelVeryNegative}}

	r := h.asViewer(http.MethodGet, fmt.Sprintf("/api/teachers/summary-levels?isu=%d&isu=%d&isu=%d", teacher, otherTeacher, teacher), nil)
	var levels struct {
		Data []json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(r.Body, &levels); err != nil || len(levels.Data) != 2 {
		t.Fatalf("%s %v", r.Body, err)
	}
	for _, l := range levels.Data {
		if got := keys(t, l); !slices.Equal(got, sorted("teacherIsu", "level")) {
			t.Fatalf("keys %v", got)
		}
	}
	if !strings.Contains(string(r.Body), `"level":"VERY_NEGATIVE"`) {
		t.Fatalf("body %s", r.Body)
	}
	// One value is split at commas, as Spring binds a List<Int>.
	h.asViewer(http.MethodGet, fmt.Sprintf("/api/teachers/summary-levels?isu=%d,%%20%d", teacher, otherTeacher), nil)
	want := []string{fmt.Sprintf("summaryLevels [%d %d %d]", teacher, otherTeacher, teacher), fmt.Sprintf("summaryLevels [%d %d]", teacher, otherTeacher)}
	if got := h.api.seen(); !slices.Equal(got, want) {
		t.Fatalf("calls %v", got)
	}

	h.api.err["summaryLevels"] = apierr.InvalidRequestDataf("Invalid teacher ISU list")
	expect(t, h.asViewer(http.MethodGet, "/api/teachers/summary-levels?isu=99999", nil), http.StatusBadRequest, "invalid_request_data")
	expect(t, h.asViewer(http.MethodGet, "/api/teachers/summary-levels?isu=", nil), http.StatusBadRequest, "invalid_request_data")
	before := len(h.api.seen())
	for _, query := range []string{"?isu=abc", "", "?isu=1,,2", "?isu=1&isu=x"} {
		expect(t, h.asViewer(http.MethodGet, "/api/teachers/summary-levels"+query, nil), http.StatusBadRequest, "invalid_request")
	}
	if len(h.api.seen()) != before {
		t.Fatalf("calls %v", h.api.seen())
	}
}

func TestEditorHintsHaveExactKeysAndANonPositiveISUIsRefused(t *testing.T) {
	h := newHTTP(t)
	h.api.hint = wire.TeacherReviewHints{TeacherISU: teacher, Coach: true, Subjects: []string{"Физическая культура", "Математика"}}

	r := h.asViewer(http.MethodGet, fmt.Sprintf("/api/teachers/%d/reviews/hints", teacher), nil)
	var data struct {
		Data json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(r.Body, &data); err != nil {
		t.Fatal(err)
	}
	if got := keys(t, data.Data); !slices.Equal(got, sorted("teacherIsu", "coach", "subjects")) {
		t.Fatalf("keys %v", got)
	}
	var hints wire.TeacherReviewHints
	r.Data(t, &hints)
	if !reflect.DeepEqual(hints, h.api.hint) {
		t.Fatalf("hints %+v", hints)
	}
	h.api.err["hints 0"] = apierr.InvalidRequestDataf("ISU must be positive")
	expect(t, h.asViewer(http.MethodGet, "/api/teachers/0/reviews/hints", nil), http.StatusBadRequest, "invalid_request_data")
	expect(t, h.asViewer(http.MethodGet, "/api/teachers/abc/reviews/hints", nil), http.StatusBadRequest, "invalid_request")
}

func TestTheReviewsCarryTheSummaryWithExactKeysOrNull(t *testing.T) {
	h := newHTTP(t)
	h.api.response = sampleResponse()
	scales := []wire.TeacherSummaryScale{}
	for i, kind := range []wire.SummaryScaleKind{wire.SummaryScaleKindExplains, wire.SummaryScaleKindAttitude,
		wire.SummaryScaleKindFairness, wire.SummaryScaleKindStrictness, wire.SummaryScaleKindWorkload} {
		scale := wire.TeacherSummaryScale{Kind: kind, Value: wire.SummaryScaleValueNotEnoughData}
		if i == 0 {
			scale = wire.TeacherSummaryScale{Kind: kind, Value: wire.SummaryScaleValueHigh, Reason: ptr("Понятно")}
		}
		scales = append(scales, scale)
	}
	h.api.response.Summary = &wire.TeacherSummary{ReviewCount: 3, Description: "Синтетическое описание сводки.",
		Pros: []string{"Понятные лекции"}, Cons: []string{}, Tags: []wire.SummaryTag{wire.SummaryTagAutomat}, Scales: scales,
		Level: wire.SummaryLevelPositive, Confidence: wire.SummaryConfidenceMedium, GeneratedAt: jsonx.NewInstant(at(t, "2026-09-29T09:00:00Z"))}

	r := h.asViewer(http.MethodGet, fmt.Sprintf("/api/teachers/%d/reviews", teacher), nil)
	var data struct {
		Data struct {
			Summary json.RawMessage `json:"summary"`
		} `json:"data"`
	}
	if err := json.Unmarshal(r.Body, &data); err != nil {
		t.Fatal(err)
	}
	if got := keys(t, data.Data.Summary); !slices.Equal(got, sorted("reviewCount", "description", "pros", "cons", "tags", "scales",
		"level", "confidence", "generatedAt")) {
		t.Fatalf("keys %v", got)
	}
	for _, want := range []string{`"generatedAt":"2026-09-29T09:00:00Z"`, `"tags":["AUTOMAT"]`,
		`{"kind":"EXPLAINS","value":"HIGH","reason":"Понятно"}`, `{"kind":"WORKLOAD","value":"NOT_ENOUGH_DATA","reason":null}`} {
		if !strings.Contains(string(data.Data.Summary), want) {
			t.Fatalf("no %s in %s", want, data.Data.Summary)
		}
	}
	h.api.response.Summary = nil
	if r := h.asViewer(http.MethodGet, fmt.Sprintf("/api/teachers/%d/reviews", teacher), nil); !strings.Contains(string(r.Body), `"summary":null`) {
		t.Fatalf("body %s", r.Body)
	}
}

// The golden fixtures: the routes answer the samples byte for byte as JSON and pass what the client sends to the
// service. The samples come from the fixtures themselves, as the Kotlin contract test mocks the service with them.

const (
	contractTeacher = 200001
	contractReview  = "00000000-0000-4000-8000-000000000201"
)

func golden(t *testing.T, file string, r *apitest.Result) {
	t.Helper()
	if r.Status != http.StatusOK {
		t.Fatalf("%s: status %d: %s", file, r.Status, r.Body)
	}
	if err := contract.Equal(contract.Read(t, file), r.Body); err != nil {
		t.Fatalf("%s: %v\n%s", file, err, r.Body)
	}
}

func TestGoldenTeacherReviewResponses(t *testing.T) {
	h := newHTTP(t)
	pages := fmt.Sprintf("/api/teachers/%d/reviews", contractTeacher)
	review := "/api/reviews/" + contractReview
	for _, c := range []struct {
		file, method, target string
		body                 any
		call                 string
	}{
		{"http/reviews/teacherReviews.json", http.MethodGet, pages, nil, fmt.Sprintf("reviews %s %d", h.viewer, contractTeacher)},
		{"http/reviews/saveMyTeacherReview.json", http.MethodPut, pages + "/mine", contract.Read(t, "requests/SaveTeacherReviewRequest.json"),
			fmt.Sprintf("save %s %d Математический анализ|Синтетический текст отзыва.|false|[7001 7002]", h.viewer, contractTeacher)},
		{"http/reviews/deleteMyTeacherReview.json", http.MethodDelete, pages + "/mine", nil, fmt.Sprintf("delete %s %d", h.viewer, contractTeacher)},
		{"http/reviews/voteTeacherReview.json", http.MethodPut, review + "/vote", contract.Read(t, "requests/ResourceVoteRequest.json"),
			fmt.Sprintf("vote %s %s 1", h.viewer, contractReview)},
		{"http/reviews/reportTeacherReview.json", http.MethodPost, review + "/report", contract.Read(t, "requests/ModerationReportRequest.json"),
			fmt.Sprintf("report %s %s OTHER Синтетическая жалоба", h.viewer, contractReview)},
	} {
		h.api.calls = nil
		h.api.response = contract.RoundTripHTTP[wire.TeacherReviewsResponse](t, c.file)
		golden(t, c.file, h.asViewer(c.method, c.target, c.body))
		if got := h.api.seen(); !slices.Equal(got, []string{c.call}) {
			t.Fatalf("%s: calls %v, want %s", c.file, got, c.call)
		}
	}

	h.api.calls = nil
	h.api.levels = contract.RoundTripHTTP[[]wire.TeacherSummaryLevel](t, "http/reviews/teacherSummaryLevels.json")
	var query []string
	var isus []int
	for _, l := range h.api.levels {
		query = append(query, fmt.Sprintf("isu=%d", l.TeacherISU))
		isus = append(isus, l.TeacherISU)
	}
	golden(t, "http/reviews/teacherSummaryLevels.json", h.asViewer(http.MethodGet, "/api/teachers/summary-levels?"+strings.Join(query, "&"), nil))
	if got := h.api.seen(); !slices.Equal(got, []string{fmt.Sprintf("summaryLevels %v", isus)}) {
		t.Fatalf("calls %v", got)
	}

	h.api.hint = contract.RoundTripHTTP[wire.TeacherReviewHints](t, "http/reviews/teacherReviewHints.json")
	golden(t, "http/reviews/teacherReviewHints.json", h.asViewer(http.MethodGet, pages+"/hints", nil))
}

func TestTheSaveRequestFixtureIsReadWhole(t *testing.T) {
	r := contract.Request[wire.SaveTeacherReviewRequest](t, "requests/SaveTeacherReviewRequest.json")
	if r.SubjectTitle == nil || *r.SubjectTitle != "Математический анализ" || bool(r.Anonymous) || !slices.Equal(r.FlowIDs, []int64{7001, 7002}) {
		t.Fatalf("request %+v", r)
	}
}
