package catalog

import (
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
)

const (
	minLessonLength = 15 * time.Minute
	maxLessonLength = 6 * time.Hour
)

// normalizedLessonEnd is the lesson end with My ITMO's inconsistent `date_end` repaired, the rule of MyItmoApi 2.1.1
// normalizedSportLessonEnd (docs/contracts/sport-automation.md). My ITMO sometimes sends a `date_end` on the wrong
// date with a plausible time (a weekly series ending two days before it starts). A rawEnd after start on the same
// Moscow date is returned unchanged. Otherwise the end is rebuilt on the start's Moscow date from slotEnd (`HH:mm`,
// Moscow) or, when that does not parse, the raw end's Moscow time of day; a rebuilt end 15 minutes to 6 hours after
// start is returned (in rawEnd's offset), any other is false.
func normalizedLessonEnd(start, rawEnd time.Time, slotEnd *string) (time.Time, bool) {
	s := start.In(clock.Moscow)
	raw := rawEnd.In(clock.Moscow)
	sy, sm, sd := s.Date()
	ry, rm, rd := raw.Date()
	if rawEnd.After(start) && sy == ry && sm == rm && sd == rd {
		return rawEnd, true
	}
	hour, minute, second, nanos := raw.Hour(), raw.Minute(), raw.Second(), raw.Nanosecond()
	if slotEnd != nil {
		if h, m, sec, n, ok := parseLocalTime(strings.TrimSpace(*slotEnd)); ok {
			hour, minute, second, nanos = h, m, sec, n
		}
	}
	end := time.Date(sy, sm, sd, hour, minute, second, nanos, clock.Moscow).In(rawEnd.Location())
	length := end.Sub(start)
	if length < minLessonLength || length > maxLessonLength {
		return time.Time{}, false
	}
	return end, true
}

// parseLocalTime reads java.time.LocalTime.parse's ISO form: HH:mm, HH:mm:ss or HH:mm:ss.fraction (1 to 9 digits).
func parseLocalTime(text string) (hour, minute, second, nanos int, ok bool) {
	two := func(s string, max int) (int, bool) {
		if len(s) != 2 || s[0] < '0' || s[0] > '9' || s[1] < '0' || s[1] > '9' {
			return 0, false
		}
		n := int(s[0]-'0')*10 + int(s[1]-'0')
		return n, n <= max
	}
	if len(text) < 5 || text[2] != ':' {
		return 0, 0, 0, 0, false
	}
	if hour, ok = two(text[0:2], 23); !ok {
		return 0, 0, 0, 0, false
	}
	if minute, ok = two(text[3:5], 59); !ok {
		return 0, 0, 0, 0, false
	}
	rest := text[5:]
	if rest == "" {
		return hour, minute, 0, 0, true
	}
	if len(rest) < 3 || rest[0] != ':' {
		return 0, 0, 0, 0, false
	}
	if second, ok = two(rest[1:3], 59); !ok {
		return 0, 0, 0, 0, false
	}
	rest = rest[3:]
	if rest == "" {
		return hour, minute, second, 0, true
	}
	if rest[0] != '.' || len(rest) < 2 || len(rest) > 10 {
		return 0, 0, 0, 0, false
	}
	digits := rest[1:]
	for i := range 9 {
		nanos *= 10
		if i < len(digits) {
			c := digits[i]
			if c < '0' || c > '9' {
				return 0, 0, 0, 0, false
			}
			nanos += int(c - '0')
		}
	}
	return hour, minute, second, nanos, true
}
