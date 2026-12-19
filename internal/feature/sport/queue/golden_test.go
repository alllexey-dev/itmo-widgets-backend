package queue

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// fakeAPI answers with the contract samples and records the calls, as the Kotlin contract test mocked the services.
type fakeAPI struct {
	calls []string

	limits       wire.SportAutoSignLimits
	autoList     []wire.SportAutoSignEntry
	autoEntry    wire.SportAutoSignEntry
	autoQueues   []wire.SportAutoSignQueue
	freeList     []wire.SportFreeSignEntry
	freeEntry    wire.SportFreeSignEntry
	freeQueues   []wire.SportFreeSignQueue
	sections     []wire.MySportSection
	section      wire.MySportSection
	slots        []wire.SportSectionSlot
	satisfied    bool
	err          error
	reportedWith *reporter
}

func (f *fakeAPI) call(name string, args ...any) { f.calls = append(f.calls, name+fmt.Sprint(args...)) }

func (f *fakeAPI) autoLimits(_ context.Context, u uuid.UUID) (wire.SportAutoSignLimits, error) {
	f.call("autoLimits", u)
	return f.limits, f.err
}

func (f *fakeAPI) autoEntries(_ context.Context, u uuid.UUID) ([]wire.SportAutoSignEntry, error) {
	f.call("autoEntries", u)
	return f.autoList, f.err
}

func (f *fakeAPI) createAuto(_ context.Context, u uuid.UUID, id int64) (wire.SportAutoSignEntry, error) {
	f.call("createAuto", u, " ", id)
	return f.autoEntry, f.err
}

func (f *fakeAPI) cancelAuto(_ context.Context, u uuid.UUID, id int64) error {
	f.call("cancelAuto", u, " ", id)
	return f.err
}

func (f *fakeAPI) cancelAutoByLesson(_ context.Context, u uuid.UUID, id int64) error {
	f.call("cancelAutoByLesson", u, " ", id)
	return f.err
}

func (f *fakeAPI) satisfyAuto(_ context.Context, u uuid.UUID, id int64) error {
	f.call("satisfyAuto", u, " ", id)
	return f.err
}

func (f *fakeAPI) satisfyAutoByLesson(_ context.Context, u uuid.UUID, id int64) (bool, error) {
	f.call("satisfyAutoByLesson", u, " ", id)
	return f.satisfied, f.err
}

func (f *fakeAPI) currentAutoQueues(context.Context) ([]wire.SportAutoSignQueue, error) {
	f.call("currentAutoQueues")
	return f.autoQueues, f.err
}

func (f *fakeAPI) freeEntries(_ context.Context, u uuid.UUID) ([]wire.SportFreeSignEntry, error) {
	f.call("freeEntries", u)
	return f.freeList, f.err
}

func (f *fakeAPI) createFree(_ context.Context, u uuid.UUID, id int64, force bool) (wire.SportFreeSignEntry, error) {
	f.call("createFree", u, " ", id, " ", force)
	return f.freeEntry, f.err
}

func (f *fakeAPI) cancelFree(_ context.Context, u uuid.UUID, id int64) error {
	f.call("cancelFree", u, " ", id)
	return f.err
}

func (f *fakeAPI) cancelFreeByLesson(_ context.Context, u uuid.UUID, id int64) error {
	f.call("cancelFreeByLesson", u, " ", id)
	return f.err
}

func (f *fakeAPI) satisfyFree(_ context.Context, u uuid.UUID, id int64) error {
	f.call("satisfyFree", u, " ", id)
	return f.err
}

func (f *fakeAPI) satisfyFreeByLesson(_ context.Context, u uuid.UUID, id int64) (bool, error) {
	f.call("satisfyFreeByLesson", u, " ", id)
	return f.satisfied, f.err
}

func (f *fakeAPI) currentFreeQueues(context.Context) ([]wire.SportFreeSignQueue, error) {
	f.call("currentFreeQueues")
	return f.freeQueues, f.err
}

func (f *fakeAPI) notifyAgentBooked(_ context.Context, u uuid.UUID, id int64, name string) {
	f.call("notifyAgentBooked", u, " ", id, " ", name)
}

func (f *fakeAPI) sectionsMine(_ context.Context, u uuid.UUID) ([]wire.MySportSection, error) {
	f.call("sectionsMine", u)
	return f.sections, f.err
}

