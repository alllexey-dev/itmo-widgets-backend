package reviewsync

import (
	"regexp"
	"strconv"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

var (
	dateTime   = regexp.MustCompile(`^\d{1,2}:\d{2} (\d{2})\.(\d{2})\.(\d{4})$`)
	beforeYear = regexp.MustCompile(`^до (\d{4})$`)
)

// parseDate reads the provider's date: `12:18 25.01.2025` keeps only the date, `до 2024` only the year. At most one
// result is set; both are nil when the date has no known form or names no real day.
func parseDate(raw string) (writtenOn *jsonx.LocalDate, writtenBeforeYear *int) {
	if m := dateTime.FindStringSubmatch(raw); m != nil {
		day, _ := strconv.Atoi(m[1])
		month, _ := strconv.Atoi(m[2])
		year, _ := strconv.Atoi(m[3])
		t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
		if t.Day() != day || int(t.Month()) != month || t.Year() != year {
			return nil, nil
		}
		date := jsonx.LocalDate{Year: year, Month: time.Month(month), Day: day}
		return &date, nil
	}
	if m := beforeYear.FindStringSubmatch(raw); m != nil {
		year, _ := strconv.Atoi(m[1])
		return nil, &year
	}
	return nil, nil
}
