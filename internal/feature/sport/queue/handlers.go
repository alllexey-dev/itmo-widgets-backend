package queue

import (
	"context"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The HTTP side (Kotlin SportAutoSignController, SportFreeSignController, SportSectionController,
// SportAttemptController). Handlers depend on api, which the service implements, so the golden tests answer with the
// contract samples the way the Kotlin contract test mocked the services.

type api interface {
	autoLimits(ctx context.Context, userID uuid.UUID) (wire.SportAutoSignLimits, error)
	autoEntries(ctx context.Context, userID uuid.UUID) ([]wire.SportAutoSignEntry, error)
	createAuto(ctx context.Context, userID uuid.UUID, prototypeLessonID int64) (wire.SportAutoSignEntry, error)
	cancelAuto(ctx context.Context, userID uuid.UUID, entryID int64) error
	cancelAutoByLesson(ctx context.Context, userID uuid.UUID, lessonID int64) error
	satisfyAuto(ctx context.Context, userID uuid.UUID, entryID int64) error
	satisfyAutoByLesson(ctx context.Context, userID uuid.UUID, lessonID int64) (bool, error)
	currentAutoQueues(ctx context.Context) ([]wire.SportAutoSignQueue, error)

	freeEntries(ctx context.Context, userID uuid.UUID) ([]wire.SportFreeSignEntry, error)
	createFree(ctx context.Context, userID uuid.UUID, lessonID int64, force bool) (wire.SportFreeSignEntry, error)
	cancelFree(ctx context.Context, userID uuid.UUID, entryID int64) error
	cancelFreeByLesson(ctx context.Context, userID uuid.UUID, lessonID int64) error
	satisfyFree(ctx context.Context, userID uuid.UUID, entryID int64) error
	satisfyFreeByLesson(ctx context.Context, userID uuid.UUID, lessonID int64) (bool, error)
	currentFreeQueues(ctx context.Context) ([]wire.SportFreeSignQueue, error)

	notifyAgentBooked(ctx context.Context, userID uuid.UUID, lessonID int64, agentName string)

	sectionsMine(ctx context.Context, userID uuid.UUID) ([]wire.MySportSection, error)
	sectionSlots(ctx context.Context, userID uuid.UUID, lessonIDs []int64) ([]wire.SportSectionSlot, error)
	subscribe(ctx context.Context, userID uuid.UUID, lessonID int64) (wire.MySportSection, error)
	setSkipped(ctx context.Context, userID uuid.UUID, subscriptionID int64, start time.Time, skipped bool) (wire.MySportSection, error)
	stopSection(ctx context.Context, userID uuid.UUID, subscriptionID int64) error

	rejectAgentAttempt(ctx context.Context, agent *auth.Connection, req wire.SportRejectedAttemptRequest) error
	report(ctx context.Context, userID uuid.UUID, req wire.SportAttemptReportRequest, rep reporter) (bool, error)
}

// userHandler is a handler of an authenticated caller.
type userHandler func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error

func withUser(h userHandler) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := auth.Require(r.Context())
		if err != nil {
			return err
		}
		return h(w, r, p)
	}
}

// pathHandler is a handler of an authenticated caller with one Long path variable.
func withPath(name string, h func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id int64) error) httpx.HandlerFunc {
	return withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		id, err := httpx.PathInt64(r, name)
		if err != nil {
			return err
		}
		return h(w, r, p, id)
	})
}

