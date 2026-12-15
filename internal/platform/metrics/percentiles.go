package metrics

import "math"

// The quantiles of the admin statistics.
const (
	Median = 0.5
	P95    = 0.95
)

// LatencyMillis is a percentile of response time from http_ms bucket counts, the way Prometheus'
// histogram_quantile reads a histogram: find the bucket that holds the rank and interpolate linearly between its
// bounds (the first bucket starts at 0). A rank in LatencyInf has no upper bound and reads as the highest finite
// one, 5000. So a value is as precise as its bucket is wide.
//
// counts are http_ms sums by dim2 as DailyCounterReader returns them; labels that are no LatencyBucket are
// ignored. The result is rounded half up; false when nothing was timed. quantile must be in (0, 1]: anything else
// is a bug of the caller and panics.
func LatencyMillis(counts map[string]int64, quantile float64) (int, bool) {
	if !(quantile > 0 && quantile <= 1) {
		panic("metrics: quantile must be in (0, 1]")
	}
	var byBucket [LatencyInf + 1]int64
	var total int64
	for label, count := range counts {
		if bucket, ok := LatencyBucketFromLabel(label); ok {
			byBucket[bucket] = count
			total += count
		}
	}
	if total <= 0 {
		return 0, false
	}
	// The explicit conversion rounds the product, as the JVM does: without it the compiler may fuse it with the
	// subtraction below into one FMA (arm64), and 0.95*100-90 would come out just under 5.
	rank := float64(quantile * float64(total))
	var below, lower int64
	for bucket, upper := range latencyBounds {
		count := byBucket[bucket]
		if count > 0 && float64(below+count) >= rank {
			// The values are never negative, so rounding half away from zero is rounding half up.
			return int(math.Round(float64(lower) + float64(upper-lower)*(rank-float64(below))/float64(count))), true
		}
		below += count
		lower = upper
	}
	// The rank is past every finite bound.
	return int(lower), true
}

func latencyOrNil(counts map[string]int64, quantile float64) *int {
	if millis, ok := LatencyMillis(counts, quantile); ok {
		return &millis
	}
	return nil
}
