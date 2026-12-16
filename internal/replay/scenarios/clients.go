package scenarios

import (
	"fmt"
	"strings"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay"
)

// Client statistics (docs/contracts/clients.md): what X-Client, X-App-Version and the agent's User-Agent write per
// credential, the admin views of clients and builds, and the app version settings (app-version.md). The rows land in
// client_installs and push_devices, which the database comparison covers. Made-up ISU numbers of this file:
// 320280-320299.
const (
	isuClientsCliApp    = 320280
	isuClientsCliOther  = 320281
	isuClientsCliAdmin  = 320282
	isuClientsCliLegacy = 320283
	isuClientsCliIOS    = 320284
	clientsInstallCli1  = "0f6f2a10-3333-4aaa-8bbb-320280000001"
	clientsInstallCli2  = "0f6f2a10-3333-4aaa-8bbb-320280000002"
	clientsInstallCliI  = "0f6f2a10-3333-4aaa-8bbb-320284000001"
)

func init() {
	replay.Register(
		replay.Scenario{Name: "clients/x-client", Run: clientsXClient},
		replay.Scenario{Name: "clients/app-version-header", Run: clientsAppVersionHeader},
		replay.Scenario{Name: "clients/admin", Run: clientsAdmin},
	)
}

func clientsXClient(s *replay.S) {
	u, other := s.User(isuClientsCliApp), s.User(isuClientsCliOther)
	u.Enroll()
	other.Enroll()
	b := u.Bearer()
	data := "/api/users/me/data"
	for _, c := range []struct{ name, header string }{
		{"an official Android build", "kind=android; version=2.3.9; build=20309; channel=play; source=alllexey-dev/ITMO.Widgets; commit=abc1234; os=35; install=" + clientsInstallCli1},
		{"the same again (no write within the hour)", "kind=android; version=2.3.9; build=20309; channel=play; source=alllexey-dev/ITMO.Widgets; commit=abc1234; os=35; install=" + clientsInstallCli1},
		{"a newer build of the install", "kind=android; version=2.4.0; build=20400; channel=play; source=alllexey-dev/ITMO.Widgets; os=36; install=" + clientsInstallCli1},
		{"a fork", "kind=android; version=2.4.0-fork.1; build=1; channel=custom; source=someone/ITMO.Widgets; base=2.3.9; os=34; install=" + clientsInstallCli2},
		{"source case ignored", "kind=android; version=2.4.0; channel=github; source=ALLLEXEY-DEV/itmo.widgets; install=" + clientsInstallCli2},
		{"source local", "kind=android; version=2.4.0; channel=dev; source=local; install=" + clientsInstallCli2},
		{"no spaces, duplicates, unknown keys", "kind=android;version=2.4.1;version=9.9;flavor=x;channel=github;install=" + clientsInstallCli2},
		{"a bad channel is dropped", "kind=android; version=2.4.1; channel=Play!; install=" + clientsInstallCli2},
		{"a bad install is dropped", "kind=android; version=2.4.1; channel=github; install=not-a-uuid"},
		{"an upper-case install", "kind=android; version=2.4.1; channel=github; install=" + strings.ToUpper(clientsInstallCli2)},
		{"a value of 65 characters is skipped", "kind=android; version=2.4.1; commit=" + strings.Repeat("a", 65) + "; install=" + clientsInstallCli2},
		{"a bad value is skipped", "kind=android; version=2.4.1; commit=a b; install=" + clientsInstallCli2},
		{"no version: ignored", "kind=android; build=1; install=" + clientsInstallCli2},
		{"unknown kind: ignored", "kind=tv; version=1.0; install=" + clientsInstallCli2},
		{"a kind the bearer cannot be", "kind=agent; version=1.0"},
		{"the web's kind on a bearer", "kind=web; version=1.0; browser=chrome/131"},
		{"over 512 characters: ignored", "kind=android; version=2.4.1; install=" + clientsInstallCli2 + "; " + strings.Repeat("x=y; ", 100)},
		{"an empty header", ""},
		{"whitespace around", "  kind=android ;  version=2.4.2  ; install=" + clientsInstallCli2 + "  "},
		{"a tab inside", "kind=android;\tversion=2.4.3; install=" + clientsInstallCli2},
		{"an iOS install of the same user", "kind=ios; version=2.3.9; build=209; channel=appstore; os=18; install=" + clientsInstallCliI},
	} {
		h := map[string]string{"X-Client": c.header}
		if c.header == "" {
			h = map[string]string{"X-Client": " "}
		}
		s.Step("X-Client: "+c.name, replay.Req{Method: "GET", Path: data, Auth: b, Header: h, Want: 200})
	}
	s.Step("another user names the same install", replay.Req{Method: "GET", Path: data, Auth: other.Bearer(), Want: 200,
		Header: map[string]string{"X-Client": "kind=android; version=2.3.9; install=" + clientsInstallCli1}})
	s.Step("another user's devices", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: other.Bearer(), Want: 200,
		Header: map[string]string{"X-Client": "kind=android; version=2.3.9; install=" + clientsInstallCli1}})
	s.Step("an anonymous request records nothing", replay.Req{Method: "GET", Path: "/api/app/version", Auth: replay.Anonymous, Want: 200,
		Header: map[string]string{"X-Client": "kind=android; version=2.3.9; install=0f6f2a10-3333-4aaa-8bbb-320299000001"}})
	s.Step("a rejected request records nothing", replay.Req{Method: "GET", Path: data, Auth: u.ExpiredBearer(), Want: 401,
		Header: map[string]string{"X-Client": "kind=android; version=2.3.9; install=0f6f2a10-3333-4aaa-8bbb-320299000002"}})
	s.Step("devices of the user", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: b, Want: 200,
		Header: map[string]string{"X-Client": "kind=android; version=2.4.3; install=" + clientsInstallCli2}})

	// Connections: the kind must be the connection's; an agent without the header is named by its User-Agent.
	agent := u.ConnectAgent("cli-agent", nil)
	s.Step("agent with its X-Client", replay.Req{Method: "GET", Path: "/api/client/me", Auth: agent, Want: 200,
		Header: map[string]string{"X-Client": "kind=agent; version=1.4.0; channel=github; source=alllexey-dev/itmo-widgets-agent; os=linux-amd64"}})
	s.Step("agent with an app's X-Client", replay.Req{Method: "GET", Path: "/api/client/me", Auth: agent, Want: 200,
		Header: map[string]string{"X-Client": "kind=android; version=2.4.0; install=" + clientsInstallCli1}})
	agent2 := u.ConnectAgent("cli-agent2", nil)
	s.Step("an older agent by its User-Agent", replay.Req{Method: "GET", Path: "/api/client/me", Auth: agent2, Want: 200,
		Header: map[string]string{"User-Agent": "itmo-widgets-agent/1.2.3"}})
	s.Step("an agent with another User-Agent", replay.Req{Method: "GET", Path: "/api/client/events", Auth: agent2, Want: 200,
		Header: map[string]string{"User-Agent": "curl/8.0"}})
	mcp := u.ConnectMCP("cli-mcp", nil)
	s.Step("mcp with its X-Client", replay.Req{Method: "GET", Path: "/api/client/me", Auth: mcp, Want: 200,
		Header: map[string]string{"X-Client": "kind=mcp; version=0.9.1; channel=custom; source=me/itmo-mcp; base=0.9.0; os=darwin-arm64"}})
	web := u.ConnectWeb("cli-web")
	s.Step("web with its X-Client", replay.Req{Method: "GET", Path: data, Auth: web, Want: 200,
		Header: map[string]string{"X-Client": "kind=web; version=1.8.0; channel=web; browser=firefox/133; commit=def5678"}})
	s.Step("web with an agent's X-Client", replay.Req{Method: "GET", Path: data, Auth: web, Want: 200,
		Header: map[string]string{"X-Client": "kind=agent; version=1.0"}})
	s.Step("devices with every client", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: b, Want: 200,
		Header: map[string]string{"X-Client": "kind=ios; version=2.3.9; install=" + clientsInstallCliI}})
}

