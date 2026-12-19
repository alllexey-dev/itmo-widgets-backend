package wire

import (
	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// RegisterDeliveryRequest confirms that this agent retained its protocol-2 pairing.
type RegisterDeliveryRequest struct {
	PairingID uuid.UUID `json:"pairingId" jsonx:"required"`
}

// DeliveryOffer is opaque to Backend except for routing and session metadata.
// SealedBlob is unpadded base64url and never appears in an owner response.
type DeliveryOffer struct {
	DeliveryID         uuid.UUID     `json:"deliveryId" jsonx:"required"`
	PairingID          uuid.UUID     `json:"pairingId" jsonx:"required"`
	ExpectedVersion    int64         `json:"expectedVersion" jsonx:"required"`
	ExpectedApprovedAt jsonx.Instant `json:"expectedApprovedAt" jsonx:"required"`
	Itmo               ItmoSession   `json:"itmo" jsonx:"required"`
	ItmoGrants         []string      `json:"itmoGrants" jsonx:"required"`
	SealedBlob         string        `json:"sealedBlob" jsonx:"required"`
}

type DeliveryDecisionRequest struct {
	DeliveryID uuid.UUID `json:"deliveryId" jsonx:"required"`
	Version    int64     `json:"version" jsonx:"required"`
	Decision   string    `json:"decision" jsonx:"required"`
}

type CancelDeliveryRequest struct {
	DeliveryID uuid.UUID `json:"deliveryId" jsonx:"required"`
	Version    int64     `json:"version" jsonx:"required"`
}

type DeliveryClosedRequest struct {
	Sid string `json:"sid" jsonx:"required"`
}

// DeliveryReceipt has no id at version zero. It records an outcome, not the current login.
type DeliveryReceipt struct {
	DeliveryID *uuid.UUID `json:"deliveryId"`
	Version    int64      `json:"version"`
	Phase      string     `json:"phase"`
}

type AgentDelivery struct {
	Receipt DeliveryReceipt `json:"receipt"`
	Offer   *DeliveryOffer  `json:"offer"`
}

type OwnerDelivery struct {
	PairingID uuid.UUID       `json:"pairingId"`
	Receipt   DeliveryReceipt `json:"receipt"`
	Cleanup   *ItmoSession    `json:"cleanup"`
}
