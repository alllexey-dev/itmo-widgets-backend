package sheets

import (
	"context"
	"net/http"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// The HTTP side (Kotlin SheetRuleController). Handlers depend on api, which the service implements, so the golden
// tests answer with the contract samples.
type api interface {
	rule(ctx context.Context, viewerID, linkID uuid.UUID) (wire.SheetRuleResponse, error)
	request(ctx context.Context, viewerID, linkID uuid.UUID) (wire.SheetRuleResponse, error)
}

func withLink(h func(ctx context.Context, viewerID, linkID uuid.UUID) (wire.SheetRuleResponse, error),
	respond func(w http.ResponseWriter, out wire.SheetRuleResponse) error) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		p, err := auth.Require(r.Context())
		if err != nil {
			return err
		}
		id, err := httpx.PathUUID(r, "id")
		if err != nil {
			return err
		}
		out, err := h(r.Context(), p.UserID, id)
		if err != nil {
			return err
		}
		return respond(w, out)
	}
}

func routes(r *httpx.Router, a api) {
	r.Handle("GET /api/links/{id}/sheet-rule", withLink(a.rule, func(w http.ResponseWriter, out wire.SheetRuleResponse) error {
		return httpx.OK(w, out)
	}))
	// 202 while the analysis waits or runs, 200 once it has an answer.
	r.Handle("POST /api/links/{id}/sheet-rule", withLink(a.request, func(w http.ResponseWriter, out wire.SheetRuleResponse) error {
		if out.Status == wire.SheetRuleStatePending || out.Status == wire.SheetRuleStateRunning {
			return httpx.Accepted(w, out)
		}
		return httpx.OK(w, out)
	}))
}
