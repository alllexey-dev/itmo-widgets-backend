package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestRecapFixtures(t *testing.T) {
	contract.RoundTripHTTP[wire.Recap](t, "http/recap/recap2026.json")
	contract.RoundTripHTTP[wire.Recap](t, "http/recap/recap2026Hidden.json")
}
