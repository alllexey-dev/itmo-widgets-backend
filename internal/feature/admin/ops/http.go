package ops

import (
	"context"
	"math"
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// backend is what the routes call: the service, or a fake in the golden tests. The moderation routes call
// ports.ModerationAdmin directly.
type backend interface {
	searchUsers(ctx context.Context, adminID uuid.UUID, query *string, role *wire.UserRole, restricted *bool, page,
		size int) (wire.AdminPage[wire.AdminUserItem], error)
	userDetail(ctx context.Context, adminID uuid.UUID, isu int) (wire.AdminUserDetail, error)
	grantRole(ctx context.Context, adminID uuid.UUID, isu int, role string) ([]string, error)
	revokeRole(ctx context.Context, adminID uuid.UUID, isu int, role string) ([]string, error)
	setAgentAccess(ctx context.Context, adminID uuid.UUID, isu int, enabled bool) (wire.AdminAgentAccess, error)
	friendsGraph(ctx context.Context, adminID uuid.UUID) (wire.AdminFriendsGraph, error)

	sportStatus(ctx context.Context, adminID uuid.UUID) (wire.AdminSportStatus, error)
	sportSettings(ctx context.Context, adminID uuid.UUID) (wire.AdminSportSettings, error)
	updateSportSettings(ctx context.Context, adminID uuid.UUID, request wire.AdminSportSettingsRequest) (wire.AdminSportSettings, error)
	appVersion(ctx context.Context, adminID uuid.UUID, platform client.AppPlatform) (wire.AdminAppVersion, error)
	updateAppVersion(ctx context.Context, adminID uuid.UUID, platform client.AppPlatform,
		request wire.AdminAppVersionRequest) (wire.AdminAppVersion, error)
	clientVersions(ctx context.Context, adminID uuid.UUID) (wire.AdminClientVersions, error)
	clients(ctx context.Context, adminID uuid.UUID) (wire.AdminClients, error)
	sheetRules(ctx context.Context, adminID uuid.UUID) (wire.AdminSheetRules, error)
	credentials(ctx context.Context, adminID uuid.UUID) ([]wire.AdminServiceCredential, error)
	replaceCredential(ctx context.Context, adminID uuid.UUID, key wire.ServiceCredential, value string) ([]wire.AdminServiceCredential, error)

	connectionClients(ctx context.Context, adminID uuid.UUID) ([]wire.ConnectionClientAdmin, error)
	updateConnectionClient(ctx context.Context, adminID uuid.UUID, id string, request wire.ConnectionClientAdmin) (wire.ConnectionClientAdmin, error)

	services(ctx context.Context, adminID uuid.UUID) ([]wire.AdminService, error)
	saveService(ctx context.Context, adminID uuid.UUID, id string, request wire.AdminServiceRequest) (wire.AdminServiceSaved, error)
	replaceServiceSecret(ctx context.Context, adminID uuid.UUID, id string) (wire.AdminServiceSecret, error)
	serviceAccess(ctx context.Context, adminID uuid.UUID, id string) ([]wire.AdminServiceAccess, error)
	grantServiceAccess(ctx context.Context, adminID uuid.UUID, id string, isu int, role string) (wire.AdminServiceAccess, error)
	revokeServiceAccess(ctx context.Context, adminID uuid.UUID, id string, isu int) (wire.AdminServiceRevocation, error)

	reviewsSync(ctx context.Context, adminID uuid.UUID) (wire.AdminReviewsSync, error)
	startReviewsSync(ctx context.Context, adminID uuid.UUID) (wire.AdminReviewsSync, error)
	reviewVerification(ctx context.Context, adminID uuid.UUID) (wire.AdminReviewVerification, error)
	aiSummaries(ctx context.Context, adminID uuid.UUID) (wire.AdminAiSummaries, error)
	startAiSummaries(ctx context.Context, adminID uuid.UUID) (wire.AdminAiSummaries, error)
	summaryTeachers(ctx context.Context, adminID uuid.UUID, status *wire.AdminSummaryStatus, page,
		size int) (wire.AdminPage[wire.AdminTeacherSummary], error)
	setSummaryHidden(ctx context.Context, adminID uuid.UUID, isu int, hidden bool) (wire.AdminTeacherSummary, error)
	regenerateSummary(ctx context.Context, adminID uuid.UUID, isu int) (wire.AdminTeacherSummary, error)
}

func (h *Handlers) routes(r *httpx.Router) {
	r.Handle("GET /api/admin/users", h.searchUsers)
	r.Handle("GET /api/admin/users/{isu}", h.userDetail)
	r.Handle("PUT /api/admin/users/{isu}/roles/{role}", h.grantRole)
	r.Handle("DELETE /api/admin/users/{isu}/roles/{role}", h.revokeRole)
	r.Handle("PUT /api/admin/users/{isu}/agent-access", h.setAgentAccess)
	r.Handle("GET /api/admin/friends/graph", h.friendsGraph)

	r.Handle("GET /api/admin/system/sport", h.sportStatus)
	r.Handle("GET /api/admin/system/sport/settings", h.sportSettings)
	r.Handle("PUT /api/admin/system/sport/settings", h.updateSportSettings)
	r.Handle("GET /api/admin/system/app-version", h.appVersion)
	r.Handle("PUT /api/admin/system/app-version", h.updateAppVersion)
	r.Handle("GET /api/admin/system/client-versions", h.clientVersions)
	r.Handle("GET /api/admin/system/clients", h.clients)
	r.Handle("GET /api/admin/system/sheet-rules", h.sheetRules)
	r.Handle("GET /api/admin/system/credentials", h.credentials)
	r.Handle("PUT /api/admin/system/credentials/{key}", h.replaceCredential)

	r.Handle("GET /api/admin/connection-clients", h.connectionClients)
	r.Handle("PUT /api/admin/connection-clients/{id}", h.updateConnectionClient)

	r.Handle("GET /api/admin/services", h.services)
	r.Handle("PUT /api/admin/services/{id}", h.saveService)
	r.Handle("POST /api/admin/services/{id}/secret", h.replaceServiceSecret)
	r.Handle("GET /api/admin/services/{id}/access", h.serviceAccess)
	r.Handle("PUT /api/admin/services/{id}/access/{isu}", h.grantServiceAccess)
	r.Handle("DELETE /api/admin/services/{id}/access/{isu}", h.revokeServiceAccess)

	r.Handle("GET /api/admin/reviews/sync", h.reviewsSync)
	r.Handle("POST /api/admin/reviews/sync", h.startReviewsSync)
	r.Handle("GET /api/admin/reviews/verification", h.reviewVerification)
	r.Handle("GET /api/admin/reviews/summaries", h.aiSummaries)
	r.Handle("POST /api/admin/reviews/summaries/run", h.startAiSummaries)
	r.Handle("GET /api/admin/reviews/summaries/teachers", h.summaryTeachers)
	r.Handle("PUT /api/admin/reviews/summaries/{isu}/hidden", h.setSummaryHidden)
	r.Handle("POST /api/admin/reviews/summaries/{isu}/regenerate", h.regenerateSummary)

	r.Handle("GET /api/admin/moderation/cases", h.moderationCases)
	r.Handle("GET /api/admin/moderation/cases/{id}", h.moderationCase)
	r.Handle("POST /api/admin/moderation/cases/{id}/decisions", h.decide)
	r.Handle("POST /api/admin/moderation/cases/{id}/decisions/{decisionId}/revert", h.revert)
	r.Handle("GET /api/admin/moderation/restrictions", h.restrictions)
	r.Handle("POST /api/admin/moderation/restrictions/{id}/revoke", h.revokeRestriction)
	r.Handle("GET /api/admin/moderation/settings", h.moderationSettings)
	r.Handle("PUT /api/admin/moderation/settings", h.updateModerationSettings)
}

// caller is the id of the authenticated user; behind the security chain there always is one.
func caller(r *http.Request) (uuid.UUID, error) {
	p, err := auth.Require(r.Context())
	if err != nil {
		return uuid.Nil, err
	}
	return p.UserID, nil
}

// fitsKotlinInt reports that every value fits the 32-bit Int of the Kotlin request field; Jackson fails reading a
// body with a value past it (400 "Invalid request body"), while the Go wire field is a 64-bit int.
func fitsKotlinInt(values ...int) bool {
	for _, v := range values {
		if v < math.MinInt32 || v > math.MaxInt32 {
			return false
		}
	}
	return true
}

// queryInt is an Int query parameter with a default for an absent or empty one (Spring @RequestParam defaultValue).
func queryInt(r *http.Request, name string, def int) (int, error) {
	v, err := httpx.QueryInt(r, name)
	if err != nil || v == nil {
		return def, err
	}
	return *v, nil
}

// pageOf reads `page` (default 0) and `size` (default 20); the bounds are checked by the services after the role.
func pageOf(r *http.Request) (int, int, error) {
	pageNo, err := queryInt(r, "page", 0)
	if err != nil {
		return 0, 0, err
	}
	size, err := queryInt(r, "size", wire.AdminPageDefaultSize)
	return pageNo, size, err
}

// queryBool is a Boolean query parameter as Spring converts one: true, on, yes, 1 or false, off, no, 0 in any case,
// surrounding spaces ignored; nil for an absent or empty one; anything else is 400 "Invalid request parameter".
func queryBool(r *http.Request, name string) (*bool, error) {
	v := httpx.Query(r, name)
	if v == nil {
		return nil, nil
	}
	switch strings.ToLower(strings.TrimSpace(*v)) {
	case "":
		return nil, nil
	case "true", "on", "yes", "1":
		return ptr(true), nil
	case "false", "off", "no", "0":
		return ptr(false), nil
	}
	return nil, apierr.InvalidParameter()
}

// platformOf is the `platform` query parameter, ANDROID when absent.
func platformOf(r *http.Request) (client.AppPlatform, error) {
	p, err := httpx.QueryEnum[client.AppPlatform](r, "platform", client.AppPlatform("").EnumValues())
	if err != nil {
		return "", err
	}
	if p == nil {
		return client.AppPlatformAndroid, nil
	}
	return *p, nil
}

// answer runs one service call for the caller and writes its result.
func answer[T any](w http.ResponseWriter, r *http.Request, call func(ctx context.Context, id uuid.UUID) (T, error)) error {
	id, err := caller(r)
	if err != nil {
		return err
	}
	out, err := call(r.Context(), id)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// Users and friends.

func (h *Handlers) searchUsers(w http.ResponseWriter, r *http.Request) error {
	query := httpx.Query(r, "query")
	role, err := httpx.QueryEnum[wire.UserRole](r, "role", wire.UserRole("").EnumValues())
	if err != nil {
		return err
	}
	restricted, err := queryBool(r, "restricted")
	if err != nil {
		return err
	}
	pageNo, size, err := pageOf(r)
	if err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminPage[wire.AdminUserItem], error) {
		return h.svc.searchUsers(ctx, id, query, role, restricted, pageNo, size)
	})
}

