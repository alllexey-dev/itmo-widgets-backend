package sched

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
)

// Cron is a parsed Spring cron expression: six fields, `second minute hour day-of-month month day-of-week`,
// evaluated on the wall clock of one zone. It follows org.springframework.scheduling.support.CronExpression:
//
//   - a field is a comma-separated list of items; an item is `*`, a number, a range `a-b` or one of those with a
//     step: `*/n`, `a-b/n`, and `a/n`, which runs from a to the end of the field;
//   - seconds and minutes are 0-59, hours 0-23, days of month 1-31, months 1-12 or JAN-DEC, days of week 0-7 or
//     MON-SUN, where 0 and 7 are both Sunday; names are case-insensitive;
//   - `?` is `*`, in the day-of-month and day-of-week fields only;
//   - a range must not run backwards (`5-1` and `FRI-MON` are refused), except that a range starting at Sunday as
//     7 or SUN starts the week there (`SUN-TUE` is Sunday, Monday, Tuesday);
//   - an instant matches when every field matches: the day of month AND the day of week, not either of them as in
//     Unix cron (`0 0 0 13 * FRI` fires only on a Friday the 13th);
//   - the macros @yearly, @annually, @monthly, @weekly, @daily, @midnight and @hourly are accepted, in any case.
//
// The Quartz forms L, W and # are not supported: no job uses them.
type Cron struct {
	expr  string
	loc   *time.Location
	sec   uint64
	min   uint64
	hour  uint64
	dom   uint64 // bits 1-31
	month uint64 // bits 1-12
	dow   uint64 // bits 1-7, Monday is 1 and Sunday 7
}

var macros = map[string]string{
	"@yearly":   "0 0 0 1 1 *",
	"@annually": "0 0 0 1 1 *",
	"@monthly":  "0 0 0 1 * *",
	"@weekly":   "0 0 0 * * 0",
	"@daily":    "0 0 0 * * *",
	"@midnight": "0 0 0 * * *",
	"@hourly":   "0 0 * * * *",
}

var (
	monthNames = []string{"JAN", "FEB", "MAR", "APR", "MAY", "JUN", "JUL", "AUG", "SEP", "OCT", "NOV", "DEC"}
	dayNames   = []string{"MON", "TUE", "WED", "THU", "FRI", "SAT", "SUN"}
)

type fieldKind struct {
	name     string
	min, max int
	weekday  bool
}

var (
	secondField     = fieldKind{name: "second", min: 0, max: 59}
	minuteField     = fieldKind{name: "minute", min: 0, max: 59}
	hourField       = fieldKind{name: "hour", min: 0, max: 23}
	dayOfMonthField = fieldKind{name: "day of month", min: 1, max: 31}
	monthField      = fieldKind{name: "month", min: 1, max: 12}
	dayOfWeekField  = fieldKind{name: "day of week", min: 1, max: 7, weekday: true}
)

// ParseCron parses expr for Europe/Moscow, the zone of every job.
func ParseCron(expr string) (Cron, error) { return ParseCronIn(expr, clock.Moscow) }

// ParseCronIn parses expr for the wall clock of loc.
func ParseCronIn(expr string, loc *time.Location) (Cron, error) {
	if loc == nil {
		return Cron{}, errors.New("sched: cron: no zone")
	}
	resolved := strings.TrimSpace(expr)
	if macro, ok := macros[strings.ToLower(resolved)]; ok {
		resolved = macro
	}
	var fields []string
	for _, token := range strings.Split(resolved, " ") {
		if token = strings.TrimSpace(token); token != "" {
			fields = append(fields, token)
		}
	}
	if len(fields) != 6 {
		return Cron{}, fmt.Errorf("sched: cron %q: %d fields, want 6 (second minute hour day-of-month month day-of-week)", expr, len(fields))
	}
	var failed error
	parse := func(value string, kind fieldKind) uint64 {
		bits, err := parseField(value, kind)
		if err != nil && failed == nil {
			failed = fmt.Errorf("sched: cron %q: %s %q: %w", expr, kind.name, value, err)
		}
		return bits
	}
	c := Cron{
		expr:  expr,
		loc:   loc,
		sec:   parse(fields[0], secondField),
		min:   parse(fields[1], minuteField),
		hour:  parse(fields[2], hourField),
		dom:   parse(question(fields[3]), dayOfMonthField),
		month: parse(replaceNames(fields[4], monthNames), monthField),
		dow:   parse(question(replaceNames(fields[5], dayNames)), dayOfWeekField),
	}
	if failed != nil {
		return Cron{}, failed
	}
	if c.dow&1 != 0 {
		// Cron writes Sunday as 0 too; it is kept as 7.
		c.dow = c.dow&^1 | 1<<7
	}
	return c, nil
}

// question turns the `?` of the two day fields into `*`.
func question(value string) string {
	if value == "?" {
		return "*"
	}
	return value
}

