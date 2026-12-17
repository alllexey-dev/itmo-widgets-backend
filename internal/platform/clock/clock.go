// Package clock is the one source of time. Feature code never calls time.Now: it takes a Clock, so tests can move
// time and so every day, week and cron is computed in Europe/Moscow.
package clock

import (
	"time"
	_ "time/tzdata" // the image has no zoneinfo

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// Moscow is the zone of academic time: counter days, statistics periods, cron schedules.
var Moscow = mustLoad("Europe/Moscow")

func mustLoad(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

// Clock tells the current time.
type Clock interface {
	// Now is the current instant, in Europe/Moscow, truncated to microseconds: the precision PostgreSQL keeps, so a
	// value answered before it is stored equals the value read back.
	Now() time.Time
}

// System is the wall clock.
type System struct{}

func (System) Now() time.Time { return time.Now().In(Moscow).Truncate(time.Microsecond) }

// Today is the Europe/Moscow date of the clock's instant.
func Today(c Clock) jsonx.LocalDate { return jsonx.DateOf(c.Now().In(Moscow)) }
