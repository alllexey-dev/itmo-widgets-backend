package connections

import (
	"net/http"
	"strings"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/auth"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

const (
	agentDeliveryPath = "/api/client/itmo-delivery"
	ownerDeliveryPath = "/api/users/me/connections/{id}/itmo-delivery"
)

func (m *Module) deliveryRoutes(r *httpx.Router) {
	r.Handle("POST "+agentDeliveryPath+"/register", m.agentDeliveryHTTP(m.registerDeliveryHTTP))
	r.Handle("GET "+agentDeliveryPath, m.agentDeliveryHTTP(m.getDeliveryHTTP))
	r.Handle("POST "+agentDeliveryPath+"/decision", m.agentDeliveryHTTP(m.decideDeliveryHTTP))

	r.Handle("GET "+ownerDeliveryPath, ownerDeliveryHTTP(m.deliveryStatusHTTP))
	r.Handle("POST "+ownerDeliveryPath, ownerDeliveryHTTP(m.publishDeliveryHTTP))
	r.Handle("POST "+ownerDeliveryPath+"/cancel", ownerDeliveryHTTP(m.cancelDeliveryHTTP))
	// Do not overload itmo-closed: older servers ignore its body and could close a newer session.
	r.Handle("POST "+ownerDeliveryPath+"/closed", ownerDeliveryHTTP(m.closeDeliveryHTTP))
}

func deliveryDisabled() error {
	return apierr.PermissionDeniedf("Agent delivery is disabled")
}

func validDeliveryRequest(r *http.Request) bool {
	return r.URL.RawQuery == "" && !r.URL.ForceQuery && (r.Method == http.MethodPost || r.ContentLength == 0)
}

// Never derive the destination from client-supplied headers, a query parameter or the offer.
// The resolver's route policy alone is not enough: e.g. it can receive a token via a web cookie.
func (m *Module) agentDeliveryHTTP(fn func(*http.Request, *auth.Connection) (any, error)) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		actor, err := auth.RequireConnection(r.Context())
		if err != nil {
			return err
		}
		if actor.Client != string(wire.ClientTypeAgent) || len(r.Header.Values("Authorization")) != 1 ||
			!strings.HasPrefix(r.Header.Get("Authorization"), "Bearer "+auth.TokenPrefix) {
			return apierr.Denied()
		}
		if !m.deps.Config.AgentDeliveryEnabled {
			return deliveryDisabled()
		}
		if !validDeliveryRequest(r) {
			return apierr.InvalidParameter()
		}
		data, err := fn(r, actor)
		return answerDelivery(w, data, err)
	}
}

// The rollout switch gates new offers. Reading the receipt, cancelling and confirming logout
// must remain possible for an owner even if the switch is turned off or the agent is revoked.
func ownerDeliveryHTTP(fn func(*http.Request, uuid.UUID, uuid.UUID) (any, error)) httpx.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		owner, err := phoneUser(r)
		if err != nil {
			return err
		}
		if len(r.Header.Values("Authorization")) != 1 {
			return apierr.Denied()
		}
		id, err := httpx.PathUUID(r, "id")
		if err != nil || id == uuid.Nil || !validDeliveryRequest(r) {
			return apierr.InvalidParameter()
		}
		data, err := fn(r, owner, id)
		return answerDelivery(w, data, err)
	}
}

func answerDelivery(w http.ResponseWriter, data any, err error) error {
	w.Header().Set("Cache-Control", "no-store")
	if err != nil {
		// The receipt and existing connection info, not the wording of an error,
		// tell a client whether to retry, check the pairing or end an unused session.
		return err
	}
	return httpx.OK(w, data)
}

func (d deliveryReceipt) wire() wire.DeliveryReceipt {
	if d.Version == 0 {
		return wire.DeliveryReceipt{Phase: "EMPTY"}
	}
	return wire.DeliveryReceipt{DeliveryID: &d.ID, Version: d.Version, Phase: d.Phase}
}