// replaceNames upper-cases value and replaces every name by its number, counted from 1, as Spring does: blindly,
// before the field is parsed.
func replaceNames(value string, names []string) string {
	value = strings.ToUpper(value)
	for i, name := range names {
		value = strings.ReplaceAll(value, name, strconv.Itoa(i+1))
	}
	return value
}

func parseField(value string, kind fieldKind) (uint64, error) {
	if strings.ContainsAny(value, "LW#") {
		return 0, errors.New("the Quartz forms L, W and # are not supported")
	}
	var bits uint64
	for _, item := range strings.Split(value, ",") {
		rangeText, stepText, stepped := strings.Cut(item, "/")
		lo, hi, err := parseRange(rangeText, kind)
		if err != nil {
			return 0, err
		}
		step := 1
		if stepped {
			if !strings.Contains(rangeText, "-") {
				hi = kind.max
			}
			step, err = strconv.Atoi(stepText)
			if err != nil {
				return 0, fmt.Errorf("%q is not a step", stepText)
			}
			if step <= 0 {
				return 0, errors.New("a step must be 1 or higher")
			}
		}
		for v := lo; v <= hi; v += step {
			bits |= 1 << v
		}
	}
	return bits, nil
}

func parseRange(value string, kind fieldKind) (lo, hi int, err error) {
	if value == "*" {
		return kind.min, kind.max, nil
	}
	number := func(text string) (int, error) {
		n, err := strconv.Atoi(text)
		if err != nil {
			return 0, fmt.Errorf("%q is not a number", text)
		}
		if kind.weekday && n == 0 {
			return 0, nil
		}
		if n < kind.min || n > kind.max {
			return 0, fmt.Errorf("%d is outside %d-%d", n, kind.min, kind.max)
		}
		return n, nil
	}
	first, last, isRange := strings.Cut(value, "-")
	if !isRange {
		n, err := number(value)
		return n, n, err
	}
	if lo, err = number(first); err != nil {
		return 0, 0, err
	}
	if hi, err = number(last); err != nil {
		return 0, 0, err
	}
	if kind.weekday && lo == 7 {
		// As the start of a range Sunday is 0, not 7.
		lo = 0
	}
	if lo > hi {
		return 0, 0, fmt.Errorf("the range %s runs backwards", value)
	}
	return lo, hi, nil
}

// String is the expression as it was written.
func (c Cron) String() string { return c.expr }

// Location is the zone the expression is evaluated in.
func (c Cron) Location() *time.Location { return c.loc }

// searchYears bounds the search of Next. The rarest date an expression can name, a February 29 on one weekday,
// comes back within 40 years.
const searchYears = 50

// Next is the first instant after `after` that matches the expression, in the zone of the expression. It is the
// zero time when there is none within searchYears (a date that does not exist, such as February 30).
//
// Wall-clock times a zone skips are never matched: a daily 02:30 does not fire on the day the clocks jump from
// 02:00 to 03:00. A time the clocks repeat matches on its first pass, and again on the second one if the
// expression still matches after the first. Europe/Moscow has neither.
func (c Cron) Next(after time.Time) time.Time {
	if c.loc == nil {
		return time.Time{}
	}
	t := after.In(c.loc).Truncate(time.Second).Add(time.Second)
	lastYear := t.Year() + searchYears
	for t.Year() <= lastYear {
		var next time.Time
		year, month, day := t.Date()
		hour, minute, second := t.Clock()
		switch {
		case c.month&(1<<uint(month)) == 0:
			next = c.startOfDay(year, month+1, 1)
		case c.dom&(1<<uint(day)) == 0 || c.dow&(1<<isoWeekday(t.Weekday())) == 0:
			next = c.startOfDay(year, month, day+1)
		case c.hour&(1<<uint(hour)) == 0:
			next = t.Add(time.Duration(3600-minute*60-second) * time.Second)
		case c.min&(1<<uint(minute)) == 0:
			next = t.Add(time.Duration(60-second) * time.Second)
		case c.sec&(1<<uint(second)) == 0:
			next = t.Add(time.Second)
		default:
			return t
		}
		if !next.After(t) {
			// Cannot happen with a sane zone; never loop on one instant.
			next = t.Add(time.Second)
		}
		t = next
	}
	return time.Time{}
}

// startOfDay is the first second of the given day in the zone of the expression; month and day may overflow, as
// in time.Date. Where the zone skips midnight, time.Date may answer an instant of the day before: move on to the
// day itself.
func (c Cron) startOfDay(year int, month time.Month, day int) time.Time {
	t := time.Date(year, month, day, 0, 0, 0, 0, c.loc)
	want := time.Date(year, month, day, 0, 0, 0, 0, time.UTC)
	for range 8 {
		y, m, d := t.Date()
		if !time.Date(y, m, d, 0, 0, 0, 0, time.UTC).Before(want) {
			break
		}
		t = t.Add(30 * time.Minute)
	}
	return t
}

// isoWeekday is the bit of a weekday: Monday 1 to Sunday 7.
func isoWeekday(d time.Weekday) uint {
	if d == time.Sunday {
		return 7
	}
	return uint(d)
}
