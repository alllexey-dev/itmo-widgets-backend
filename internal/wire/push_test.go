package wire_test

import (
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestDeviceFixtures(t *testing.T) {
	contract.RoundTripHTTP[string](t, "http/device/registerDevice.json")
	contract.RoundTripHTTP[string](t, "http/device/registerDeviceIos.json")
	contract.RoundTripHTTP[string](t, "http/device/unregisterCurrentDevice.json")
}

func TestDeviceRequests(t *testing.T) {
	// A released Android client sends the token and the name only.
	android := contract.Request[wire.RegisterDeviceRequest](t, "requests/RegisterDeviceRequest.json")
	if android.Platform != nil || android.AlertsAllowed != nil || android.AppVersion != nil {
		t.Errorf("RegisterDeviceRequest: an absent optional field is not null: %+v", android)
	}
	ios := contract.Request[wire.RegisterDeviceRequest](t, "requests/RegisterDeviceRequestIos.json")
	if ios.Platform == nil || *ios.Platform != wire.AppPlatformIOS {
		t.Errorf("RegisterDeviceRequestIos: platform = %v, want IOS", ios.Platform)
	}
	if ios.AlertsAllowed == nil || *ios.AlertsAllowed {
		t.Errorf("RegisterDeviceRequestIos: alertsAllowed = %v, want false", ios.AlertsAllowed)
	}
	if got := contract.Request[wire.UnregisterDeviceRequest](t, "requests/UnregisterDeviceRequest.json"); got.FCMToken == "" {
		t.Error("UnregisterDeviceRequest: fcmToken is not read")
	}
}

func TestRegisterDeviceRequestRules(t *testing.T) {
	refused := map[string]string{
		"no token":            `{"deviceName":"d"}`,
		"no name":             `{"fcmToken":"t"}`,
		"a null token":        `{"fcmToken":null,"deviceName":"d"}`,
		"an unknown platform": `{"fcmToken":"t","deviceName":"d","platform":"ios"}`,
		"a platform ordinal":  `{"fcmToken":"t","deviceName":"d","platform":1}`,
	}
	for name, body := range refused {
		var r wire.RegisterDeviceRequest
		if err := jsonx.Unmarshal([]byte(body), &r); err == nil {
			t.Errorf("%s was read", name)
		}
	}
	var r wire.RegisterDeviceRequest
	if err := jsonx.Unmarshal([]byte(`{"fcmToken":"t","deviceName":"d","platform":null,"alertsAllowed":null}`), &r); err != nil {
		t.Fatal(err)
	}
	if r.Platform != nil || r.AlertsAllowed != nil {
		t.Errorf("a null optional field is not null: %+v", r)
	}
}
