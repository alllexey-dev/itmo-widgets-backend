package queue

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/apitest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestAgentRejectionRouteAndContract(t *testing.T) {
	const path = "/api/client/sport/attempts/rejected"
	f := &fakeAPI{}
	server, owner := fakeServer(t, f)
	// Exercise the handler's own restrictions independently of the connection policy.
	server.Connections.Policy = func(*auth.Connection, string, string) auth.Decision { return auth.Allowed }
	body := contract.Read(t, "requests/SportRejectedAttemptRequest.json")
	for _, c := range []struct {
		client, scope string
		status        int
	}{
		{"web", "user", 403}, {"mcp", "sport", 403}, {"agent", "sport:queue", 403}, {"agent", "sport", 200},
	} {
		token := auth.TokenPrefix + c.client
		server.Connections.Add(token, &auth.Connection{ConnectionID: uuid.New(), UserID: owner, Client: c.client, Scopes: []string{c.scope}})
		with := apitest.Authorization("Bearer " + token)
		if c.client == "web" {
			with = apitest.Browser(token)
		}
		res := server.Do(t, "POST", path, body, with)
		if res.Status != c.status {
			t.Fatalf("%s/%s: %d", c.client, c.scope, res.Status)
		}
		if c.status == 200 {
			if err := contract.Equal(contract.Read(t, "http/client/reportAgentSportRejection.json"), res.Body); err != nil {
				t.Fatal(err)
			}
		}
	}
	if res := server.Do(t, "POST", path, body, apitest.Bearer(viewerISU)); res.Status != 403 {
		t.Fatal("phone accepted")
	}
	if !slices.Equal(f.calls, []string{"rejectAgentAttempt" + owner.String() + " sport-free:11:1 9001"}) {
		t.Fatalf("calls %v", f.calls)
	}
}

type rejectionGate struct {
	agent    auth.Connection
	attempt  string
	typ      string
	reserved time.Time
}

func (g rejectionGate) CanReportSport(ctx context.Context, owner, connection uuid.UUID, approved, reserved time.Time, key, typ string) (bool, error) {
	return owner == g.agent.UserID && connection == g.agent.ConnectionID && approved.Equal(g.agent.ApprovedAt) &&
		reserved.Equal(g.reserved) && key == g.attempt && typ == g.typ, db.MustTx(ctx)
}

func (h *harness) rejection(in *intent) (*auth.Connection, wire.SportRejectedAttemptRequest) {
	agent := auth.Connection{UserID: in.UserID, ConnectionID: uuid.New(), ApprovedAt: h.now().Add(-time.Hour), Client: "agent", Scopes: []string{"sport"}, Name: "never echo"}
	h.s.agentReports = rejectionGate{agent, in.key().wire(), in.Payload.FcmType(), h.now()}
	return &agent, wire.SportRejectedAttemptRequest{Attempt: in.key().wire(), LessonID: in.LessonID}
}

func TestAgentRejectionCommitsOnceOnLastAttemptAndMatchesPush(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		fixture, data := readFCMFixture(t, "fcm/SPORT_AGENT_REJECTED_PAYLOAD.json")
		dto := fixture.Data.Payload.SportLessons[0]
		lesson := h.fixtureLesson(dto, dto.ID, 0)
		owner := h.owner()
		h.agents.set(owner, true)
		var entry candidate
		if kind == kindAuto {
			prototype := h.fixtureLesson(dto, dto.ID-1, -predictionPeriod)
			entry = h.auto(owner, prototype, entryOpt{maxAttempts: 1})
		} else {
			entry = h.free(owner, lesson, entryOpt{maxAttempts: 1})
		}
		f := deliveryFixture{owner: owner, kind: kind, lessonID: lesson, c: entry}
		in := h.reserveFixture(f, true)
		agent, req := h.rejection(in)
		h.assertFixture(f, "GAVE_UP_NOTIFYING", 1)
		rollback := errors.New("rollback")
		err := h.db.InTx(h.ctx(), func(ctx context.Context) error {
			if err := h.s.rejectAgentAttempt(ctx, agent, req); err != nil {
				return err
			}
			h.assertNoPush()
			return rollback
		})
		if !errors.Is(err, rollback) || h.cancelled(kindTable(kind), f.c) {
			t.Fatalf("rollback: %v", err)
		}
		h.assertNoPush()

		// Concurrent retries and a transport failure cannot send a second alert.
		h.push.err = errors.New("synthetic transport failure")
		results := make(chan error, 2)
		for range 2 {
			go func() { results <- h.s.rejectAgentAttempt(h.ctx(), agent, req) }()
		}
		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
		h.assertCancelled(f)
		sent := h.push.all()
		if len(sent) != 1 {
			t.Fatalf("push count %d", len(sent))
		}
		p := sent[0]
		if p.UserID != owner || p.Type != "SPORT_AGENT_REJECTED_PAYLOAD" || !p.ExpiresAt.Equal(dto.End.Time) || p.Extra != nil {
			t.Fatal("wrong push destination or envelope")
		}
		alert := wire.PushAlert{TitleLocKey: "notification_sport_failure", LocKey: "notification_sport_lesson", LocArgs: []string{dto.SectionName, "07.10 10:00"},
			CollapseID: fmt.Sprintf("sport-rejected-%d", dto.ID), ThreadID: "sport", InterruptionLevel: "active"}
		if !reflect.DeepEqual(p.Alert, alert) {
			t.Fatalf("alert %+v", p.Alert)
		}
		assertFixtureData(t, data, p.Type, p.Payload)
	})
}

