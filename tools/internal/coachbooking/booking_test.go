package coachbooking

import (
	"strings"
	"testing"
	"time"

	testclock "github.com/alllexey-dev/itmo-widgets-backend/internal/testkit/clock"
)

const (
	day         = "2026-10-04"
	calendarURL = "https://my.itmo.ru/api/sport/personal/calendar?date_start=2026-10-04&date_end=2026-10-04"
	// Synthetic, including an alternative with a different coach. Both instants fall on
	// October 4 in Moscow despite the UTC date of the start.
	booked = `{"id":11,"date":"2026-10-03T21:15:00.123Z","date_end":"2026-10-04T01:45+03:00","signed":true,"teacher_isu":200002,"other_lessons":[{"teacher_isu":200003}]}`
	body   = `{"error_code":0,"error_message":null,"result":[{"date":"2026-10-04","lessons":[` + booked + `]}]}`
)

func example() (Claim, VerifiedCalendar) {
	return Claim{CallerISU: 300001, CoachISU: 200002, Day: day},
		VerifiedCalendar{OwnerISU: 300001, Method: "GET", URL: calendarURL, Status: 200}
}

func TestMatchesUsesOneCompletedMoscowDay(t *testing.T) {
	claim, response := example()
	if Matches(nil, claim, response, []byte(body)) {
		t.Fatal("accepted a day without a clock")
	}
	clock := testclock.At(time.Date(2026, 10, 4, 20, 59, 59, 0, time.UTC))
	if Matches(clock, claim, response, []byte(body)) {
		t.Fatal("today is not a past day even if the lesson ended")
	}
	clock.Advance(time.Second)
	if !Matches(clock, claim, response, []byte(body)) {
		t.Fatal("yesterday's signed booking did not match at Moscow midnight")
	}
	// The qualifying booking need not come first. An unsigned row is not evidence.
	unsigned := `{"id":12,"date":"2026-10-04T04:00Z","date_end":"2026-10-04T05:30Z","signed":false,"teacher_isu":null}`
	multiple := strings.Replace(body, booked, unsigned+","+booked, 1)
	if !Matches(clock, claim, response, []byte(multiple)) {
		t.Fatal("the second booking did not match")
	}
}

func TestMatchesBindsTheCallerCoachAndExactRequest(t *testing.T) {
	for name, change := range map[string]func(*Claim, *VerifiedCalendar){
		"other owner":         func(_ *Claim, c *VerifiedCalendar) { c.OwnerISU++ },
		"missing owner":       func(_ *Claim, c *VerifiedCalendar) { c.OwnerISU = 0 },
		"both unknown":        func(q *Claim, c *VerifiedCalendar) { q.CallerISU, c.OwnerISU = 0, 0 },
		"invalid coach":       func(q *Claim, _ *VerifiedCalendar) { q.CoachISU = -1 },
		"only an alternative": func(q *Claim, _ *VerifiedCalendar) { q.CoachISU = 200003 },
		"other day":           func(q *Claim, _ *VerifiedCalendar) { q.Day = "2026-10-03" },
		"impossible date":     func(q *Claim, _ *VerifiedCalendar) { q.Day = "2026-02-31" },
		"future":              func(q *Claim, _ *VerifiedCalendar) { q.Day = "2026-10-06" },
		"wrong method":        func(_ *Claim, c *VerifiedCalendar) { c.Method = "POST" },
		"HTTP error":          func(_ *Claim, c *VerifiedCalendar) { c.Status = 403 },
		"partial content":     func(_ *Claim, c *VerifiedCalendar) { c.Status = 206 },
	} {
		t.Run(name, func(t *testing.T) {
			claim, response := example()
			change(&claim, &response)
			if Matches(testclock.Default(), claim, response, []byte(body)) {
				t.Fatal("accepted the wrong context")
			}
		})
	}
	for name, target := range map[string]string{
		"plain HTTP":      strings.Replace(calendarURL, "https:", "http:", 1),
		"another host":    strings.Replace(calendarURL, "my.itmo.ru", "my.itmo.ru.invalid", 1),
		"public schedule": strings.Replace(calendarURL, "personal/calendar", "sign/schedule", 1),
		"another day":     strings.ReplaceAll(calendarURL, day, "2026-10-03"),
		"multiple days":   strings.Replace(calendarURL, day, "2026-10-03", 1),
		"extra parameter": calendarURL + "&extra=1",
		"duplicate end":   calendarURL + "&date_end=" + day,
		"fragment":        calendarURL + "#fragment",
		"missing end":     strings.Split(calendarURL, "&")[0],
	} {
		t.Run(name, func(t *testing.T) {
			claim, response := example()
			response.URL = target
			if Matches(testclock.Default(), claim, response, []byte(body)) {
				t.Fatal("accepted another endpoint or date range")
			}
		})
	}
}

