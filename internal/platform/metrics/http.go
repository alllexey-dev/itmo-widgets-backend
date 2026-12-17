package metrics

import (
	"context"
	"strconv"
	"strings"
	"time"
)

// The HTTP metrics (docs/contracts/server-statistics.md).
var (
	// HTTP is every /api/ answer: dim1 the route group, dim2 the status class (2xx, 3xx, 4xx, 5xx).
	HTTP = MustDailyMetric("http")

	// HTTPMillis is every /api/ answer but the long-poll: dim1 the route group, dim2 a LatencyBucket label.
	HTTPMillis = MustDailyMetric("http_ms")
)

// OtherRouteGroup is the route group of a request no route matched.
const OtherRouteGroup = "other"

// StatusClass is the status class of a final status (204 is 2xx); false for a 1xx one and for anything that is no
// HTTP status.
func StatusClass(status int) (string, bool) {
	class := status / 100
	if class < 2 || class > 5 {
		return "", false
	}
	return strconv.Itoa(class) + "xx", true
}

// LatencyBucket is a latency bucket of http_ms: answers that took at most its upper bound, or longer than every
// finite bound (LatencyInf).
type LatencyBucket int

// The buckets, in order. The bounds are inclusive.
const (
	Latency10 LatencyBucket = iota
	Latency25
	Latency50
	Latency100
	Latency250
	Latency500
	Latency1000
	Latency2500
	Latency5000
	LatencyInf
)

var latencyBounds = [...]int64{10, 25, 50, 100, 250, 500, 1000, 2500, 5000}

// LatencyBuckets is every bucket in order, LatencyInf last.
func LatencyBuckets() []LatencyBucket {
	return []LatencyBucket{Latency10, Latency25, Latency50, Latency100, Latency250, Latency500, Latency1000, Latency2500, Latency5000, LatencyInf}
}

// UpperMillis is the inclusive upper bound in milliseconds; false for LatencyInf.
func (b LatencyBucket) UpperMillis() (int64, bool) {
	if b < 0 || int(b) >= len(latencyBounds) {
		return 0, false
	}
	return latencyBounds[b], true
}

// Label is the stored dim2: the upper bound in milliseconds, or "inf".
func (b LatencyBucket) Label() string {
	if upper, finite := b.UpperMillis(); finite {
		return strconv.FormatInt(upper, 10)
	}
	return "inf"
}

func (b LatencyBucket) String() string { return b.Label() }

// LatencyBucketOf is the first bucket whose bound elapsed does not exceed.
func LatencyBucketOf(elapsed time.Duration) LatencyBucket {
	for i, upper := range latencyBounds {
		if elapsed <= time.Duration(upper)*time.Millisecond {
			return LatencyBucket(i)
		}
	}
	return LatencyInf
}

// LatencyBucketFromLabel is the bucket stored as label; false when label is no bucket.
func LatencyBucketFromLabel(label string) (LatencyBucket, bool) {
	for _, bucket := range LatencyBuckets() {
		if bucket.Label() == label {
			return bucket, true
		}
	}
	return 0, false
}

const apiPrefix = "/api/"

// RouteGroup is the group of a route pattern: its literal first segment after /api/, 1-64 characters of [a-z0-9-];
// false when the pattern has none. The pattern is a path pattern ("/api/users/{isu}") or a ServeMux pattern with a
// method and a host ("GET /api/users/{isu}", "GET example.com/api/app"); "" is no match.
func RouteGroup(pattern string) (string, bool) {
	if _, rest, hasMethod := strings.Cut(pattern, " "); hasMethod {
		pattern = strings.TrimLeft(rest, " \t")
	}
	if slash := strings.IndexByte(pattern, '/'); slash > 0 {
		pattern = pattern[slash:] // a host
	}
	if !strings.HasPrefix(pattern, apiPrefix) {
		return "", false
	}
	segment, _, _ := strings.Cut(pattern[len(apiPrefix):], "/")
	if len(segment) < 1 || len(segment) > 64 {
		return "", false
	}
	for i := 0; i < len(segment); i++ {
		c := segment[i]
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return "", false
		}
	}
	return segment, true
}

// HTTPRecorder counts the /api/ answers. The router middleware that wraps everything else (the body limit and the
// authentication included, so their 413, 401 and 403 answers are counted too) calls it once per answer.
type HTTPRecorder struct {
	requests *DailyCounter
	latency  *DailyCounter
}

// NewHTTPRecorder declares the metrics http and http_ms in counters, so at most one recorder per DailyCounters.
func NewHTTPRecorder(counters *DailyCounters) *HTTPRecorder {
	return &HTTPRecorder{requests: counters.Counter(HTTP), latency: counters.Counter(HTTPMillis)}
}

// Observe counts one answer and times it.
//
// routePattern is the pattern of the route the request was for, matched the way the router would have matched it
// even when a middleware answered first (a 401 for GET /api/users/1 belongs to "GET /api/users/{isu}"); "" when no
// route matches, which counts as OtherRouteGroup. Never pass the raw path. status is the final status; a request
// that panicked out of the handler chain is passed as 500. A 1xx status counts no answer but is still timed.
// method is not part of any key: the pattern already carries what is stored.
func (r *HTTPRecorder) Observe(method, routePattern string, status int, elapsed time.Duration) {
	group := groupOf(routePattern)
	r.count(group, status)
	r.latency.Inc(context.Background(), group, LatencyBucketOf(elapsed).Label())
}

// ObserveUntimed counts one answer that waited by design, the agent long-poll GET /api/client/events when it
// parked: it is an answer of its route group, but its time says nothing about the server.
func (r *HTTPRecorder) ObserveUntimed(method, routePattern string, status int) {
	r.count(groupOf(routePattern), status)
}

func (r *HTTPRecorder) count(group string, status int) {
	if class, final := StatusClass(status); final {
		r.requests.Inc(context.Background(), group, class)
	}
}

func groupOf(routePattern string) string {
	if group, ok := RouteGroup(routePattern); ok {
		return group
	}
	return OtherRouteGroup
}
