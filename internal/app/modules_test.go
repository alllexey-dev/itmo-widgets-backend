package app

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/httpx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/module"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/contract"
)

// switchProbe is a module with one route, one Leader job and one hook.
func switchProbe(hooked *atomic.Int32) *probe {
	return &probe{
		name: "switch_probe",
		routes: func(r *httpx.Router) {
			r.Handle("GET /api/switch-probe/ping", func(w http.ResponseWriter, _ *http.Request) error {
				w.WriteHeader(http.StatusNoContent)
				return nil
			})
		},
		jobs:  []sched.Job{{Name: "switch_probe.tick", Cron: "0 0 * * * *", Run: func(context.Context) error { return nil }}},
		hooks: []httpx.Hook{func(*http.Request) { hooked.Add(1) }},
	}
}

func jobNames(a *App) []string {
	var names []string
	for _, j := range a.Jobs() {
		names = append(names, j.Name)
	}
	return names
}

func TestFeatureSwitch(t *testing.T) {
	for _, on := range []bool{true, false} {
		name := map[bool]string{true: "on", false: "off"}[on]
		t.Run(name, func(t *testing.T) {
			w := newWorld(t)
			w.users.Enroll(enrolledISU)
			var hooked atomic.Int32
			cfg := testConfig(t, noDatabase, "n-test")
			cfg.SetFeature("switch_probe", on)
			a := build(t, cfg, w.options(cfg, Options{Modules: []module.Module{switchProbe(&hooked)}}))
			h := a.Handler()
			bearer := w.realm.Bearer(t, enrolledISU, "phone")

			anonymous := call{method: "GET", path: "/api/switch-probe/ping"}.do(h)
			authenticated := call{method: "GET", path: "/api/switch-probe/ping", bearer: bearer}.do(h)
			registered := slices.ContainsFunc(a.Routes(), func(r httpx.Route) bool { return r.Module == "switch_probe" })
			scheduled := slices.Contains(jobNames(a), "switch_probe.tick")

			if anonymous.Code != 401 {
				t.Fatalf("anonymous: %d", anonymous.Code)
			}
			if err := contract.Equal(unauthorized, anonymous.Body.Bytes()); err != nil {
				t.Fatal(err)
			}
			if on {
				if authenticated.Code != 204 || !registered || !scheduled || hooked.Load() != 1 {
					t.Fatalf("on: status %d, route %v, job %v, hooks %d", authenticated.Code, registered, scheduled, hooked.Load())
				}
				return
			}
			if authenticated.Code != 404 || registered || scheduled || hooked.Load() != 0 {
				t.Fatalf("off: status %d, route %v, job %v, hooks %d", authenticated.Code, registered, scheduled, hooked.Load())
			}
			if err := contract.Equal(unhandled, authenticated.Body.Bytes()); err != nil {
				t.Fatal(err)
			}
			state := a.Modules()[len(a.Modules())-1]
			if state.Name != "switch_probe" || state.Enabled || state.Switch != "FEATURE_SWITCH_PROBE_ENABLED" {
				t.Fatalf("state %+v", state)
			}
		})
	}
}

// The modules whose switch predates FEATURE_<NAME>_ENABLED stay registered and name their own switch.
func TestOwnSwitchesWin(t *testing.T) {
	cfg := testConfig(t, noDatabase, "n-test")
	for _, name := range []string{"ai_summary", "reviews_sync", "sheets", "users"} {
		cfg.SetFeature(name, false)
	}
	a := build(t, cfg, newWorld(t).options(cfg, Options{}))
	want := map[string]ModuleState{
		"ai_summary":   {Name: "ai_summary", Enabled: true, Switch: "AI_SUMMARY_ENABLED"},
		"reviews_sync": {Name: "reviews_sync", Enabled: true, Switch: "REVIEWS_SYNC_ENABLED"},
		"sheets":       {Name: "sheets", Enabled: true, Switch: "SHEET_RULES_ENABLED"},
		"users":        {Name: "users", Enabled: false, Switch: "FEATURE_USERS_ENABLED"},
	}
	for _, m := range a.Modules() {
		if w, ok := want[m.Name]; ok && m != w {
			t.Fatalf("%+v, want %+v", m, w)
		}
	}
}

// A FEATURE_<NAME>_ENABLED that names no module, or a module with its own switch, is a warning, one per variable.
func TestSwitchesThatNameNoModuleAreWarnedAbout(t *testing.T) {
	cfg := testConfig(t, noDatabase, "n-test")
	cfg.SetFeature("user", false)
	cfg.SetFeature("sport_queue", true)
	cfg.SetFeature("ai_summary", true)
	cfg.SetFeature("links", false)
	var out bytes.Buffer
	log := slog.New(slog.NewTextHandler(&out, &slog.HandlerOptions{Level: slog.LevelWarn}))
	build(t, cfg, newWorld(t).options(cfg, Options{Log: log}))
	var got []string
	for line := range strings.Lines(out.String()) {
		got = append(got, strings.TrimSpace(line[strings.Index(line, "level="):]))
	}
	want := []string{
		`level=WARN msg="feature switch ignored: this module has its own" variable=FEATURE_AI_SUMMARY_ENABLED use=AI_SUMMARY_ENABLED`,
		`level=WARN msg="feature switch matches no module" variable=FEATURE_SPORT_QUEUE_ENABLED`,
		`level=WARN msg="feature switch matches no module" variable=FEATURE_USER_ENABLED`,
	}
	if !slices.Equal(got, want) {
		t.Fatalf("warnings:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

// The 19 real modules, each built by its own wire file, all on by default.
func TestRealModules(t *testing.T) {
	want := []string{
		"activity", "admin", "ai_summary", "app", "clients", "connections", "credentials", "isu_verification",
		"links", "moderation", "push", "reviews", "reviews_sync", "schedule", "sheets", "social", "sport",
		"sport_automation", "users",
	}
	cfg := testConfig(t, noDatabase, "n-test")
	a := build(t, cfg, newWorld(t).options(cfg, Options{}))
	var names []string
	for _, m := range a.Modules() {
		if !m.Enabled {
			t.Fatalf("%s is off by default", m.Name)
		}
		names = append(names, m.Name)
		if _, err := os.Stat("wire_" + m.Name + ".go"); err != nil {
			t.Fatalf("module %s has no wire file: %v", m.Name, err)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, want) {
		t.Fatalf("modules %v, want %v", names, want)
	}
	if len(wirings) != len(want) {
		t.Fatalf("%d wirings", len(wirings))
	}
	// The platform's own jobs, both in every process, next to the jobs of the modules.
	platform := map[string]bool{"metrics.flush": true, "auth.azp-counts": true}
	found := 0
	for _, j := range a.Jobs() {
		if platform[j.Name] {
			found++
			if j.Scope != sched.Local {
				t.Fatalf("job %s is %s", j.Name, j.Scope)
			}
		}
	}
	if found != len(platform) {
		t.Fatalf("jobs %v", jobNames(a))
	}
}
