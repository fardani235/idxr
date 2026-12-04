package vec

import (
	"context"
	"errors"
	"math"
	"math/rand/v2"
	"sync"
)

// KMeans clusters stored vectors by direction (spherical k-means) and returns
// k centroids of unit length in one flat block: centroid c is
// out[c*dims:(c+1)*dims].
//
// data holds the vectors in their stored form, dims bytes each, one int8 per
// byte. The per-vector scale does not matter: only the direction is
// clustered. k is lowered to the number of vectors when there are fewer. The
// result depends only on the input and the seed, so a build can be repeated.
// The work is split across workers goroutines and stops between passes over
// the data when ctx ends.
func KMeans(ctx context.Context, data []byte, dims, k, iterations, workers int, seed uint64) ([]float32, error) {
	if dims <= 0 || dims > MaxDims || len(data)%dims != 0 {
		return nil, errors.New("the vectors to cluster have an unusable size")
	}
	n := len(data) / dims
	if k > n {
		k = n
	}
	if k <= 0 {
		return nil, errors.New("there is nothing to cluster")
	}
	if workers < 1 {
		workers = 1
	}
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))

	// Start from k distinct vectors.
	centroids := make([]float32, k*dims)
	for c, i := range rng.Perm(n)[:k] {
		unitRow(centroids[c*dims:(c+1)*dims], data[i*dims:(i+1)*dims])
	}

	assign := make([]int32, n)
	sums := make([]float64, k*dims)
	counts := make([]int, k)
	for it := 0; it < iterations; it++ {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		var wg sync.WaitGroup
		for w := 0; w < workers; w++ {
			lo, hi := w*n/workers, (w+1)*n/workers
			wg.Add(1)
			go func(lo, hi int) {
				defer wg.Done()
				buf := make([]float32, dims)
				for i := lo; i < hi; i++ {
					if i&255 == 0 && ctx.Err() != nil {
						return
					}
					assign[i] = int32(Nearest(centroids, dims, data[i*dims:(i+1)*dims], buf))
				}
			}(lo, hi)
		}
		wg.Wait()
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		clear(sums)
		clear(counts)
		buf := make([]float32, dims)
		for i := 0; i < n; i++ {
			c := int(assign[i])
			if !unitRow(buf, data[i*dims:(i+1)*dims]) {
				continue // a zero vector has no direction to add
			}
			counts[c]++
			sum := sums[c*dims : (c+1)*dims]
			for j, x := range buf {
				sum[j] += float64(x)
			}
		}
		for c := 0; c < k; c++ {
			cen := centroids[c*dims : (c+1)*dims]
			sum := sums[c*dims : (c+1)*dims]
			var sq float64
			for _, x := range sum {
				sq += x * x
			}
			if counts[c] == 0 || sq == 0 || math.IsNaN(sq) || math.IsInf(sq, 0) {
				// An empty list is started again from a vector of the data,
				// so no list is wasted on a direction nothing points in.
				unitRow(cen, data[rng.IntN(n)*dims:][:dims])
				continue
			}
			inv := 1 / math.Sqrt(sq)
			for j, x := range sum {
				cen[j] = float32(x * inv)
			}
		}
	}
	return centroids, nil
}

// Nearest is the index of the centroid whose direction is closest to row, a
// vector in its stored form. centroids is the flat block KMeans returns; buf
// is scratch space of dims values. The length of row does not change which
// centroid is nearest, so it is not divided out. It returns -1 when there are
// no centroids.
func Nearest(centroids []float32, dims int, row []byte, buf []float32) int {
	buf = buf[:dims]
	for j, b := range row[:dims] {
		buf[j] = float32(int8(b))
	}
	best, bestDot := -1, float32(math.Inf(-1))
	for c := 0; (c+1)*dims <= len(centroids); c++ {
		if d := dot(centroids[c*dims:(c+1)*dims], buf); d > bestDot {
			best, bestDot = c, d
		}
	}
	return best
}

// UnitCentroid writes the direction of a quantized centroid into dst, and
// reports whether it has one.
func UnitCentroid(dst []float32, q []byte) bool { return unitRow(dst, q) }

// unitRow writes row, a stored vector, into dst scaled to unit length. It
// reports false, and writes zeros, for a zero vector.
func unitRow(dst []float32, row []byte) bool {
	var sq int64
	for _, b := range row {
		x := int64(int8(b))
		sq += x * x
	}
	if sq == 0 {
		clear(dst[:len(row)])
		return false
	}
	inv := float32(1 / math.Sqrt(float64(sq)))
	for j, b := range row {
		dst[j] = float32(int8(b)) * inv
	}
	return true
}

// dot is the inner product of two vectors of the same length. It keeps four
// running sums, which is several times faster than one and is why its result
// is not the one a plain loop gives; nothing that needs the exact ranking
// uses it.
func dot(a, b []float32) float32 {
	b = b[:len(a)]
	var s0, s1, s2, s3 float32
	i := 0
	for ; i+4 <= len(a); i += 4 {
		s0 += a[i] * b[i]
		s1 += a[i+1] * b[i+1]
		s2 += a[i+2] * b[i+2]
		s3 += a[i+3] * b[i+3]
	}
	for ; i < len(a); i++ {
		s0 += a[i] * b[i]
	}
	return (s0 + s1) + (s2 + s3)
}
