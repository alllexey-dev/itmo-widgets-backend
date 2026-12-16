package adminstats

import (
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/apierr"
	"github.com/alllexey-dev/itmo-widgets-backend/internal/platform/jsonx"
)

// isoDay is java.time's ISO_LOCAL_DATE, as Spring binds a LocalDate request parameter: a four-digit year, or a
// signed year of more digits ("+10000-01-01"), then a month and a day that exist.
var isoDay = regexp.MustCompile(`^(\d{4}|[+-]\d{5,9}|-\d{4})-(\d{2})-(\d{2})$`)

// queryDay reads an optional day parameter of the admin statistics and audit: missing or blank is nil, a day that
// cannot be read is 400 invalid_request "Invalid request parameter". A year past 9999 is a day like any other, so the
// period and filter rules answer it as Kotlin does.
func queryDay(text string) (*jsonx.LocalDate, error) {
	if strings.TrimSpace(text) == "" {
		return nil, nil
	}
	m := isoDay.FindStringSubmatch(text)
	if m == nil {
		return nil, apierr.InvalidParameter()
	}
	year, _ := strconv.Atoi(m[1])
	month, _ := strconv.Atoi(m[2])
	day, _ := strconv.Atoi(m[3])
	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, time.UTC)
	if month < 1 || month > 12 || t.Day() != day || t.Month() != time.Month(month) {
		return nil, apierr.InvalidParameter()
	}
	d := jsonx.DateOf(t)
	return &d, nil
}
