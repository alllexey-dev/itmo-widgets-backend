package connections

import (
	"context"
	"fmt"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// Ports of the Kotlin ConnectionStatisticsTest: the aggregates over synthetic connections in 2032. Moscow is UTC+3:
// its day starts at 21:00 UTC.

func date(t testing.TB, s string) jsonx.LocalDate {
	t.Helper()
	d, err := jsonx.ParseLocalDate(s)
	must(t, err)
	return d
}

func period(t testing.TB, from, to string) stats.Period {
	t.Helper()
	p, err := stats.NewPeriod(date(t, from), date(t, to))
	must(t, err)
	return p
}

// perClient is every client, 0 unless given.
func perClient(given map[wire.ClientType]int64) map[wire.ClientType]int64 {
	out := map[wire.ClientType]int64{}
	for _, c := range clientTypes {
		out[c] = given[c]
	}
	return out
}

func (h *harness) readStats(p stats.Period) (ports.ConnectionStats, []ports.PairingFunnel, stats.FeatureUsage) {
	h.t.Helper()
	var s ports.ConnectionStats
	var funnel []ports.PairingFunnel
	var u stats.FeatureUsage
	must(h.t, h.db.InReadTx(h.ctx, func(ctx context.Context) error {
		var err error
		if s, err = h.m.admin.Stats(ctx, p); err != nil {
			return err
		}
		if funnel, err = h.m.admin.Pairing(ctx, p); err != nil {
			return err
		}
		u, err = h.m.Usage().Usage(ctx, p)
		return err
	}))
	return s, funnel, u
}

func (h *harness) syntheticConnection(user uuid.UUID, client wire.ClientType, created string, revoked *string) {
	h.t.Helper()
	at := func(s string) time.Time {
		v, err := time.Parse(time.RFC3339, s)
		must(h.t, err)
		return v
	}
	var revokedAt *time.Time
	if revoked != nil {
		v := at(*revoked)
		revokedAt = &v
	}
	_, err := h.db.Pool().Exec(h.ctx, `INSERT INTO connections (id, user_id, client, name, scopes, created_at, approved_at, revoked_at)
		VALUES ($1, $2, $3, 'Synthetic client', 'user', $4, $4, $5)`, uuid.New(), user, clientName(client), at(created), revokedAt)
	must(h.t, err)
}

func TestEmptyPeriodStats(t *testing.T) {
	h := newHarness(t)
	empty := period(t, "2032-07-01", "2032-07-02")
	s, _, u := h.readStats(empty)
	want := []ports.ConnectionStatsDay{
		{Day: date(t, "2032-07-01"), Created: perClient(nil), Revoked: perClient(nil)},
		{Day: date(t, "2032-07-02"), Created: perClient(nil), Revoked: perClient(nil)},
	}
	if !reflect.DeepEqual(s.Days, want) || *u.Events != 0 || len(u.Users) != 0 {
		t.Fatalf("stats %+v usage %+v", s.Days, u)
	}
}

func TestConnectionsPerClientByMoscowDay(t *testing.T) {
	h := newHarness(t)
	first, second, third := h.user(), h.user(), h.user()
	h.syntheticConnection(first, wire.ClientTypeWeb, "2032-03-01T10:00:00Z", nil)
	h.syntheticConnection(first, wire.ClientTypeAgent, "2032-02-29T21:00:00Z", ptr("2032-03-02T10:00:00Z"))
	h.syntheticConnection(second, wire.ClientTypeMcp, "2032-02-20T10:00:00Z", ptr("2032-03-01T20:59:59Z"))
	h.syntheticConnection(third, wire.ClientTypeWeb, "2032-03-02T21:00:00Z", nil)

	s, _, u := h.readStats(period(t, "2032-03-01", "2032-03-02"))
	want := []ports.ConnectionStatsDay{
		{Day: date(t, "2032-03-01"), Created: perClient(map[wire.ClientType]int64{wire.ClientTypeWeb: 1, wire.ClientTypeAgent: 1}),
			Revoked: perClient(map[wire.ClientType]int64{wire.ClientTypeMcp: 1})},
		{Day: date(t, "2032-03-02"), Created: perClient(nil), Revoked: perClient(map[wire.ClientType]int64{wire.ClientTypeAgent: 1})},
	}
	if !reflect.DeepEqual(s.Days, want) {
		t.Fatalf("stats %+v", s.Days)
	}
	if _, ok := u.Users[first]; *u.Events != 2 || len(u.Users) != 1 || !ok || h.m.Usage().Feature() != "CONNECTIONS" {
		t.Fatalf("usage %+v", u)
	}
}

func TestPairingFunnel(t *testing.T) {
	h := newHarness(t)
	step := func(day string, s ports.PairingStep, client string) metrics.DailyCounterKey {
		return metrics.DailyCounterKey{Day: date(t, day), Metric: pairingStepMetric, Dim1: string(s), Dim2: client}
	}
	must(t, metrics.NewDailyCounterStore(h.db).Add(h.ctx, map[metrics.DailyCounterKey]int64{
		step("2032-02-29", ports.PairingStepCreated, "WEB"):   100,
		step("2032-03-01", ports.PairingStepCreated, "WEB"):   5,
		step("2032-03-02", ports.PairingStepCreated, "WEB"):   2,
		step("2032-03-02", ports.PairingStepOpened, "WEB"):    6,
		step("2032-03-02", ports.PairingStepClaimed, "WEB"):   4,
		step("2032-03-01", ports.PairingStepExpired, "AGENT"): 1,
		step("2032-03-03", ports.PairingStepClaimed, "AGENT"): 100,
		// A client this build does not know is left out.
		step("2032-03-01", ports.PairingStepCreated, "DESKTOP"): 9,
	}))
	steps := func(given map[ports.PairingStep]int64) map[ports.PairingStep]int64 {
		out := map[ports.PairingStep]int64{}
		for _, s := range pairingSteps {
			out[s] = given[s]
		}
		return out
	}
	_, funnel, _ := h.readStats(period(t, "2032-03-01", "2032-03-02"))
	want := []ports.PairingFunnel{
		{Client: wire.ClientTypeAgent, Steps: steps(map[ports.PairingStep]int64{ports.PairingStepExpired: 1})},
		{Client: wire.ClientTypeMcp, Steps: steps(nil)},
		{Client: wire.ClientTypeWeb, Steps: steps(map[ports.PairingStep]int64{ports.PairingStepCreated: 7,
			ports.PairingStepOpened: 6, ports.PairingStepClaimed: 4})},
		{Client: wire.ClientTypeApp, Steps: steps(nil)},
	}
	if !reflect.DeepEqual(funnel, want) {
		t.Fatalf("funnel %+v", funnel)
	}
	// Before any counter: every client with zeros.
	_, funnel, _ = h.readStats(period(t, "2032-07-01", "2032-07-02"))
	for i, f := range funnel {
		if f.Client != clientTypes[i] || !reflect.DeepEqual(f.Steps, steps(nil)) {
			t.Fatalf("empty funnel %s", fmt.Sprint(funnel))
		}
	}
}

// Ports of the Kotlin ClientAccessServiceTest: client kinds are switched per Backend, not per user.
func TestAccessSwitches(t *testing.T) {
	on := func(agent, mcp bool, client wire.ClientType) bool {
		cfg := testConfig()
		cfg.AgentEnabled, cfg.MCPEnabled = agent, mcp
		return access{cfg: cfg}.enabled(client)
	}
	if !on(true, true, wire.ClientTypeAgent) || on(false, true, wire.ClientTypeAgent) {
		t.Fatal("agent switch")
	}
	if !on(false, true, wire.ClientTypeMcp) || on(true, false, wire.ClientTypeMcp) {
		t.Fatal("mcp switch")
	}
	if !on(false, false, wire.ClientTypeWeb) || !on(false, false, wire.ClientTypeApp) {
		t.Fatal("web and app have no switch")
	}
}