func (h *Handlers) userDetail(w http.ResponseWriter, r *http.Request) error {
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminUserDetail, error) {
		return h.svc.userDetail(ctx, id, isu)
	})
}

func (h *Handlers) grantRole(w http.ResponseWriter, r *http.Request) error {
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	role := r.PathValue("role")
	return answer(w, r, func(ctx context.Context, id uuid.UUID) ([]string, error) {
		return h.svc.grantRole(ctx, id, isu, role)
	})
}

func (h *Handlers) revokeRole(w http.ResponseWriter, r *http.Request) error {
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	role := r.PathValue("role")
	return answer(w, r, func(ctx context.Context, id uuid.UUID) ([]string, error) {
		return h.svc.revokeRole(ctx, id, isu, role)
	})
}

func (h *Handlers) setAgentAccess(w http.ResponseWriter, r *http.Request) error {
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	var body wire.AdminAgentAccess
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminAgentAccess, error) {
		return h.svc.setAgentAccess(ctx, id, isu, body.Enabled)
	})
}

func (h *Handlers) friendsGraph(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.friendsGraph)
}

// System.

func (h *Handlers) sportStatus(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.sportStatus)
}

func (h *Handlers) sportSettings(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.sportSettings)
}

func (h *Handlers) updateSportSettings(w http.ResponseWriter, r *http.Request) error {
	var body wire.AdminSportSettingsRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminSportSettings, error) {
		return h.svc.updateSportSettings(ctx, id, body)
	})
}

