package queue

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
)

var moduleRoutes = []struct{ method, path, body string }{
	{"POST", "/api/client/sport/attempts/rejected", `{}`},
	{"POST", "/api/sport/attempts/report", `{}`},
	{"POST", "/api/sport/auto-sign/entry/create", `{"prototypeLessonId":1}`},
	{"GET", "/api/sport/auto-sign/entry/my", ""},
	{"POST", "/api/sport/auto-sign/entry/1/cancel", ""},
	{"POST", "/api/sport/auto-sign/entry/1/mark-satisfied", ""},
	{"POST", "/api/sport/auto-sign/lesson/1/cancel", ""},
	{"POST", "/api/sport/auto-sign/lesson/1/mark-satisfied", ""},
	{"GET", "/api/sport/auto-sign/limits", ""},
	{"POST", "/api/sport/auto-sign/queue/current", ""},
	{"POST", "/api/sport/free-sign/entry/create", `{"lessonId":1}`},
	{"GET", "/api/sport/free-sign/entry/my", ""},
	{"POST", "/api/sport/free-sign/entry/1/cancel", ""},
	{"POST", "/api/sport/free-sign/entry/1/mark-satisfied", ""},
	{"POST", "/api/sport/free-sign/lesson/1/cancel", ""},
	{"POST", "/api/sport/free-sign/lesson/1/mark-satisfied", ""},
	{"GET", "/api/sport/free-sign/queue/current", ""},
	{"POST", "/api/sport/sections/create", `{"lessonId":1}`},
	{"GET", "/api/sport/sections/my", ""},
	{"GET", "/api/sport/sections/slots?lessonIds=1", ""},
	{"POST", "/api/sport/sections/1/occurrence", `{"start":"2026-11-04T07:00:00Z","skipped":true}`},
	{"POST", "/api/sport/sections/1/stop", ""},
}

