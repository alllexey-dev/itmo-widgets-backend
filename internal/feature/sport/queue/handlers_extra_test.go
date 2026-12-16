package queue

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The scenarios of the Kotlin SportAttemptControllerSecurityTest that security_test.go and golden_test.go do not
// cover: the reporter when both headers are sent or only X-App-Version, the request as the service gets it, a 404
// from the service, and unknown priorities. SportSectionControllerSecurityTest is covered there in full.

const reportBody = `{"attempt":"sport-free:42:3","lessonId":9001,"outcome":"FULL","receivedAt":"2026-10-07T09:00:01+03:00",
 "startedAt":"2026-10-07T09:04:30+03:00","finishedAt":"2026-10-07T09:04:31+03:00"}`

// reportCapture is fakeAPI that keeps the whole report request.
type reportCapture struct {
	*fakeAPI
	requests []wire.SportAttemptReportRequest
	users    []uuid.UUID
}

func (c *reportCapture) report(ctx context.Context, u uuid.UUID, req wire.SportAttemptReportRequest, rep reporter) (bool, error) {
	c.requests = append(c.requests, req)
	c.users = append(c.users, u)
	return c.fakeAPI.report(ctx, u, req, rep)
}

func reportServer(t *testing.T, err error) (*apitest.Server, uuid.UUID, *reportCapture) {
	t.Helper()
	c := &reportCapture{fakeAPI: &fakeAPI{err: err}}
	s := apitest.New(t, &Module{api: c})
	return s, s.Enroll(viewerISU), c
}

func TestReportHandlerTakesTheAppFromXClientOverXAppVersion(t *testing.T) {
	s, viewer, c := reportServer(t, nil)
	install := uuid.New()
	res := s.Do(t, "POST", "/api/sport/attempts/report", reportBody, apitest.Bearer(viewerISU),
		apitest.Header("X-Client", "kind=android; version=2.4.0; build=20400; install="+install.String()),
		apitest.Header("X-App-Version", "2.3.0 (20300); ios; testflight"))
	if res.Status != http.StatusOK {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	android := client.AppPlatformAndroid
	version := "2.4.0"
	if want := (reporter{&install, &android, &version}); !reflect.DeepEqual(*c.reportedWith, want) {
		t.Fatalf("reporter %+v", *c.reportedWith)
	}
	started := time.Date(2026, 10, 7, 6, 4, 30, 0, time.UTC)
	if len(c.requests) != 1 || c.users[0] != viewer {
		t.Fatalf("calls %q", c.calls)
	}
	r := c.requests[0]
	if r.Attempt != "sport-free:42:3" || r.LessonID != 9001 || r.Outcome != wire.SportAttemptOutcomeFull || r.Reason != nil ||
		!r.ReceivedAt.Equal(time.Date(2026, 10, 7, 6, 0, 1, 0, time.UTC)) || r.StartedAt == nil || !r.StartedAt.Equal(started) ||
		!r.FinishedAt.Equal(time.Date(2026, 10, 7, 6, 4, 31, 0, time.UTC)) || r.Priority != nil || r.OriginalPriority != nil {
		t.Fatalf("request %+v", r)
	}
}

func TestReportHandlerNamesAnAppWithoutXClientByXAppVersion(t *testing.T) {
	s, _, c := reportServer(t, nil)
	res := s.Do(t, "POST", "/api/sport/attempts/report", reportBody, apitest.Bearer(viewerISU),
		apitest.Header("X-App-Version", "2.3.0 (20300); ios; testflight"))
	if res.Status != http.StatusOK {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	ios := client.AppPlatformIOS
	version := "2.3.0"
	if want := (reporter{nil, &ios, &version}); !reflect.DeepEqual(*c.reportedWith, want) {
		t.Fatalf("reporter %+v", *c.reportedWith)
	}
}

func TestReportHandlerAnswersAnUnknownOrForeignAttemptWith404(t *testing.T) {
	s, _, _ := reportServer(t, apierr.NotFoundf("Attempt not found"))
	res := s.Do(t, "POST", "/api/sport/attempts/report", reportBody, apitest.Bearer(viewerISU))
	if res.Status != http.StatusNotFound || res.ErrorCode(t) != "not_found" {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
}

func TestReportHandlerPassesThePrioritiesAndRefusesUnknownOnes(t *testing.T) {
	s, _, c := reportServer(t, nil)
	withPriorities := strings.Replace(reportBody, "}", `,"priority":"NORMAL","originalPriority":"HIGH"}`, 1)
	res := s.Do(t, "POST", "/api/sport/attempts/report", withPriorities, apitest.Bearer(viewerISU))
	if res.Status != http.StatusOK || len(c.requests) != 1 {
		t.Fatalf("%d %s", res.Status, res.Body)
	}
	if p, o := c.requests[0].Priority, c.requests[0].OriginalPriority; p == nil || *p != wire.SportAttemptPriorityNormal ||
		o == nil || *o != wire.SportAttemptPriorityHigh {
		t.Fatalf("priorities %v %v", p, o)
	}
	for _, bad := range []string{`"priority":"URGENT"`, `"originalPriority":"high"`} {
		res := s.Do(t, "POST", "/api/sport/attempts/report", strings.Replace(reportBody, "}", ","+bad+"}", 1), apitest.Bearer(viewerISU))
		if res.Status != http.StatusBadRequest || res.ErrorCode(t) != "invalid_request" {
			t.Fatalf("%s: %d %s", bad, res.Status, res.Body)
		}
	}
	if len(c.requests) != 1 {
		t.Fatalf("service reached %d times", len(c.requests))
	}
}
