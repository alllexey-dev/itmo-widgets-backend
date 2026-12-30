package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestAppFixtures(t *testing.T) {
	contract.RoundTripHTTP[string](t, "http/app/latestAppVersion.json")
	contract.RoundTripHTTP[wire.AppVersionInfo](t, "http/app/appVersionInfo.json")
	contract.RoundTripHTTP[wire.AppStats](t, "http/app/appStats.json")
	if got := contract.RoundTripHTTP[wire.AppVersionInfo](t, "http/app/appVersionInfoIos.json"); got.Note != "" {
		t.Errorf("appVersionInfoIos: note = %q, want an empty note", got.Note)
	}
}
