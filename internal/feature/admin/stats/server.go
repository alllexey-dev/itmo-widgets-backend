package adminstats

import (
	"context"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/metrics"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// server is the server tab over the daily counters: it zero-fills the daily series of the HTTP figures, the pushes
// and the My ITMO calls (Kotlin AdminServerStatsService).
func (s *service) server(ctx context.Context, adminID uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminServerStats, error) {
	var out wire.AdminServerStats
	err := s.readTx(ctx, func(ctx context.Context) error {
		period, err := s.adminPeriod(ctx, adminID, from, to)
		if err != nil {
			return err
		}
		http, err := s.deps.HTTP.Stats(ctx, period)
		if err != nil {
			return err
		}
		push, err := s.deps.Push.Stats(ctx, period)
		if err != nil {
			return err
		}
		myItmo, err := s.deps.Credentials.MyItmoStats(ctx, period)
		if err != nil {
			return err
		}
		requests, err := period.ZeroFilled(http.Requests)
		if err != nil {
			return err
		}
		errors5xx, err := period.ZeroFilled(http.Errors5xx)
		if err != nil {
			return err
		}
		latency := make(map[jsonx.LocalDate]metrics.DayLatency, len(http.Latency))
		for _, l := range http.Latency {
			latency[l.Day] = l
		}
		calls, err := period.ZeroFilled(myItmo.Calls)
		if err != nil {
			return err
		}
		failures, err := period.ZeroFilled(myItmo.Failures)
		if err != nil {
			return err
		}
		sent, err := period.ZeroFilled(push.Sent)
		if err != nil {
			return err
		}
		failed, err := period.ZeroFilled(push.Failed)
		if err != nil {
			return err
		}
		tokenGone, err := period.ZeroFilled(push.TokenGone)
		if err != nil {
			return err
		}
		collectedSince, err := s.deps.Counters.FirstDay(ctx)
		if err != nil {
			return err
		}

		days := period.Days()
		out = wire.AdminServerStats{
			From: period.From(), To: period.To(), CollectedSince: collectedSince,
			Days:   make([]wire.AdminServerDay, len(days)),
			Routes: make([]wire.AdminRouteStats, 0, len(http.Routes)),
			MyItmo: make([]wire.AdminUpstreamStats, 0, len(myItmo.Operations)),
			Push:   make([]wire.AdminPushStats, 0, len(push.Types)),
		}
		for i, day := range days {
			d := wire.AdminServerDay{
				Date: day, Requests: requests[i].Count, Errors5xx: errors5xx[i].Count,
				MyItmoCalls: calls[i].Count, MyItmoFailures: failures[i].Count,
				PushSent: sent[i].Count, PushFailed: failed[i].Count, PushTokenGone: tokenGone[i].Count,
			}
			if l, ok := latency[day]; ok {
				d.P50Millis, d.P95Millis = l.P50Millis, l.P95Millis
			}
			out.Days[i] = d
		}
		for _, r := range http.Routes {
			out.Routes = append(out.Routes, wire.AdminRouteStats{
				Group: r.Group, Requests: r.Requests, Errors4xx: r.Errors4xx, Errors5xx: r.Errors5xx,
				P50Millis: r.P50Millis, P95Millis: r.P95Millis,
			})
		}
		for _, op := range myItmo.Operations {
			out.MyItmo = append(out.MyItmo, wire.AdminUpstreamStats{Operation: op.Operation, Calls: op.Calls, Failures: op.Failures})
		}
		for _, t := range push.Types {
			out.Push = append(out.Push, wire.AdminPushStats{
				Type: t.Type, Sent: t.Outcomes[ports.PushOutcomeSent], Failed: t.Outcomes[ports.PushOutcomeFailed],
				TokenGone: t.Outcomes[ports.PushOutcomeTokenGone], NoDevice: t.Outcomes[ports.PushOutcomeNoDevice],
			})
		}
		return nil
	})
	return out, err
}