func clientsAppVersionHeader(s *replay.S) {
	u := s.User(isuClientsCliLegacy)
	u.Enroll()
	b := u.Bearer()
	s.Step("register an Android device", replay.Req{Method: "POST", Path: "/api/device/register-device", Auth: b, Want: 200,
		JSON: map[string]any{"fcmToken": fmt.Sprintf("replay-fcm-%d", isuClientsCliLegacy), "deviceName": "Old Android"}})
	for _, h := range []string{
		"2.3.0 (20300); android; github",
		"2.3.0 (20300); android; github",
		"2.3.1-beta.2 (20312); android; play",
		"2.3 android github",
		"2.3.1.4.5 (1); android; github",
		"2.3.1 (0); android; github",
		"2.3.1 (1000000000); android; github",
		"2.3.1 (5); Android; github",
		"2.3.1 (5); android; Git",
		"2.3.1 (5);  android; github",
		strings.Repeat("1.", 20) + "1 (5); android; github",
		"2.4.0 (20400); ios; testflight",
	} {
		s.Step("X-App-Version: "+h, replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: b, Want: 200, Header: map[string]string{"X-App-Version": h}})
	}
	s.Step("devices after the reports", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: b, Want: 200})

	// An iOS build without push: the report creates the device, a registration with a token takes it over.
	i := s.User(isuClientsCliIOS)
	i.Enroll()
	s.Step("an iOS report without a device", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: i.Bearer(), Want: 200,
		Header: map[string]string{"X-App-Version": "2.3.9 (209); ios; sideload"}})
	s.Step("an Android report without a device", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: i.Bearer(), Want: 200,
		Header: map[string]string{"X-App-Version": "2.3.9 (20309); android; github"}})
	s.Step("an iOS report again", replay.Req{Method: "GET", Path: "/api/users/me/data", Auth: i.Bearer(), Want: 200,
		Header: map[string]string{"X-App-Version": "2.4.0 (210); ios; sideload"}})
	s.Step("the iOS registration takes it over", replay.Req{Method: "POST", Path: "/api/device/register-device", Auth: i.Bearer(), Want: 200,
		Header: map[string]string{"X-Client": "kind=ios; version=2.4.0; build=210; channel=sideload; install=" + clientsInstallCliI},
		JSON:   map[string]any{"fcmToken": fmt.Sprintf("replay-fcm-%d-ios", isuClientsCliIOS), "deviceName": "iPhone", "platform": "IOS"}})
	s.Step("devices of the iOS user", replay.Req{Method: "GET", Path: "/api/users/me/devices", Auth: i.Bearer(), Want: 200})
	mark := s.OutsideMark()
	s.Step("a friend request to the iOS user", replay.Req{Method: "POST", Path: fmt.Sprintf("/api/friends/%d/request", isuClientsCliIOS), Auth: b, Want: 200})
	devicesComparePushes(s, "the iOS device", mark, 1)
}

