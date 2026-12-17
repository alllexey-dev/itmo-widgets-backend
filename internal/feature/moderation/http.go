package moderation

import (
	"context"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// backend is what the routes call; the module's service, or a fake in the golden tests.
type backend interface {
	casesByStatus(ctx context.Context, viewerID uuid.UUID, status wire.ModerationCaseStatus) ([]wire.ModerationCase, error)
	decide(ctx context.Context, moderatorID, caseID uuid.UUID, request wire.ModerationDecisionRequest) (wire.ModerationCase, error)
	restrictionsOf(ctx context.Context, moderatorID uuid.UUID, isu int) ([]wire.UserRestriction, error)
	revokeRestriction(ctx context.Context, moderatorID, restrictionID uuid.UUID) error
	settingsFor(ctx context.Context, moderatorID uuid.UUID) (wire.ModerationSettings, error)
	recentNotices(ctx context.Context, userID uuid.UUID) ([]wire.ModerationNotice, error)
}

// handlers are the routes of Kotlin ModerationController and ModerationNoticeController. The legacy
// `PUT /api/moderation/settings` is the admin's audited update, as in Kotlin.
type handlers struct {
	svc   backend
	admin ports.ModerationAdmin
}

func (h *handlers) routes(r *httpx.Router) {
	r.Handle("GET /api/moderation/cases", h.cases)
	r.Handle("POST /api/moderation/cases/{id}/decisions", h.decide)
	r.Handle("GET /api/moderation/restrictions", h.restrictions)
	r.Handle("POST /api/moderation/restrictions/{id}/revoke", h.revoke)
	r.Handle("GET /api/moderation/settings", h.settings)
	r.Handle("PUT /api/moderation/settings", h.updateSettings)
	r.Handle("GET /api/users/me/moderation-notices", h.notices)
}

func caller(r *http.Request) (uuid.UUID, error) {
	p, err := auth.Require(r.Context())
	if err != nil {
		return uuid.Nil, err
	}
	return p.UserID, nil
}

func (h *handlers) cases(w http.ResponseWriter, r *http.Request) error {
	status, err := httpx.QueryEnum[wire.ModerationCaseStatus](r, "status", wire.ModerationCaseStatus("").EnumValues())
	if err != nil {
		return err
	}
	if status == nil {
		open := wire.ModerationCaseStatusOpen
		status = &open
	}
	id, err := caller(r)
	if err != nil {
		return err
	}
	out, err := h.svc.casesByStatus(r.Context(), id, *status)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (h *handlers) decide(w http.ResponseWriter, r *http.Request) error {
	caseID, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var body wire.ModerationDecisionRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	id, err := caller(r)
	if err != nil {
		return err
	}
	out, err := h.svc.decide(r.Context(), id, caseID, body)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (h *handlers) restrictions(w http.ResponseWriter, r *http.Request) error {
	raw, err := httpx.RequiredQuery(r, "isu")
	if err != nil {
		return err
	}
	if raw == "" {
		return apierr.Unhandled(http.StatusBadRequest)
	}
	isu, err := strconv.ParseInt(raw, 10, 32)
	if err != nil {
		return apierr.InvalidParameter()
	}
	id, err := caller(r)
	if err != nil {
		return err
	}
	out, err := h.svc.restrictionsOf(r.Context(), id, int(isu))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (h *handlers) revoke(w http.ResponseWriter, r *http.Request) error {
	restrictionID, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	id, err := caller(r)
	if err != nil {
		return err
	}
	if err := h.svc.revokeRestriction(r.Context(), id, restrictionID); err != nil {
		return err
	}
	return httpx.OK(w, httpx.Unit)
}

func (h *handlers) settings(w http.ResponseWriter, r *http.Request) error {
	id, err := caller(r)
	if err != nil {
		return err
	}
	out, err := h.svc.settingsFor(r.Context(), id)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (h *handlers) updateSettings(w http.ResponseWriter, r *http.Request) error {
	var body wire.ModerationSettings
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	id, err := caller(r)
	if err != nil {
		return err
	}
	out, err := h.admin.UpdateSettings(r.Context(), id, body)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (h *handlers) notices(w http.ResponseWriter, r *http.Request) error {
	id, err := caller(r)
	if err != nil {
		return err
	}
	out, err := h.svc.recentNotices(r.Context(), id)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}