func body(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// Every route needs a credential: without one it is 401 before the service is reached; an unenrolled bearer is 403.
func TestSecurityAnonymousAndUnenrolled(t *testing.T) {
	for _, r := range moduleRoutes {
		t.Run(r.method+" "+r.path, func(t *testing.T) {
			f := &fakeAPI{}
			s, _ := fakeServer(t, f)
			res := s.Do(t, r.method, r.path, body(r.body))
			if res.Status != http.StatusUnauthorized || res.ErrorCode(t) != "unauthorized" {
				t.Fatalf("anonymous: %d %s", res.Status, res.Body)
			}
			res = s.Do(t, r.method, r.path, body(r.body), apitest.Bearer(100999))
			if res.Status != http.StatusForbidden {
				t.Fatalf("unenrolled: %d %s", res.Status, res.Body)
			}
			if len(f.calls) != 0 {
				t.Fatalf("service reached: %q", f.calls)
			}
		})
	}
}

// A connection the route policy denies never reaches the service; one it allows acts as its owner.
func TestSecurityConnections(t *testing.T) {
	f := &fakeAPI{}
	s, viewer := fakeServer(t, f)
	s.Connections.Add(auth.TokenPrefix+"agent", &auth.Connection{UserID: viewer, ConnectionID: uuid.New(), Client: "agent", Name: "nas"})
	s.Connections.Add(auth.TokenPrefix+"web", &auth.Connection{UserID: viewer, ConnectionID: uuid.New(), Client: "web", Name: "browser"})
	for _, r := range moduleRoutes {
		res := s.Do(t, r.method, r.path, body(r.body), apitest.Authorization("Bearer "+auth.TokenPrefix+"agent"))
		if res.Status != http.StatusForbidden {
			t.Fatalf("%s %s denied connection: %d %s", r.method, r.path, res.Status, res.Body)
		}
	}
	if len(f.calls) != 0 {
		t.Fatalf("service reached: %q", f.calls)
	}
	res := s.Do(t, "GET", "/api/sport/free-sign/entry/my", nil, apitest.Authorization("Bearer "+auth.TokenPrefix+"web"))
	if res.Status != http.StatusOK || len(f.calls) != 1 || !strings.Contains(f.calls[0], viewer.String()) {
		t.Fatalf("allowed connection: %d %s %q", res.Status, res.Body, f.calls)
	}
}

// The agent-booked push follows a satisfaction by lesson only when an entry became satisfied and the caller is a
// connection, named as the owner sees it.
func TestAgentBookedOnlyForConnections(t *testing.T) {
	for _, kind := range []string{"auto-sign", "free-sign"} {
		for _, c := range []struct {
			name      string
			satisfied bool
			token     string
			want      bool
		}{
			{"connection satisfied", true, "web", true},
			{"connection unchanged", false, "web", false},
			{"bearer satisfied", true, "", false},
		} {
			t.Run(kind+" "+c.name, func(t *testing.T) {
				f := &fakeAPI{satisfied: c.satisfied}
				s, viewer := fakeServer(t, f)
				s.Connections.Add(auth.TokenPrefix+"web", &auth.Connection{UserID: viewer, ConnectionID: uuid.New(), Client: "web", Name: "browser"})
				with := apitest.Bearer(viewerISU)
				if c.token != "" {
					with = apitest.Authorization("Bearer " + auth.TokenPrefix + "web")
				}
				res := s.Do(t, "POST", "/api/sport/"+kind+"/lesson/9001/mark-satisfied", nil, with)
				if res.Status != http.StatusOK {
					t.Fatalf("%d %s", res.Status, res.Body)
				}
				notified := len(f.calls) == 2 && f.calls[1] == "notifyAgentBooked"+viewer.String()+" 9001 browser"
				if notified != c.want || (!c.want && len(f.calls) != 1) {
					t.Fatalf("calls %q", f.calls)
				}
			})
		}
	}
}

// Malformed path variables, parameters and bodies are refused before the service.
func TestSecurityMalformedRequests(t *testing.T) {
	for _, c := range []struct {
		method, path string
		body         any
		status       int
		code         string
	}{
		{"POST", "/api/sport/auto-sign/entry/abc/cancel", nil, 400, "invalid_request"},
		{"POST", "/api/sport/free-sign/lesson/99999999999999999999/cancel", nil, 400, "invalid_request"},
		{"POST", "/api/sport/sections/x/stop", nil, 400, "invalid_request"},
		{"GET", "/api/sport/sections/slots", nil, 400, "invalid_request"},
		{"GET", "/api/sport/sections/slots?lessonIds=1,x", nil, 400, "invalid_request"},
		{"POST", "/api/sport/free-sign/entry/create", "{", 400, "invalid_request"},
		{"POST", "/api/sport/auto-sign/entry/create", "", 400, "invalid_request"},
		{"POST", "/api/sport/sections/1/occurrence", `{"skipped":true}`, 400, "invalid_request"},
		{"POST", "/api/sport/attempts/report", `{"attempt":"sport-free:1:1","lessonId":1}`, 400, "invalid_request"},
		{"POST", "/api/sport/attempts/report", `{"attempt":"sport-free:1:1","lessonId":1,"outcome":"WON",` +
			`"receivedAt":"2026-10-07T06:00:01Z","finishedAt":"2026-10-07T06:00:01Z"}`, 400, "invalid_request"},
	} {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			f := &fakeAPI{}
			s, _ := fakeServer(t, f)
			res := s.Do(t, c.method, c.path, c.body, apitest.Bearer(viewerISU))
			if res.Status != c.status || res.ErrorCode(t) != c.code {
				t.Fatalf("%d %s", res.Status, res.Body)
			}
			if len(f.calls) != 0 {
				t.Fatalf("service reached: %q", f.calls)
			}
		})
	}
}

func TestLessonIDsParam(t *testing.T) {
	for _, c := range []struct {
		query string
		want  string
	}{
		{"lessonIds=1,2", "[1 2]"},
		{"lessonIds=1&lessonIds=3", "[1 3]"},
		{"lessonIds=", "[]"},
		{"lessonIds=%201%20,,2", "[1 2]"},
	} {
		f := &fakeAPI{}
		s, viewer := fakeServer(t, f)
		res := s.Do(t, "GET", "/api/sport/sections/slots?"+c.query, nil, apitest.Bearer(viewerISU))
		if res.Status != http.StatusOK || f.calls[0] != "sectionSlots"+viewer.String()+" "+c.want {
			t.Fatalf("%s: %d %q", c.query, res.Status, f.calls)
		}
	}
}
