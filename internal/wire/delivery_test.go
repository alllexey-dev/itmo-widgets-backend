package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestDeliveryFixtures(t *testing.T) {
	contract.Request[wire.RegisterDeliveryRequest](t, "requests/RegisterDeliveryRequest.json")
	contract.Request[wire.DeliveryOffer](t, "requests/DeliveryOffer.json")
	contract.Request[wire.DeliveryDecisionRequest](t, "requests/DeliveryDecisionRequest.json")
	contract.Request[wire.CancelDeliveryRequest](t, "requests/CancelDeliveryRequest.json")
	contract.Request[wire.DeliveryClosedRequest](t, "requests/DeliveryClosedRequest.json")
	contract.RoundTripHTTP[wire.OwnerDelivery](t, "http/connections/ownerDelivery.json")
	contract.RoundTripHTTP[wire.DeliveryReceipt](t, "http/connections/publishDelivery.json")
	contract.RoundTripHTTP[wire.AgentDelivery](t, "http/client/agentDelivery.json")
	contract.RoundTripHTTP[struct{}](t, "http/client/registerDelivery.json")
	contract.RoundTripHTTP[struct{}](t, "http/client/decideDelivery.json")
	contract.RoundTripHTTP[struct{}](t, "http/connections/cancelDelivery.json")
	contract.RoundTripHTTP[struct{}](t, "http/connections/closeDeliverySession.json")
}
