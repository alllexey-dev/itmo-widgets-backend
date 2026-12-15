// Package stats holds what every statistics answer shares, a port of the Kotlin platform/stats package: the period
// of an answer, a daily series, the feature-use rows the features register, and the SQL side of a period.
//
// Rules:
//
//   - A Period is the Europe/Moscow calendar days From to To, both inclusive, at most MaxDays of them. A value of
//     Period is always valid: it is made only by NewPeriod, Requested and RequestedQuery.
//   - A request names it with the optional query parameters `from` and `to` (YYYY-MM-DD). `to` defaults to today
//     in Moscow, `from` to `to` minus 29 days. A date that cannot be read is 400 invalid_request "Invalid request
//     parameter"; `to` after today, `from` after `to` and more than MaxDays days are 400 invalid_request_data with
//     the Kotlin texts.
//   - A query selects its rows by [Start, EndExclusive) and groups them into days of Zone; a daily series has no
//     row for a day without any, and ZeroFilled turns it into one row per day of the period.
//   - Days, weeks and periods are Moscow; instants are zone-free.
package stats

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// Zone is the zone of a statistics day.
var Zone = clock.Moscow

const (
	// DefaultDays is the length of the default period: today and the 29 days before it.
	DefaultDays = 30
	// MaxDays is the longest period a request may ask for.
	MaxDays = 1100
)

// Period is the Kotlin StatsPeriod. The zero value is not a period.
type Period struct {
	from, to jsonx.LocalDate
}

// NewPeriod is the period from..to. from after to and more than MaxDays days are invalid_request_data.
func NewPeriod(from, to jsonx.LocalDate) (Period, error) {
	if from.After(to) {
		return Period{}, apierr.InvalidRequestDataf("from is after to")
	}
	if daysBetween(from, to)+1 > MaxDays {
		return Period{}, apierr.InvalidRequestDataf("The period is over %d days", MaxDays)
	}
	return Period{from: from, to: to}, nil
}

// Requested is the period a request asks for with the optional from and to. to defaults to today in Zone, from to
// to minus 29 days. to after today is invalid_request_data, checked before the rules of NewPeriod.
func Requested(from, to *jsonx.LocalDate, c clock.Clock) (Period, error) {
	today := jsonx.DateOf(c.Now().In(Zone))
	end := today
	if to != nil {
		end = *to
	}
	if end.After(today) {
		return Period{}, apierr.InvalidRequestDataf("to is in the future")
	}
	start := end.AddDays(-(DefaultDays - 1))
	if from != nil {
		start = *from
	}
	return NewPeriod(start, end)
}

// RequestedQuery is Requested for the `from` and `to` parameters of a query string, read with ParseDay.
func RequestedQuery(query url.Values, c clock.Clock) (Period, error) {
	from, err := ParseDay(query.Get("from"))
	if err != nil {
		return Period{}, err
	}
	to, err := ParseDay(query.Get("to"))
	if err != nil {
		return Period{}, err
	}
	return Requested(from, to, c)
}

// ParseDay reads an optional day parameter as Spring binds a `LocalDate?` request parameter: a missing or blank
// value is nil, YYYY-MM-DD is that day, anything else is 400 invalid_request "Invalid request parameter". Of a
// repeated parameter the first value counts (url.Values.Get).
func ParseDay(text string) (*jsonx.LocalDate, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	day, err := jsonx.ParseLocalDate(text)
	if err != nil {
		return nil, apierr.InvalidParameter()
	}
	return &day, nil
}

// From is the first day of the period.
func (p Period) From() jsonx.LocalDate { return p.from }

// To is the last day of the period.
func (p Period) To() jsonx.LocalDate { return p.to }

// Days is every day of the period, oldest first.
func (p Period) Days() []jsonx.LocalDate {
	days := make([]jsonx.LocalDate, 0, daysBetween(p.from, p.to)+1)
	for day := p.from; !day.After(p.to); day = day.AddDays(1) {
		days = append(days, day)
	}
	return days
}

// Start is the start of From in Zone (Kotlin startInstant).
func (p Period) Start() time.Time { return p.from.In(Zone) }

// EndExclusive is the start of the day after To in Zone (Kotlin endInstantExclusive).
func (p Period) EndExclusive() time.Time { return p.to.AddDays(1).In(Zone) }

// DayCount is one day of a daily series and its count.
type DayCount struct {
	Day   jsonx.LocalDate `json:"day"`
	Count int64           `json:"count"`
}

// ZeroFilled is counts as one row per day of the period, oldest first; a day without a row counts 0. Each day may
// appear once and only inside the period: anything else is a query bug, not data, and the error is not an API error
// (it answers 500, as the Kotlin IllegalArgumentException does).
func (p Period) ZeroFilled(counts []DayCount) ([]DayCount, error) {
	byDay := make(map[jsonx.LocalDate]int64, len(counts))
	for _, c := range counts {
		if _, twice := byDay[c.Day]; twice {
			return nil, errors.New("stats: a day appears twice in a daily series")
		}
		if c.Day.Before(p.from) || c.Day.After(p.to) {
			return nil, fmt.Errorf("stats: a daily series has a day outside %s..%s", p.from, p.to)
		}
		byDay[c.Day] = c.Count
	}
	days := p.Days()
	filled := make([]DayCount, len(days))
	for i, day := range days {
		filled[i] = DayCount{Day: day, Count: byDay[day]}
	}
	return filled, nil
}

// daysBetween is ChronoUnit.DAYS.between: 0 for the same day. Dates too far apart for a time.Duration saturate,
// which is still far over MaxDays.
func daysBetween(from, to jsonx.LocalDate) int {
	return int(to.In(time.UTC).Sub(from.In(time.UTC)) / (24 * time.Hour))
}
