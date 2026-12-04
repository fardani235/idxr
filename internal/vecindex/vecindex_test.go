package vecindex

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"path/filepath"
	"reflect"
	"runtime"
	"runtime/debug"
	"sort"
	"sync/atomic"
	"testing"

	"idxr/internal/index"
	"idxr/internal/vec"
)

// corpus generates synthetic vectors around a number of directions, the way
// passages of one topic sit near each other. The same seed gives the same
// vectors.
type corpus struct {
	dims    int
	centres [][]float32
	noise   float32
	rng     *rand.Rand
}

func newCorpus(dims, centres int, noise float32, seed uint64) *corpus {
	c := &corpus{dims: dims, noise: noise, rng: rand.New(rand.NewPCG(seed, 17))}
	for i := 0; i < centres; i++ {
		v := make([]float32, dims)
		for j := range v {
			v[j] = float32(c.rng.NormFloat64())
		}
		c.centres = append(c.centres, v)
	}
	return c
}

// vector writes one vector near a random direction.
func (c *corpus) vector(v []float32) {
	centre := c.centres[c.rng.IntN(len(c.centres))]
	for j := range v {
		v[j] = centre[j] + c.noise*float32(c.rng.NormFloat64())
	}
}

func openStore(t testing.TB) *index.Store {
	t.Helper()
	s, err := index.Open(filepath.Join(t.TempDir(), "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func fill(t testing.TB, s *index.Store, c *corpus, n int) []int64 {
	t.Helper()
	ids, err := index.FillVectorsForTest(s, "synthetic", "test", c.dims, n, func(_ int, v []float32) { c.vector(v) })
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func open(t testing.TB, s *index.Store, o Options) Index {
	t.Helper()
	st, err := s.Embedding()
	if err != nil {
		t.Fatal(err)
	}
	idx, err := Open(s, st, o)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { idx.Close() })
	return idx
}

func topK(t testing.TB, idx Index, q []float32, k int, min float32) []vec.Scored {
	t.Helper()
	got, err := idx.TopK(context.Background(), q, k, min)
	if err != nil {
		t.Fatal(err)
	}
	return got
}

// 2.1: one index scanned in memory and from disk gives the same chunk ids,
// scores, and order, including between vectors that tie, whatever the page
// size and the number of workers.
func TestDiskScanMatchesMemoryScan(t *testing.T) {
	const n, dims = 5000, 48
	s := openStore(t)
	c := newCorpus(dims, 30, 0.6, 1)
	// Every fifth vector repeats the one before it, so many scores tie, and
	// some vectors are zero, which have no direction.
	var prev []float32
	i := 0
	_, err := index.FillVectorsForTest(s, "synthetic", "test", dims, n, func(_ int, v []float32) {
		switch {
		case i%5 == 4:
			copy(v, prev)
		case i%97 == 0:
		default:
			c.vector(v)
		}
		prev = append(prev[:0], v...)
		i++
	})
	if err != nil {
		t.Fatal(err)
	}
	mem := open(t, s, Options{MemoryMax: n})
	if mem.Kind() != Memory || mem.Len() != n || mem.Dims() != dims {
		t.Fatalf("memory index: %s, %d vectors of %d", mem.Kind(), mem.Len(), mem.Dims())
	}
	queries := make([][]float32, 6)
	for i := range queries {
		queries[i] = make([]float32, dims)
		c.vector(queries[i])
	}
	for _, o := range []Options{
		{MemoryMax: 1, Page: 7, Workers: 2},
		{MemoryMax: 1, Page: 97, Workers: 1},
		{MemoryMax: 1, Page: 97, Workers: 3},
		{MemoryMax: 1, Page: 1024, Workers: 8},
		{MemoryMax: 1, Page: 60_000, Workers: 64},
		{MemoryMax: 1},
	} {
		disk := open(t, s, o)
		if disk.Kind() != Exact || disk.Len() != n || disk.Dims() != dims {
			t.Fatalf("%+v: %s, %d vectors of %d", o, disk.Kind(), disk.Len(), disk.Dims())
		}
		for qi, q := range queries {
			if o.Page < 50 && qi > 0 {
				break // a page of seven vectors is 700 reads a scan
			}
			for _, k := range []int{1, 20, 333} {
				for _, min := range []float32{-2, 0.5, 0.99} {
					want, got := topK(t, mem, q, k, min), topK(t, disk, q, k, min)
					if !reflect.DeepEqual(got, want) {
						t.Fatalf("%+v, query %d, k %d, floor %v: the scans differ\ndisk   %v\nmemory %v", o, qi, k, min, got, want)
					}
					if k == 20 && min == -2 && (len(got) != 20 || got[0].Score < got[19].Score) {
						t.Fatalf("an unlikely ranking: %v", got)
					}
				}
			}
		}
		// The edges answer as the memory scan does.
		if got := topK(t, disk, queries[0], 0, 0); got != nil {
			t.Fatalf("k = 0: %v", got)
		}
		if got := topK(t, disk, make([]float32, dims), 5, -2); got != nil {
			t.Fatalf("a zero query: %v", got)
		}
		if _, err := disk.TopK(context.Background(), queries[0][:dims-1], 5, 0); err == nil {
			t.Fatal("a query of another size was accepted")
		}
		nan := append([]float32(nil), queries[0]...)
		nan[3] = float32(math.NaN())
		if got := topK(t, disk, nan, 5, -2); got != nil {
			t.Fatalf("a query that is not finite: %v", got)
		}
	}
}

// The ranges of a scan cover every chunk id exactly once, at the edges of
// the integers too: the ids come from a file.
func TestSplitRange(t *testing.T) {
	const minInt, maxInt = math.MinInt64, math.MaxInt64
	for _, c := range []struct {
		lo, hi int64
		parts  int
	}{
		{1, 1, 1}, {1, 1, 8}, {1, 2, 8}, {1, 10, 3}, {1, 10, 10}, {1, 10, 11}, {5, 1000, 7}, {1, 1_000_000, 4},
		{-10, 10, 4}, {minInt, minInt + 5, 3}, {maxInt - 5, maxInt, 3}, {minInt, maxInt, 1}, {minInt, maxInt, 2},
		{minInt, maxInt, 7}, {0, maxInt, 256}, {minInt, 0, 256}, {3, 9, 0}, {3, 9, -2},
	} {
		ranges := splitRange(c.lo, c.hi, c.parts)
		if len(ranges) == 0 || len(ranges) > max(c.parts, 1) {
			t.Fatalf("%+v: %d ranges", c, len(ranges))
		}
		if ranges[0].From != c.lo || ranges[len(ranges)-1].UpTo != c.hi {
			t.Fatalf("%+v: covers %d..%d", c, ranges[0].From, ranges[len(ranges)-1].UpTo)
		}
		for i, r := range ranges {
			if r.From > r.UpTo {
				t.Fatalf("%+v: range %d is empty: %+v", c, i, r)
			}
			if i > 0 && (ranges[i-1].UpTo == maxInt || r.From != ranges[i-1].UpTo+1) {
				t.Fatalf("%+v: ranges %d and %d do not meet: %+v %+v", c, i-1, i, ranges[i-1], r)
			}
		}
	}
	if got := splitRange(5, 4, 3); got != nil {
		t.Fatalf("an empty range: %v", got)
	}
}

// heapGrowth runs f and returns how far the live heap rose above where it
// started, sampled each time sample is called.
func heapGrowth(f func(sample func())) uint64 {
	defer debug.SetGCPercent(debug.SetGCPercent(10))
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	base := m.HeapAlloc
	var peak atomic.Uint64
	var calls atomic.Int64
	f(func() {
		if calls.Add(1)%4 != 0 {
			return
		}
		var m runtime.MemStats
		runtime.ReadMemStats(&m)
		for {
			old := peak.Load()
			if m.HeapAlloc <= old || peak.CompareAndSwap(old, m.HeapAlloc) {
				break
			}
		}
	})
	if p := peak.Load(); p > base {
		return p - base
	}
	return 0
}

// 2.1: a query in the disk mode does not read the vector set into memory.
// The corpus is 24 MB of vectors; the heap may rise by 4 MB, a bound that
// does not depend on the corpus.
func TestDiskScanMemoryIsBounded(t *testing.T) {
	if testing.Short() {
		t.Skip("fills a large index")
	}
	const n, dims, bound = 96_000, 256, 4 << 20
	s := openStore(t)
	c := newCorpus(dims, 50, 0.5, 2)
	fill(t, s, c, n)
	q := make([]float32, dims)
	c.vector(q)

	d := open(t, s, Options{MemoryMax: 1, Workers: 4}).(*disk)
	var pages atomic.Int64
	var got []vec.Scored
	grew := heapGrowth(func(sample func()) {
		d.pageRead = func() { pages.Add(1); sample() }
		got = topK(t, d, q, 20, -2)
	})
	if len(got) != 20 {
		t.Fatalf("%d results", len(got))
	}
	if want := int64(n / 1024); pages.Load() < want {
		t.Fatalf("%d pages for %d vectors", pages.Load(), n)
	}
	t.Logf("scanned %d MB of vectors in %d pages; the heap rose by %.2f MB", n*dims>>20, pages.Load(), float64(grew)/(1<<20))
	if grew > bound {
		t.Fatalf("the heap rose by %d bytes, the bound is %d", grew, bound)
	}
	// The same scan in memory needs the whole set, which is what the bound
	// rules out: the comparison shows the measurement can tell them apart.
	var set *vec.Set
	loaded := heapGrowth(func(sample func()) {
		var err error
		if set, err = s.Vectors(context.Background()); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 8; i++ {
			sample()
		}
	})
	if loaded < n*dims || set.Len() != n {
		t.Fatalf("loading %d vectors raised the heap by only %d bytes", set.Len(), loaded)
	}
	runtime.KeepAlive(set)
}

// 2.1: a cancelled context stops the scan between pages.
func TestDiskScanStopsWhenCancelled(t *testing.T) {
	const n, dims = 20_000, 16
	s := openStore(t)
	c := newCorpus(dims, 10, 0.5, 3)
	fill(t, s, c, n)
	q := make([]float32, dims)
	c.vector(q)

	d := open(t, s, Options{MemoryMax: 1, Page: 100, Workers: 2}).(*disk)
	ctx, cancel := context.WithCancel(context.Background())
	var pages atomic.Int64
	d.pageRead = func() {
		if pages.Add(1) == 3 {
			cancel()
		}
	}
	got, err := d.TopK(ctx, q, 10, -2)
	if !errors.Is(err, context.Canceled) || got != nil {
		t.Fatalf("a cancelled scan: %v, %v", got, err)
	}
	// Each worker may finish the page it was reading; none starts another.
	if p := pages.Load(); p > 3+2 {
		t.Fatalf("%d of %d pages were read after the cancel", p, n/100)
	}
	// Cancelled before it starts: nothing is read.
	pages.Store(100)
	if _, err := d.TopK(ctx, q, 10, -2); !errors.Is(err, context.Canceled) || pages.Load() != 100 {
		t.Fatalf("a scan under a cancelled context: %v, %d pages", err, pages.Load()-100)
	}
}

// 4.1: the index is chosen by the two sizes and by whether a valid
// approximate index exists.
func TestOpenChoosesByTheCorpusSize(t *testing.T) {
	const n, dims = 3000, 16
	s := openStore(t)
	c := newCorpus(dims, 20, 0.5, 4)
	fill(t, s, c, n)
	for _, tc := range []struct {
		name string
		o    Options
		want Kind
	}{
		{"at the first size", Options{MemoryMax: n, ExactMax: 2 * n}, Memory},
		{"the defaults", Options{}, Memory},
		{"above the first size", Options{MemoryMax: n - 1, ExactMax: 2 * n}, Exact},
		{"at the second size", Options{MemoryMax: 10, ExactMax: n}, Exact},
		{"above the second size, no approximate index", Options{MemoryMax: 10, ExactMax: n - 1}, Exact},
	} {
		if got := open(t, s, tc.o).Kind(); got != tc.want {
			t.Errorf("%s: %s, want %s", tc.name, got, tc.want)
		}
	}
	if _, err := s.BuildVectorIndex(context.Background(), 2, nil); err != nil {
		t.Fatal(err)
	}
	if got := open(t, s, Options{MemoryMax: 10, ExactMax: n - 1}).Kind(); got != IVF {
		t.Fatalf("above the second size with a valid approximate index: %s", got)
	}
	if got := open(t, s, Options{MemoryMax: 10, ExactMax: n}).Kind(); got != Exact {
		t.Fatalf("an approximate index was used at the second size: %s", got)
	}
	if d := Defaults(); d.MemoryMax != 50_000 || d.ExactMax != 100_000 || d.Page != 1024 || d.Probes != 16 || d.Workers != runtime.GOMAXPROCS(0) {
		t.Fatalf("defaults = %+v", d)
	}

	// An index without vectors opens, and answers nothing.
	empty := openStore(t)
	idx := open(t, empty, Options{})
	if got := topK(t, idx, make([]float32, 4), 5, 0); got != nil || idx.Len() != 0 {
		t.Fatalf("an empty index: %v", got)
	}
	if _, err := Open(nil, index.EmbeddingState{}, Options{}); err == nil {
		t.Fatal("no store")
	}
}

// recall is the share of the exact top k that the approximate top k holds.
func recall(exact, approx []vec.Scored) float64 {
	if len(exact) == 0 {
		return 1
	}
	in := map[int64]bool{}
	for _, s := range approx {
		in[s.ID] = true
	}
	hit := 0
	for _, s := range exact {
		if in[s.ID] {
			hit++
		}
	}
	return float64(hit) / float64(len(exact))
}

// recallFloor is the stated floor: the mean recall at k = 10 with the
// default probes on 20,000 synthetic vectors of 64 dimensions.
const recallFloor = 0.90

// 3.2: the approximate index reaches the recall floor against the exact
// ranking, reads no more than Probes lists, and scores what it returns
// exactly.
func TestApproximateIndexRecall(t *testing.T) {
	if testing.Short() {
		t.Skip("builds an approximate index")
	}
	const n, dims, k, queries = 20_000, 64, 10, 200
	s := openStore(t)
	c := newCorpus(dims, 400, 0.9, 5)
	fill(t, s, c, n)
	built, err := s.BuildVectorIndex(context.Background(), 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	if built.Lists != 142 || built.Vectors != n {
		t.Fatalf("built = %+v", built)
	}
	exact := open(t, s, Options{MemoryMax: n})
	approx := open(t, s, Options{MemoryMax: 10, ExactMax: 1000})
	x, ok := approx.(*ivf)
	if !ok || approx.Kind() != IVF || approx.Len() != n || approx.Dims() != dims {
		t.Fatalf("the approximate index was not opened: %s", approx.Kind())
	}
	probes := Defaults().Probes
	// The most vectors 16 lists can hold: the bound on what a query reads.
	lists, err := s.VectorLists(context.Background(), dims)
	if err != nil {
		t.Fatal(err)
	}
	sizes := make([]int, len(lists))
	for i, l := range lists {
		sizes[i] = l.Count
	}
	sort.Sort(sort.Reverse(sort.IntSlice(sizes)))
	readBound := int64(0)
	for _, c := range sizes[:probes] {
		readBound += int64(c)
	}

	var sum, worst float64 = 0, 1
	maxProbed, maxRead := int64(0), int64(0)
	q := make([]float32, dims)
	for i := 0; i < queries; i++ {
		c.vector(q)
		want := topK(t, exact, q, k, -2)
		got := topK(t, approx, q, k, -2)
		if x.fellBack.Load() {
			t.Fatal("a valid approximate index fell back to the exact scan")
		}
		maxProbed, maxRead = max(maxProbed, x.probed.Load()), max(maxRead, x.read.Load())
		// What it returns is ranked, and scored exactly: a chunk in both
		// lists has one score.
		byID := map[int64]float32{}
		for _, w := range want {
			byID[w.ID] = w.Score
		}
		for j, g := range got {
			if score, both := byID[g.ID]; both && score != g.Score {
				t.Fatalf("chunk %d scored %v, exactly %v", g.ID, g.Score, score)
			}
			if j > 0 && !vec.Better(got[j-1], g) {
				t.Fatalf("out of order: %v", got)
			}
		}
		r := recall(want, got)
		sum += r
		worst = min(worst, r)
	}
	mean := sum / queries
	t.Logf("recall@%d over %d queries: mean %.3f, worst %.2f; at most %d of %d lists and %d of %d vectors read",
		k, queries, mean, worst, maxProbed, built.Lists, maxRead, n)
	if mean < recallFloor {
		t.Fatalf("recall %.3f is below the floor of %.2f", mean, recallFloor)
	}
	if maxProbed > int64(probes) || maxProbed == 0 {
		t.Fatalf("%d lists were read, the bound is %d", maxProbed, probes)
	}
	// A query reads the lists it probes and nothing else: its memory and its
	// work are bounded by the lists, not by the corpus.
	if maxRead > readBound || maxRead == 0 || maxRead > n/2 {
		t.Fatalf("%d vectors were read; %d lists hold at most %d of %d", maxRead, probes, readBound, n)
	}

	// The relevance floor applies to the cosine that was computed.
	c.vector(q)
	for _, g := range topK(t, approx, q, k, 0.6) {
		if g.Score < 0.6 {
			t.Fatalf("a result below the floor: %v", g)
		}
	}
	// Fewer probes read fewer lists, and one probe still answers.
	one := open(t, s, Options{MemoryMax: 10, ExactMax: 1000, Probes: 1}).(*ivf)
	if got := topK(t, one, q, k, -2); len(got) == 0 || one.probed.Load() != 1 {
		t.Fatalf("one probe: %d results from %d lists", len(got), one.probed.Load())
	}
	if _, err := approx.TopK(context.Background(), q[:5], k, 0); err == nil {
		t.Fatal("a query of another size was accepted")
	}
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := approx.TopK(cancelled, q, k, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled query: %v", err)
	}
}

// 3.2, 3.3: an approximate index that is not valid never answers. One that
// goes stale after it was opened falls back to the exact scan for the query,
// and a new open chooses the exact scan.
func TestStaleApproximateIndexFallsBack(t *testing.T) {
	const n, dims, k = 4000, 24, 10
	s := openStore(t)
	c := newCorpus(dims, 60, 0.7, 6)
	fill(t, s, c, n)
	ctx := context.Background()
	if _, err := s.BuildVectorIndex(ctx, 2, nil); err != nil {
		t.Fatal(err)
	}
	o := Options{MemoryMax: 10, ExactMax: 1000}
	exact := open(t, s, Options{MemoryMax: 10, ExactMax: 2 * n})
	x := open(t, s, o).(*ivf)
	q := make([]float32, dims)
	c.vector(q)
	if topK(t, x, q, k, -2); x.fellBack.Load() {
		t.Fatal("fell back while valid")
	}

	check := func(what string) {
		t.Helper()
		got := topK(t, x, q, k, -2)
		if !x.fellBack.Load() || x.probed.Load() != 0 {
			t.Fatalf("%s: the stale index answered (%d lists read)", what, x.probed.Load())
		}
		if want := topK(t, exact, q, k, -2); !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: the fallback is not the exact ranking", what)
		}
		if kind := open(t, s, o).Kind(); kind != Exact {
			t.Fatalf("%s: a new open chose %s", what, kind)
		}
	}
	set := func(key, value string) (restore func()) {
		t.Helper()
		old, err := s.Meta(key)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetMeta(key, value); err != nil {
			t.Fatal(err)
		}
		return func() {
			if err := s.SetMeta(key, old); err != nil {
				t.Fatal(err)
			}
		}
	}

	// Another run is building it again.
	restore := set(index.MetaVectorIndexState, "building")
	check("building")
	restore()
	// It was built for another model, backend, or size.
	for _, key := range []string{index.MetaEmbeddingModel, index.MetaEmbeddingBackend} {
		restore = set(key, "another")
		if kind := open(t, s, o).Kind(); kind != Exact {
			t.Fatalf("%s changed: a new open chose %s", key, kind)
		}
		restore()
	}
	restore = set(index.MetaVectorIndexDims, "12")
	check("dimensions")
	restore()
	if topK(t, x, q, k, -2); x.fellBack.Load() {
		t.Fatal("fell back after the record was restored")
	}

	// A run embedded vectors it has not assigned: the nearest one is new, so
	// an index that answered without it would be wrong.
	added, err := index.FillVectorsForTest(s, "synthetic", "test", dims, 1, func(_ int, v []float32) { copy(v, q) })
	if err != nil {
		t.Fatal(err)
	}
	got := topK(t, x, q, k, -2)
	if !x.fellBack.Load() || got[0].ID != added[0] {
		t.Fatalf("new vectors: fell back %v, best %v, the new chunk is %d", x.fellBack.Load(), got[0], added[0])
	}
	if kind := open(t, s, o).Kind(); kind != Exact {
		t.Fatalf("new vectors: a new open chose %s", kind)
	}
	// Assigning them makes the index valid again; the open one was loaded
	// under the old record, so it keeps falling back, and a new open uses it.
	state, err := s.VectorIndexState(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if assigned, err := s.AssignVectors(ctx, state, 2, nil); err != nil || assigned != 1 {
		t.Fatalf("assigned %d, %v", assigned, err)
	}
	if topK(t, x, q, k, -2); !x.fellBack.Load() {
		t.Fatal("an index opened under an older record answered")
	}
	y := open(t, s, o).(*ivf)
	if got := topK(t, y, q, k, -2); y.fellBack.Load() || got[0].ID != added[0] {
		t.Fatalf("after assigning: fell back %v, best %v", y.fellBack.Load(), got[0])
	}

	// Lists that cannot be read: the open falls back to the exact scan.
	restore = set(index.MetaVectorIndexLists, "63")
	if kind := open(t, s, o).Kind(); kind != Exact {
		t.Fatalf("a wrong list count: a new open chose %s", kind)
	}
	restore()

	// Close holds nothing back: a question that is still being answered when
	// the engine drops its index finishes against it.
	for _, idx := range []Index{y, open(t, s, Options{MemoryMax: 10, ExactMax: 2 * n}), open(t, s, Options{MemoryMax: n + 1})} {
		want := topK(t, idx, q, k, -2)
		if err := idx.Close(); err != nil {
			t.Fatal(err)
		}
		if got := topK(t, idx, q, k, -2); !reflect.DeepEqual(got, want) || idx.Dims() != dims {
			t.Fatalf("a closed %s index answers differently", idx.Kind())
		}
	}
}
