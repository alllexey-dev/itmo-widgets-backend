package connections

import (
	"context"
	"net/http"
	"net/netip"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// backend is what the handlers call: the module's services, or a fake in the contract tests.
type backend interface {
	create(ctx context.Context, req wire.CreateChallengeRequest, clientIP string) (wire.CreatedChallenge, error)
	claim(ctx context.Context, challengeID uuid.UUID, claimSecret string, assertion *string) (claim, error)
	jwks() wire.Jwks
	open(ctx context.Context, userID uuid.UUID, code string, protocol *int) (wire.PairingPreview, error)
	approve(ctx context.Context, userID, challengeID uuid.UUID, req wire.ApprovePairingRequest) (uuid.UUID, error)
	renew(ctx context.Context, connectionID uuid.UUID, req wire.RenewChallengeRequest, clientIP string) (wire.CreatedChallenge, error)
	devices(ctx context.Context, userID uuid.UUID, currentInstall *uuid.UUID) (wire.UserDevices, error)
	get(ctx context.Context, connectionID uuid.UUID) (wire.ConnectionInfo, error)
	updateScopes(ctx context.Context, userID, id uuid.UUID, scopes []wire.ConnectionScope, mayWiden bool) (wire.ConnectionInfo, error)
	revoke(ctx context.Context, userID, id uuid.UUID) error
	itmoEnded(ctx context.Context, userID, id uuid.UUID) error
	itmoClosed(ctx context.Context, userID, id uuid.UUID) error
	reportStatus(ctx context.Context, id uuid.UUID, itmo wire.ItmoStatus, version *string) error
	signOutInstall(ctx context.Context, userID, instanceID uuid.UUID, currentInstall *uuid.UUID) error
	signal(ctx context.Context, agent *auth.Connection, kinds []wire.CheckKind) error
	watchSheets(ctx context.Context, agent *auth.Connection) ([]wire.WatchedSheet, error)
	poll(ctx context.Context, agent *auth.Connection, after int64, waitSeconds int, itmo string) (eventsSlice, error)
	isuOf(ctx context.Context, userID uuid.UUID) (int, error)
	ensureSSO(ctx context.Context, connectionID uuid.UUID, presented string) (string, error)
	connected(ctx context.Context, userID, connectionID uuid.UUID, client wire.ClientType, name string)
}

type handlers struct {
	b       backend
	clock   clock.Clock
	trusted []netip.Prefix
}

func (h *handlers) routes(r *httpx.Router) {
	r.Handle("POST /api/pair/challenges", h.createChallenge)
	r.Handle("POST /api/pair/challenges/{challengeId}/claim", h.claim)
	r.Handle("GET /api/pair/jwks", h.jwks)
	r.Handle("POST /api/users/me/pair/{code}/open", h.open)
	r.Handle("POST /api/users/me/pair/{challengeId}/approve", h.approve)

	r.Handle("GET /api/users/me/devices", h.devices)
	r.Handle("PUT /api/users/me/connections/{id}/scopes", h.updateScopes)
	r.Handle("POST /api/users/me/connections/{id}/revoke", h.revoke)
	r.Handle("POST /api/users/me/connections/{id}/itmo-ended", h.itmoEnded)
	r.Handle("POST /api/users/me/connections/{id}/itmo-closed", h.itmoClosed)
	r.Handle("POST /api/users/me/installs/{instanceId}/sign-out", h.signOutInstall)

	r.Handle("GET /api/client/me", h.me)
	r.Handle("DELETE /api/client/self", h.revokeSelf)
	r.Handle("POST /api/client/sso", h.sso)
	r.Handle("POST /api/client/pair/renew", h.renew)
	r.Handle("PUT /api/client/status", h.status)
	r.Handle("GET /api/client/events", h.events)
	r.Handle("POST /api/client/signals", h.signal)
	r.Handle("GET /api/client/sheets", h.watchSheets)
}

// phoneUser is the app's ITMO.ID bearer only: no connection, the web included, approves or reconciles for the phone.
func phoneUser(r *http.Request) (uuid.UUID, error) {
	p, err := auth.Require(r.Context())
	if err != nil {
		return uuid.Nil, err
	}
	if !p.IsBearer() {
		return uuid.Nil, apierr.PermissionDeniedf("Only the app does this")
	}
	return p.UserID, nil
}

// callerInstall is the calling app install from X-Client, for a bearer caller only.
func callerInstall(r *http.Request) *uuid.UUID {
	p := auth.From(r.Context())
	if !p.IsBearer() {
		return nil
	}
	h := client.ParseClientHeader(r.Header.Get(client.HeaderXClient))
	if h == nil {
		return nil
	}
	return h.Install
}

func (h *handlers) createChallenge(w http.ResponseWriter, r *http.Request) error {
	var body wire.CreateChallengeRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	out, err := h.b.create(withLanguage(r.Context(), r), body, httpx.ClientAddress(r, h.trusted))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// claim: the claim of a new connection pushes to the owner's devices; the web's sets the iw_client and iw_sso cookies
// instead of answering a token.
func (h *handlers) claim(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "challengeId")
	if err != nil {
		return err
	}
	var body wire.ClaimPairingRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	ctx := withLanguage(r.Context(), r)
	c, err := h.b.claim(ctx, id, body.ClaimSecret, body.ClientAssertion)
	if err != nil {
		return err
	}
	if c.waiting {
		status := wire.PairingClaimStatusPending
		if c.opened {
			status = wire.PairingClaimStatusOpened
		}
		return httpx.Accepted(w, wire.PairingClaimResponse{Status: status})
	}
	if c.kind == wire.PairKindConnect {
		h.b.connected(ctx, c.userID, c.connection.ID, c.connection.Client, c.connection.Name)
	}
	resp := wire.PairingClaimResponse{Status: wire.PairingClaimStatusClaimed, Token: c.token, Connection: &c.connection,
		Identity: c.identity}
	if c.sealedBundle != nil {
		bundle := b64(c.sealedBundle)
		resp.SealedBundle = &bundle
	}
	if c.token != nil && c.connection.Client == wire.ClientTypeWeb {
		w.Header().Add("Set-Cookie", auth.IssueCookie(*c.token, h.clock.Now()))
		if c.sso != nil {
			w.Header().Add("Set-Cookie", auth.IssueSSOCookie(*c.sso, h.clock.Now()))
		}
		resp.Token = nil
	}
	return httpx.OK(w, resp)
}

// jwks: the keys identity tokens are signed with, as a bare JWKS, cacheable for an hour.
func (h *handlers) jwks(w http.ResponseWriter, _ *http.Request) error {
	w.Header().Set("Cache-Control", "public, max-age=3600")
	return httpx.Raw(w, h.b.jwks())
}

// open: protocol is the highest pairing protocol the app knows; released apps send none (1).
func (h *handlers) open(w http.ResponseWriter, r *http.Request) error {
	protocol, err := httpx.QueryInt(r, "protocol")
	if err != nil {
		return err
	}
	user, err := phoneUser(r)
	if err != nil {
		return err
	}
	out, err := h.b.open(phoneContext(r), user, r.PathValue("code"), protocol)
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (h *handlers) approve(w http.ResponseWriter, r *http.Request) error {
	id, err := httpx.PathUUID(r, "challengeId")
	if err != nil {
		return err
	}
	var body wire.ApprovePairingRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	user, err := phoneUser(r)
	if err != nil {
		return err
	}
	connectionID, err := h.b.approve(phoneContext(r), user, id, body)
	if err != nil {
		return err
	}
	return httpx.OK(w, wire.ApprovedPairing{ConnectionID: connectionID})
}

func (h *handlers) devices(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	out, err := h.b.devices(phoneContext(r), p.UserID, callerInstall(r))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

// updateScopes: narrowing from anywhere, widening only from the app (which asks for the device unlock first).
func (h *handlers) updateScopes(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	var body wire.UpdateScopesRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	out, err := h.b.updateScopes(phoneContext(r), p.UserID, id, distinct(body.Scopes), p.IsBearer())
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (h *handlers) revoke(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	if err := h.b.revoke(r.Context(), p.UserID, id); err != nil {
		return err
	}
	return httpx.OK(w, httpx.Unit)
}

func (h *handlers) itmoEnded(w http.ResponseWriter, r *http.Request) error {
	return h.phoneAction(w, r, h.b.itmoEnded)
}

// itmoClosed: the phone ended a live client's ITMO.ID session; the connection stays without ITMO grants.
func (h *handlers) itmoClosed(w http.ResponseWriter, r *http.Request) error {
	return h.phoneAction(w, r, h.b.itmoClosed)
}

func (h *handlers) phoneAction(w http.ResponseWriter, r *http.Request, action func(context.Context, uuid.UUID, uuid.UUID) error) error {
	id, err := httpx.PathUUID(r, "id")
	if err != nil {
		return err
	}
	user, err := phoneUser(r)
	if err != nil {
		return err
	}
	if err := action(r.Context(), user, id); err != nil {
		return err
	}
	return httpx.OK(w, httpx.Unit)
}

// signOutInstall: another install of the caller; signing out the calling install is the app's own sign-out.
func (h *handlers) signOutInstall(w http.ResponseWriter, r *http.Request) error {
	p, err := auth.Require(r.Context())
	if err != nil {
		return err
	}
	id, err := httpx.PathUUID(r, "instanceId")
	if err != nil {
		return err
	}
	if err := h.b.signOutInstall(r.Context(), p.UserID, id, callerInstall(r)); err != nil {
		return err
	}
	return httpx.OK(w, httpx.Unit)
}

func (h *handlers) me(w http.ResponseWriter, r *http.Request) error {
	c, err := auth.RequireConnection(r.Context())
	if err != nil {
		return err
	}
	isu, err := h.b.isuOf(r.Context(), c.UserID)
	if err != nil {
		return err
	}
	info, err := h.b.get(withLanguage(r.Context(), r), c.ConnectionID)
	if err != nil {
		return err
	}
	return httpx.OK(w, wire.ClientMe{ISU: isu, Connection: info})
}

// revokeSelf is the client's unpair or the web's sign-out: the same revocation as in the app; a second call is 401
// like any other.
func (h *handlers) revokeSelf(w http.ResponseWriter, r *http.Request) error {
	c, err := auth.RequireConnection(r.Context())
	if err != nil {
		return err
	}
	if err := h.b.revoke(r.Context(), c.UserID, c.ConnectionID); err != nil {
		return err
	}
	w.Header().Add("Set-Cookie", auth.ClearCookie())
	w.Header().Add("Set-Cookie", auth.ClearSSOCookie())
	return httpx.OK(w, httpx.Unit)
}

// sso gives a connected browser the iw_sso cookie: browsers connected before it existed, and ones that lost it. The
// one the browser already holds is kept and its age renewed.
func (h *handlers) sso(w http.ResponseWriter, r *http.Request) error {
	c, err := auth.RequireConnection(r.Context())
	if err != nil {
		return err
	}
	presented := ""
	if cookies := r.CookiesNamed(auth.SSOCookieName); len(cookies) > 0 {
		presented = cookies[0].Value
	}
	token, err := h.b.ensureSSO(r.Context(), c.ConnectionID, presented)
	if err != nil {
		return err
	}
	w.Header().Add("Set-Cookie", auth.IssueSSOCookie(token, h.clock.Now()))
	return httpx.OK(w, httpx.Unit)
}

func (h *handlers) renew(w http.ResponseWriter, r *http.Request) error {
	var body wire.RenewChallengeRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	c, err := auth.RequireConnection(r.Context())
	if err != nil {
		return err
	}
	out, err := h.b.renew(r.Context(), c.ConnectionID, body, httpx.ClientAddress(r, h.trusted))
	if err != nil {
		return err
	}
	return httpx.OK(w, out)
}

func (h *handlers) status(w http.ResponseWriter, r *http.Request) error {
	var body wire.ClientStatusRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	c, err := auth.RequireConnection(r.Context())
	if err != nil {
		return err
	}
	if err := h.b.reportStatus(r.Context(), c.ConnectionID, body.Itmo, body.Version); err != nil {
		return err
	}
	return httpx.OK(w, httpx.Unit)
}

func (h *handlers) watchSheets(w http.ResponseWriter, r *http.Request) error {
	agent, err := auth.RequireConnection(r.Context())
	if err != nil {
		return err
	}
	if r.URL.RawQuery != "" || r.ContentLength != 0 {
		return apierr.InvalidParameter()
	}
	plans, err := h.b.watchSheets(r.Context(), agent)
	if err != nil {
		return err
	}
	w.Header().Set("Cache-Control", "private, no-store")
	return httpx.OK(w, plans)
}

func (h *handlers) signal(w http.ResponseWriter, r *http.Request) error {
	agent, err := auth.RequireConnection(r.Context())
	if err != nil {
		return err
	}
	var body wire.ClientSignalsRequest
	if err := httpx.ReadJSON(r, &body); err != nil {
		return err
	}
	if err := h.b.signal(r.Context(), agent, body.Kinds); err != nil {
		return err
	}
	return httpx.OK(w, httpx.Unit)
}

// events is the agent's long-poll; itmo is its ITMO.ID session state (ok, closed, none).
func (h *handlers) events(w http.ResponseWriter, r *http.Request) error {
	after, err := httpx.QueryInt64(r, "after")
	if err != nil {
		return err
	}
	wait, err := httpx.QueryInt(r, "wait")
	if err != nil {
		return err
	}
	itmo := "none"
	if v := httpx.Query(r, "itmo"); v != nil && *v != "" {
		itmo = *v
	}
	c, err := auth.RequireConnection(r.Context())
	if err != nil {
		return err
	}
	var a int64
	if after != nil {
		a = *after
	}
	wt := 0
	if wait != nil {
		wt = *wait
	}
	slice, err := h.b.poll(r.Context(), c, a, wt, itmo)
	if err != nil {
		// Kotlin refuses a bad after or itmo before it starts its asynchronous answer: counted and timed.
		return err
	}
	// Every other answer is Kotlin's asynchronous one (a DeferredResult), which stats_daily counts but never times,
	// whether it waited or not.
	httpx.Untimed(r)
	return httpx.OK(w, slice.page())
}
