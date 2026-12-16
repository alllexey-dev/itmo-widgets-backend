package scenarios

import (
	"fmt"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/fake"
)

// Device registration, the device list and pushes (docs/contracts/connections.md#devices, app-version.md,
// clients.md). Made-up ISU numbers of the files devices*.go, connections*.go and clients*.go: 3202xx; this file
// 320200-320229.
const (
	isuDevOwner    = 320201
	isuDevOther    = 320202
	isuDevSignOut  = 320203
	isuPushAlice   = 320210
	isuPushBob     = 320211
	isuPushNoDev   = 320212
	installDevA    = "0f6f2a10-1111-4aaa-8bbb-320201000001"
	installDevB    = "0f6f2a10-1111-4aaa-8bbb-320201000002"
	installSoA     = "0f6f2a10-1111-4aaa-8bbb-320203000001"
	installSoB     = "0f6f2a10-1111-4aaa-8bbb-320203000002"
	installBobA    = "0f6f2a10-2222-4aaa-8bbb-320211000001"
	installBobI    = "0f6f2a10-2222-4aaa-8bbb-320211000002"
	installUnknown = "0f6f2a10-9999-4aaa-8bbb-320299000009"
)

func init() {
	replay.Register(
		replay.Scenario{Name: "devices/register", Run: devicesRegister},
		replay.Scenario{Name: "devices/install-sign-out", Run: devicesInstallSignOut},
		replay.Scenario{Name: "devices/pushes", Run: devicesPushes},
	)
}

func androidClient(install string) map[string]string {
	return map[string]string{"X-Client": "kind=android; version=2.3.9; build=20309; channel=github; source=alllexey-dev/ITMO.Widgets; os=35; install=" + install}
}

func iosClient(install string) map[string]string {
	return map[string]string{"X-Client": "kind=ios; version=2.3.9; build=209; channel=testflight; os=18; install=" + install}
}

func withHeader(h map[string]string, k, v string) map[string]string {
	out := map[string]string{k: v}
	for a, b := range h {
		out[a] = b
	}
	return out
}