func (h *Handlers) appVersion(w http.ResponseWriter, r *http.Request) error {
	platform, err := platformOf(r)
	if err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminAppVersion, error) {
		return h.svc.appVersion(ctx, id, platform)
	})
}

func (h *Handlers) updateAppVersion(w http.ResponseWriter, r *http.Request) error {
	platform, err := platformOf(r)
	if err != nil {
		return err
	}
	var body wire.AdminAppVersionRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminAppVersion, error) {
		return h.svc.updateAppVersion(ctx, id, platform, body)
	})
}

func (h *Handlers) clientVersions(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.clientVersions)
}

func (h *Handlers) clients(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.clients)
}

func (h *Handlers) sheetRules(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.sheetRules)
}

func (h *Handlers) credentials(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.credentials)
}

// replaceCredential: an unknown key is 400 invalid_request from the path conversion, before the body is read.
func (h *Handlers) replaceCredential(w http.ResponseWriter, r *http.Request) error {
	raw := r.PathValue("key")
	var key wire.ServiceCredential
	for _, name := range key.EnumValues() {
		if raw == name {
			key = wire.ServiceCredential(name)
		}
	}
	if key == "" {
		return apierr.InvalidParameter()
	}
	var body wire.ServiceCredentialRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) ([]wire.AdminServiceCredential, error) {
		return h.svc.replaceCredential(ctx, id, key, body.Value)
	})
}

