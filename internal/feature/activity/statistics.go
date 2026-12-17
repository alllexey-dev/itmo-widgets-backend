package activity

import (
	"context"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/db"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/stats"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
)

const (
	maxCohorts     = 26
	retentionWeeks = 12
	historyDays    = 90
	// NightlyCron writes yesterday's people row, next to the clients rollup (Europe/Moscow).
	NightlyCron = "0 20 0 * * *"
)

// LastSeen is the one definition of a user's last activity: the latest of the last request of any of their clients
// (hour precision), the last registration of any of their devices and the last use of any of their connections. A
// user of Android 2.2 or older, which sends neither X-Client nor X-App-Version, is seen only when its device
// registers. Each part belongs to the feature that records it (docs/contracts/clients.md#people).
type LastSeen struct {
	db          *db.DB
	clients     ports.ClientLastSeen
	devices     ports.DeviceLastLogin
	connections ports.ConnectionLastUsed
}

var _ ports.UserLastSeen = (*LastSeen)(nil)

// LastSeen is the user's last activity; false when nothing was ever recorded.
func (l *LastSeen) LastSeen(ctx context.Context, userID uuid.UUID) (time.Time, bool, error) {
	var latest time.Time
	found := false
	err := l.db.InReadTx(ctx, func(ctx context.Context) error {
		for _, part := range []func(context.Context, uuid.UUID) (time.Time, bool, error){
			l.clients.LastSeen, l.devices.LastLogin, l.connections.LastUsed,
		} {
			at, ok, err := part(ctx, userID)
			if err != nil {
				return err
			}
			if ok && (!found || at.After(latest)) {
				latest, found = at, true
			}
		}
		return nil
	})
	return latest, found, err
}

// all is the last activity of every user with one, in three queries.
func (l *LastSeen) all(ctx context.Context) (map[uuid.UUID]time.Time, error) {
	latest := map[uuid.UUID]time.Time{}
	err := l.db.InReadTx(ctx, func(ctx context.Context) error {
		for _, part := range []func(context.Context) (map[uuid.UUID]time.Time, error){
			l.clients.LastSeenByUser, l.devices.LastLoginByUser, l.connections.LastUsedByUser,
		} {
			byUser, err := part(ctx)
			if err != nil {
				return err
			}
			for id, at := range byUser {
				if prev, ok := latest[id]; !ok || at.After(prev) {
					latest[id] = at
				}
			}
		}
		return nil
	})
	return latest, err
}

// activeOf are the counts as of now over the last activity of every person.
func activeOf(seen map[uuid.UUID]time.Time, now time.Time) ports.ActivePeople {
	var a ports.ActivePeople
	for _, at := range seen {
		if !at.Before(now.Add(-day)) {
			a.Active1d++
		}
		if !at.Before(now.Add(-week)) {
			a.Active7d++
		}
		if !at.Before(now.Add(-month)) {
			a.Active30d++
		}
	}
	return a
}

// Statistics is who is active, by people rather than clients: the counts by last activity, their nightly history and
// the retention of registration cohorts (docs/contracts/clients.md#people). Counts only; the one set of accounts it
// returns is for a caller that groups them its own way and never leaves Backend.
type Statistics struct {
	db       *db.DB
	store    *store
	lastSeen *LastSeen
	users    ports.UserAccounts
	clock    clock.Clock
}

var _ ports.PeopleStatistics = (*Statistics)(nil)

// People are the figures as of now, with one cohort per registration week whose Monday is a day of period, the
// latest maxCohorts of them, oldest first. A cohort is the accounts registered in its week, as the users feature
// defines an account: a deleted one leaves its cohort. Reads every user's last activity once.
func (s *Statistics) People(ctx context.Context, period stats.Period) (ports.PeopleStats, error) {
	var out ports.PeopleStats
	err := s.db.InReadTx(ctx, func(ctx context.Context) error {
		now := s.clock.Now()
		seen, err := s.lastSeen.all(ctx)
		if err != nil {
			return err
		}
		weeks := cohortWeeks(period)
		members, err := s.members(ctx, weeks)
		if err != nil {
			return err
		}
		history, err := s.store.daysSince(ctx, dayOf(now).AddDays(-historyDays))
		if err != nil {
			return err
		}
		classic, err := s.classicRetention(ctx, weeks, members, now)
		if err != nil {
			return err
		}
		retention := make([]ports.RetentionCohort, 0, len(weeks))
		for _, w := range weeks {
			retention = append(retention, retentionOf(w, members[w], seen, now))
		}
		active30 := map[uuid.UUID]struct{}{}
		for id, at := range seen {
			if !at.Before(now.Add(-month)) {
				active30[id] = struct{}{}
			}
		}
		if history == nil {
			history = []ports.PeopleDay{}
		}
		out = ports.PeopleStats{
			Active: activeOf(seen, now), History: history, Retention: retention, ClassicRetention: classic,
			ActiveIn30Days: active30,
		}
		return nil
	})
	return out, err
}

