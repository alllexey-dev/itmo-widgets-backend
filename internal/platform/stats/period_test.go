package stats

import (
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"reflect"
	"testing"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
	fake "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
)

// 23:30 UTC on March 14 is already March 15 in Moscow (UTC+3).
var (
	now   = fake.At(time.Date(2031, 3, 14, 23, 30, 0, 0, time.UTC))
	today = day("2031-03-15")
)

func day(text string) jsonx.LocalDate {
	d, err := jsonx.ParseLocalDate(text)
	if err != nil {
		panic(err)
	}
	return d
}

func ptr(d jsonx.LocalDate) *jsonx.LocalDate { return &d }

func period(t *testing.T, from, to string) Period {
	t.Helper()
	p, err := NewPeriod(day(from), day(to))
	if err != nil {
		t.Fatalf("NewPeriod(%s, %s): %v", from, to, err)
	}
	return p
}

// wantAPIError checks the status, code and message of an API error.
func wantAPIError(t *testing.T, err error, code apierr.Code, message string) {
	t.Helper()
	var api *apierr.Error
	if !errors.As(err, &api) {
		t.Fatalf("error = %v, want an API error %s %q", err, code, message)
	}
	if api.Status != http.StatusBadRequest || api.Code != code || api.Message != message {
		t.Fatalf("error = %d %s %q, want 400 %s %q", api.Status, api.Code, api.Message, code, message)
	}
}

func TestRequested(t *testing.T) {
	tests := []struct {
		name     string
		from, to *jsonx.LocalDate
		wantFrom jsonx.LocalDate
		wantTo   jsonx.LocalDate
		wantDays int
		wantErr  string // an invalid_request_data message
	}{
		// StatsPeriodTest: defaults are the 30 Moscow days ending today.
		{name: "defaults are the 30 Moscow days ending today", wantFrom: today.AddDays(-29), wantTo: today, wantDays: 30},
		// StatsPeriodTest: a missing bound defaults on its own.
		{name: "a missing from is to minus 29 days", to: ptr(day("2031-01-31")), wantFrom: day("2031-01-02"), wantTo: day("2031-01-31"), wantDays: 30},
		{name: "a missing to is today", from: ptr(day("2031-03-01")), wantFrom: day("2031-03-01"), wantTo: today, wantDays: 15},
		{name: "one day", from: ptr(today), to: ptr(today), wantFrom: today, wantTo: today, wantDays: 1},
		// StatsPeriodTest: a future end, a reversed period and more than 1100 days are invalid data.
		{name: "to after today", to: ptr(today.AddDays(1)), wantErr: "to is in the future"},
		{name: "from after to", from: ptr(today), to: ptr(today.AddDays(-1)), wantErr: "from is after to"},
		{name: "from after today with the default to", from: ptr(today.AddDays(1)), wantErr: "from is after to"},
		{name: "exactly 1100 days", from: ptr(today.AddDays(-1099)), to: ptr(today), wantFrom: today.AddDays(-1099), wantTo: today, wantDays: 1100},
		{name: "1101 days", from: ptr(today.AddDays(-1100)), to: ptr(today), wantErr: "The period is over 1100 days"},
		{name: "the future end is reported before the reversed period", from: ptr(today.AddDays(9)), to: ptr(today.AddDays(1)), wantErr: "to is in the future"},
		{name: "a from too far back for a duration", from: ptr(day("0001-01-01")), wantErr: "The period is over 1100 days"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := Requested(tt.from, tt.to, now)
			if tt.wantErr != "" {
				wantAPIError(t, err, apierr.InvalidRequestData, tt.wantErr)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.From() != tt.wantFrom || got.To() != tt.wantTo {
				t.Fatalf("period = %s..%s, want %s..%s", got.From(), got.To(), tt.wantFrom, tt.wantTo)
			}
			days := got.Days()
			if len(days) != tt.wantDays || days[0] != tt.wantFrom || days[len(days)-1] != tt.wantTo {
				t.Fatalf("days = %d from %s to %s, want %d from %s to %s", len(days), days[0], days[len(days)-1], tt.wantDays, tt.wantFrom, tt.wantTo)
			}
			if want, _ := NewPeriod(tt.wantFrom, tt.wantTo); got != want {
				t.Fatalf("period %v is not equal to NewPeriod of its bounds", got)
			}
		})
	}
}