// Connection clients.

func (h *Handlers) connectionClients(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.connectionClients)
}

func (h *Handlers) updateConnectionClient(w http.ResponseWriter, r *http.Request) error {
	clientID := r.PathValue("id")
	var body wire.ConnectionClientAdmin
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	if body.MaxPerUser != nil && !fitsKotlinInt(*body.MaxPerUser) {
		return apierr.InvalidBody()
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.ConnectionClientAdmin, error) {
		return h.svc.updateConnectionClient(ctx, id, clientID, body)
	})
}

// Services.

func (h *Handlers) services(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.services)
}

func (h *Handlers) saveService(w http.ResponseWriter, r *http.Request) error {
	serviceID := r.PathValue("id")
	var body wire.AdminServiceRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminServiceSaved, error) {
		return h.svc.saveService(ctx, id, serviceID, body)
	})
}

func (h *Handlers) replaceServiceSecret(w http.ResponseWriter, r *http.Request) error {
	serviceID := r.PathValue("id")
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminServiceSecret, error) {
		return h.svc.replaceServiceSecret(ctx, id, serviceID)
	})
}

func (h *Handlers) serviceAccess(w http.ResponseWriter, r *http.Request) error {
	serviceID := r.PathValue("id")
	return answer(w, r, func(ctx context.Context, id uuid.UUID) ([]wire.AdminServiceAccess, error) {
		return h.svc.serviceAccess(ctx, id, serviceID)
	})
}

func (h *Handlers) grantServiceAccess(w http.ResponseWriter, r *http.Request) error {
	serviceID := r.PathValue("id")
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	var body wire.AdminServiceAccessRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminServiceAccess, error) {
		return h.svc.grantServiceAccess(ctx, id, serviceID, isu, body.Role)
	})
}

func (h *Handlers) revokeServiceAccess(w http.ResponseWriter, r *http.Request) error {
	serviceID := r.PathValue("id")
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminServiceRevocation, error) {
		return h.svc.revokeServiceAccess(ctx, id, serviceID, isu)
	})
}

// Reviews.

func (h *Handlers) reviewsSync(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.reviewsSync)
}

func (h *Handlers) startReviewsSync(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.startReviewsSync)
}

func (h *Handlers) reviewVerification(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.reviewVerification)
}

func (h *Handlers) aiSummaries(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.aiSummaries)
}

func (h *Handlers) startAiSummaries(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.svc.startAiSummaries)
}

