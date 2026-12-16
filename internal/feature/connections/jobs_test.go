package connections

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/sched"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

type fakeLease struct {
	held     bool
	fenceErr error
	fenced   int
}

func (l *fakeLease) Held() bool { return l.held }

func (l *fakeLease) Fence(context.Context) error {
	l.fenced++
	return l.fenceErr
}

// The jobs keep the Kotlin schedule, run on the leader alone (the registry refresh on every instance) and act only
// while the lease holds: a lost lease does nothing, a failed fence rolls the decision back.
func TestJobsScheduleAndLease(t *testing.T) {
	h := newHarness(t)
	jobs := h.m.Jobs()
	want := []sched.Job{
		{Name: "connections.pairing-expiry", Cron: "15 * * * * *"},
		{Name: "connections.retention", Cron: "0 25 * * * *"},
		{Name: "connections.registry-refresh", Every: time.Minute, InitialDelay: time.Minute, Scope: sched.Local},
	}
	for i, j := range jobs {
		w := want[i]
		if j.Name != w.Name || j.Cron != w.Cron || j.Every != w.Every || j.InitialDelay != w.InitialDelay || j.Scope != w.Scope {
			t.Fatalf("job %+v", j)
		}
	}

	h.create(h.request(wire.ClientTypeMcp, "nas"))
	h.clock.Advance(3 * time.Minute)
	pending := func() int {
		return h.count("SELECT count(*) FROM connection_pair_challenges WHERE status = 'PENDING'")
	}
	lease := &fakeLease{}
	h.m.jobs.lease = lease
	must(t, h.m.jobs.expireChallenges(h.ctx))
	if pending() != 1 || lease.fenced != 0 {
		t.Fatalf("acted without the lease")
	}
	lease.held, lease.fenceErr = true, errors.New("fenced out")
	if err := h.m.jobs.expireChallenges(h.ctx); !errors.Is(err, lease.fenceErr) || pending() != 1 {
		t.Fatalf("a failed fence acted: %v", err)
	}
	lease.fenceErr = nil
	must(t, h.m.jobs.expireChallenges(h.ctx))
	if pending() != 0 || lease.fenced != 2 {
		t.Fatalf("pending %d fenced %d", pending(), lease.fenced)
	}
}
