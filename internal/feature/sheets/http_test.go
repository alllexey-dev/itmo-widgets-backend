package sheets

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	viewerISU  = 100001
	sampleLink = "00000000-0000-4000-8000-000000000101"
)

// fakeAPI answers with a prepared response and records the calls, as the Kotlin web tests mocked the service.
type fakeAPI struct {
	calls    []string
	response wire.SheetRuleResponse
	err      error
}

func (f *fakeAPI) rule(_ context.Context, viewer, link uuid.UUID) (wire.SheetRuleResponse, error) {
	f.calls = append(f.calls, fmt.Sprintf("rule %s %s", viewer, link))
	return f.response, f.err
}

func (f *fakeAPI) request(_ context.Context, viewer, link uuid.UUID) (wire.SheetRuleResponse, error) {
	f.calls = append(f.calls, fmt.Sprintf("request %s %s", viewer, link))
	return f.response, f.err
}

// routesOnly is a module of just the routes over api.
type routesOnly struct{ a api }

func (routesOnly) Name() string             { return Name }
func (m routesOnly) Routes(r *httpx.Router) { routes(r, m.a) }
func (routesOnly) Jobs() []sched.Job        { return nil }

func fakeServer(t *testing.T, f *fakeAPI) (*apitest.Server, uuid.UUID) {
	t.Helper()
	s := apitest.New(t, routesOnly{f})
	return s, s.Enroll(viewerISU)
}

const sheetRulePath = "/api/links/" + sampleLink + "/sheet-rule"

// TestSheetsGolden serves both routes with the contract samples and compares the answers with their fixtures.
func TestSheetsGolden(t *testing.T) {
	for _, c := range []struct{ method, fixture, call string }{
		{http.MethodGet, "http/sheets/sheetRule.json", "rule"},
		{http.MethodPost, "http/sheets/requestSheetRule.json", "request"},
	} {
		t.Run(c.fixture, func(t *testing.T) {
			f := &fakeAPI{response: contract.RoundTripHTTP[wire.SheetRuleResponse](t, c.fixture)}
			s, viewer := fakeServer(t, f)
			res := s.Do(t, c.method, sheetRulePath, nil, apitest.Bearer(viewerISU))
			if res.Status != http.StatusOK {
				t.Fatalf("status %d: %s", res.Status, res.Body)
			}
			if err := contract.Equal(contract.Read(t, c.fixture), res.Body); err != nil {
				t.Fatalf("answer differs from %s: %v\n%s", c.fixture, err, res.Body)
			}
			if want := []string{c.call + " " + viewer.String() + " " + sampleLink}; !slices.Equal(f.calls, want) {
				t.Fatalf("calls %q, want %q", f.calls, want)
			}
		})
	}
}

func TestBothRoutesRejectAnonymousCallersBeforeTheService(t *testing.T) {
	f := &fakeAPI{}
	s, _ := fakeServer(t, f)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if res := s.Do(t, method, sheetRulePath, nil); res.Status != http.StatusUnauthorized {
			t.Errorf("%s: %d", method, res.Status)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("calls %q", f.calls)
	}
}

