package metrics

import "testing"

func assertMillis(t *testing.T, want int, counts map[string]int64, quantile float64) {
	t.Helper()
	if got, ok := LatencyMillis(counts, quantile); !ok || got != want {
		t.Errorf("LatencyMillis(%v, %v) = %d, %v, want %d", counts, quantile, got, ok, want)
	}
}

func TestAPercentileInterpolatesInsideTheBucketThatHoldsItsRank(t *testing.T) {
	// 100 answers: 50 up to 10 ms, 40 up to 25 ms, 10 up to 50 ms.
	counts := map[string]int64{"10": 50, "25": 40, "50": 10}

	// Rank 50 is the last of the first bucket: its upper bound.
	assertMillis(t, 10, counts, Median)
	// Rank 95 is the 5th of 10 in (25, 50]: halfway, 37.5 rounded half up.
	assertMillis(t, 38, counts, P95)
	// Rank 25 is half of the first bucket, which starts at 0.
	assertMillis(t, 5, counts, 0.25)
	assertMillis(t, 50, counts, 1.0)
}

func TestEmptyBucketsAreSkippedAndARankPastEveryBoundReadsAsTheHighestOne(t *testing.T) {
	assertMillis(t, 175, map[string]int64{"250": 2}, Median)
	assertMillis(t, 5000, map[string]int64{"10": 1, "inf": 9}, Median)
	assertMillis(t, 5000, map[string]int64{"inf": 1}, P95)
}

func TestNothingTimedHasNoPercentileAndUnknownLabelsAreIgnored(t *testing.T) {
	for _, counts := range []map[string]int64{nil, {}, {"10": 0, "7": 5}} {
		if got, ok := LatencyMillis(counts, Median); ok {
			t.Errorf("LatencyMillis(%v) = %d, want none", counts, got)
		}
		if got := latencyOrNil(counts, Median); got != nil {
			t.Errorf("latencyOrNil(%v) = %d, want nil", counts, *got)
		}
	}
	assertMillis(t, 10, map[string]int64{"10": 1, "7": 5}, P95)
}

func TestTheFiguresOfTheStatisticsTest(t *testing.T) {
	// The same arithmetic as the PostgreSQL statistics test, without the database.
	day := map[string]int64{"10": 5, "100": 5, "inf": 3}
	// 13 timed answers: the median's rank 6.5 is the 1.5th of the five in 50-100 ms.
	assertMillis(t, 65, day, Median)
	assertMillis(t, 5000, day, P95)
	// Two answers in 10-25 ms: ranks 1 and 1.9.
	assertMillis(t, 18, map[string]int64{"25": 2}, Median)
	assertMillis(t, 24, map[string]int64{"25": 2}, P95)
	assertMillis(t, 95, map[string]int64{"10": 5, "100": 5}, P95)
}

func TestTheQuantileIsAbove0AndAtMost1(t *testing.T) {
	for _, bad := range []float64{0, -0.5, 1.5} {
		mustPanic(t, "a bad quantile", func() { LatencyMillis(map[string]int64{"10": 1}, bad) })
	}
}
