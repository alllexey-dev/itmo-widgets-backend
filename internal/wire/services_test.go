package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestServicesFixtures(t *testing.T) {
	contract.RoundTripHTTP[struct{}](t, "http/client/issueClientSso.json")
	nav := contract.RoundTripHTTP[wire.SiteNav](t, "http/services/siteNav.json")
	anonymous := contract.RoundTripHTTP[wire.SiteNav](t, "http/services/siteNavAnonymous.json")
	if nav.User == nil || len(nav.Services) != 2 || anonymous.User != nil || len(anonymous.Services) != 1 {
		t.Errorf("nav %+v, anonymous %+v", nav, anonymous)
	}
}
