package replay

import (
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/alllexey-dev/itmo-widgets-backend/internal/replay/jsontree"
)

// counterKey is one stats_daily row as the database comparison sees it: http_ms rows are folded over the bucket.
type counterKey struct{ day, metric, dim1, dim2 string }

// driverLoad counts the requests the driver sent outside the compared steps (the polls of Await), per side, as each
// backend counts them in stats_daily. How many polls a side needs is the timing of its jobs, not its behavior: the
// database comparison takes them out before it compares the http and http_ms rows.
type driverLoad [2]map[counterKey]int64

func (l *driverLoad) add(side Side, cov *Coverage, method, path string, status int, at time.Time) {
	if l[side] == nil {
		l[side] = map[counterKey]int64{}
	}
	pathOnly, _, _ := strings.Cut(path, "?")
	group := routeGroupOf(cov.Template(method, pathOnly))
	day := at.In(moscow).Format(time.DateOnly)
	if class := status / 100; class >= 2 && class <= 5 {
		l[side][counterKey{day, "http", group, strconv.Itoa(class) + "xx"}]++
	}
	if status > 0 {
		l[side][counterKey{day, "http_ms", group, "any latency"}]++
	}
}

// routeGroupOf is the stats_daily route group of an operation ("GET /api/admin/reviews/sync" is admin), "other"
// when no operation matched: the rule of both backends (docs/contracts/server-statistics.md).
func routeGroupOf(op string) string {
	_, path, ok := strings.Cut(op, " ")
	if !ok || !strings.HasPrefix(path, "/api/") {
		return "other"
	}
	seg, _, _ := strings.Cut(strings.TrimPrefix(path, "/api/"), "/")
	if len(seg) < 1 || len(seg) > 64 {
		return "other"
	}
	for _, c := range seg {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return "other"
		}
	}
	return seg
}

// subtractDriverLoad takes the driver's own requests of a side out of its stats_daily rows (after foldLatency). A
// row that drops to zero goes; a count the driver made that has no row, or a smaller one, is returned as a note: the
// backend counted fewer answers than it gave, which the comparison must not hide.
func subtractDriverLoad(rows []*jsontree.Node, load map[counterKey]int64) ([]*jsontree.Node, []string) {
	left := map[counterKey]int64{}
	for k, v := range load {
		left[k] = v
	}
	out := make([]*jsontree.Node, 0, len(rows))
	for _, r := range rows {
		text := func(col string) string {
			if n := r.Get(col); n != nil {
				return n.Text
			}
			return ""
		}
		key := counterKey{text("day"), text("metric"), text("dim1"), text("dim2")}
		n, ok := left[key]
		if !ok {
			out = append(out, r)
			continue
		}
		v, _ := strconv.ParseInt(text("value"), 10, 64)
		take := min(n, v)
		left[key] = n - take
		if left[key] == 0 {
			delete(left, key)
		}
		if v-take == 0 {
			continue
		}
		cp := &jsontree.Node{Kind: jsontree.Object, Keys: append([]string(nil), r.Keys...), Vals: append([]*jsontree.Node(nil), r.Vals...)}
		for i, k := range cp.Keys {
			if k == "value" {
				cp.Vals[i] = &jsontree.Node{Kind: jsontree.Number, Text: strconv.FormatInt(v-take, 10)}
			}
		}
		out = append(out, cp)
	}
	var notes []string
	for k, n := range left {
		notes = append(notes, fmt.Sprintf("%s %s %s %s: %d requests of the driver not counted", k.day, k.metric, k.dim1, k.dim2, n))
	}
	sort.Strings(notes)
	return out, notes
}

// summary lists the driver's own requests per side for the report's notes.
func (l *driverLoad) summary() string {
	var parts []string
	for _, side := range Sides {
		var keys []string
		for k, n := range l[side] {
			if k.metric == "http" {
				keys = append(keys, fmt.Sprintf("%s %s %d", k.dim1, k.dim2, n))
			}
		}
		sort.Strings(keys)
		if len(keys) == 0 {
			keys = []string{"none"}
		}
		parts = append(parts, fmt.Sprintf("%s: %s", side, strings.Join(keys, ", ")))
	}
	return "stats_daily http and http_ms without the driver's polls (Await) of each side; " + strings.Join(parts, "; ")
}