func (f *fakeAPI) sectionSlots(_ context.Context, u uuid.UUID, ids []int64) ([]wire.SportSectionSlot, error) {
	f.call("sectionSlots", u, " ", ids)
	return f.slots, f.err
}

func (f *fakeAPI) subscribe(_ context.Context, u uuid.UUID, id int64) (wire.MySportSection, error) {
	f.call("subscribe", u, " ", id)
	return f.section, f.err
}

func (f *fakeAPI) setSkipped(_ context.Context, u uuid.UUID, id int64, start time.Time, skipped bool) (wire.MySportSection, error) {
	f.call("setSkipped", u, " ", id, " ", start.UTC().Format(time.RFC3339), " ", skipped)
	return f.section, f.err
}

func (f *fakeAPI) stopSection(_ context.Context, u uuid.UUID, id int64) error {
	f.call("stopSection", u, " ", id)
	return f.err
}

func (f *fakeAPI) rejectAgentAttempt(_ context.Context, agent *auth.Connection, req wire.SportRejectedAttemptRequest) error {
	f.call("rejectAgentAttempt", agent.UserID, " ", req.Attempt, " ", req.LessonID)
	return f.err
}

func (f *fakeAPI) report(_ context.Context, u uuid.UUID, req wire.SportAttemptReportRequest, rep reporter) (bool, error) {
	f.call("report", u, " ", req.Attempt, " ", req.LessonID, " ", req.Outcome)
	f.reportedWith = &rep
	return true, f.err
}

const (
	viewerISU      = 100001
	freeEntryID    = 11
	autoEntryID    = 21
	sectionID      = 31
	sportLessonID  = 9001
	prototypeID    = 9101
	installIDValue = "00000000-0000-4000-8000-000000000701"
)

func fakeServer(t *testing.T, f *fakeAPI) (*apitest.Server, uuid.UUID) {
	t.Helper()
	m := &Module{api: f}
	s := apitest.New(t, m)
	return s, s.Enroll(viewerISU)
}

