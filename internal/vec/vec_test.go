package vec

import (
	"context"
	"math"
	"math/rand/v2"
	"sort"
	"testing"
)

// recallFloor is the recorded floor for top-10 recall of the int8 scan
// against exact float cosine on random vectors, which are harder than prose
// embeddings because their scores are closer together.
const recallFloor = 0.95

func cosine(a, b []float32) float64 {
	var dot, na, nb float64
	for i := range a {
		dot += float64(a[i]) * float64(b[i])
		na += float64(a[i]) * float64(a[i])
		nb += float64(b[i]) * float64(b[i])
	}
	return dot / math.Sqrt(na*nb)
}

func randomVectors(r *rand.Rand, n, dims int) [][]float32 {
	out := make([][]float32, n)
	for i := range out {
		v := make([]float32, dims)
		for j := range v {
			v[j] = float32(r.NormFloat64())
		}
		out[i] = v
	}
	return out
}

func buildSet(vs [][]float32) *Set {
	s := &Set{Dims: len(vs[0])}
	for i, v := range vs {
		q, scale := Quantize(v)
		s.Add(int64(i+1), q, scale)
	}
	return s
}

func TestQuantizeRoundTrip(t *testing.T) {
	v := []float32{0.5, -1, 0.25, 0, 0.999}
	q, scale := Quantize(v)
	if q[1] != -127 {
		t.Fatalf("largest magnitude maps to %d", q[1])
	}
	back := Dequantize(q, scale)
	for i := range v {
		if d := math.Abs(float64(v[i] - back[i])); d > float64(scale)/2+1e-6 {
			t.Fatalf("value %d off by %g, scale %g", i, d, scale)
		}
	}
	q, scale = Quantize(make([]float32, 4))
	if scale != 0 || q[0] != 0 {
		t.Fatal("zero vector must quantize to zeros")
	}
}

