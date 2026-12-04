package vecindex

import (
	"math"
	"testing"
)

// FuzzSplitRange holds the split of a scan to its contract for any chunk ids
// a file could hold: the ranges are in order, touch without overlapping,
// cover lo through hi exactly, and are no more than the workers asked for.
func FuzzSplitRange(f *testing.F) {
	for _, seed := range [][3]int64{{1, 1, 1}, {1, 1000, 4}, {math.MinInt64, math.MaxInt64, 1}, {math.MinInt64, math.MaxInt64, 3},
		{-5, 5, 100}, {math.MaxInt64 - 1, math.MaxInt64, 2}, {7, 3, 2}, {0, 0, 0}, {1, 9, -4}} {
		f.Add(seed[0], seed[1], seed[2])
	}
	f.Fuzz(func(t *testing.T, lo, hi, parts int64) {
		if parts > 1<<20 {
			parts %= 1 << 20
		}
		ranges := splitRange(lo, hi, int(parts))
		if hi < lo {
			if ranges != nil {
				t.Fatalf("an empty span gave %v", ranges)
			}
			return
		}
		if len(ranges) == 0 || int64(len(ranges)) > max(parts, 1) {
			t.Fatalf("%d ranges for %d parts", len(ranges), parts)
		}
		if ranges[0].From != lo || ranges[len(ranges)-1].UpTo != hi {
			t.Fatalf("covers %d..%d, want %d..%d", ranges[0].From, ranges[len(ranges)-1].UpTo, lo, hi)
		}
		for i, r := range ranges {
			if r.From > r.UpTo || r.Done() {
				t.Fatalf("range %d is empty: %+v", i, r)
			}
			if i > 0 && (ranges[i-1].UpTo == math.MaxInt64 || ranges[i-1].UpTo+1 != r.From) {
				t.Fatalf("ranges %d and %d do not meet: %+v %+v", i-1, i, ranges[i-1], r)
			}
		}
	})
}
