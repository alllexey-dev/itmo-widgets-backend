package scenarios

import "github.com/alllexey-dev/itmo-widgets-backend/internal/replay"

// Made-up ISU numbers of this file: 3002xx.
const isuApp = 300201

func init() {
	replay.Register(replay.Scenario{Name: "app/version", Run: appVersion})
}

func appVersion(s *replay.S) {
	anon := replay.Anonymous
	s.Step("version", replay.Req{Method: "GET", Path: "/api/app/version", Auth: anon, Want: 200})
	s.Step("version-info", replay.Req{Method: "GET", Path: "/api/app/version-info", Auth: anon, Want: 200})
	for _, p := range []string{"ANDROID", "IOS", "android", "WEB", ""} {
		s.Step("version-info platform="+p, replay.Req{Method: "GET", Path: "/api/app/version-info?platform=" + p, Auth: anon})
	}
	s.Step("version-info twice the platform", replay.Req{Method: "GET", Path: "/api/app/version-info?platform=IOS&platform=ANDROID", Auth: anon})
	u := s.User(isuApp)
	s.Step("version, not enrolled bearer", replay.Req{Method: "GET", Path: "/api/app/version", Auth: u.Bearer(), Want: 200})
	s.Step("version, expired bearer", replay.Req{Method: "GET", Path: "/api/app/version", Auth: u.ExpiredBearer(), Want: 200})
	u.Enroll()
	s.Step("version-info, enrolled bearer with X-App-Version", replay.Req{Method: "GET", Path: "/api/app/version-info?platform=ANDROID",
		Auth: u.Bearer(), Header: map[string]string{"X-App-Version": "2.3.9 (239); android; github"}, Want: 200})
	s.Step("version-info, enrolled bearer with X-Client", replay.Req{Method: "GET", Path: "/api/app/version-info?platform=IOS",
		Auth: u.Bearer(), Header: map[string]string{"X-Client": "kind=ios; version=2.3; install=6f1c1111-2222-4333-8444-555566667777"}, Want: 200})
	s.Step("HEAD version-info", replay.Req{Method: "HEAD", Path: "/api/app/version-info", Auth: anon})
	s.Step("pairing key set", replay.Req{Method: "GET", Path: "/api/pair/jwks", Auth: anon, Want: 200})

	// The probes of the Go image (multi-node health); Kotlin has none.
	s.Step("health", replay.Req{Method: "GET", Path: "/api/health", Auth: anon})
	s.Step("ready", replay.Req{Method: "GET", Path: "/api/ready", Auth: anon})
}
