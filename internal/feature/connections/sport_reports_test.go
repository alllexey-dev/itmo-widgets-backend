package connections

import (
	"context"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

func TestAgentRejectionAuthorisationUsesCurrentConnectionAndEvent(t *testing.T) {
	h := newHarness(t)
	owner := h.user()
	token, id := h.connect(owner, wire.ClientTypeAgent, wire.ConnectionScopeSport)
	agent := h.resolve(token)
	const key = "sport-free:11:1"
	const typ = wire.SportFreeSignLessonsPayloadType
	reserved := h.clock.Now()
	check := func(want bool) {
		t.Helper()
		must(t, h.db.InTx(h.ctx, func(ctx context.Context) error {
			ok, err := h.m.CanReportSport(ctx, owner, id, agent.ApprovedAt, reserved, key, typ)
			if err == nil && ok != want {
				t.Errorf("can report: %v, want %v", ok, want)
			}
			return err
		}))
	}
	_, err := h.m.poller.poll(h.ctx, agent, 0, 0, "ok")
	must(t, err)
	check(false)
	_, err = h.m.events.Append(h.ctx, owner, typ, key, wire.SportFreeSignLessonsPayload{}, reserved.Add(time.Minute))
	must(t, err)
	check(true)
	h.clock.Advance(time.Minute)
	check(false)
	h.clock.Set(reserved)
	_, err = h.m.service.updateScopes(h.ctx, owner, id, []wire.ConnectionScope{wire.ConnectionScopeFriendsRead}, true)
	must(t, err)
	check(false)
	_, err = h.m.service.updateScopes(h.ctx, owner, id, []wire.ConnectionScope{wire.ConnectionScopeSport}, true)
	must(t, err)
	check(true)
	must(t, h.m.service.itmoClosed(h.ctx, owner, id))
	check(false)
}
