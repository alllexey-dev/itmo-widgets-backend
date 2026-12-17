package sched

import (
	"strings"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
)

func msk(year int, month time.Month, day, hour, minute, second int) time.Time {
	return time.Date(year, month, day, hour, minute, second, 0, clock.Moscow)
}

func TestCronNext(t *testing.T) {
	// Monday, 2026-10-05, 12:03:07 Moscow.
	base := msk(2026, 10, 5, 12, 3, 7)
	tests := []struct {
		name  string
		expr  string
		after time.Time
		want  time.Time
	}{
		// Every expression of the Kotlin @Scheduled methods.
		{"J2 lesson updates", "0 */10 * * * *", base, msk(2026, 10, 5, 12, 10, 0)},
		{"J2 at the last ten minutes of an hour", "0 */10 * * * *", msk(2026, 10, 5, 12, 50, 0), msk(2026, 10, 5, 13, 0, 0)},
		{"J1 J4 J5 J14 hourly", "0 0 * * * *", base, msk(2026, 10, 5, 13, 0, 0)},
		{"J16 reviews sync", "0 0 5 * * *", base, msk(2026, 10, 6, 5, 0, 0)},
		{"J6 sport log retention", "0 15 4 * * *", base, msk(2026, 10, 6, 4, 15, 0)},
		{"J12 J13 nightly", "0 20 0 * * *", base, msk(2026, 10, 6, 0, 20, 0)},
		{"J9 connection retention", "0 25 * * * *", base, msk(2026, 10, 5, 12, 25, 0)},
		{"J7 attempt retention", "0 25 4 * * *", base, msk(2026, 10, 6, 4, 25, 0)},
		{"J17 AI summaries", "0 30 5 * * *", base, msk(2026, 10, 6, 5, 30, 0)},
		{"J19 ISU maintenance", "0 40 4 * * *", base, msk(2026, 10, 6, 4, 40, 0)},
		{"J8 pairing expiry", "15 * * * * *", base, msk(2026, 10, 5, 12, 3, 15)},
		{"J3 sport limits", "30 * * * * *", base, msk(2026, 10, 5, 12, 3, 30)},
		{"J3 just after its second", "30 * * * * *", msk(2026, 10, 5, 12, 3, 30), msk(2026, 10, 5, 12, 4, 30)},

		// The instant itself never matches; a fraction rounds up to the next second.
		{"strictly after", "0 0 * * * *", msk(2026, 10, 5, 13, 0, 0), msk(2026, 10, 5, 14, 0, 0)},
		{"a fraction before the second", "15 * * * * *", msk(2026, 10, 5, 12, 3, 14).Add(999 * time.Millisecond), msk(2026, 10, 5, 12, 3, 15)},
		{"a fraction after the second", "15 * * * * *", msk(2026, 10, 5, 12, 3, 15).Add(time.Microsecond), msk(2026, 10, 5, 12, 4, 15)},
		{"every second", "* * * * * *", base.Add(500 * time.Millisecond), msk(2026, 10, 5, 12, 3, 8)},
		{"the zone of the argument does not matter", "0 0 5 * * *", base.UTC(), msk(2026, 10, 6, 5, 0, 0)},

		// Lists, ranges, steps.
		{"a list", "0 0 9,18 * * *", base, msk(2026, 10, 5, 18, 0, 0)},
		{"a range of hours on weekdays", "0 0 9-11 * * MON-FRI", msk(2026, 10, 9, 12, 0, 0), msk(2026, 10, 12, 9, 0, 0)},
		{"a step from a start", "0 5/20 * * * *", base, msk(2026, 10, 5, 12, 5, 0)},
		{"a step from a start wraps to the next hour", "0 5/20 * * * *", msk(2026, 10, 5, 12, 45, 0), msk(2026, 10, 5, 13, 5, 0)},
		{"a step over a range", "0 10-30/10 * * * *", msk(2026, 10, 5, 12, 20, 0), msk(2026, 10, 5, 12, 30, 0)},
		{"a step of seconds", "*/20 * * * * *", base, msk(2026, 10, 5, 12, 3, 20)},
		{"extra spaces", "  0  0 * * * *  ", base, msk(2026, 10, 5, 13, 0, 0)},

		// Days: both day fields must match.
		{"Friday the 13th", "0 0 0 13 * FRI", base, msk(2026, 11, 13, 0, 0, 0)},
		{"the 13th", "0 0 0 13 * *", base, msk(2026, 10, 13, 0, 0, 0)},
		{"a Friday", "0 0 0 * * FRI", base, msk(2026, 10, 9, 0, 0, 0)},
		{"? as day of month", "0 0 12 ? * MON", base, msk(2026, 10, 12, 12, 0, 0)},
		{"? as day of week", "0 0 0 1 * ?", base, msk(2026, 11, 1, 0, 0, 0)},
		{"Sunday as 0", "0 0 0 * * 0", base, msk(2026, 10, 11, 0, 0, 0)},
		{"Sunday as 7", "0 0 0 * * 7", base, msk(2026, 10, 11, 0, 0, 0)},
		{"Sunday by a lower-case name", "0 0 0 * * sun", base, msk(2026, 10, 11, 0, 0, 0)},
		{"a range from Sunday", "0 0 0 * * SUN-TUE", base, msk(2026, 10, 6, 0, 0, 0)},
		{"a range from Sunday wraps to Sunday", "0 0 0 * * SUN-TUE", msk(2026, 10, 6, 12, 0, 0), msk(2026, 10, 11, 0, 0, 0)},
		{"weekdays 0-7", "0 0 0 * * 0-7", base, msk(2026, 10, 6, 0, 0, 0)},
		{"a weekday step from Monday", "0 0 0 * * */2", base, msk(2026, 10, 7, 0, 0, 0)},
		{"a weekday step from 0", "0 0 0 * * 0/2", base, msk(2026, 10, 6, 0, 0, 0)},
		{"the 31st skips short months", "0 0 0 31 * *", msk(2026, 10, 31, 12, 0, 0), msk(2026, 12, 31, 0, 0, 0)},
		{"February 29", "0 0 0 29 2 *", base, msk(2028, 2, 29, 0, 0, 0)},
		{"February 30 never comes", "0 0 0 30 2 *", base, time.Time{}},

		// Months and the end of a year.
		{"month names", "0 0 0 1 JAN,jul *", base, msk(2027, 1, 1, 0, 0, 0)},
		{"over the end of a year", "0 0 0 * * *", msk(2026, 12, 31, 23, 59, 59).Add(500 * time.Millisecond), msk(2027, 1, 1, 0, 0, 0)},

		// Macros.
		{"@hourly", "@hourly", base, msk(2026, 10, 5, 13, 0, 0)},
		{"@DAILY", "@DAILY", base, msk(2026, 10, 6, 0, 0, 0)},
		{"@midnight", "@midnight", base, msk(2026, 10, 6, 0, 0, 0)},
		{"@weekly", "@weekly", base, msk(2026, 10, 11, 0, 0, 0)},
		{"@monthly", "@monthly", base, msk(2026, 11, 1, 0, 0, 0)},
		{"@yearly", "@yearly", base, msk(2027, 1, 1, 0, 0, 0)},
		{"@annually", "@annually", base, msk(2027, 1, 1, 0, 0, 0)},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := ParseCron(tt.expr)
			if err != nil {
				t.Fatalf("ParseCron(%q): %v", tt.expr, err)
			}
			got := c.Next(tt.after)
			if !got.Equal(tt.want) {
				t.Fatalf("Next(%s) = %s, want %s", tt.after, got, tt.want)
			}
			if !got.IsZero() && got.Location() != clock.Moscow {
				t.Fatalf("Next answered in %s, want Europe/Moscow", got.Location())
			}
		})
	}
}