func routes(r *httpx.Router, a api) {
	// Auto-sign.
	r.Handle("GET /api/sport/auto-sign/limits", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		limits, err := a.autoLimits(r.Context(), p.UserID)
		if err != nil {
			return err
		}
		return httpx.OK(w, limits)
	}))
	r.Handle("GET /api/sport/auto-sign/entry/my", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		list, err := a.autoEntries(r.Context(), p.UserID)
		if err != nil {
			return err
		}
		return httpx.OK(w, list)
	}))
	r.Handle("POST /api/sport/auto-sign/entry/create", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		var req wire.SportAutoSignRequest
		if err := httpx.ReadJSON(r, &req); err != nil {
			return err
		}
		entry, err := a.createAuto(r.Context(), p.UserID, req.PrototypeLessonID)
		if err != nil {
			return err
		}
		return httpx.OK(w, entry)
	}))
	r.Handle("POST /api/sport/auto-sign/entry/{id}/cancel", withPath("id", func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id int64) error {
		if err := a.cancelAuto(r.Context(), p.UserID, id); err != nil {
			return err
		}
		return httpx.OK(w, "Entry successfully cancelled")
	}))
	r.Handle("POST /api/sport/auto-sign/lesson/{lessonId}/cancel", withPath("lessonId", func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id int64) error {
		if err := a.cancelAutoByLesson(r.Context(), p.UserID, id); err != nil {
			return err
		}
		return httpx.OK(w, "Entry successfully cancelled")
	}))
	// Kotlin mapped it as POST, and released apps call it so.
	r.Handle("POST /api/sport/auto-sign/queue/current", func(w http.ResponseWriter, r *http.Request) error {
		queues, err := a.currentAutoQueues(r.Context())
		if err != nil {
			return err
		}
		return httpx.OK(w, queues)
	})
	r.Handle("POST /api/sport/auto-sign/entry/{id}/mark-satisfied", withPath("id", func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id int64) error {
		if err := a.satisfyAuto(r.Context(), p.UserID, id); err != nil {
			return err
		}
		return httpx.OK(w, "Entry marked satisfied")
	}))
	r.Handle("POST /api/sport/auto-sign/lesson/{lessonId}/mark-satisfied", withPath("lessonId", func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id int64) error {
		satisfied, err := a.satisfyAutoByLesson(r.Context(), p.UserID, id)
		if err != nil {
			return err
		}
		agentBooked(r.Context(), a, p, id, satisfied)
		return httpx.OK(w, "Entry marked satisfied")
	}))

	// Free-sign.
	r.Handle("GET /api/sport/free-sign/entry/my", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		list, err := a.freeEntries(r.Context(), p.UserID)
		if err != nil {
			return err
		}
		return httpx.OK(w, list)
	}))
	r.Handle("POST /api/sport/free-sign/entry/create", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		var req wire.SportFreeSignRequest
		if err := httpx.ReadJSON(r, &req); err != nil {
			return err
		}
		entry, err := a.createFree(r.Context(), p.UserID, req.LessonID, req.ForceSign)
		if err != nil {
			return err
		}
		return httpx.OK(w, entry)
	}))
	r.Handle("POST /api/sport/free-sign/entry/{id}/cancel", withPath("id", func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id int64) error {
		if err := a.cancelFree(r.Context(), p.UserID, id); err != nil {
			return err
		}
		return httpx.OK(w, "Entry successfully cancelled")
	}))
	r.Handle("POST /api/sport/free-sign/lesson/{lessonId}/cancel", withPath("lessonId", func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id int64) error {
		if err := a.cancelFreeByLesson(r.Context(), p.UserID, id); err != nil {
			return err
		}
		return httpx.OK(w, "Entry successfully cancelled")
	}))
	r.Handle("GET /api/sport/free-sign/queue/current", func(w http.ResponseWriter, r *http.Request) error {
		queues, err := a.currentFreeQueues(r.Context())
		if err != nil {
			return err
		}
		return httpx.OK(w, queues)
	})
	r.Handle("POST /api/sport/free-sign/entry/{id}/mark-satisfied", withPath("id", func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id int64) error {
		if err := a.satisfyFree(r.Context(), p.UserID, id); err != nil {
			return err
		}
		return httpx.OK(w, "Entry marked as satisfied")
	}))
	r.Handle("POST /api/sport/free-sign/lesson/{lessonId}/mark-satisfied", withPath("lessonId", func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id int64) error {
		satisfied, err := a.satisfyFreeByLesson(r.Context(), p.UserID, id)
		if err != nil {
			return err
		}
		agentBooked(r.Context(), a, p, id, satisfied)
		return httpx.OK(w, "Entry marked satisfied")
	}))

	// Sections.
	r.Handle("GET /api/sport/sections/my", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		list, err := a.sectionsMine(r.Context(), p.UserID)
		if err != nil {
			return err
		}
		return httpx.OK(w, list)
	}))
	r.Handle("GET /api/sport/sections/slots", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		ids, err := lessonIDsParam(r)
		if err != nil {
			return err
		}
		slots, err := a.sectionSlots(r.Context(), p.UserID, ids)
		if err != nil {
			return err
		}
		return httpx.OK(w, slots)
	}))
	r.Handle("POST /api/sport/sections/create", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		var req wire.SportSectionRequest
		if err := httpx.ReadJSON(r, &req); err != nil {
			return err
		}
		section, err := a.subscribe(r.Context(), p.UserID, req.LessonID)
		if err != nil {
			return err
		}
		return httpx.OK(w, section)
	}))
	r.Handle("POST /api/sport/sections/{id}/occurrence", withPath("id", func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id int64) error {
		var req wire.SportSectionOccurrenceRequest
		if err := httpx.ReadJSON(r, &req); err != nil {
			return err
		}
		section, err := a.setSkipped(r.Context(), p.UserID, id, req.Start.Time, req.Skipped)
		if err != nil {
			return err
		}
		return httpx.OK(w, section)
	}))
	r.Handle("POST /api/sport/sections/{id}/stop", withPath("id", func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id int64) error {
		if err := a.stopSection(r.Context(), p.UserID, id); err != nil {
			return err
		}
		return httpx.OK(w, "Section stopped")
	}))

	// A refusal is explicit and bound to an attempt. A plain cancel never implies one.
	r.Handle("POST /api/client/sport/attempts/rejected", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		agent := p.Connection
		if agent == nil || agent.Client != string(wire.ClientTypeAgent) || agent.UserID != p.UserID ||
			!slices.Contains(agent.Scopes, string(wire.ConnectionScopeSport)) {
			return apierr.Denied()
		}
		var req wire.SportRejectedAttemptRequest
		if err := httpx.ReadJSON(r, &req); err != nil {
			return err
		}
		if err := a.rejectAgentAttempt(r.Context(), agent, req); err != nil {
			return err
		}
		return httpx.OK(w, httpx.Unit)
	}))

	// Attempt reports: stored once per attempt and install, a repeat answers the same; unknown and foreign attempts
	// are 404. Connections are refused by the route policy, and again here.
	r.Handle("POST /api/sport/attempts/report", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		if !p.IsBearer() {
			return apierr.Denied()
		}
		var req wire.SportAttemptReportRequest
		if err := httpx.ReadJSON(r, &req); err != nil {
			return err
		}
		rep := reporterOf(r.Header.Get(client.HeaderXClient), r.Header.Get(client.HeaderXAppVersion))
		if _, err := a.report(r.Context(), p.UserID, req, rep); err != nil {
			return err
		}
		return httpx.OK(w, "Report recorded")
	}))
}

