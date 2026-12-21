// Package coachbooking is a development-only rule for a single verified My ITMO
// personal calendar response. It establishes a booking, never attendance.
// The tools/internal boundary keeps it out of cmd/backend.
package coachbooking

import (
	"bytes"
	"encoding/json"
	"io"
	"regexp"
	"strconv"
	"time"
	"unicode/utf8"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/clock"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// Claim is the question being checked. CallerISU must come from the caller's
// identity, not from the submitted calendar or a field the caller can set.
type Claim struct {
	CallerISU int
	CoachISU  int64
	Day       string // YYYY-MM-DD in Moscow
}

// VerifiedCalendar is trusted metadata belonging to the very same response as
// the body passed to Matches. The calendar body does not identify its owner.
// An adapter must independently establish OwnerISU before calling this rule.
type VerifiedCalendar struct {
	OwnerISU int
	Method   string
	URL      string
	Status   int
}

func calendarPath(day string) string {
	return "/api/sport/personal/calendar?date_start=" + day + "&date_end=" + day
}

// MyItmoApi: spec/services/sport.md, SportApi.getPersonalSportCalendar,
// SportSchedule and SportLesson. Raw scalars prevent Jackson-style coercion
// of strings, fractional identifiers or a missing error_code into evidence.
type calendar struct {
	ErrorCode json.RawMessage `json:"error_code"`
	Result    []struct {
		Date    string   `json:"date"`
		Lessons []lesson `json:"lessons"`
	} `json:"result"`
}

type lesson struct {
	ID         json.RawMessage  `json:"id"`
	Date       string           `json:"date"`
	End        string           `json:"date_end"`
	Signed     jsonx.StrictBool `json:"signed"`
	TeacherISU json.RawMessage  `json:"teacher_isu"`
	// other_lessons lists alternatives, not the owner's bookings.
}

// Matches accepts only the canonical request emitted by MyItmoApi for one
// completed Moscow day. No body, URL or parse error is retained or returned.
func Matches(c clock.Clock, claim Claim, verified VerifiedCalendar, body []byte) bool {
	if c == nil || claim.CallerISU <= 0 || claim.CallerISU != verified.OwnerISU || claim.CoachISU <= 0 {
		return false
	}
	day, err := jsonx.ParseLocalDate(claim.Day)
	if err != nil || day.Year < 1 || !day.Before(clock.Today(c)) {
		return false
	}
	want := "https://" + calendarHost + calendarPath(claim.Day)
	if verified.Method != "GET" || verified.URL != want || verified.Status != 200 {
		return false
	}

	var response calendar
	if !singleDocument(body) || jsonx.Unmarshal(body, &response) != nil ||
		string(response.ErrorCode) != "0" || len(response.Result) != 1 || response.Result[0].Date != claim.Day {
		return false
	}
	coach := strconv.FormatInt(claim.CoachISU, 10)
	found := false
	seen := make(map[int64]bool)
	for _, l := range response.Result[0].Lessons {
		id, err := strconv.ParseInt(string(l.ID), 10, 64)
		if err != nil || id <= 0 || seen[id] {
			return false
		}
		seen[id] = true
		start, end := instant(l.Date), instant(l.End)
		// My ITMO sometimes sends the wrong date_end. Unlike a display calendar,
		// this rule must not reconstruct it from a slot or assume a duration.
		if start.IsZero() || !end.After(start) || jsonx.DateOf(start.In(clock.Moscow)) != day ||
			jsonx.DateOf(end.In(clock.Moscow)) != day {
			return false
		}
		if l.Signed && string(l.TeacherISU) == coach {
			found = true
		}
	}
	return found
}

// WireInstantSerializer accepts offset times from minute through nanosecond precision.
var timestamp = regexp.MustCompile(`^[0-9]{4}-[0-9]{2}-[0-9]{2}T[0-9]{2}:[0-9]{2}(:[0-9]{2}(\.[0-9]{1,9})?)?(Z|[+-]((0[0-9]|1[0-7]):[0-5][0-9]|18:00))$`)

func instant(value string) time.Time {
	if !timestamp.MatchString(value) {
		return time.Time{}
	}
	layout := time.RFC3339Nano
	if value[16] != ':' {
		layout = "2006-01-02T15:04Z07:00"
	}
	t, err := time.Parse(layout, value)
	if err != nil {
		return time.Time{}
	}
	return t
}

// jsonx permits duplicate keys and content after a value for compatibility
// with released clients. Neither is acceptable in the evidence for a booking.
func singleDocument(body []byte) bool {
	if len(body) > 1<<20 || !utf8.Valid(body) {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.UseNumber()
	if !uniqueKeys(dec, 0) {
		return false
	}
	_, err := dec.Token()
	return err == io.EOF
}

func uniqueKeys(dec *json.Decoder, depth int) bool {
	if depth > 32 {
		return false
	}
	tok, err := dec.Token()
	if err != nil {
		return false
	}
	if tok != json.Delim('{') && tok != json.Delim('[') {
		return true
	}
	var keys map[string]bool
	if tok == json.Delim('{') {
		keys = make(map[string]bool)
	}
	for dec.More() {
		if keys != nil {
			k, err := dec.Token()
			key, ok := k.(string)
			if err != nil || !ok || keys[key] {
				return false
			}
			keys[key] = true
		}
		if !uniqueKeys(dec, depth+1) {
			return false
		}
	}
	_, err = dec.Token()
	return err == nil
}