// TestGolden serves every route of the module with the contract samples and compares the answer with its fixture,
// and the arguments the service got with the Kotlin contract test's.
func TestGolden(t *testing.T) {
	type tc struct {
		method, path, request, fixture string
		headers                        map[string]string
		setup                          func(t *testing.T, f *fakeAPI, file string)
		call                           string // with %s for the viewer id
	}
	cases := map[string]tc{
		"sportAutoSignLimits": {method: "GET", path: "/api/sport/auto-sign/limits", fixture: "http/sport-auto-sign/sportAutoSignLimits.json",
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.limits = contract.RoundTripHTTP[wire.SportAutoSignLimits](t, file)
			}, call: "autoLimits%s"},
		"mySportAutoSignEntries": {method: "GET", path: "/api/sport/auto-sign/entry/my", fixture: "http/sport-auto-sign/mySportAutoSignEntries.json",
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.autoList = contract.RoundTripHTTP[[]wire.SportAutoSignEntry](t, file)
			}, call: "autoEntries%s"},
		"createSportAutoSignEntry": {method: "POST", path: "/api/sport/auto-sign/entry/create", request: "requests/SportAutoSignRequest.json",
			fixture: "http/sport-auto-sign/createSportAutoSignEntry.json",
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.autoEntry = contract.RoundTripHTTP[wire.SportAutoSignEntry](t, file)
			}, call: fmt.Sprintf("createAuto%%s %d", prototypeID)},
		"cancelSportAutoSignEntry": {method: "POST", path: fmt.Sprintf("/api/sport/auto-sign/entry/%d/cancel", autoEntryID),
			fixture: "http/sport-auto-sign/cancelSportAutoSignEntry.json", call: fmt.Sprintf("cancelAuto%%s %d", autoEntryID)},
		"cancelSportAutoSignEntryByLesson": {method: "POST", path: fmt.Sprintf("/api/sport/auto-sign/lesson/%d/cancel", sportLessonID),
			fixture: "http/sport-auto-sign/cancelSportAutoSignEntryByLesson.json", call: fmt.Sprintf("cancelAutoByLesson%%s %d", sportLessonID)},
		"currentSportAutoSignQueues": {method: "POST", path: "/api/sport/auto-sign/queue/current", fixture: "http/sport-auto-sign/currentSportAutoSignQueues.json",
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.autoQueues = contract.RoundTripHTTP[[]wire.SportAutoSignQueue](t, file)
			}, call: "currentAutoQueues"},
		"markSportAutoSignEntrySatisfied": {method: "POST", path: fmt.Sprintf("/api/sport/auto-sign/entry/%d/mark-satisfied", autoEntryID),
			fixture: "http/sport-auto-sign/markSportAutoSignEntrySatisfied.json", call: fmt.Sprintf("satisfyAuto%%s %d", autoEntryID)},
		"markSportAutoSignEntrySatisfiedByLesson": {method: "POST", path: fmt.Sprintf("/api/sport/auto-sign/lesson/%d/mark-satisfied", sportLessonID),
			fixture: "http/sport-auto-sign/markSportAutoSignEntrySatisfiedByLesson.json", call: fmt.Sprintf("satisfyAutoByLesson%%s %d", sportLessonID)},

		"mySportFreeSignEntries": {method: "GET", path: "/api/sport/free-sign/entry/my", fixture: "http/sport-free-sign/mySportFreeSignEntries.json",
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.freeList = contract.RoundTripHTTP[[]wire.SportFreeSignEntry](t, file)
			}, call: "freeEntries%s"},
		"createSportFreeSignEntry": {method: "POST", path: "/api/sport/free-sign/entry/create", request: "requests/SportFreeSignRequest.json",
			fixture: "http/sport-free-sign/createSportFreeSignEntry.json",
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.freeEntry = contract.RoundTripHTTP[wire.SportFreeSignEntry](t, file)
			}, call: fmt.Sprintf("createFree%%s %d true", sportLessonID)},
		"cancelSportFreeSignEntry": {method: "POST", path: fmt.Sprintf("/api/sport/free-sign/entry/%d/cancel", freeEntryID),
			fixture: "http/sport-free-sign/cancelSportFreeSignEntry.json", call: fmt.Sprintf("cancelFree%%s %d", freeEntryID)},
		"cancelSportFreeSignEntryByLesson": {method: "POST", path: fmt.Sprintf("/api/sport/free-sign/lesson/%d/cancel", sportLessonID),
			fixture: "http/sport-free-sign/cancelSportFreeSignEntryByLesson.json", call: fmt.Sprintf("cancelFreeByLesson%%s %d", sportLessonID)},
		"currentSportFreeSignQueues": {method: "GET", path: "/api/sport/free-sign/queue/current", fixture: "http/sport-free-sign/currentSportFreeSignQueues.json",
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.freeQueues = contract.RoundTripHTTP[[]wire.SportFreeSignQueue](t, file)
			}, call: "currentFreeQueues"},
		"markSportFreeSignEntrySatisfied": {method: "POST", path: fmt.Sprintf("/api/sport/free-sign/entry/%d/mark-satisfied", freeEntryID),
			fixture: "http/sport-free-sign/markSportFreeSignEntrySatisfied.json", call: fmt.Sprintf("satisfyFree%%s %d", freeEntryID)},
		"markSportFreeSignEntrySatisfiedByLesson": {method: "POST", path: fmt.Sprintf("/api/sport/free-sign/lesson/%d/mark-satisfied", sportLessonID),
			fixture: "http/sport-free-sign/markSportFreeSignEntrySatisfiedByLesson.json", call: fmt.Sprintf("satisfyFreeByLesson%%s %d", sportLessonID)},

		"mySportSections": {method: "GET", path: "/api/sport/sections/my", fixture: "http/sport-sections/mySportSections.json",
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.sections = contract.RoundTripHTTP[[]wire.MySportSection](t, file)
			}, call: "sectionsMine%s"},
		"sportSectionSlots": {method: "GET", path: fmt.Sprintf("/api/sport/sections/slots?lessonIds=%d,%d", sportLessonID, sportLessonID+1),
			fixture: "http/sport-sections/sportSectionSlots.json",
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.slots = contract.RoundTripHTTP[[]wire.SportSectionSlot](t, file)
			}, call: fmt.Sprintf("sectionSlots%%s [%d %d]", sportLessonID, sportLessonID+1)},
		"createSportSection": {method: "POST", path: "/api/sport/sections/create", request: "requests/SportSectionRequest.json",
			fixture: "http/sport-sections/createSportSection.json",
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.section = contract.RoundTripHTTP[wire.MySportSection](t, file)
			}, call: fmt.Sprintf("subscribe%%s %d", sportLessonID)},
		"updateSportSectionOccurrence": {method: "POST", path: fmt.Sprintf("/api/sport/sections/%d/occurrence", sectionID),
			request: "requests/SportSectionOccurrenceRequest.json", fixture: "http/sport-sections/updateSportSectionOccurrence.json",
			setup: func(t *testing.T, f *fakeAPI, file string) {
				f.section = contract.RoundTripHTTP[wire.MySportSection](t, file)
			}, call: fmt.Sprintf("setSkipped%%s %d 2026-11-04T07:00:00Z true", sectionID)},
		"stopSportSection": {method: "POST", path: fmt.Sprintf("/api/sport/sections/%d/stop", sectionID),
			fixture: "http/sport-sections/stopSportSection.json", call: fmt.Sprintf("stopSection%%s %d", sectionID)},

		"reportSportAttempt": {method: "POST", path: "/api/sport/attempts/report", request: "requests/SportAttemptReportRequest.json",
			fixture: "http/sport-attempts/reportSportAttempt.json",
			headers: map[string]string{"X-Client": "kind=ios; version=2.4.0; install=" + installIDValue},
			call:    fmt.Sprintf("report%%s sport-free:11:3 %d FAILED", sportLessonID)},
		"reportSportAttemptAndroid": {method: "POST", path: "/api/sport/attempts/report", request: "requests/SportAttemptReportRequestAndroid.json",
			fixture: "http/sport-attempts/reportSportAttemptAndroid.json",
			headers: map[string]string{"X-Client": "kind=android; version=2.4.0; install=" + installIDValue},
			call:    fmt.Sprintf("report%%s sport-auto:21:1 %d SKIPPED", sportLessonID)},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			f := &fakeAPI{}
			if c.setup != nil {
				c.setup(t, f, c.fixture)
			} else {
				contract.RoundTripHTTP[string](t, c.fixture)
			}
			s, viewer := fakeServer(t, f)
			var body any
			if c.request != "" {
				body = contract.Read(t, c.request)
			}
			with := []apitest.With{apitest.Bearer(viewerISU)}
			for k, v := range c.headers {
				with = append(with, apitest.Header(k, v))
			}
			res := s.Do(t, c.method, c.path, body, with...)
			if res.Status != http.StatusOK {
				t.Fatalf("status %d: %s", res.Status, res.Body)
			}
			if err := contract.Equal(contract.Read(t, c.fixture), res.Body); err != nil {
				t.Fatalf("answer differs from %s: %v\n%s", c.fixture, err, res.Body)
			}
			want := c.call
			if want != "currentAutoQueues" && want != "currentFreeQueues" {
				want = fmt.Sprintf(c.call, viewer)
			}
			if len(f.calls) != 1 || f.calls[0] != want {
				t.Fatalf("calls %q, want %q", f.calls, want)
			}
		})
	}
}