// Task 4.2: ranking matches the exact float ranking on separated vectors.
func TestRankingMatchesFloatRanking(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	const dims = 64
	query := randomVectors(r, 1, dims)[0]
	// Vectors at controlled angles from the query, so the exact cosines are
	// evenly spaced and far further apart than the quantization error.
	var qn float64
	for _, x := range query {
		qn += float64(x) * float64(x)
	}
	qn = math.Sqrt(qn)
	var vs [][]float32
	for i := 0; i < 40; i++ {
		noise := randomVectors(r, 1, dims)[0]
		var proj, nn float64
		for j := range noise {
			proj += float64(noise[j]) * float64(query[j]) / qn
		}
		for j := range noise {
			noise[j] -= float32(proj * float64(query[j]) / qn)
			nn += float64(noise[j]) * float64(noise[j])
		}
		nn = math.Sqrt(nn)
		c := 0.98 - 0.035*float64(i)
		v := make([]float32, dims)
		for j := range v {
			v[j] = float32(c*float64(query[j])/qn + math.Sqrt(1-c*c)*float64(noise[j])/nn)
		}
		vs = append(vs, v)
	}
	r.Shuffle(len(vs), func(i, j int) { vs[i], vs[j] = vs[j], vs[i] })
	exact := make([]int64, len(vs))
	for i := range exact {
		exact[i] = int64(i + 1)
	}
	sort.Slice(exact, func(a, b int) bool {
		return cosine(query, vs[exact[a]-1]) > cosine(query, vs[exact[b]-1])
	})
	got, err := buildSet(vs).TopK(context.Background(), query, len(vs), -1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(vs) {
		t.Fatalf("got %d results", len(got))
	}
	for i := range got {
		if got[i].ID != exact[i] {
			t.Fatalf("rank %d: int8 scan has %d, float ranking has %d", i, got[i].ID, exact[i])
		}
		if d := math.Abs(float64(got[i].Score) - cosine(query, vs[got[i].ID-1])); d > 0.02 {
			t.Fatalf("rank %d: score off by %g", i, d)
		}
	}
}

func TestRecallStaysAboveFloor(t *testing.T) {
	r := rand.New(rand.NewPCG(7, 9))
	const dims, n, k, queries = 256, 3000, 10, 25
	vs := randomVectors(r, n, dims)
	set := buildSet(vs)
	hits, total := 0, 0
	for _, q := range randomVectors(r, queries, dims) {
		idx := make([]int, n)
		for i := range idx {
			idx[i] = i
		}
		sort.Slice(idx, func(a, b int) bool { return cosine(q, vs[idx[a]]) > cosine(q, vs[idx[b]]) })
		want := map[int64]bool{}
		for _, i := range idx[:k] {
			want[int64(i+1)] = true
		}
		got, err := set.TopK(context.Background(), q, k, -1)
		if err != nil {
			t.Fatal(err)
		}
		for _, g := range got {
			if want[g.ID] {
				hits++
			}
		}
		total += k
	}
	recall := float64(hits) / float64(total)
	t.Logf("recall@%d = %.4f over %d vectors", k, recall, n)
	if recall < recallFloor {
		t.Fatalf("recall %.4f is below the floor %.2f", recall, recallFloor)
	}
}

func TestTopKFloorCancelAndBadInput(t *testing.T) {
	set := buildSet([][]float32{{1, 0}, {0, 1}, {-1, 0}, {0, 0}})
	got, _ := set.TopK(context.Background(), []float32{1, 0}, 10, 0.5)
	if len(got) != 1 || got[0].ID != 1 {
		t.Fatalf("floor: %v", got)
	}
	if _, err := set.TopK(context.Background(), []float32{1, 0, 0}, 10, 0); err == nil {
		t.Fatal("wrong query size accepted")
	}
	if got, _ := set.TopK(context.Background(), []float32{0, 0}, 10, -1); got != nil {
		t.Fatalf("zero query returned %v", got)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := set.TopK(ctx, []float32{1, 0}, 10, -1); err == nil {
		t.Fatal("cancelled scan returned no error")
	}
	if Validate([]float32{1, float32(math.NaN())}, 2) == nil || Validate([]float32{1}, 2) == nil || Validate(nil, 0) == nil {
		t.Fatal("Validate accepted a bad vector")
	}
}

func BenchmarkScan50kx768(b *testing.B) {
	r := rand.New(rand.NewPCG(3, 4))
	const dims, n = 768, 50000
	set := &Set{Dims: dims}
	row := make([]int8, dims)
	for i := 0; i < n; i++ {
		for j := range row {
			row[j] = int8(r.IntN(255) - 127)
		}
		set.Add(int64(i), row, 0.01)
	}
	q := randomVectors(r, 1, dims)[0]
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := set.TopK(context.Background(), q, 20, -1); err != nil {
			b.Fatal(err)
		}
	}
}

// Cosine compares two stored rows as TopK compares a row with a query: the
// scale of a row does not matter, a zero row has no direction, and a row that
// is not there is not compared.
func TestSetCosine(t *testing.T) {
	s := &Set{Dims: 3}
	add := func(id int64, v ...float32) {
		q, scale := Quantize(v)
		s.Add(id, q, scale)
	}
	add(1, 1, 0, 0)
	add(2, 50, 0, 0) // the same direction at another scale
	add(3, 0, 1, 0)  // orthogonal
	add(4, -3, 0, 0) // opposite
	add(5, 0, 0, 0)  // no direction
	add(6, 1, 1, 0)  // 45 degrees
	for _, c := range []struct {
		i, j int
		want float32
		ok   bool
	}{
		{0, 0, 1, true}, {0, 1, 1, true}, {0, 2, 0, true}, {0, 3, -1, true},
		{0, 5, 0.70710677, true}, {5, 0, 0.70710677, true},
		{0, 4, 0, false}, {4, 4, 0, false}, {-1, 0, 0, false}, {0, 6, 0, false},
	} {
		got, ok := s.Cosine(c.i, c.j)
		if ok != c.ok || got < c.want-1e-3 || got > c.want+1e-3 {
			t.Errorf("Cosine(%d, %d) = %v %v, want %v %v", c.i, c.j, got, ok, c.want, c.ok)
		}
	}
}