func TestRuleHasTheExactWireKeysAndPassesTheRuleThrough(t *testing.T) {
	f := &fakeAPI{response: contract.RoundTripHTTP[wire.SheetRuleResponse](t, "http/sheets/sheetRule.json")}
	s, _ := fakeServer(t, f)
	res := s.Do(t, http.MethodGet, sheetRulePath, nil, apitest.Bearer(viewerISU))
	var env struct {
		Data map[string]json.RawMessage `json:"data"`
	}
	if err := json.Unmarshal(res.Body, &env); err != nil {
		t.Fatal(err)
	}
	var keys []string
	for k := range env.Data {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	if !slices.Equal(keys, []string{"analyzedAt", "reason", "rule", "status"}) {
		t.Errorf("keys %v", keys)
	}
	if string(env.Data["analyzedAt"]) != `"2026-10-04T12:00:00Z"` || string(env.Data["reason"]) != "null" {
		t.Errorf("data %s", res.Body)
	}
	if err := contract.Equal([]byte(ruleJSON(sampleRule(t))), env.Data["rule"]); err != nil {
		t.Error(err)
	}
}

func TestRequestIsAcceptedWhileItWaitsAndAnsweredOnceItHasAResult(t *testing.T) {
	f := &fakeAPI{}
	s, _ := fakeServer(t, f)
	for _, c := range []struct {
		status wire.SheetRuleState
		reason *string
		want   int
	}{
		{wire.SheetRuleStatePending, nil, http.StatusAccepted},
		{wire.SheetRuleStateRunning, nil, http.StatusAccepted},
		{wire.SheetRuleStateFailed, ptr("closed"), http.StatusOK},
		{wire.SheetRuleStateNone, nil, http.StatusOK},
	} {
		f.response = wire.SheetRuleResponse{Status: c.status, Reason: c.reason}
		res := s.Do(t, http.MethodPost, sheetRulePath, nil, apitest.Bearer(viewerISU))
		var env struct {
			Data wire.SheetRuleResponse `json:"data"`
		}
		res.Decode(t, &env)
		if res.Status != c.want || env.Data.Status != c.status {
			t.Errorf("%s: %d %s", c.status, res.Status, res.Body)
		}
	}
}

func TestDeniedPathsAnswerWithTheirStableCodes(t *testing.T) {
	f := &fakeAPI{err: apierr.NotFoundf("Link not found")}
	s, _ := fakeServer(t, f)
	if res := s.Do(t, http.MethodGet, sheetRulePath, nil, apitest.Bearer(viewerISU)); res.Status != http.StatusNotFound ||
		res.ErrorCode(t) != "not_found" {
		t.Errorf("not found: %d %s", res.Status, res.Body)
	}
	for _, message := range []string{reasonNotASheet, reasonDisabled} {
		f.err = apierr.BusinessRulef("%s", message)
		res := s.Do(t, http.MethodPost, sheetRulePath, nil, apitest.Bearer(viewerISU))
		var env struct {
			Error struct {
				Code    string `json:"code"`
				Message string `json:"message"`
			} `json:"error"`
		}
		res.Decode(t, &env)
		if res.Status != http.StatusConflict || env.Error.Code != "business_rule_violation" || env.Error.Message != message {
			t.Errorf("%s: %d %s", message, res.Status, res.Body)
		}
	}
	f.err = apierr.TooManyRequestsf("Too many sheet analyses, try again later")
	if res := s.Do(t, http.MethodPost, sheetRulePath, nil, apitest.Bearer(viewerISU)); res.Status != http.StatusTooManyRequests ||
		res.ErrorCode(t) != "rate_limited" {
		t.Errorf("rate limited: %d %s", res.Status, res.Body)
	}
}

func TestMalformedLinkIDIsRejectedBeforeTheService(t *testing.T) {
	f := &fakeAPI{}
	s, _ := fakeServer(t, f)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		if res := s.Do(t, method, "/api/links/not-a-uuid/sheet-rule", nil, apitest.Bearer(viewerISU)); res.Status != http.StatusBadRequest {
			t.Errorf("%s: %d", method, res.Status)
		}
	}
	if len(f.calls) != 0 {
		t.Errorf("calls %q", f.calls)
	}
}

// TestRoutesOverTheService runs a request through the real module: the kick runs the job, and the answer is 200 with
// the stored rule.
func TestRoutesOverTheService(t *testing.T) {
	h := newHarness(t, testConfig())
	s := apitest.New(t, h.m)
	viewer := s.Enroll(viewerISU)
	link := uuid.MustParse(sampleLink)
	h.links.show(viewer, link, wire.LinkVisibilityAll, googleSheetURL(testSheet))

	if res := s.Do(t, http.MethodGet, sheetRulePath, nil, apitest.Bearer(viewerISU)); res.Status != http.StatusOK {
		t.Fatalf("rule: %d %s", res.Status, res.Body)
	}
	res := s.Do(t, http.MethodPost, sheetRulePath, nil, apitest.Bearer(viewerISU))
	var env struct {
		Data wire.SheetRuleResponse `json:"data"`
	}
	res.Decode(t, &env)
	if res.Status != http.StatusOK || env.Data.Status != wire.SheetRuleStateReady {
		t.Fatalf("request: %d %s", res.Status, res.Body)
	}
	if err := contract.Equal([]byte(ruleJSON(sampleRule(t))), env.Data.Rule); err != nil {
		t.Error(err)
	}
}