func devicesRegister(s *replay.S) {
	u, other := s.User(isuDevOwner), s.User(isuDevOther)
	b := u.Bearer()
	reg := "/api/device/register-device"
	tokA := fmt.Sprintf("replay-fcm-%d-a", isuDevOwner)
	tokI := fmt.Sprintf("replay-fcm-%d-i", isuDevOwner)

	s.Step("register before consent enrolls", replay.Req{Method: "POST", Path: reg, Auth: b,
		Header: withHeader(androidClient(installDevA), "X-App-Version", "2.3.9 (20309); android; github"),
		JSON:   map[string]any{"fcmToken": "  " + tokA + "  ", "deviceName": "Pixel 9"}, Want: 200})
	s.Step("data after the registration", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: b, Want: 200})
	s.Step("devices: one install, no id token yet", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: b,
		Header: androidClient(installDevA), Want: 200})
	u.Enroll()

	// Validation: the released body has fcmToken and deviceName; platform, alertsAllowed and appVersion are newer.
	for _, c := range []struct {
		name string
		body string
	}{
		{"no fcmToken", `{"deviceName":"Pixel"}`},
		{"no deviceName", `{"fcmToken":"replay-fcm-x"}`},
		{"null fcmToken", `{"fcmToken":null,"deviceName":"Pixel"}`},
		{"fcmToken a number", `{"fcmToken":5,"deviceName":"Pixel"}`},
		{"platform WEB", `{"fcmToken":"replay-fcm-x","deviceName":"Pixel","platform":"WEB"}`},
		{"platform lower case", `{"fcmToken":"replay-fcm-x","deviceName":"Pixel","platform":"ios"}`},
		{"alertsAllowed a string", `{"fcmToken":"replay-fcm-x","deviceName":"Pixel","alertsAllowed":"yes"}`},
		{"empty object", `{}`},
		{"not JSON", `fcm`},
		{"an array", `[]`},
	} {
		s.Step("register: "+c.name, replay.Req{Method: "POST", Path: reg, Auth: b, Body: c.body})
	}
	s.Step("register: blank token", replay.Req{Method: "POST", Path: reg, Auth: b,
		JSON: map[string]any{"fcmToken": "   ", "deviceName": "Pixel"}})
	s.Step("register: unknown field", replay.Req{Method: "POST", Path: reg, Auth: b,
		Body: `{"fcmToken":"` + tokA + `","deviceName":"Pixel 9","color":"red"}`})

	s.Step("register iOS without alerts, body version", replay.Req{Method: "POST", Path: reg, Auth: b, Header: iosClient(installDevB),
		JSON: map[string]any{"fcmToken": tokI, "deviceName": "iPhone 16", "platform": "IOS", "alertsAllowed": false,
			"appVersion": "2.3.9"}, Want: 200})
	s.Step("register iOS again: alerts on, version too long is ignored", replay.Req{Method: "POST", Path: reg, Auth: b,
		Header: iosClient(installDevB),
		JSON: map[string]any{"fcmToken": tokI, "deviceName": "iPhone 16 Pro", "platform": "IOS", "alertsAllowed": true,
			"appVersion": strings.Repeat("9", 33)}, Want: 200})
	s.Step("re-register the Android token without the header", replay.Req{Method: "POST", Path: reg, Auth: b,
		JSON: map[string]any{"fcmToken": tokA, "deviceName": "Pixel 9a"}, Want: 200})
	s.Step("register with an X-App-Version build", replay.Req{Method: "POST", Path: reg, Auth: b,
		Header: withHeader(androidClient(installDevA), "X-App-Version", "2.4.0-beta.1 (20400); android; play"),
		JSON:   map[string]any{"fcmToken": tokA, "deviceName": "Pixel 9a", "platform": "ANDROID", "appVersion": "2.3.9"}, Want: 200})
	s.Step("register with a malformed X-App-Version", replay.Req{Method: "POST", Path: reg, Auth: b,
		Header: map[string]string{"X-App-Version": "2.4 android"},
		JSON:   map[string]any{"fcmToken": tokA, "deviceName": "Pixel 9a"}, Want: 200})
	s.Step("devices with both installs", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: b,
		Header: iosClient(installDevB), Want: 200})

	// Another user registers the same token: the device moves to them.
	other.Enroll()
	s.Step("another user takes the Android token", replay.Req{Method: "POST", Path: reg, Auth: other.Bearer(),
		JSON: map[string]any{"fcmToken": tokA, "deviceName": "Pixel 9a (used)"}, Want: 200})
	s.Step("owner's devices after the takeover", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: b, Want: 200})
	s.Step("other's devices", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: other.Bearer(), Want: 200})

	// Unregistration answers the same for a foreign, unknown and blank token, and removes only the caller's own.
	del := "/api/device/current"
	s.Step("unregister a foreign token", replay.Req{Method: "DELETE", Path: del, Auth: b, JSON: map[string]any{"fcmToken": tokA}, Want: 200})
	s.Step("unregister an unknown token", replay.Req{Method: "DELETE", Path: del, Auth: b, JSON: map[string]any{"fcmToken": "replay-fcm-nobody"}, Want: 200})
	s.Step("unregister a blank token", replay.Req{Method: "DELETE", Path: del, Auth: b, JSON: map[string]any{"fcmToken": "  "}})
	s.Step("unregister without a body", replay.Req{Method: "DELETE", Path: del, Auth: b})
	s.Step("unregister without fcmToken", replay.Req{Method: "DELETE", Path: del, Auth: b, JSON: map[string]any{}})
	s.Step("unregister own token, padded", replay.Req{Method: "DELETE", Path: del, Auth: b, JSON: map[string]any{"fcmToken": " " + tokI + " "}, Want: 200})
	s.Step("unregister it again", replay.Req{Method: "DELETE", Path: del, Auth: b, JSON: map[string]any{"fcmToken": tokI}, Want: 200})
	s.Step("unregister anonymously", replay.Req{Method: "DELETE", Path: del, Auth: replay.Anonymous, JSON: map[string]any{"fcmToken": tokA}, Want: 401})
	s.Step("devices after unregistering", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: b, Want: 200})

	// The phone-only device routes refuse a connection.
	web := u.ConnectWeb("dev-web")
	s.Step("register with the web cookie", replay.Req{Method: "POST", Path: reg, Auth: web.WithHeader("X-Web-Request", "1"),
		JSON: map[string]any{"fcmToken": "replay-fcm-web", "deviceName": "Browser"}})
	s.Step("devices with the web cookie", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: web, Want: 200})
}