func TestRequestedQuery(t *testing.T) {
	// The clock of AdminApiSecurityTest: today is 2026-09-24.
	at := fake.At(time.Date(2026, 9, 24, 12, 0, 0, 0, Zone))
	tests := []struct {
		query    string
		wantFrom string
		wantTo   string
		wantCode apierr.Code
		wantErr  string
	}{
		{query: "", wantFrom: "2026-08-26", wantTo: "2026-09-24"},
		{query: "from=2026-09-18&to=2026-09-24", wantFrom: "2026-09-18", wantTo: "2026-09-24"},
		{query: "from=2026-09-01", wantFrom: "2026-09-01", wantTo: "2026-09-24"},
		{query: "to=2026-09-01", wantFrom: "2026-08-03", wantTo: "2026-09-01"},
		{query: "from=2023-09-21&to=2026-09-24", wantFrom: "2023-09-21", wantTo: "2026-09-24"},
		// Spring binds a blank value of an optional LocalDate as null.
		{query: "from=&to=", wantFrom: "2026-08-26", wantTo: "2026-09-24"},
		{query: "from=%20&to=2026-09-01", wantFrom: "2026-08-03", wantTo: "2026-09-01"},
		// Of a repeated parameter the first value counts.
		{query: "to=2026-09-01&to=nonsense", wantFrom: "2026-08-03", wantTo: "2026-09-01"},
		{query: "other=1&FROM=2026-09-01", wantFrom: "2026-08-26", wantTo: "2026-09-24"},

		// AdminApiSecurityTest: a statistics period in the future, reversed, over 1100 days or unreadable is rejected.
		{query: "to=2026-09-25", wantCode: apierr.InvalidRequestData, wantErr: "to is in the future"},
		{query: "from=2026-09-25", wantCode: apierr.InvalidRequestData, wantErr: "from is after to"},
		{query: "from=2026-09-24&to=2026-09-23", wantCode: apierr.InvalidRequestData, wantErr: "from is after to"},
		{query: "from=2023-09-20&to=2026-09-24", wantCode: apierr.InvalidRequestData, wantErr: "The period is over 1100 days"},
		{query: "from=2026-13-01", wantCode: apierr.InvalidRequest, wantErr: "Invalid request parameter"},
		{query: "to=yesterday", wantCode: apierr.InvalidRequest, wantErr: "Invalid request parameter"},

		{query: "from=24.09.2026", wantCode: apierr.InvalidRequest, wantErr: "Invalid request parameter"},
		{query: "from=2026-9-1", wantCode: apierr.InvalidRequest, wantErr: "Invalid request parameter"},
		{query: "from=2026-02-30", wantCode: apierr.InvalidRequest, wantErr: "Invalid request parameter"},
		{query: "from=2026-09-01T00:00:00Z", wantCode: apierr.InvalidRequest, wantErr: "Invalid request parameter"},
		{query: "from=%202026-09-01", wantCode: apierr.InvalidRequest, wantErr: "Invalid request parameter"},
		// An unreadable from is reported even when to alone would be invalid data: binding comes first.
		{query: "from=soon&to=2026-09-25", wantCode: apierr.InvalidRequest, wantErr: "Invalid request parameter"},
	}
	for _, tt := range tests {
		t.Run(tt.query, func(t *testing.T) {
			values, err := url.ParseQuery(tt.query)
			if err != nil {
				t.Fatal(err)
			}
			got, err := RequestedQuery(values, at)
			if tt.wantErr != "" {
				wantAPIError(t, err, tt.wantCode, tt.wantErr)
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.From() != day(tt.wantFrom) || got.To() != day(tt.wantTo) {
				t.Fatalf("period = %s..%s, want %s..%s", got.From(), got.To(), tt.wantFrom, tt.wantTo)
			}
		})
	}
}

func TestNewPeriod(t *testing.T) {
	if _, err := NewPeriod(day("2031-03-02"), day("2031-03-01")); err == nil {
		t.Fatal("a reversed period was accepted")
	} else {
		wantAPIError(t, err, apierr.InvalidRequestData, "from is after to")
	}
	// NewPeriod has no rule about the future: only a request does.
	if _, err := NewPeriod(day("2040-01-01"), day("2040-01-02")); err != nil {
		t.Fatal(err)
	}
	if got := len(period(t, "2028-02-28", "2028-03-01").Days()); got != 3 {
		t.Fatalf("days over a leap day = %d, want 3", got)
	}
}

// StatsPeriodTest: the instants are the Moscow midnights around the period.
func TestInstants(t *testing.T) {
	p := period(t, "2031-03-01", "2031-03-02")
	if want := time.Date(2031, 2, 28, 21, 0, 0, 0, time.UTC); !p.Start().Equal(want) {
		t.Fatalf("Start = %s, want %s", p.Start(), want)
	}
	if want := time.Date(2031, 3, 2, 21, 0, 0, 0, time.UTC); !p.EndExclusive().Equal(want) {
		t.Fatalf("EndExclusive = %s, want %s", p.EndExclusive(), want)
	}
	if Zone.String() != "Europe/Moscow" {
		t.Fatalf("Zone = %s", Zone)
	}
}

func TestZeroFilled(t *testing.T) {
	p := period(t, "2031-03-01", "2031-03-04")
	tests := []struct {
		name    string
		counts  []DayCount
		want    []int64
		wantErr bool
	}{
		// StatsPeriodTest: a daily series is zero filled oldest first.
		{name: "filled oldest first", counts: []DayCount{{day("2031-03-03"), 5}, {day("2031-03-01"), 2}}, want: []int64{2, 0, 5, 0}},
		{name: "an empty series", counts: []DayCount{}, want: []int64{0, 0, 0, 0}},
		{name: "a nil series", counts: nil, want: []int64{0, 0, 0, 0}},
		{name: "the bounds", counts: []DayCount{{day("2031-03-04"), 4}, {day("2031-03-01"), 1}}, want: []int64{1, 0, 0, 4}},
		// StatsPeriodTest: a daily series with a repeated day or a day outside the period is a bug.
		{name: "a repeated day", counts: []DayCount{{day("2031-03-02"), 1}, {day("2031-03-02"), 2}}, wantErr: true},
		{name: "a day after the period", counts: []DayCount{{day("2031-03-05"), 1}}, wantErr: true},
		{name: "a day before the period", counts: []DayCount{{day("2031-02-28"), 1}}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := p.ZeroFilled(tt.counts)
			if tt.wantErr {
				var api *apierr.Error
				if err == nil || errors.As(err, &api) {
					t.Fatalf("error = %v, want an error that is not an API error", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			days := p.Days()
			if len(got) != len(days) {
				t.Fatalf("rows = %d, want %d", len(got), len(days))
			}
			for i, row := range got {
				if row.Day != days[i] || row.Count != tt.want[i] {
					t.Fatalf("row %d = %s %d, want %s %d", i, row.Day, row.Count, days[i], tt.want[i])
				}
			}
		})
	}
}

func TestDayCountJSON(t *testing.T) {
	series := []DayCount{{day("2031-03-01"), 2}, {day("2031-03-02"), 0}}
	want := `[{"day":"2031-03-01","count":2},{"day":"2031-03-02","count":0}]`
	got, err := jsonx.Marshal(series)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("jsonx = %s, want %s", got, want)
	}
	if std, err := json.Marshal(series); err != nil || string(std) != want {
		t.Fatalf("encoding/json = %s, %v, want %s", std, err, want)
	}
	var back []DayCount
	if err := jsonx.Unmarshal(got, &back); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(back, series) {
		t.Fatalf("read back %v, want %v", back, series)
	}
}

func TestSeconds(t *testing.T) {
	if Seconds(nil) != nil {
		t.Fatal("nil did not stay nil")
	}
	for value, want := range map[float64]int64{0: 0, 0.49: 0, 0.5: 1, 1.5: 2, 2.5: 3, 59.999: 60, -0.5: 0, -1.5: -1, -1.51: -2} {
		if got := Seconds(&value); got == nil || *got != want {
			t.Errorf("Seconds(%v) = %v, want %d", value, got, want)
		}
	}
}

type ownSource struct {
	OwnActions
}

func (ownSource) Feature() string { return "SAMPLE" }

func TestOwnActionsIsTheKotlinDefault(t *testing.T) {
	var source interface {
		Feature() string
		OwnAction() bool
	} = ownSource{}
	if !source.OwnAction() {
		t.Fatal("OwnAction = false")
	}
}