func (m *Module) registerDeliveryHTTP(r *http.Request, actor *auth.Connection) (any, error) {
	var req wire.RegisterDeliveryRequest
	if err := readDelivery(r, &req, "pairingId"); err != nil {
		return nil, err
	}
	return httpx.Unit, m.registerDelivery(r.Context(), actor, req.PairingID)
}

func (m *Module) getDeliveryHTTP(r *http.Request, actor *auth.Connection) (any, error) {
	receipt, o, err := m.getDelivery(r.Context(), actor)
	if err != nil {
		return nil, err
	}
	out := wire.AgentDelivery{Receipt: receipt.wire()}
	if o != nil {
		out.Offer = &wire.DeliveryOffer{
			DeliveryID: o.ID, PairingID: o.PairingID, ExpectedVersion: o.ExpectedVersion,
			ExpectedApprovedAt: jsonx.NewInstant(o.ExpectedApprovedAt), Itmo: o.Session, ItmoGrants: o.Grants, SealedBlob: b64(o.SealedBlob),
		}
	}
	return out, nil
}

func (m *Module) decideDeliveryHTTP(r *http.Request, actor *auth.Connection) (any, error) {
	var req wire.DeliveryDecisionRequest
	if err := readDelivery(r, &req, "deliveryId", "version", "decision"); err != nil {
		return nil, err
	}
	switch req.Decision {
	case "ACK":
		return httpx.Unit, m.ackDelivery(r.Context(), actor, req.DeliveryID, req.Version)
	case "REJECT":
		return httpx.Unit, m.rejectDelivery(r.Context(), actor, req.DeliveryID, req.Version)
	default:
		return nil, apierr.InvalidBody()
	}
}

func (m *Module) deliveryStatusHTTP(r *http.Request, owner, id uuid.UUID) (any, error) {
	receipt, pairing, cleanup, err := m.ownerDelivery(r.Context(), owner, id)
	if err != nil {
		return nil, err
	}
	if pairing == nil {
		return nil, ErrDeliveryRegistration
	}
	return wire.OwnerDelivery{PairingID: *pairing, Receipt: receipt.wire(), Cleanup: cleanup}, nil
}

func (m *Module) publishDeliveryHTTP(r *http.Request, owner, id uuid.UUID) (any, error) {
	if !m.deps.Config.AgentDeliveryEnabled {
		return nil, deliveryDisabled()
	}
	var o wire.DeliveryOffer
	if err := readDelivery(r, &o, "deliveryId", "pairingId", "expectedVersion", "expectedApprovedAt", "itmo", "itmoGrants", "sealedBlob"); err != nil {
		return nil, err
	}
	blob, err := decodeBytes(o.SealedBlob, minBundle, maxBundle, "sealedBlob")
	if err != nil || b64(blob) != o.SealedBlob || len(o.ItmoGrants) < 1 || len(o.ItmoGrants) > 2 {
		return nil, apierr.InvalidBody()
	}
	receipt, err := m.publishDelivery(r.Context(), owner, id, deliveryOffer{
		ID: o.DeliveryID, PairingID: o.PairingID, ExpectedVersion: o.ExpectedVersion, ExpectedApprovedAt: o.ExpectedApprovedAt.Time,
		Session: o.Itmo, Grants: o.ItmoGrants, SealedBlob: blob,
	})
	return receipt.wire(), err
}

func (m *Module) cancelDeliveryHTTP(r *http.Request, owner, id uuid.UUID) (any, error) {
	var req wire.CancelDeliveryRequest
	if err := readDelivery(r, &req, "deliveryId", "version"); err != nil {
		return nil, err
	}
	return httpx.Unit, m.cancelDelivery(r.Context(), owner, id, req.DeliveryID, req.Version)
}

func (m *Module) closeDeliveryHTTP(r *http.Request, owner, id uuid.UUID) (any, error) {
	var req wire.DeliveryClosedRequest
	if err := readDelivery(r, &req, "sid"); err != nil {
		return nil, err
	}
	if !sidPattern.MatchString(req.Sid) {
		return nil, apierr.InvalidBody()
	}
	return httpx.Unit, m.closeDeliverySession(r.Context(), owner, id, req.Sid)
}
