package app

import (
	"fmt"
	"strings"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/config"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/pgtest"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// switchOff turns module name off: its FEATURE_<NAME>_ENABLED, or the switch of its own for the three that have one.
func switchOff(cfg *config.Config, name string) string {
	switch name {
	case "ai_summary":
		cfg.AISummary.Enabled = false
		return "AI_SUMMARY_ENABLED=false"
	case "reviews_sync":
		cfg.ReviewsSync.Enabled = false
		return "REVIEWS_SYNC_ENABLED=false"
	case "sheets":
		cfg.SheetRules.Enabled = false
		return "SHEET_RULES_ENABLED=false"
	}
	cfg.SetFeature(name, false)
	return config.FeatureEnv(name) + "=false"
}

// Each module switched off in turn, the others on against the fakes: the process starts and becomes active, says
// which module is off and why, the routes of the other modules answer (the admin pages included, their read ports
// being real or stood in), the routes of the off module are gone, and every remaining job runs a tick without an
// error. The stand-ins of standins.go are what keeps the neighbours of an off module working.
func TestEachModuleOff(t *testing.T) {
	routes := []struct {
		module, method, path string
		anonymous            bool
	}{
		{"app", "GET", "/api/app/version", true},
		{"users", "GET", "/api/users/me/privacy", false},
		{"social", "GET", "/api/friends", false},
		{"schedule", "GET", "/api/schedule/friends?date=2026-09-21", false},
		{"moderation", "GET", "/api/moderation/cases", false},
		{"connections", "GET", "/api/users/me/devices", false},
		{"services", "GET", "/api/nav", true},
		{"admin", "GET", "/api/admin/services", false},
		{"admin", "GET", "/api/admin/dashboard", false},
		{"admin", "GET", fmt.Sprintf("/api/admin/users?query=%d", ownerISU), false},
		{"admin", "GET", fmt.Sprintf("/api/admin/users/%d", ownerISU), false},
		{"admin", "GET", "/api/admin/system/credentials", false},
		{"admin", "GET", "/api/admin/system/sport", false},
		{"admin", "GET", "/api/admin/stats/audience", false},
		{"admin", "GET", "/api/admin/stats/features", false},
		{"admin", "GET", "/api/admin/audit", false},
		{"admin", "GET", "/api/admin/friends/graph", false},
		{"admin", "GET", "/api/admin/moderation/cases", false},
	}
	for _, w := range wirings {
		t.Run(w.name, func(t *testing.T) {
			o := newOutside(t)
			url := pgtest.URL(t)
			var reason string
			p := startProcess(t, o, url, func(cfg *config.Config) { reason = switchOff(cfg, w.name) })

			off := o.logs.lines("INFO module off module=" + w.name + " ")
			if len(off) != 1 || !strings.HasSuffix(off[0], "reason="+reason) {
				t.Fatalf("startup log %q, want reason=%s", off, reason)
			}
			if got := len(o.logs.lines("INFO module on ")); got != len(wirings)-1 {
				t.Fatalf("%d modules on, want %d", got, len(wirings)-1)
			}

			enroll(t, p.d, ownerISU)
			admin := enroll(t, p.d, moderatorISU)
			exec(t, p.d, `INSERT INTO user_roles (user_id, role, granted_at) VALUES ($1, 'ADMIN', now())`, admin)
			for _, r := range routes {
				var headers []string
				if !r.anonymous {
					headers = append(headers, bearer(t, o, moderatorISU))
				}
				got := p.http.do(r.method, r.path, "", headers...)
				switch {
				case r.module == w.name && got.status != 404:
					t.Errorf("%s %s of the off module: %d %s, want 404", r.method, r.path, got.status, got.body)
				case r.module != w.name && got.status != 200:
					t.Errorf("%s %s: %d %s, want 200", r.method, r.path, got.status, got.body)
				}
			}

			for _, j := range p.Jobs() {
				p.runJob(t, j.Name)
			}
			if err := p.stop(t); err != nil {
				t.Fatal(err)
			}
			if errs := o.logs.lines("ERROR"); len(errs) != 0 {
				t.Fatalf("errors logged:\n%s", strings.Join(errs, "\n"))
			}
		})
	}
}

func TestCheckRequestPortFollowsThePushSwitch(t *testing.T) {
	for _, enabled := range []bool{false, true} {
		t.Run(fmt.Sprint(enabled), func(t *testing.T) {
			o := newOutside(t)
			p := startProcess(t, o, pgtest.URL(t), func(cfg *config.Config) { cfg.SetFeature("push", enabled) })
			id := enroll(t, p.d, ownerISU)
			exec(t, p.d, `INSERT INTO push_devices (id, user_id, fcm_token, device_name, last_login)
				VALUES (gen_random_uuid(), $1, 'synthetic-owner-token', 'Synthetic phone', now())`, id)
			sender := provided[ports.CheckRequestSender](p.App)
			if sender == nil {
				t.Fatal("no port")
			}
			if err := sender.SendCheckRequest(t.Context(), id, []wire.CheckKind{wire.CheckKindQR}); err != nil {
				t.Fatal(err)
			}
			if got := len(o.pushed()); got != map[bool]int{true: 1, false: 0}[enabled] {
				t.Fatalf("push enabled=%v, got %d checks", enabled, got)
			}
		})
	}
}
