package links

import (
	"context"
	"net/http"
	"slices"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The HTTP side (Kotlin SubjectLinkController). Handlers depend on api, which the service implements, so the golden
// tests answer with the contract samples the way the Kotlin contract test mocked the service.

type api interface {
	match(ctx context.Context, viewerID uuid.UUID, req wire.LinkMatchRequest) ([]wire.LinkMatchOption, error)
	links(ctx context.Context, viewerID uuid.UUID, subjectID int64, periodKey string) (wire.SubjectLinksResponse, error)
	save(ctx context.Context, viewerID, id uuid.UUID, req wire.SaveSubjectLinkRequest) (wire.SubjectLink, error)
	delete(ctx context.Context, viewerID, id uuid.UUID) error
	pin(ctx context.Context, viewerID uuid.UUID, subjectID int64, req wire.PinSubjectLinkRequest) (wire.SubjectLinksResponse, error)
	vote(ctx context.Context, viewerID, id uuid.UUID, value int) (wire.SubjectLink, error)
	report(ctx context.Context, viewerID, id uuid.UUID, req wire.ModerationReportRequest) (wire.SubjectLink, error)
}

// withUser runs h for an authenticated caller; the security filter answers anonymous calls before any binding.
func withUser(h func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := auth.Require(r.Context())
		if err != nil {
			return err
		}
		return h(w, r, p)
	}
}

// withID binds the `{id}` path variable, a UUID.
func withID(h func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id uuid.UUID) error) httpx.HandlerFunc {
	return withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		id, err := httpx.PathUUID(r, "id")
		if err != nil {
			return err
		}
		return h(w, r, p, id)
	})
}

func routes(r *httpx.Router, a api) {
	r.Handle("GET /api/subjects/{subjectId}/links", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		subjectID, err := httpx.PathInt64(r, "subjectId")
		if err != nil {
			return err
		}
		period, err := httpx.RequiredQuery(r, "period")
		if err != nil {
			return err
		}
		out, err := a.links(r.Context(), p.UserID, subjectID, period)
		if err != nil {
			return err
		}
		return httpx.OK(w, out)
	}))

	r.Handle("POST /api/links/match", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		var req wire.LinkMatchRequest
		if err := httpx.ReadJSON(r, &req); err != nil {
			return err
		}
		out, err := a.match(r.Context(), p.UserID, req)
		if err != nil {
			return err
		}
		return httpx.OK(w, out)
	}))

	r.Handle("PUT /api/links/{id}", withID(func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id uuid.UUID) error {
		var req wire.SaveSubjectLinkRequest
		if err := httpx.ReadJSON(r, &req); err != nil {
			return err
		}
		// Jackson refuses a null element of the non-null List<LinkAudience> while binding.
		if req.FlowOptions != nil && slices.Contains(*req.FlowOptions, nil) {
			return apierr.InvalidBody()
		}
		out, err := a.save(r.Context(), p.UserID, id, req)
		if err != nil {
			return err
		}
		return httpx.OK(w, out)
	}))

	r.Handle("DELETE /api/links/{id}", withID(func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id uuid.UUID) error {
		if err := a.delete(r.Context(), p.UserID, id); err != nil {
			return err
		}
		return httpx.OK(w, httpx.Unit)
	}))

	r.Handle("PUT /api/subjects/{subjectId}/links/pin", withUser(func(w http.ResponseWriter, r *http.Request, p *auth.Principal) error {
		subjectID, err := httpx.PathInt64(r, "subjectId")
		if err != nil {
			return err
		}
		var req wire.PinSubjectLinkRequest
		if err := httpx.ReadJSON(r, &req); err != nil {
			return err
		}
		out, err := a.pin(r.Context(), p.UserID, subjectID, req)
		if err != nil {
			return err
		}
		return httpx.OK(w, out)
	}))

	r.Handle("PUT /api/links/{id}/vote", withID(func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id uuid.UUID) error {
		var req wire.ResourceVoteRequest
		if err := httpx.ReadJSON(r, &req); err != nil {
			return err
		}
		out, err := a.vote(r.Context(), p.UserID, id, req.Value)
		if err != nil {
			return err
		}
		return httpx.OK(w, out)
	}))

	r.Handle("POST /api/links/{id}/report", withID(func(w http.ResponseWriter, r *http.Request, p *auth.Principal, id uuid.UUID) error {
		var req wire.ModerationReportRequest
		if err := httpx.ReadJSON(r, &req); err != nil {
			return err
		}
		out, err := a.report(r.Context(), p.UserID, id, req)
		if err != nil {
			return err
		}
		return httpx.OK(w, out)
	}))
}
