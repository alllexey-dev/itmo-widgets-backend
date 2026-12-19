package links

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// fakeAPI answers with the contract samples and records the calls, as the Kotlin contract test mocked the service.
type fakeAPI struct {
	calls    []string
	response wire.SubjectLinksResponse
	matches  []wire.LinkMatchOption
	link     wire.SubjectLink
	err      error
}

func (f *fakeAPI) call(format string, args ...any) {
	f.calls = append(f.calls, fmt.Sprintf(format, args...))
}

func (f *fakeAPI) links(_ context.Context, viewer uuid.UUID, subject int64, period string) (wire.SubjectLinksResponse, error) {
	f.call("links %s %d %s", viewer, subject, period)
	return f.response, f.err
}

func (f *fakeAPI) match(_ context.Context, viewer uuid.UUID, req wire.LinkMatchRequest) ([]wire.LinkMatchOption, error) {
	f.call("match %s %d %s %s", viewer, req.SubjectID, req.PeriodKey, req.URL)
	return f.matches, f.err
}

func (f *fakeAPI) save(_ context.Context, viewer, id uuid.UUID, req wire.SaveSubjectLinkRequest) (wire.SubjectLink, error) {
	options := "nil"
	if req.FlowOptions != nil {
		var list []string
		for _, o := range *req.FlowOptions {
			if o == nil {
				list = append(list, "nil")
			} else {
				list = append(list, fmt.Sprint(*o))
			}
		}
		options = fmt.Sprint(list)
	}
	title, flow := "nil", "nil"
	if req.Title != nil {
		title = *req.Title
	}
	if req.FlowID != nil {
		flow = fmt.Sprint(*req.FlowID)
	}
	f.call("save %s %s %d %s %s %s %s %s %s %s %s", viewer, id, req.SubjectID, req.SubjectName, req.PeriodKey, req.Category,
		req.URL, title, req.Visibility, flow, options)
	return f.link, f.err
}

func (f *fakeAPI) delete(_ context.Context, viewer, id uuid.UUID) error {
	f.call("delete %s %s", viewer, id)
	return f.err
}

func (f *fakeAPI) pin(_ context.Context, viewer uuid.UUID, subject int64, req wire.PinSubjectLinkRequest) (wire.SubjectLinksResponse, error) {
	link := "nil"
	if req.LinkID != nil {
		link = req.LinkID.String()
	}
	f.call("pin %s %d %s %s", viewer, subject, req.PeriodKey, link)
	return f.response, f.err
}

func (f *fakeAPI) vote(_ context.Context, viewer, id uuid.UUID, value int) (wire.SubjectLink, error) {
	f.call("vote %s %s %d", viewer, id, value)
	return f.link, f.err
}

func (f *fakeAPI) report(_ context.Context, viewer, id uuid.UUID, req wire.ModerationReportRequest) (wire.SubjectLink, error) {
	comment := "nil"
	if req.Comment != nil {
		comment = *req.Comment
	}
	f.call("report %s %s %s %s", viewer, id, req.Reason, comment)
	return f.link, f.err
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

const (
	viewerISU     = 100001
	sampleLink    = "00000000-0000-4000-8000-000000000101"
	sampleSubject = 501
	samplePeriod  = "2026-1"
)

// TestLinksGolden serves every route with the contract samples and compares the answer with its fixture, and the
// arguments the service got with the Kotlin contract test's.
func TestLinksGolden(t *testing.T) {
	links := func(t *testing.T, f *fakeAPI, file string) {
		f.response = contract.RoundTripHTTP[wire.SubjectLinksResponse](t, file)
	}
	link := func(t *testing.T, f *fakeAPI, file string) {
		f.link = contract.RoundTripHTTP[wire.SubjectLink](t, file)
	}
	cases := map[string]struct {
		method, path, request, fixture, call string
		setup                                func(t *testing.T, f *fakeAPI, file string)
	}{
		"subjectLinks": {method: "GET", path: fmt.Sprintf("/api/subjects/%d/links?period=%s", sampleSubject, samplePeriod),
			fixture: "http/links/subjectLinks.json", setup: links, call: "links %s 501 2026-1"},
		"matchSubjectLink": {method: "POST", path: "/api/links/match", request: "requests/LinkMatchRequest.json", fixture: "http/links/matchSubjectLink.json", setup: func(t *testing.T, f *fakeAPI, file string) {
			f.matches = contract.RoundTripHTTP[[]wire.LinkMatchOption](t, file)
		}, call: "match %s 501 2026-1 https://docs.google.com/spreadsheets/d/example"},
		"saveSubjectLink": {method: "PUT", path: "/api/links/" + sampleLink, request: "requests/SaveSubjectLinkRequest.json",
			fixture: "http/links/saveSubjectLink.json", setup: link,
			call: "save %s " + sampleLink + " 501 Математический анализ 2026-1 MATERIALS https://example.org/links/new " +
				"Конспекты лекций FLOW 7001 nil"},
		"deleteSubjectLink": {method: "DELETE", path: "/api/links/" + sampleLink, fixture: "http/links/deleteSubjectLink.json",
			call: "delete %s " + sampleLink},
		"pinSubjectLink": {method: "PUT", path: fmt.Sprintf("/api/subjects/%d/links/pin", sampleSubject),
			request: "requests/PinSubjectLinkRequest.json", fixture: "http/links/pinSubjectLink.json", setup: links,
			call: "pin %s 501 2026-1 " + sampleLink},
		"voteSubjectLink": {method: "PUT", path: "/api/links/" + sampleLink + "/vote", request: "requests/ResourceVoteRequest.json",
			fixture: "http/links/voteSubjectLink.json", setup: link, call: "vote %s " + sampleLink + " 1"},
		"reportSubjectLink": {method: "POST", path: "/api/links/" + sampleLink + "/report",
			request: "requests/ModerationReportRequest.json", fixture: "http/links/reportSubjectLink.json", setup: link,
			call: "report %s " + sampleLink + " OTHER Синтетическая жалоба"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeAPI{}
			if c.setup != nil {
				c.setup(t, f, c.fixture)
			} else {
				contract.RoundTripHTTP[struct{}](t, c.fixture)
			}
			s, viewer := fakeServer(t, f)
			var body any
			if c.request != "" {
				body = contract.Read(t, c.request)
			}
			res := s.Do(t, c.method, c.path, body, apitest.Bearer(viewerISU))
			if res.Status != http.StatusOK {
				t.Fatalf("status %d: %s", res.Status, res.Body)
			}
			if err := contract.Equal(contract.Read(t, c.fixture), res.Body); err != nil {
				t.Fatalf("answer differs from %s: %v\n%s", c.fixture, err, res.Body)
			}
			if want := fmt.Sprintf(c.call, viewer); len(f.calls) != 1 || f.calls[0] != want {
				t.Fatalf("calls %q, want %q", f.calls, want)
			}
		})
	}
}

// TestLinksGoldenRequests reads every request fixture of the module with the request reader.
func TestLinksGoldenRequests(t *testing.T) {
	contract.Request[wire.LinkMatchRequest](t, "requests/LinkMatchRequest.json")
	contract.Request[wire.SaveSubjectLinkRequest](t, "requests/SaveSubjectLinkRequest.json")
	contract.Request[wire.PinSubjectLinkRequest](t, "requests/PinSubjectLinkRequest.json")
	contract.Request[wire.ResourceVoteRequest](t, "requests/ResourceVoteRequest.json")
}