// TestGoldenRequests reads every request fixture of the module with the request reader.
func TestGoldenRequests(t *testing.T) {
	contract.Request[wire.SportAutoSignRequest](t, "requests/SportAutoSignRequest.json")
	contract.Request[wire.SportFreeSignRequest](t, "requests/SportFreeSignRequest.json")
	contract.Request[wire.SportSectionRequest](t, "requests/SportSectionRequest.json")
	contract.Request[wire.SportSectionOccurrenceRequest](t, "requests/SportSectionOccurrenceRequest.json")
	contract.Request[wire.SportAttemptReportRequest](t, "requests/SportAttemptReportRequest.json")
	contract.Request[wire.SportAttemptReportRequest](t, "requests/SportAttemptReportRequestAndroid.json")
}

// The reporter of an attempt report is the app's X-Client: its install, platform and version.
func TestGoldenReporter(t *testing.T) {
	for _, c := range []struct {
		header   string
		platform string
	}{
		{"kind=ios; version=2.4.0; install=" + installIDValue, "IOS"},
		{"kind=android; version=2.4.0; install=" + installIDValue, "ANDROID"},
	} {
		f := &fakeAPI{}
		s, _ := fakeServer(t, f)
		res := s.Do(t, "POST", "/api/sport/attempts/report", contract.Read(t, "requests/SportAttemptReportRequest.json"),
			apitest.Bearer(viewerISU), apitest.Header("X-Client", c.header))
		if res.Status != http.StatusOK || f.reportedWith == nil {
			t.Fatalf("status %d: %s", res.Status, res.Body)
		}
		r := f.reportedWith
		if r.InstallID == nil || r.InstallID.String() != installIDValue || r.Platform == nil ||
			string(*r.Platform) != c.platform || r.AppVersion == nil || *r.AppVersion != "2.4.0" {
			t.Fatalf("reporter %+v", r)
		}
	}
}