func TestAgentRejectionNeverCancelsSomeoneElsesAttempt(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		h.agents.set(f.owner, true)
		in := h.reserveFixture(f, true)
		agent, req := h.rejection(in)
		other := *agent
		other.UserID = h.owner()
		stale := *agent
		stale.ConnectionID = uuid.New()
		for _, tc := range []struct {
			agent *auth.Connection
			req   wire.SportRejectedAttemptRequest
			code  apierr.Code
		}{
			{agent, wire.SportRejectedAttemptRequest{Attempt: "bad", LessonID: req.LessonID}, apierr.InvalidRequestData},
			{agent, wire.SportRejectedAttemptRequest{Attempt: req.Attempt, LessonID: req.LessonID + 1}, apierr.NotFound},
			{&other, req, apierr.NotFound},
			{&stale, req, apierr.AccessDenied},
		} {
			err := h.s.rejectAgentAttempt(h.ctx(), tc.agent, tc.req)
			var e *apierr.Error
			if !errors.As(err, &e) || e.Code != tc.code {
				t.Fatalf("want %s, got %v", tc.code, err)
			}
		}
		if h.cancelled(kindTable(kind), f.c) {
			t.Fatal("wrong caller cancelled entry")
		}
		p := h.deliveryFixture(kind, deliveryOpt{})
		agent, req = h.rejection(h.reserveFixture(p, true))
		if err := h.s.rejectAgentAttempt(h.ctx(), agent, req); err == nil || h.cancelled(kindTable(kind), p.c) {
			t.Fatal("agent settled push attempt")
		}
		h.assertNoPush()
	})
}

func TestAgentRejectionSkipsOldOrSettledReservations(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		for _, scenario := range []string{"satisfied", "expired", "booked", "cancelled", "later attempt", "no longer reserved", "past debounce"} {
			f := h.deliveryFixture(kind, deliveryOpt{})
			h.agents.set(f.owner, true)
			agent, req := h.rejection(h.reserveFixture(f, true))
			table := kindTable(kind)
			switch scenario {
			case "satisfied":
				h.exec("UPDATE "+table+" SET status='SATISFIED',satisfied_at=$1 WHERE id=$2", h.now(), f.c.EntryID)
			case "expired":
				h.exec("UPDATE "+table+" SET status='EXPIRED',expired_at=$1 WHERE id=$2", h.now(), f.c.EntryID)
			case "booked":
				h.book(f.owner, f.lessonID)
			case "cancelled":
				if err := h.cancelFixture(f); err != nil {
					t.Fatal(err)
				}
			case "later attempt":
				h.exec("UPDATE "+table+" SET notification_attempts=notification_attempts+1 WHERE id=$1", f.c.EntryID)
			case "no longer reserved":
				h.exec("UPDATE "+table+" SET status='GAVE_UP_NOTIFYING' WHERE id=$1", f.c.EntryID)
			case "past debounce":
				h.clock.Advance(debounce)
			}
			if err := h.s.rejectAgentAttempt(h.ctx(), agent, req); err != nil {
				t.Fatalf("%s: %v", scenario, err)
			}
			if h.cancelled(table, f.c) != (scenario == "cancelled") {
				t.Fatalf("changed %s", scenario)
			}
			h.assertNoPush()
		}
	})
}

func TestAgentRejectionHonoursFreeDeadlineAndReplacement(t *testing.T) {
	h := newHarness(t)
	f := h.deliveryFixture(kindFree, deliveryOpt{start: h.now().Add(time.Hour + time.Minute)})
	h.agents.set(f.owner, true)
	agent, req := h.rejection(h.reserveFixture(f, true))
	h.clock.Set(f.deadline)
	if err := h.s.rejectAgentAttempt(h.ctx(), agent, req); err != nil || h.cancelled(freeTable, f.c) {
		t.Fatalf("rejected past deadline: %v", err)
	}

	f = h.deliveryFixture(kindFree, deliveryOpt{})
	h.agents.set(f.owner, true)
	agent, req = h.rejection(h.reserveFixture(f, true))
	if err := h.cancelFixture(f); err != nil {
		t.Fatal(err)
	}
	next := h.free(f.owner, f.lessonID, entryOpt{})
	if err := h.s.rejectAgentAttempt(h.ctx(), agent, req); err != nil || h.cancelled(freeTable, next) {
		t.Fatalf("changed replacement: %v", err)
	}
	h.assertNoPush()
}

func TestPlainAgentCancelNeverNotifies(t *testing.T) {
	eachQueueKind(t, func(t *testing.T, h *harness, kind queueKind) {
		f := h.deliveryFixture(kind, deliveryOpt{})
		h.agents.set(f.owner, true)
		h.reserveFixture(f, true)
		cancel := h.s.cancelAutoByLesson
		if kind == kindFree {
			cancel = h.s.cancelFreeByLesson
		}
		if err := cancel(h.ctx(), f.owner, f.lessonID); err != nil {
			t.Fatal(err)
		}
		h.assertCancelled(f)
		h.assertNoPush()
	})
}