// cohortWeeks are the Mondays of period, the latest maxCohorts of them.
func cohortWeeks(period stats.Period) []jsonx.LocalDate {
	var weeks []jsonx.LocalDate
	for w := firstWeekFrom(period.From()); !w.After(period.To()); w = w.AddDays(7) {
		weeks = append(weeks, w)
	}
	if len(weeks) > maxCohorts {
		weeks = weeks[len(weeks)-maxCohorts:]
	}
	return weeks
}

// members are the accounts of each cohort week with their registration times.
func (s *Statistics) members(ctx context.Context, weeks []jsonx.LocalDate) (map[jsonx.LocalDate]map[uuid.UUID]time.Time, error) {
	out := map[jsonx.LocalDate]map[uuid.UUID]time.Time{}
	if len(weeks) == 0 {
		return out, nil
	}
	registered, err := s.users.Registrations(ctx, startOf(weeks[0]), startOf(weeks[len(weeks)-1].AddDays(7)))
	if err != nil {
		return nil, err
	}
	for id, at := range registered {
		w := weekOf(at)
		if out[w] == nil {
			out[w] = map[uuid.UUID]time.Time{}
		}
		out[w][id] = at
	}
	return out, nil
}

// retentionOf has retained[n-1] for the n weeks that passed since the end of the cohort week, so its youngest account
// lived them.
func retentionOf(w jsonx.LocalDate, members map[uuid.UUID]time.Time, seen map[uuid.UUID]time.Time, now time.Time) ports.RetentionCohort {
	days := int64(now.Sub(startOf(w.AddDays(7))) / day)
	lived := max(days, 0) / 7
	retained := []int64{}
	for n := int64(1); n <= min(lived, retentionWeeks); n++ {
		var count int64
		for id, registeredAt := range members {
			if last, ok := seen[id]; ok && !last.Before(registeredAt.Add(time.Duration(n)*week)) {
				count++
			}
		}
		retained = append(retained, count)
	}
	return ports.RetentionCohort{WeekStart: w, Size: int64(len(members)), Retained: retained}
}

// classicRetention has active[n] for every finished week from the cohort week on; nil before the first collected
// week.
func (s *Statistics) classicRetention(ctx context.Context, weeks []jsonx.LocalDate, members map[jsonx.LocalDate]map[uuid.UUID]time.Time, now time.Time) ([]ports.ClassicCohort, error) {
	out := []ports.ClassicCohort{}
	if len(weeks) == 0 {
		return out, nil
	}
	current := weekOf(now)
	collectedFrom, collected, err := s.store.firstWeek(ctx)
	if err != nil {
		return nil, err
	}
	cohortOf := map[uuid.UUID]jsonx.LocalDate{}
	for w, accounts := range members {
		for id := range accounts {
			cohortOf[id] = w
		}
	}
	counts, err := s.store.countByCohort(ctx, cohortOf)
	if err != nil {
		return nil, err
	}
	for _, cohort := range weeks {
		finished := max(daysBetween(cohort, current)/7, 0)
		active := make([]*int64, 0, finished)
		for n := 0; n < finished; n++ {
			w := cohort.AddDays(7 * n)
			if !collected || w.Before(collectedFrom) {
				active = append(active, nil)
				continue
			}
			c := counts[cohortWeek{cohort, w}]
			active = append(active, &c)
		}
		out = append(out, ports.ClassicCohort{WeekStart: cohort, Size: int64(len(members[cohort])), Active: active})
	}
	return out, nil
}

// Nightly writes yesterday's (Moscow) stats_people_daily row from the last activity as of now. The windows end at the
// moment of the run, so a rerun later in the day would count other people: the first row of a day stays and a rerun
// changes nothing.
func (s *Statistics) Nightly(ctx context.Context) error {
	now := s.clock.Now()
	seen, err := s.lastSeen.all(ctx)
	if err != nil {
		return err
	}
	_, err = s.store.insertDay(ctx, dayOf(now).AddDays(-1), activeOf(seen, now))
	return err
}
