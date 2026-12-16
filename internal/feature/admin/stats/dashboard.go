package adminstats

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/client"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// dashboardDays is the length of the daily series of the dashboard, ending today in Moscow.
const dashboardDays = 30

// dashboard is the admin-only totals and 30 daily points; every figure is an aggregate query, no rows are loaded
// (Kotlin AdminDashboardService). The rolling windows end now; the days are Europe/Moscow.
func (s *service) dashboard(ctx context.Context, adminID uuid.UUID) (wire.AdminDashboard, error) {
	var out wire.AdminDashboard
	err := s.readTx(ctx, func(ctx context.Context) error {
		if err := s.deps.Roles.RequireAdmin(ctx, adminID); err != nil {
			return err
		}
		now := s.deps.Clock.Now()
		week := now.Add(-7 * 24 * time.Hour)
		linkStatuses, err := s.deps.Links.CountByOwnerStatus(ctx)
		if err != nil {
			return err
		}
		platforms, err := s.deps.Push.CountByPlatform(ctx)
		if err != nil {
			return err
		}
		var t wire.AdminDashboardTotals
		if t.Users, err = s.deps.Users.Accounts(ctx); err != nil {
			return err
		}
		if t.NewUsers7d, err = s.deps.Users.CreatedSince(ctx, week); err != nil {
			return err
		}
		if t.ActiveDevices7d, err = s.deps.Push.CountByLastLoginSince(ctx, week); err != nil {
			return err
		}
		if t.ActiveDevices30d, err = s.deps.Push.CountByLastLoginSince(ctx, now.Add(-30*24*time.Hour)); err != nil {
			return err
		}
		t.DevicesByPlatform = everyKey[client.AppPlatform](platforms)
		if t.WebSessions7d, err = s.deps.Connections.CountCreatedSince(ctx, wire.ClientTypeWeb, week); err != nil {
			return err
		}
		if t.Friendships, err = s.deps.Social.CountByStatus(ctx, ports.FriendshipStatusAccepted); err != nil {
			return err
		}
		t.Links = everyKey[wire.SubjectLinkStatus](linkStatuses)
		if t.OpenCases, err = s.deps.Moderation.CountCasesByStatus(ctx, wire.ModerationCaseStatusOpen); err != nil {
			return err
		}
		if t.ActiveAutoSignEntries, err = s.deps.Sport.CountActiveAuto(ctx); err != nil {
			return err
		}
		if t.ActiveFreeSignEntries, err = s.deps.Sport.CountActiveFree(ctx); err != nil {
			return err
		}

		today := jsonx.DateOf(now.In(stats.Zone))
		first := today.AddDays(-(dashboardDays - 1))
		from := first.In(stats.Zone)
		period, err := stats.NewPeriod(first, today)
		if err != nil {
			return err
		}
		growth, err := s.deps.Users.Growth(ctx, period)
		if err != nil {
			return err
		}
		newUsers := map[jsonx.LocalDate]int64{}
		for _, c := range growth.Created {
			newUsers[c.Day] = c.Count
		}
		lastLogins, err := s.deps.Push.CountLastLoginPerDay(ctx, from, stats.Zone.String())
		if err != nil {
			return err
		}
		activeDevices, err := byDay(lastLogins)
		if err != nil {
			return err
		}
		createdPerDay, err := s.deps.Links.CountCreatedPerDay(ctx, from, stats.Zone.String())
		if err != nil {
			return err
		}
		createdLinks, err := byDay(createdPerDay)
		if err != nil {
			return err
		}
		days := make([]wire.AdminDashboardDay, dashboardDays)
		for i := range days {
			date := first.AddDays(i)
			days[i] = wire.AdminDashboardDay{Date: date, NewUsers: newUsers[date], ActiveDevices: activeDevices[date], CreatedLinks: createdLinks[date]}
		}
		out = wire.AdminDashboard{Totals: t, Days: days}
		return nil
	})
	return out, err
}

// everyKey is the counts by label with every value of the enum E a key, 0 for one without a row.
func everyKey[E interface {
	~string
	EnumValues() []string
}](counts []ports.LabelCount) map[E]int64 {
	byLabel := make(map[string]int64, len(counts))
	for _, c := range counts {
		byLabel[c.Label] = c.Total
	}
	var zero E
	out := map[E]int64{}
	for _, v := range zero.EnumValues() {
		out[E(v)] = byLabel[v]
	}
	return out
}

// byDay reads labels that are days; an unreadable one is a provider bug (500, as LocalDate.parse failed).
func byDay(counts []ports.LabelCount) (map[jsonx.LocalDate]int64, error) {
	out := make(map[jsonx.LocalDate]int64, len(counts))
	for _, c := range counts {
		day, err := jsonx.ParseLocalDate(c.Label)
		if err != nil {
			return nil, fmt.Errorf("adminstats: the day label %q: %w", c.Label, err)
		}
		out[day] = c.Total
	}
	return out, nil
}
