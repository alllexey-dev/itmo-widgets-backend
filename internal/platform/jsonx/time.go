package jsonx

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

// Instant is a java.time.Instant on the wire: UTC with Z, seconds always, and a fraction only when it is not zero,
// in groups of three digits (.120Z, .123456Z), as Instant.toString writes it.
type Instant struct{ time.Time }

// NewInstant wraps t; the zone of t does not matter.
func NewInstant(t time.Time) Instant { return Instant{t.UTC()} }

// InstantPtr is NewInstant of a nullable time.
func InstantPtr(t *time.Time) *Instant {
	if t == nil {
		return nil
	}
	i := NewInstant(*t)
	return &i
}

func (i Instant) String() string {
	t := i.UTC()
	s := t.Format("2006-01-02T15:04:05")
	switch ns := t.Nanosecond(); {
	case ns == 0:
	case ns%1_000_000 == 0:
		s += fmt.Sprintf(".%03d", ns/1_000_000)
	case ns%1_000 == 0:
		s += fmt.Sprintf(".%06d", ns/1_000)
	default:
		s += fmt.Sprintf(".%09d", ns)
	}
	return s + "Z"
}

func (i Instant) MarshalJSON() ([]byte, error) { return []byte(`"` + i.String() + `"`), nil }

func (i *Instant) UnmarshalJSON(b []byte) error {
	t, err := parseDateTime(b)
	if err != nil {
		return err
	}
	i.Time = t.UTC()
	return nil
}

// MarshalText and UnmarshalText make an Instant usable as a query parameter.
func (i Instant) MarshalText() ([]byte, error) { return []byte(i.String()), nil }

func (i *Instant) UnmarshalText(b []byte) error {
	t, err := parseDateTimeText(string(b))
	if err != nil {
		return err
	}
	i.Time = t.UTC()
	return nil
}

// OffsetDateTime is a java.time.OffsetDateTime on the wire: it keeps the offset of its value (Z for +00:00), writes
// seconds always and a fraction without trailing zeros. A value read from a request is normalized to UTC, as the
// Jackson mapper does.
type OffsetDateTime struct{ time.Time }

// NewOffsetDateTime wraps t keeping its offset; pass t.UTC() for a value that Kotlin builds from an Instant.
func NewOffsetDateTime(t time.Time) OffsetDateTime { return OffsetDateTime{t} }

// OffsetDateTimePtr is NewOffsetDateTime of a nullable time.
func OffsetDateTimePtr(t *time.Time) *OffsetDateTime {
	if t == nil {
		return nil
	}
	o := NewOffsetDateTime(*t)
	return &o
}

func (o OffsetDateTime) String() string { return o.Format(time.RFC3339Nano) }

func (o OffsetDateTime) MarshalJSON() ([]byte, error) { return []byte(`"` + o.String() + `"`), nil }

func (o *OffsetDateTime) UnmarshalJSON(b []byte) error {
	t, err := parseDateTime(b)
	if err != nil {
		return err
	}
	o.Time = t.UTC()
	return nil
}

// UnmarshalFixture reads the value keeping its offset. Only fixture tests use it: a response fixture carries
// "+03:00" values that a request reader would normalize away.
func (o *OffsetDateTime) UnmarshalFixture(b []byte) error {
	t, err := parseDateTime(b)
	if err != nil {
		return err
	}
	o.Time = t
	return nil
}

func parseDateTime(b []byte) (time.Time, error) {
	if len(b) > 0 && b[0] != '"' {
		// Jackson reads a number as epoch seconds, with a fraction.
		f, err := strconv.ParseFloat(string(b), 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return time.Time{}, errors.New("expected a date-time")
		}
		sec, frac := math.Modf(f)
		return time.Unix(int64(sec), int64(frac*1e9)).UTC(), nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return time.Time{}, errors.New("expected a date-time")
	}
	return parseDateTimeText(s)
}

// parseDateTimeText accepts ISO-8601 with an offset, with or without seconds (Gson writes OffsetDateTime.toString,
// which drops zero seconds: 2026-11-04T07:00Z).
func parseDateTimeText(s string) (time.Time, error) {
	s = strings.TrimSpace(s)
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("expected a date-time")
}

// LocalDate is a java.time.LocalDate: 2026-10-05.
type LocalDate struct {
	Year  int
	Month time.Month
	Day   int
}

// DateOf is the calendar date of t in t's own zone.
func DateOf(t time.Time) LocalDate {
	y, m, d := t.Date()
	return LocalDate{y, m, d}
}

// In is the start of the date in loc.
func (d LocalDate) In(loc *time.Location) time.Time {
	return time.Date(d.Year, d.Month, d.Day, 0, 0, 0, 0, loc)
}

// AddDays moves the date by n days.
func (d LocalDate) AddDays(n int) LocalDate { return DateOf(d.In(time.UTC).AddDate(0, 0, n)) }

// Compare is -1, 0 or 1 as d is before, equal to or after other.
func (d LocalDate) Compare(other LocalDate) int { return d.In(time.UTC).Compare(other.In(time.UTC)) }

func (d LocalDate) Before(other LocalDate) bool { return d.Compare(other) < 0 }

func (d LocalDate) After(other LocalDate) bool { return d.Compare(other) > 0 }

func (d LocalDate) String() string { return fmt.Sprintf("%04d-%02d-%02d", d.Year, int(d.Month), d.Day) }

// ParseLocalDate reads 2026-10-05.
func ParseLocalDate(s string) (LocalDate, error) {
	t, err := time.Parse("2006-01-02", s)
	if err != nil {
		return LocalDate{}, errors.New("expected a date")
	}
	return DateOf(t), nil
}

func (d LocalDate) MarshalJSON() ([]byte, error) { return []byte(`"` + d.String() + `"`), nil }