func TestCronInOtherZones(t *testing.T) {
	utc, err := ParseCronIn("0 0 9 * * *", time.UTC)
	if err != nil {
		t.Fatal(err)
	}
	// 12:03:07 Moscow is 09:03:07 UTC: 09:00 UTC has passed.
	if got, want := utc.Next(msk(2026, 10, 5, 12, 3, 7)), time.Date(2026, 10, 6, 9, 0, 0, 0, time.UTC); !got.Equal(want) {
		t.Fatalf("UTC Next = %s, want %s", got, want)
	}

	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Fatal(err)
	}
	c, err := ParseCronIn("0 30 2 * * *", berlin)
	if err != nil {
		t.Fatal(err)
	}
	// On 2026-03-29 Berlin jumps from 02:00 to 03:00: 02:30 does not exist that day.
	got := c.Next(time.Date(2026, 3, 28, 3, 0, 0, 0, berlin))
	if want := time.Date(2026, 3, 30, 2, 30, 0, 0, berlin); !got.Equal(want) {
		t.Fatalf("Next over the spring gap = %s, want %s", got, want)
	}

	if _, err := ParseCronIn("0 0 * * * *", nil); err == nil {
		t.Fatal("a nil zone was accepted")
	}
}

func TestCronParseErrors(t *testing.T) {
	tests := []struct {
		expr string
		want string
	}{
		{"", "0 fields"},
		{"0 0 * * *", "5 fields"},
		{"0 0 0 * * * 2026", "7 fields"},
		{"@reboot", "1 fields"},
		{"60 * * * * *", "second"},
		{"* 60 * * * *", "minute"},
		{"* * 24 * * *", "hour"},
		{"* * * 0 * *", "day of month"},
		{"* * * 32 * *", "day of month"},
		{"* * * * 0 *", "month"},
		{"* * * * 13 *", "month"},
		{"* * * * * 8", "day of week"},
		{"0 0 5-1 * * *", "runs backwards"},
		{"0 0 0 * * FRI-MON", "runs backwards"},
		{"*/0 * * * * *", "step must be 1 or higher"},
		{"*/x * * * * *", "not a step"},
		{"*/ * * * * *", "not a step"},
		{"/5 * * * * *", "not a number"},
		{"1,,2 * * * * *", "not a number"},
		{"abc * * * * *", "not a number"},
		{"? * * * * *", "second"},
		{"0 0 0 L * *", "Quartz"},
		{"0 0 0 15W * *", "Quartz"},
		{"0 0 0 * * 5#3", "Quartz"},
		{"0 0 0 * * 5L", "Quartz"},
		{"0 0 0 * FOO *", "month"},
	}
	for _, tt := range tests {
		t.Run(tt.expr, func(t *testing.T) {
			_, err := ParseCron(tt.expr)
			if err == nil {
				t.Fatalf("ParseCron(%q) was accepted", tt.expr)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Fatalf("ParseCron(%q) = %v, want it to mention %q", tt.expr, err, tt.want)
			}
		})
	}
}

func TestCronString(t *testing.T) {
	c, err := ParseCron("@hourly")
	if err != nil {
		t.Fatal(err)
	}
	if c.String() != "@hourly" || c.Location() != clock.Moscow {
		t.Fatalf("String, Location = %q, %s", c.String(), c.Location())
	}
}
