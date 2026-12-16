package catalog

import (
	"testing"
	"time"
)

func at(t *testing.T, s string) time.Time {
	t.Helper()
	v, err := time.Parse("2006-01-02T15:04Z07:00", s)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func ptr[T any](v T) *T { return &v }

func TestNormalizedLessonEnd(t *testing.T) {
	for _, c := range []struct {
		name             string
		start, raw, want string
		slot             *string
	}{
		// The observed shape: Thursday 19:00 MSK with date_end on Tuesday 21:00 MSK, sent in UTC.
		{"weekly series 1", "2026-10-15T16:00Z", "2026-10-13T18:00Z", "2026-10-15T18:00Z", ptr("21:00")},
		{"weekly series 2", "2026-10-22T16:00Z", "2026-10-20T18:00Z", "2026-10-22T18:00Z", ptr("21:00")},
		{"consistent end wins over the slot", "2026-10-05T07:00Z", "2026-10-05T08:30Z", "2026-10-05T08:30Z", ptr("11:45")},
		{"raw time of day without slot", "2026-10-15T16:00Z", "2026-10-13T17:30Z", "2026-10-15T17:30Z", nil},
		{"raw time of day with blank slot", "2026-10-15T16:00Z", "2026-10-13T17:30Z", "2026-10-15T17:30Z", ptr("  ")},
		// 00:30 MSK on the 16th is 21:30 UTC on the 15th.
		{"Moscow date consistent", "2026-10-15T21:30Z", "2026-10-15T23:00Z", "2026-10-15T23:00Z", ptr("02:00")},
		{"Moscow date rebuilt", "2026-10-15T21:30Z", "2026-10-13T23:00Z", "2026-10-15T23:00Z", ptr("02:00")},
		{"slot with seconds", "2026-10-15T16:00Z", "2026-10-13T18:00Z", "2026-10-15T18:00Z", ptr(" 21:00:00 ")},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, ok := normalizedLessonEnd(at(t, c.start), at(t, c.raw), c.slot)
			if !ok || !got.Equal(at(t, c.want)) {
				t.Fatalf("got %v %v, want %s", got, ok, c.want)
			}
		})
	}
	for _, c := range []struct {
		name       string
		start, raw string
		slot       *string
	}{
		// 23:00 to 01:00 MSK would be rebuilt before its start.
		{"overnight", "2026-10-15T20:00Z", "2026-10-15T22:00Z", ptr("01:00")},
		{"too short", "2026-10-15T16:00Z", "2026-10-13T16:05Z", ptr("19:05")},
		{"too long", "2026-10-15T05:00Z", "2026-10-13T18:00Z", ptr("21:00")},
		{"equal", "2026-10-15T16:00Z", "2026-10-15T16:00Z", nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			if got, ok := normalizedLessonEnd(at(t, c.start), at(t, c.raw), c.slot); ok {
				t.Fatalf("got %v, want none", got)
			}
		})
	}
}

// A rebuilt end keeps the offset the raw end came with.
func TestNormalizedLessonEndKeepsRawOffset(t *testing.T) {
	start := time.Date(2026, 10, 15, 19, 0, 0, 0, time.FixedZone("", 3*3600))
	raw := time.Date(2026, 10, 13, 21, 0, 0, 0, time.FixedZone("", 3*3600))
	got, ok := normalizedLessonEnd(start, raw, ptr("21:00"))
	if !ok || got.Format(time.RFC3339) != "2026-10-15T21:00:00+03:00" {
		t.Fatalf("got %s %v", got.Format(time.RFC3339), ok)
	}
}

func TestParseLocalTime(t *testing.T) {
	for text, ok := range map[string]bool{
		"08:20": true, "23:59:59": true, "08:20:00.5": true, "8:20": false, "24:00": false, "08:60": false,
		"08:20:": false, "08:20:00.": false, "": false, "ab:cd": false,
	} {
		if _, _, _, _, got := parseLocalTime(text); got != ok {
			t.Errorf("parseLocalTime(%q) = %v, want %v", text, got, ok)
		}
	}
}
