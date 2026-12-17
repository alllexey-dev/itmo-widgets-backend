package metrics

import (
	"maps"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestAnAnswerFallsIntoTheFirstBucketWhoseBoundItDoesNotExceed(t *testing.T) {
	cases := []struct {
		elapsed time.Duration
		want    LatencyBucket
	}{
		{-time.Millisecond, Latency10},
		{0, Latency10},
		{10 * time.Millisecond, Latency10},
		{10*time.Millisecond + time.Nanosecond, Latency25},
		{25 * time.Millisecond, Latency25},
		{999 * time.Millisecond, Latency1000},
		{5000 * time.Millisecond, Latency5000},
		{5000*time.Millisecond + time.Nanosecond, LatencyInf},
		{5001 * time.Millisecond, LatencyInf},
		{time.Hour, LatencyInf},
	}
	for _, c := range cases {
		if got := LatencyBucketOf(c.elapsed); got != c.want {
			t.Errorf("LatencyBucketOf(%v) = %v, want %v", c.elapsed, got, c.want)
		}
	}

	var labels []string
	for _, bucket := range LatencyBuckets() {
		labels = append(labels, bucket.Label())
	}
	want := []string{"10", "25", "50", "100", "250", "500", "1000", "2500", "5000", "inf"}
	if !slices.Equal(want, labels) {
		t.Errorf("labels = %v, want %v", labels, want)
	}
	if upper, finite := Latency250.UpperMillis(); upper != 250 || !finite {
		t.Errorf("Latency250.UpperMillis() = %d, %v", upper, finite)
	}
	if _, finite := LatencyInf.UpperMillis(); finite {
		t.Error("LatencyInf has an upper bound")
	}
	if bucket, ok := LatencyBucketFromLabel("inf"); !ok || bucket != LatencyInf {
		t.Errorf("LatencyBucketFromLabel(inf) = %v, %v", bucket, ok)
	}
	if bucket, ok := LatencyBucketFromLabel("2500"); !ok || bucket != Latency2500 {
		t.Errorf("LatencyBucketFromLabel(2500) = %v, %v", bucket, ok)
	}
	if _, ok := LatencyBucketFromLabel("7"); ok {
		t.Error("7 is a bucket")
	}
}

func TestTheGroupIsTheLiteralFirstSegmentAfterAPIOfThePattern(t *testing.T) {
	groups := map[string]string{
		"/api/users/{isu}":                "users",
		"/api/admin/stats/server":         "admin",
		"/api/app":                        "app",
		"GET /api/users/{isu}":            "users",
		"POST /api/sport/sign/sync":       "sport",
		"GET  /api/sport-sections/{id}":   "sport-sections",
		"GET example.com/api/app/version": "app",
		"/api/a1/{rest...}":               "a1",
		"/api/" + strings.Repeat("a", 64): strings.Repeat("a", 64),
	}
	for pattern, want := range groups {
		if got, ok := RouteGroup(pattern); !ok || got != want {
			t.Errorf("RouteGroup(%q) = %q, %v, want %q", pattern, got, ok, want)
		}
	}
	for _, pattern := range []string{
		"", "/", "/api", "/api/", "GET /api/", "/api/{group}/x", "GET /api/{rest...}", "/api/**", "/**", "/error",
		"/api/Users", "/api/a_b/x", "/apix/users", "/v2/api/users", "api/users", "GET /{$}",
		"/api/" + strings.Repeat("a", 65),
	} {
		if got, ok := RouteGroup(pattern); ok {
			t.Errorf("RouteGroup(%q) = %q, want none", pattern, got)
		}
	}
}

func TestTheStatusClass(t *testing.T) {
	classes := map[int]string{200: "2xx", 204: "2xx", 302: "3xx", 404: "4xx", 499: "4xx", 500: "5xx", 503: "5xx", 599: "5xx"}
	for status, want := range classes {
		if got, ok := StatusClass(status); !ok || got != want {
			t.Errorf("StatusClass(%d) = %q, %v, want %q", status, got, ok, want)
		}
	}
	for _, status := range []int{-1, 0, 100, 101, 199, 600} {
		if got, ok := StatusClass(status); ok {
			t.Errorf("StatusClass(%d) = %q, want none", status, got)
		}
	}
}

func TestAnswersCountByTheRouteGroupAndStatusClassAndAreTimed(t *testing.T) {
	counters := NewDailyCounters(lateEvening())
	recorder := NewHTTPRecorder(counters)

	recorder.Observe("PUT", "PUT /api/client/status", 200, 3*time.Millisecond)
	recorder.Observe("GET", "GET /api/client/me", 500, 30*time.Millisecond)
	recorder.Observe("GET", "GET /api/client/events", 400, 7*time.Second)
	recorder.Observe("GET", "GET /api/client/events", 401, time.Millisecond)
	recorder.Observe("GET", "GET /api/users/{isu}", 403, 11*time.Millisecond)

	want := map[DailyCounterKey]int64{
		{Day: today, Metric: HTTP, Dim1: "client", Dim2: "2xx"}:       1,
		{Day: today, Metric: HTTP, Dim1: "client", Dim2: "4xx"}:       2,
		{Day: today, Metric: HTTP, Dim1: "client", Dim2: "5xx"}:       1,
		{Day: today, Metric: HTTP, Dim1: "users", Dim2: "4xx"}:        1,
		{Day: today, Metric: HTTPMillis, Dim1: "client", Dim2: "10"}:  2,
		{Day: today, Metric: HTTPMillis, Dim1: "client", Dim2: "50"}:  1,
		{Day: today, Metric: HTTPMillis, Dim1: "client", Dim2: "inf"}: 1,
		{Day: today, Metric: HTTPMillis, Dim1: "users", Dim2: "25"}:   1,
	}
	assertCounts(t, want, counters.Drain())
}

func TestAPathNoRouteMatchesIsOtherAndItsSegmentsAreNeverStored(t *testing.T) {
	counters := NewDailyCounters(lateEvening())
	recorder := NewHTTPRecorder(counters)

	recorder.Observe("GET", "", 401, time.Millisecond)
	recorder.Observe("GET", "", 403, time.Millisecond)
	// A caller that passes the raw path against the rule still stores no id: a pattern has no group past the first
	// segment, and a wildcard first segment has none at all.
	recorder.Observe("GET", "GET /api/{rest...}", 404, time.Millisecond)
	recorder.Observe("GET", "/", 404, time.Millisecond)

	counted := counters.Drain()
	assertCounts(t, map[DailyCounterKey]int64{
		{Day: today, Metric: HTTP, Dim1: OtherRouteGroup, Dim2: "4xx"}:      4,
		{Day: today, Metric: HTTPMillis, Dim1: OtherRouteGroup, Dim2: "10"}: 4,
	}, counted)
}

func TestTheLongPollCountsOnceAndIsNotTimed(t *testing.T) {
	counters := NewDailyCounters(lateEvening())
	recorder := NewHTTPRecorder(counters)

	recorder.ObserveUntimed("GET", "GET /api/client/events", 200)

	assertCounts(t, map[DailyCounterKey]int64{{Day: today, Metric: HTTP, Dim1: "client", Dim2: "2xx"}: 1}, counters.Drain())
}

func TestAnInformationalStatusCountsNoAnswer(t *testing.T) {
	counters := NewDailyCounters(lateEvening())
	recorder := NewHTTPRecorder(counters)

	recorder.Observe("GET", "GET /api/app/version-info", 101, time.Millisecond)
	recorder.ObserveUntimed("GET", "GET /api/app/version-info", 101)

	counted := counters.Drain()
	if !maps.Equal(counted, map[DailyCounterKey]int64{{Day: today, Metric: HTTPMillis, Dim1: "app", Dim2: "10"}: 1}) {
		t.Fatalf("counted %v", counted)
	}
}

func TestOneRecorderPerCounters(t *testing.T) {
	counters := NewDailyCounters(lateEvening())
	NewHTTPRecorder(counters)
	mustPanic(t, "a second recorder", func() { NewHTTPRecorder(counters) })
}

// The signature of httpx.Observer, repeated here so this package's tests do not depend on httpx.
var _ interface {
	Observe(method, pattern string, status int, elapsed time.Duration)
} = (*HTTPRecorder)(nil)