// agentBooked tells the owner's phones about a booking a connection reported; the satisfaction has committed when
// the service returns.
func agentBooked(ctx context.Context, a api, p *auth.Principal, lessonID int64, satisfied bool) {
	if satisfied && p.Connection != nil {
		a.notifyAgentBooked(context.WithoutCancel(ctx), p.UserID, lessonID, p.Connection.Name)
	}
}

// lessonIDsParam binds `lessonIds` as Spring binds a required List<Long> parameter: one value is split on commas,
// several are taken one by one; a value that is not a number is 400 "Invalid request parameter", a missing parameter
// 400 "Request could not be handled". Empty parts are skipped.
func lessonIDsParam(r *http.Request) ([]int64, error) {
	values, ok := r.URL.Query()["lessonIds"]
	if !ok || len(values) == 0 {
		return nil, apierr.Unhandled(http.StatusBadRequest)
	}
	if len(values) == 1 {
		values = strings.Split(values[0], ",")
	}
	ids := []int64{}
	for _, v := range values {
		v = strings.TrimSpace(v)
		if v == "" {
			continue
		}
		id, err := strconv.ParseInt(v, 10, 64)
		if err != nil {
			return nil, apierr.InvalidParameter()
		}
		ids = append(ids, id)
	}
	return ids, nil
}
