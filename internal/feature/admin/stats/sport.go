package adminstats

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/ports"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/wire"
)

// sport is the sport tab: the sport statistics of the queues mapped to the wire (Kotlin AdminSportStatsService).
func (s *service) sport(ctx context.Context, adminID uuid.UUID, from, to *jsonx.LocalDate) (wire.AdminSportStats, error) {
	var out wire.AdminSportStats
	err := s.readTx(ctx, func(ctx context.Context) error {
		period, err := s.adminPeriod(ctx, adminID, from, to)
		if err != nil {
			return err
		}
		st, err := s.deps.Sport.Stats(ctx, period)
		if err != nil {
			return err
		}
		out = wire.AdminSportStats{
			From: period.From(), To: period.To(),
			Days:     make([]wire.AdminSportStatsDay, len(st.Days)),
			AutoSign: entryStats(st.AutoSign),
			FreeSign: entryStats(st.FreeSign),
			Subscriptions: wire.AdminSportSubscriptionStats{
				Active: st.Subscriptions.Active, Stopped: st.Subscriptions.Stopped,
				Created: st.Subscriptions.Created, Occurrences: st.Subscriptions.Occurrences,
			},
			Sections: make([]wire.AdminSportSectionStats, len(st.Sections)),
			Slots:    make([]wire.AdminSportSlotStats, len(st.Slots)),
		}
		for i, d := range st.Days {
			out.Days[i] = wire.AdminSportStatsDay{
				Date: d.Day, AutoSign: dayEntries(d.AutoSign), FreeSign: dayEntries(d.FreeSign), SignUps: d.SignUps,
			}
		}
		for i, sec := range st.Sections {
			out.Sections[i] = wire.AdminSportSectionStats{
				SectionName: sec.SectionName, AutoSignEntries: sec.AutoSignEntries, FreeSignEntries: sec.FreeSignEntries,
				Satisfied: sec.Satisfied, MedianWaitSeconds: sec.MedianWaitSeconds,
			}
		}
		for i, slot := range st.Slots {
			out.Slots[i] = wire.AdminSportSlotStats{
				Weekday: isoWeekday(slot.Weekday), TimeStart: fmt.Sprintf("%02d:%02d", slot.TimeStart.Hour, slot.TimeStart.Minute),
				Entries: slot.Entries, Satisfied: slot.Satisfied,
			}
		}
		return nil
	})
	return out, err
}

func dayEntries(d ports.SportDayEntries) wire.AdminSportDayEntries {
	return wire.AdminSportDayEntries{Created: d.Created, Satisfied: d.Satisfied}
}

func entryStats(e ports.SportEntryStats) wire.AdminSportEntryStats {
	return wire.AdminSportEntryStats{
		Created: e.Created, Outcomes: e.Outcomes, Timed: e.Waits.Timed,
		MedianSeconds: e.Waits.MedianSeconds, P90Seconds: e.Waits.P90Seconds,
	}
}

// isoWeekday is java.time.DayOfWeek.value: 1 for Monday to 7 for Sunday.
func isoWeekday(d time.Weekday) int {
	if d == time.Sunday {
		return 7
	}
	return int(d)
}