func devicesInstallSignOut(s *replay.S) {
	u := s.User(isuDevSignOut)
	u.Enroll()
	b := u.Bearer()
	reg := "/api/device/register-device"
	// Two installs of the user, each with a push token.
	s.Step("install A registers", replay.Req{Method: "POST", Path: reg, Auth: b, Header: androidClient(installSoA),
		JSON: map[string]any{"fcmToken": fmt.Sprintf("replay-fcm-%d-so-a", isuDevSignOut), "deviceName": "Pixel 9"}, Want: 200})
	s.Step("install B registers", replay.Req{Method: "POST", Path: reg, Auth: b, Header: iosClient(installSoB),
		JSON: map[string]any{"fcmToken": fmt.Sprintf("replay-fcm-%d-so-b", isuDevSignOut), "deviceName": "iPhone", "platform": "IOS"}, Want: 200})
	s.Step("install B sends its id token", replay.Req{Method: "PUT", Path: "/api/users/me/id-token", Auth: b, Header: iosClient(installSoB),
		JSON: map[string]any{"idToken": u.IDToken(func(c map[string]any) { c["sid"] = "replay-sid-install-b" })}, Want: 200})
	signOut := func(id string) string { return "/api/users/me/installs/" + id + "/sign-out" }
	s.Step("devices from A", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: b, Header: androidClient(installSoA), Want: 200})
	s.Step("sign out the calling install", replay.Req{Method: "POST", Path: signOut(installSoA), Auth: b, Header: androidClient(installSoA), Want: 400})
	s.Step("sign out an unknown install", replay.Req{Method: "POST", Path: signOut(installUnknown), Auth: b, Header: androidClient(installSoA), Want: 404})
	s.Step("sign out a malformed id", replay.Req{Method: "POST", Path: signOut("not-a-uuid"), Auth: b, Header: androidClient(installSoA)})
	s.Step("sign out an upper-case id", replay.Req{Method: "POST", Path: signOut(strings.ToUpper(installSoB)), Auth: b, Header: androidClient(installSoA)})
	stranger := s.User(isuDevOther)
	stranger.Enroll()
	s.Step("another user signs out B", replay.Req{Method: "POST", Path: signOut(installSoB), Auth: stranger.Bearer(), Want: 404})
	s.Step("sign out B from A", replay.Req{Method: "POST", Path: signOut(installSoB), Auth: b, Header: androidClient(installSoA), Want: 200})
	s.Step("devices: B signed out", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: b, Header: androidClient(installSoA), Want: 200})
	s.Step("sign out B again", replay.Req{Method: "POST", Path: signOut(installSoB), Auth: b, Header: androidClient(installSoA), Want: 200})
	s.Step("sign out B without X-Client", replay.Req{Method: "POST", Path: signOut(installSoB), Auth: b, Want: 200})
	s.Step("B registers again", replay.Req{Method: "POST", Path: reg, Auth: b, Header: iosClient(installSoB),
		JSON: map[string]any{"fcmToken": fmt.Sprintf("replay-fcm-%d-so-b2", isuDevSignOut), "deviceName": "iPhone", "platform": "IOS"}, Want: 200})
	s.Step("devices: B back", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: b, Header: iosClient(installSoB), Want: 200})
	web := u.ConnectWeb("so-web")
	s.Step("the web signs out A", replay.Req{Method: "POST", Path: signOut(installSoA), Auth: web.WithHeader("X-Web-Request", "1"), Want: 200})
	s.Step("the web without X-Web-Request", replay.Req{Method: "POST", Path: signOut(installSoB), Auth: web, Want: 403})
	s.Step("devices from the web", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: web, Want: 200})
}

func devicesPushes(s *replay.S) {
	alice, bob, nodev := s.User(isuPushAlice), s.User(isuPushBob), s.User(isuPushNoDev)
	alice.Enroll()
	bob.Enroll()
	nodev.Enroll()
	reg := "/api/device/register-device"
	s.Step("bob's Android", replay.Req{Method: "POST", Path: reg, Auth: bob.Bearer(), Header: androidClient(installBobA),
		JSON: map[string]any{"fcmToken": fmt.Sprintf("replay-fcm-%d-android", isuPushBob), "deviceName": "Pixel"}, Want: 200})
	s.Step("bob's iPhone", replay.Req{Method: "POST", Path: reg, Auth: bob.Bearer(), Header: iosClient(installBobI),
		JSON: map[string]any{"fcmToken": fmt.Sprintf("replay-fcm-%d-ios", isuPushBob), "deviceName": "iPhone", "platform": "IOS"}, Want: 200})
	s.Step("bob's old phone, uninstalled since", replay.Req{Method: "POST", Path: reg, Auth: bob.Bearer(),
		JSON: map[string]any{"fcmToken": fake.FCMUnregisteredPrefix + fmt.Sprintf("-%d", isuPushBob), "deviceName": "Old phone"}, Want: 200})
	s.Step("bob's broken registration", replay.Req{Method: "POST", Path: reg, Auth: bob.Bearer(),
		JSON: map[string]any{"fcmToken": fake.FCMInvalidPrefix + fmt.Sprintf("-%d", isuPushBob), "deviceName": "Broken", "platform": "IOS"}, Want: 200})

	mark := s.OutsideMark()
	s.Step("alice asks bob", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/request", isuPushBob), Auth: alice.Bearer(), Want: 200})
	comparePushes(s, "the friend request reaches bob's four devices", mark, 4)
	s.Step("bob's devices: the uninstalled one is gone", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: bob.Bearer(), Want: 200})

	mark = s.OutsideMark()
	s.Step("bob accepts", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/accept", isuPushAlice), Auth: bob.Bearer(), Want: 200})
	comparePushes(s, "alice has no device", mark, 0)

	mark = s.OutsideMark()
	bob.ConnectWeb("push-web")
	comparePushes(s, "a new web connection tells bob's devices", mark, 3)

	mark = s.OutsideMark()
	bob.ConnectAgent("push-agent", nil)
	comparePushes(s, "a new agent tells bob's devices", mark, 3)

	mark = s.OutsideMark()
	nodev.ConnectWeb("push-nodev")
	comparePushes(s, "no device, no push", mark, 0)
}
