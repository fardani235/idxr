package vecindex

import (
	"context"
	"os"
	"runtime"
	"sort"
	"strconv"
	"testing"
	"time"

	"idxr/internal/index"
)

// TestScaleBenchmark measures the three modes on a large synthetic corpus:
// the query latency of each, the build time of the approximate index, its
// recall, and the memory a query needs. It is the measurement behind the
// thresholds (vector-search-at-scale 4.3) and is not part of the suite: it
// fills an index of up to a gigabyte, so it runs only when asked for.
//
//	IDXR_BENCH_VECTORS=1000000 IDXR_BENCH_DIMS=768 go test ./internal/vecindex -run TestScaleBenchmark -v -timeout 2h
func TestScaleBenchmark(t *testing.T) {
	n, _ := strconv.Atoi(os.Getenv("IDXR_BENCH_VECTORS"))
	if n <= 0 {
		t.Skip("set IDXR_BENCH_VECTORS to run the benchmark")
	}
	dims, _ := strconv.Atoi(os.Getenv("IDXR_BENCH_DIMS"))
	if dims <= 0 {
		dims = 768
	}
	const k = 10
	queries, _ := strconv.Atoi(os.Getenv("IDXR_BENCH_QUERIES"))
	if queries <= 0 {
		queries = 20
	}
	ctx := context.Background()
	s := openStore(t)
	c := newCorpus(dims, 2000, 0.9, 11)

	start := time.Now()
	fill(t, s, c, n)
	t.Logf("%d vectors of %d dimensions (%d MB) on %d CPUs; filled in %s",
		n, dims, n*dims>>20, runtime.GOMAXPROCS(0), time.Since(start).Round(time.Second))
	st, err := s.Embedding()
	if err != nil {
		t.Fatal(err)
	}
	qs := make([][]float32, queries)
	for i := range qs {
		qs[i] = make([]float32, dims)
		c.vector(qs[i])
	}

	// measure runs every query once and reports the median latency and the
	// peak rise of the live heap.
	measure := func(name string, idx Index, sample *func()) [][]int64 {
		t.Helper()
		var lat []time.Duration
		out := make([][]int64, len(qs))
		grew := heapGrowth(func(smp func()) {
			if sample != nil {
				*sample = smp
			}
			for i, q := range qs {
				begin := time.Now()
				got, err := idx.TopK(ctx, q, k, -2)
				if err != nil {
					t.Fatal(err)
				}
				lat = append(lat, time.Since(begin))
				for _, g := range got {
					out[i] = append(out[i], g.ID)
				}
				smp()
			}
		})
		sort.Slice(lat, func(i, j int) bool { return lat[i] < lat[j] })
		t.Logf("%-28s median %8s  slowest %8s  heap +%.1f MB", name, lat[len(lat)/2].Round(time.Millisecond/10),
			lat[len(lat)-1].Round(time.Millisecond/10), float64(grew)/(1<<20))
		return out
	}

	begin := time.Now()
	count, err := s.VectorCount(ctx)
	if err != nil || count != n {
		t.Fatal(count, err)
	}
	t.Logf("counting the vectors: %s", time.Since(begin).Round(time.Millisecond/10))

	var exactIDs [][]int64
	for _, workers := range []int{1, runtime.GOMAXPROCS(0)} {
		d := &disk{store: s, dims: dims, n: n, o: fromLimits(index.VectorLimits{Workers: workers}.Filled())}
		var sample func()
		d.pageRead = func() {
			if sample != nil {
				sample()
			}
		}
		exactIDs = measure("exact, "+strconv.Itoa(workers)+" workers", d, &sample)
	}

	if os.Getenv("IDXR_BENCH_ONLY") == "exact" {
		return
	}
	if n <= 200_000 {
		begin = time.Now()
		var mem Index
		grew := heapGrowth(func(sample func()) {
			if mem, err = Open(s, st, Options{MemoryMax: n}); err != nil {
				t.Fatal(err)
			}
			sample()
			sample()
			sample()
			sample()
		})
		t.Logf("memory: loaded in %s, heap +%.1f MB", time.Since(begin).Round(time.Millisecond), float64(grew)/(1<<20))
		measure("memory", mem, nil)
		mem.Close()
	}

	var built index.VectorBuild
	grew := heapGrowth(func(sample func()) {
		calls := 0
		built, err = s.BuildVectorIndex(ctx, 0, func(done, total int) {
			if calls++; calls%2 == 0 {
				for i := 0; i < 4; i++ {
					sample()
				}
			}
		})
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("approximate index: %d lists built in %s, heap +%.1f MB", built.Lists, built.Took.Round(time.Millisecond), float64(grew)/(1<<20))

	for _, probes := range []int{8, 16, 32} {
		idx, err := Open(s, st, Options{MemoryMax: 1, ExactMax: 2, Probes: probes})
		if err != nil || idx.Kind() != IVF {
			t.Fatalf("%v %v", idx, err)
		}
		got := measure("ivf, "+strconv.Itoa(probes)+" probes", idx, nil)
		hit, total := 0, 0
		for i := range got {
			in := map[int64]bool{}
			for _, id := range got[i] {
				in[id] = true
			}
			for _, id := range exactIDs[i] {
				total++
				if in[id] {
					hit++
				}
			}
		}
		t.Logf("%-28s recall@%d %.3f", "", k, float64(hit)/float64(total))
		idx.Close()
	}
	if info, err := os.Stat(s.Path()); err == nil {
		t.Logf("index file: %d MB", info.Size()>>20)
	}
}
