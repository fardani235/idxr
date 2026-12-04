package vec

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"reflect"
	"testing"
)

// blobOf is a vector in its stored form.
func blobOf(v []float32) []byte {
	q, _ := Quantize(v)
	b := make([]byte, len(q))
	for i, x := range q {
		b[i] = byte(x)
	}
	return b
}

// clustered returns n vectors of dims values around k well separated
// directions, in stored form, and the direction each belongs to.
func clustered(n, dims, k int, seed uint64) (data []byte, truth []int) {
	rng := rand.New(rand.NewPCG(seed, 1))
	centres := make([][]float32, k)
	for c := range centres {
		centres[c] = make([]float32, dims)
		for j := range centres[c] {
			centres[c][j] = float32(rng.NormFloat64())
		}
	}
	v := make([]float32, dims)
	for i := 0; i < n; i++ {
		c := i % k
		for j := range v {
			v[j] = centres[c][j] + 0.15*float32(rng.NormFloat64())
		}
		data = append(data, blobOf(v)...)
		truth = append(truth, c)
	}
	return data, truth
}

// vector-search-at-scale 3.1: the clustering finds the directions the data
// has: with a few lists per direction every list holds vectors of one
// direction only, each vector is close to its centroid, and the result is
// repeatable.
func TestKMeansFindsTheClusters(t *testing.T) {
	const n, dims, clusters, k = 2000, 24, 8, 24
	data, truth := clustered(n, dims, clusters, 7)
	cen, err := KMeans(context.Background(), data, dims, k, 10, 3, 42)
	if err != nil || len(cen) != k*dims {
		t.Fatalf("%d values, %v", len(cen), err)
	}
	for c := 0; c < k; c++ {
		var sq float64
		for _, x := range cen[c*dims : (c+1)*dims] {
			sq += float64(x) * float64(x)
		}
		if math.Abs(sq-1) > 1e-3 {
			t.Fatalf("centroid %d has length %v", c, math.Sqrt(sq))
		}
	}
	clusterOf := map[int]int{} // list -> the cluster of its first vector
	mixed := 0
	var cosine float64
	buf, unit := make([]float32, dims), make([]float32, dims)
	for i := 0; i < n; i++ {
		row := data[i*dims : (i+1)*dims]
		list := Nearest(cen, dims, row, buf)
		if want, seen := clusterOf[list]; !seen {
			clusterOf[list] = truth[i]
		} else if want != truth[i] {
			mixed++
		}
		UnitCentroid(unit, row)
		cosine += float64(dot(unit, cen[list*dims:(list+1)*dims]))
	}
	if mixed > 0 {
		t.Fatalf("%d vectors share a list with another cluster", mixed)
	}
	if mean := cosine / n; mean < 0.95 {
		t.Fatalf("mean cosine to the centroid %.3f", mean)
	}

	again, err := KMeans(context.Background(), data, dims, k, 10, 1, 42)
	if err != nil || !reflect.DeepEqual(cen, again) {
		t.Fatalf("the same input and seed gave another clustering (%v)", err)
	}
}

func TestKMeansEdges(t *testing.T) {
	ctx := context.Background()
	data, _ := clustered(5, 8, 5, 1)
	// More lists than vectors: one list per vector.
	cen, err := KMeans(ctx, data, 8, 64, 10, 4, 1)
	if err != nil || len(cen) != 5*8 {
		t.Fatalf("%d values, %v", len(cen), err)
	}
	for _, bad := range []struct {
		name string
		data []byte
		dims int
		k    int
	}{
		{"no data", nil, 8, 4},
		{"no lists", data, 8, 0},
		{"no dimensions", data, 0, 4},
		{"too many dimensions", data, MaxDims + 1, 4},
		{"a ragged block", data[:len(data)-1], 8, 4},
	} {
		if _, err := KMeans(ctx, bad.data, bad.dims, bad.k, 10, 2, 1); err == nil {
			t.Errorf("%s: accepted", bad.name)
		}
	}
	// Zero vectors have no direction; they must not produce a NaN centroid.
	zeros := make([]byte, 20*8)
	copy(zeros, data)
	cen, err = KMeans(ctx, zeros, 8, 4, 10, 2, 1)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range cen {
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			t.Fatal("a centroid is not finite")
		}
	}
	if got := Nearest(nil, 8, data[:8], make([]float32, 8)); got != -1 {
		t.Fatalf("nearest of no centroids = %d", got)
	}

	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	big, _ := clustered(500, 8, 4, 2)
	if _, err := KMeans(cancelled, big, 8, 4, 10, 2, 1); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled clustering: %v", err)
	}
}

// vector-search-at-scale 2.1: a vector scores the same from its stored bytes
// as from the set in memory, bit for bit.
func TestScoreBlobMatchesTheSet(t *testing.T) {
	rng := rand.New(rand.NewPCG(3, 4))
	const dims, n = 37, 400
	set := &Set{Dims: dims}
	blobs := make([][]byte, n)
	for i := 0; i < n; i++ {
		v := make([]float32, dims)
		if i%50 != 7 { // some zero vectors
			for j := range v {
				v[j] = float32(rng.NormFloat64())
			}
		}
		q, scale := Quantize(v)
		set.Add(int64(i+1), q, scale)
		blobs[i] = blobOf(v)
	}
	query := make([]float32, dims)
	for j := range query {
		query[j] = float32(rng.NormFloat64())
	}
	want, err := set.TopK(context.Background(), query, n, -2)
	if err != nil {
		t.Fatal(err)
	}
	qnorm, ok := QueryNorm(query)
	if !ok {
		t.Fatal("query norm")
	}
	var got []Scored
	for i, b := range blobs {
		if score, ok := ScoreBlob(b, query, qnorm); ok {
			got = Insert(got, Scored{int64(i + 1), score}, n)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("scores differ:\n%v\n%v", got[:5], want[:5])
	}
	if len(got) != n-n/50 {
		t.Fatalf("%d scored, zero vectors must be left out", len(got))
	}
	for _, q := range [][]float32{make([]float32, dims), {float32(math.NaN())}, {float32(math.Inf(1))}} {
		if _, ok := QueryNorm(q); ok {
			t.Fatalf("query %v has a usable norm", q[:1])
		}
	}
}
