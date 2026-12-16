package replay

import (
	"context"
	"fmt"
	"net/http"
	"time"
)

// RestartBackends stops both backends gracefully and starts them again, Kotlin first. Stopping is what makes both
// write their pending daily counters (each flushes on shutdown, otherwise once a minute on its own phase), and each
// writes nothing more until a minute after its start: a scenario reads the statistics right after this and sees the
// same counts on both sides. In-memory state of the backends (rate limits, caches) is gone afterwards.
//
// The readiness probes match stand.sh reset: Kotlin is polled on /api/app/version-info (it does not listen before its
// migrations, so only the one answered probe is counted), Go on /api/health (never counted), then Go gets one
// /api/app/version-info too, so the counters of the two stay equal.
func (s *S) RestartBackends() {
	r := s.r
	ctx := context.Background()
	if _, err := dockerCompose(ctx, r.opt.Stand, "--profile", "backends", "stop", "kotlin", "go"); err != nil {
		s.failf("restart: %v", err)
		return
	}
	r.client.CloseIdleConnections()
	for _, b := range []struct{ service, probe string }{
		{"kotlin", r.base[Kotlin] + "/api/app/version-info"},
		{"go", r.base[Go] + "/api/health"},
	} {
		if _, err := dockerCompose(ctx, r.opt.Stand, "--profile", "backends", "start", b.service); err != nil {
			s.failf("restart: %v", err)
			return
		}
		if err := r.waitOK(b.probe, 4*time.Minute); err != nil {
			s.failf("restart: %s: %v", b.service, err)
			return
		}
	}
	if err := r.waitOK(r.base[Go]+"/api/app/version-info", 10*time.Second); err != nil {
		s.failf("restart: go: %v", err)
	}
}

// waitOK polls url until it answers 200; refused connections and other answers are retried every second.
func (r *Runner) waitOK(url string, limit time.Duration) error {
	deadline := time.Now().Add(limit)
	client := &http.Client{Timeout: 5 * time.Second}
	for {
		resp, err := client.Get(url)
		if err == nil {
			_ = resp.Body.Close()
			if resp.StatusCode == http.StatusOK {
				return nil
			}
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("%s did not answer 200 in %s", url, limit)
		}
		time.Sleep(time.Second)
	}
}