func clientsAdmin(s *replay.S) {
	a := s.User(isuClientsCliAdmin)
	a.Enroll()
	a.GrantRole("ADMIN")
	ab := a.Bearer()
	s.Step("an admin request with X-Client", replay.Req{Method: "GET", Path: "/api/admin/system/clients", Auth: ab, Want: 200,
		Header: map[string]string{"X-Client": "kind=android; version=2.3.9; install=0f6f2a10-3333-4aaa-8bbb-320282000001"}})
	s.Step("client builds", replay.Req{Method: "GET", Path: "/api/admin/system/client-versions", Auth: ab, Want: 200})
	s.Step("clients for a user", replay.Req{Method: "GET", Path: "/api/admin/system/clients", Auth: s.User(isuClientsCliApp).Bearer()})

	av := "/api/admin/system/app-version"
	s.Step("app version", replay.Req{Method: "GET", Path: av, Auth: ab, Want: 200})
	s.Step("app version iOS", replay.Req{Method: "GET", Path: av + "?platform=IOS", Auth: ab, Want: 200})
	s.Step("app version WEB", replay.Req{Method: "GET", Path: av + "?platform=WEB", Auth: ab, Want: 400})
	for _, c := range []struct {
		name string
		body map[string]any
	}{
		{"minimum above latest", map[string]any{"latest": "2.3.9", "minimum": "2.4.0"}},
		{"not a version", map[string]any{"latest": "two", "minimum": "2.1"}},
		{"a note of 501", map[string]any{"latest": "2.4.0", "minimum": "2.1", "note": strings.Repeat("н", 501)}},
		{"no minimum", map[string]any{"latest": "2.4.0"}},
	} {
		s.Step("put app version: "+c.name, replay.Req{Method: "PUT", Path: av, Auth: ab, JSON: c.body, Want: 400})
	}
	s.Step("put app version", replay.Req{Method: "PUT", Path: av, Auth: ab, Want: 200,
		JSON: map[string]any{"latest": "2.4.0", "minimum": "2.2", "note": "Новая версия\nс исправлениями"}})
	s.Step("put the same again", replay.Req{Method: "PUT", Path: av, Auth: ab, Want: 200,
		JSON: map[string]any{"latest": "2.4.0", "minimum": "2.2", "note": "Новая версия\nс исправлениями"}})
	s.Step("put iOS without a note", replay.Req{Method: "PUT", Path: av + "?platform=IOS", Auth: ab, Want: 200,
		JSON: map[string]any{"latest": "2.4.0-beta.1", "minimum": "2.3"}})
	s.Step("version", replay.Req{Method: "GET", Path: "/api/app/version", Auth: replay.Anonymous, Want: 200})
	s.Step("version-info", replay.Req{Method: "GET", Path: "/api/app/version-info", Auth: replay.Anonymous, Want: 200})
	s.Step("version-info iOS", replay.Req{Method: "GET", Path: "/api/app/version-info?platform=IOS", Auth: replay.Anonymous, Want: 200})
	s.Step("app version after the write", replay.Req{Method: "GET", Path: av, Auth: ab, Want: 200})
	s.Step("app version iOS after the write", replay.Req{Method: "GET", Path: av + "?platform=IOS", Auth: ab, Want: 200})
	s.Step("put by a user", replay.Req{Method: "PUT", Path: av, Auth: s.User(isuClientsCliApp).Bearer(),
		JSON: map[string]any{"latest": "2.4.0", "minimum": "2.2"}})
	// The settings are global: put the defaults back, so that app/version of another scenario reads what it did.
	s.ExecBoth(`DELETE FROM app_settings WHERE key IN ('app.latest', 'app.minimum', 'app.note', 'app.ios.latest', 'app.ios.minimum', 'app.ios.note')`)
	s.Step("version-info after the reset", replay.Req{Method: "GET", Path: "/api/app/version-info", Auth: replay.Anonymous, Want: 200})
}