// UnmarshalJSON reads what Jackson's LocalDateDeserializer reads in a body: an ISO date with whitespace around it,
// the date of an ISO local date-time, the UTC date of an ISO instant ending in Z, an epoch day as a JSON integer and
// [year, month, day]. Query parameters stay ISO only (UnmarshalText).
func (d *LocalDate) UnmarshalJSON(b []byte) error {
	errDate := errors.New("expected a date")
	if parts, ok := intArray(b); ok {
		if len(parts) != 3 {
			return errDate
		}
		t := time.Date(int(parts[0]), time.Month(parts[1]), int(parts[2]), 0, 0, 0, 0, time.UTC)
		if parts[1] < 1 || parts[1] > 12 || t.Day() != int(parts[2]) {
			return errDate
		}
		*d = DateOf(t)
		return nil
	}
	if n, ok := jsonInt32(b); ok {
		*d = DateOf(time.Unix(0, 0).UTC().AddDate(0, 0, int(n)))
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errDate
	}
	s = strings.TrimSpace(s)
	if len(s) > 10 && s[10] == 'T' {
		if strings.HasSuffix(s, "Z") {
			t, err := time.Parse("2006-01-02T15:04:05.999999999Z", s)
			if err != nil {
				return errDate
			}
			*d = DateOf(t.UTC())
			return nil
		}
		t, err := parseLocalDateTime(s)
		if err != nil {
			return errDate
		}
		*d = DateOf(t)
		return nil
	}
	return d.UnmarshalText([]byte(s))
}

// parseLocalDateTime reads an ISO local date-time, seconds and fraction optional (ISO_LOCAL_DATE_TIME).
func parseLocalDateTime(s string) (time.Time, error) {
	for _, layout := range []string{"2006-01-02T15:04:05.999999999", "2006-01-02T15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t, nil
		}
	}
	return time.Time{}, errors.New("expected a date-time")
}

// jsonInt32 is a JSON integer literal (no fraction, no exponent) within 32 bits, as Jackson's getIntValue.
func jsonInt32(b []byte) (int32, bool) {
	n, err := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 32)
	return int32(n), err == nil
}

// intArray is a JSON array of integer literals; ok is false for anything else.
func intArray(b []byte) ([]int64, bool) {
	var raw []json.RawMessage
	if t := strings.TrimSpace(string(b)); !strings.HasPrefix(t, "[") || json.Unmarshal(b, &raw) != nil {
		return nil, false
	}
	out := make([]int64, len(raw))
	for i, r := range raw {
		n, ok := jsonInt32(r)
		if !ok {
			return nil, false
		}
		out[i] = int64(n)
	}
	return out, true
}

func (d LocalDate) MarshalText() ([]byte, error) { return []byte(d.String()), nil }

func (d *LocalDate) UnmarshalText(b []byte) error {
	parsed, err := ParseLocalDate(string(b))
	if err != nil {
		return err
	}
	*d = parsed
	return nil
}

// LocalTime is a java.time.LocalTime: written as 08:20:00 (seconds always, a fraction only when it is not zero),
// read as 08:20 or 08:20:00.
type LocalTime struct {
	Hour, Minute, Second, Nano int
}

// TimeOf is the wall-clock time of t in t's own zone.
func TimeOf(t time.Time) LocalTime {
	return LocalTime{t.Hour(), t.Minute(), t.Second(), t.Nanosecond()}
}

func (l LocalTime) String() string {
	s := fmt.Sprintf("%02d:%02d:%02d", l.Hour, l.Minute, l.Second)
	if l.Nano != 0 {
		s += strings.TrimRight(fmt.Sprintf(".%09d", l.Nano), "0")
	}
	return s
}

// ParseLocalTime reads 08:20, 08:20:00 or 08:20:00.5.
func ParseLocalTime(s string) (LocalTime, error) {
	for _, layout := range []string{"15:04:05.999999999", "15:04"} {
		if t, err := time.Parse(layout, s); err == nil {
			return TimeOf(t), nil
		}
	}
	return LocalTime{}, errors.New("expected a time")
}

func (l LocalTime) MarshalJSON() ([]byte, error) { return []byte(`"` + l.String() + `"`), nil }

// UnmarshalJSON reads what Jackson's LocalTimeDeserializer reads in a body: an ISO time with whitespace around it,
// the time of an ISO local date-time and [hour, minute(, second(, nano))].
func (l *LocalTime) UnmarshalJSON(b []byte) error {
	errTime := errors.New("expected a time")
	if parts, ok := intArray(b); ok {
		if len(parts) < 2 || len(parts) > 4 {
			return errTime
		}
		v := [4]int64{}
		copy(v[:], parts)
		if v[0] < 0 || v[0] > 23 || v[1] < 0 || v[1] > 59 || v[2] < 0 || v[2] > 59 || v[3] < 0 || v[3] > 999999999 {
			return errTime
		}
		*l = LocalTime{int(v[0]), int(v[1]), int(v[2]), int(v[3])}
		return nil
	}
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return errTime
	}
	s = strings.TrimSpace(s)
	if strings.Contains(s, "T") {
		t, err := parseLocalDateTime(s)
		if err != nil {
			return errTime
		}
		*l = TimeOf(t)
		return nil
	}
	parsed, err := ParseLocalTime(s)
	if err != nil {
		return err
	}
	*l = parsed
	return nil
}

// StrictBool is a boolean that reads only true and false: no numbers, no strings (StrictBooleanDeserializer).
type StrictBool bool

func (b *StrictBool) UnmarshalJSON(raw []byte) error {
	switch string(raw) {
	case "true":
		*b = true
	case "false":
		*b = false
	default:
		return errors.New("expected true or false")
	}
	return nil
}