func (h *Handlers) summaryTeachers(w http.ResponseWriter, r *http.Request) error {
	status, err := httpx.QueryEnum[wire.AdminSummaryStatus](r, "status", wire.AdminSummaryStatus("").EnumValues())
	if err != nil {
		return err
	}
	pageNo, size, err := pageOf(r)
	if err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminPage[wire.AdminTeacherSummary], error) {
		return h.svc.summaryTeachers(ctx, id, status, pageNo, size)
	})
}

func (h *Handlers) setSummaryHidden(w http.ResponseWriter, r *http.Request) error {
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	var body wire.AdminSummaryHiddenRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminTeacherSummary, error) {
		return h.svc.setSummaryHidden(ctx, id, isu, bool(body.Hidden))
	})
}

func (h *Handlers) regenerateSummary(w http.ResponseWriter, r *http.Request) error {
	isu, err := httpx.PathInt(r, "isu")
	if err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminTeacherSummary, error) {
		return h.svc.regenerateSummary(ctx, id, isu)
	})
}

// Moderation: the web queue of moderators and admins; the settings are admin only. ModerationAdmin authorizes.

func (h *Handlers) moderationCases(w http.ResponseWriter, r *http.Request) error {
	status, err := httpx.QueryEnum[wire.ModerationCaseStatus](r, "status", wire.ModerationCaseStatus("").EnumValues())
	if err != nil {
		return err
	}
	if status == nil {
		status = ptr(wire.ModerationCaseStatusOpen)
	}
	reason, err := httpx.QueryEnum[wire.ModerationCaseReason](r, "reason", wire.ModerationCaseReason("").EnumValues())
	if err != nil {
		return err
	}
	pageNo, size, err := pageOf(r)
	if err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminPage[wire.AdminCaseItem], error) {
		return h.moderation.Cases(ctx, id, *status, reason, pageNo, size)
	})
}

func (h *Handlers) moderationCase(w http.ResponseWriter, r *http.Request) error {
	caseID, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.ModerationCase, error) {
		return h.moderation.Case(ctx, id, caseID)
	})
}

func (h *Handlers) decide(w http.ResponseWriter, r *http.Request) error {
	caseID, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var body wire.ModerationDecisionRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	if body.Restriction != nil && body.Restriction.Days != nil && !fitsKotlinInt(*body.Restriction.Days) {
		return apierr.InvalidBody()
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.ModerationCase, error) {
		return h.moderation.Decide(ctx, id, caseID, body)
	})
}

// revert: the deciding moderator or an admin, within the revert window; no body.
func (h *Handlers) revert(w http.ResponseWriter, r *http.Request) error {
	caseID, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	decisionID, err := httpx.PathUUID(r, "decisionId")
	if err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.ModerationCase, error) {
		return h.moderation.Revert(ctx, id, caseID, decisionID)
	})
}

func (h *Handlers) restrictions(w http.ResponseWriter, r *http.Request) error {
	isu, err := httpx.QueryInt(r, "isu")
	if err != nil {
		return err
	}
	query := httpx.Query(r, "q")
	active, err := queryBool(r, "active")
	if err != nil {
		return err
	}
	if active == nil {
		active = ptr(true)
	}
	pageNo, size, err := pageOf(r)
	if err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.AdminPage[wire.AdminRestriction], error) {
		return h.moderation.Restrictions(ctx, id, isu, query, *active, pageNo, size)
	})
}

func (h *Handlers) revokeRestriction(w http.ResponseWriter, r *http.Request) error {
	restrictionID, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (any, error) {
		return httpx.Unit, h.moderation.RevokeRestriction(ctx, id, restrictionID)
	})
}

func (h *Handlers) moderationSettings(w http.ResponseWriter, r *http.Request) error {
	return answer(w, r, h.moderation.Settings)
}

func (h *Handlers) updateModerationSettings(w http.ResponseWriter, r *http.Request) error {
	var body wire.ModerationSettings
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	for _, p := range body.Policies {
		if !fitsKotlinInt(p.ReportThreshold, p.VoteThreshold, p.DailySubmissionLimit, p.DailyReportLimit) {
			return apierr.InvalidBody()
		}
	}
	return answer(w, r, func(ctx context.Context, id uuid.UUID) (wire.ModerationSettings, error) {
		return h.moderation.UpdateSettings(ctx, id, body)
	})
}