func TestMatchesRejectsIncompleteAmbiguousOrUnrelatedEvidence(t *testing.T) {
	replace := func(from, to string) string {
		t.Helper()
		if !strings.Contains(body, from) {
			t.Fatal("test setup: no such field")
		}
		return strings.Replace(body, from, to, 1)
	}
	for name, invalid := range map[string]string{
		"absent body":          "",
		"unexpected shape":     `{"error_code":0,"result":{}}`,
		"too deep":             strings.Repeat("[", 34) + strings.Repeat("]", 34),
		"empty result":         `{"error_code":0,"result":[]}`,
		"empty lessons":        replace(booked, ""),
		"null lessons":         replace("["+booked+"]", "null"),
		"missing result":       `{"error_code":0}`,
		"multiple days":        replace(`"result":[`, `"result":[{"date":"2026-10-03","lessons":null},`),
		"different group date": replace(day, "2026-10-03"),
		"API error":            replace(`"error_code":0`, `"error_code":137`),
		"no API status":        replace(`"error_code":0,`, ""),
		"null API status":      replace(`"error_code":0`, `"error_code":null`),
		"string API status":    replace(`"error_code":0`, `"error_code":"0"`),
		"duplicate status":     replace(`"error_code":0`, `"error_code":100,"error_code":0`),
		"absent signed":        replace(`"signed":true,`, ""),
		"unsigned":             replace(`"signed":true`, `"signed":false`),
		"string signed":        replace(`"signed":true`, `"signed":"true"`),
		"numeric signed":       replace(`"signed":true`, `"signed":1`),
		"duplicate signed":     replace(`"signed":true`, `"signed":false,"signed":true`),
		"no teacher":           replace(`"teacher_isu":200002,`, ""),
		"null teacher":         replace("200002", "null"),
		"fractional teacher":   replace("200002", "200002.1"),
		"string teacher":       replace("200002", `"200002"`),
		"duplicate teacher":    replace(`"teacher_isu":200002`, `"teacher_isu":200001,"teacher_\u0069su":200002`),
		"different lesson has signed": replace(booked,
			strings.Replace(booked, "200002", "200003", 1)+","+strings.NewReplacer(`"id":11`, `"id":12`, "true", "false").Replace(booked)),
		"missing ID":           replace(`"id":11,`, ""),
		"zero ID":              replace(`"id":11`, `"id":0`),
		"duplicate ID":         replace(booked, booked+","+booked),
		"different Moscow day": replace("21:15:00.123Z", "20:15:00.123Z"),
		"missing offset":       replace("21:15:00.123Z", "21:15:00"),
		"invalid offset":       replace("+03:00", "+03:60"),
		"invalid start":        replace("21:15:00.123Z", "25:15:00Z"),
		"wrong end day":        replace("2026-10-04T01:45", "2026-10-05T01:45"),
		"end before start":     replace("01:45", "00:10"),
		"missing end":          replace(`"date_end":"2026-10-04T01:45+03:00",`, ""),
		"truncated JSON":       body[:len(body)-1],
		"second document":      body + body,
		"oversize":             body + strings.Repeat(" ", 1<<20),
	} {
		t.Run(name, func(t *testing.T) {
			claim, response := example()
			if Matches(testclock.Default(), claim, response, []byte(invalid)) {
				t.Fatal("accepted invalid evidence")
			}
		})
	}
}
