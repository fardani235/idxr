// Package vec stores embeddings as int8 vectors and ranks them by cosine
// similarity with a brute-force scan. At the size of a personal corpus a
// linear scan is faster than an index and needs no extension.
package vec

import (
	"context"
	"errors"
	"math"
	"runtime"
	"sort"
	"sync"
)

// MaxDims bounds the vector size accepted from an embedding backend.
const MaxDims = 16384

// Quantize maps v onto int8 with one scale for the whole vector:
// v[i] ≈ float32(q[i]) * scale. A zero vector has scale 0.
func Quantize(v []float32) (q []int8, scale float32) {
	var maxAbs float32
	for _, x := range v {
		if a := float32(math.Abs(float64(x))); a > maxAbs {
			maxAbs = a
		}
	}
	q = make([]int8, len(v))
	if maxAbs == 0 {
		return q, 0
	}
	scale = maxAbs / 127
	for i, x := range v {
		q[i] = int8(math.RoundToEven(float64(x / scale)))
	}
	return q, scale
}

// Dequantize reverses Quantize up to rounding.
func Dequantize(q []int8, scale float32) []float32 {
	v := make([]float32, len(q))
	for i, x := range q {
		v[i] = float32(x) * scale
	}
	return v
}

// Validate rejects a vector that cannot be ranked: wrong size, or a value
// that is not a finite number.
func Validate(v []float32, dims int) error {
	if len(v) == 0 || len(v) > MaxDims {
		return errors.New("embedding has an unusable number of dimensions")
	}
	if dims > 0 && len(v) != dims {
		return errors.New("embedding size differs from the index")
	}
	for _, x := range v {
		if math.IsNaN(float64(x)) || math.IsInf(float64(x), 0) {
			return errors.New("embedding holds a value that is not a finite number")
		}
	}
	return nil
}

// Set is every stored vector in one flat block: row i is
// Data[i*Dims:(i+1)*Dims] and belongs to chunk IDs[i].
type Set struct {
	Dims   int
	IDs    []int64
	Data   []int8
	Scales []float32
	norms  []float32
}

// Add appends one quantized vector. A row of the wrong size is ignored.
func (s *Set) Add(id int64, q []int8, scale float32) {
	if len(q) != s.Dims || s.Dims == 0 {
		return
	}
	s.IDs = append(s.IDs, id)
	s.Data = append(s.Data, q...)
	s.Scales = append(s.Scales, scale)
	var sum float64
	for _, x := range q {
		sum += float64(x) * float64(x)
	}
	s.norms = append(s.norms, float32(math.Sqrt(sum)))
}

// Len is the number of vectors.
func (s *Set) Len() int { return len(s.IDs) }

// Cosine is the cosine similarity of rows i and j. It is computed on the
// stored values: each row's scale multiplies its dot product and its norm
// alike, so it cancels. ok is false when either row is a zero vector, which
// has no direction, or when a row is not in the set.
func (s *Set) Cosine(i, j int) (cos float32, ok bool) {
	if i < 0 || j < 0 || i >= s.Len() || j >= s.Len() || s.norms[i] == 0 || s.norms[j] == 0 {
		return 0, false
	}
	a, b := s.Data[i*s.Dims:(i+1)*s.Dims], s.Data[j*s.Dims:(j+1)*s.Dims]
	var dot int64
	for k, x := range a {
		dot += int64(x) * int64(b[k])
	}
	return float32(float64(dot) / (float64(s.norms[i]) * float64(s.norms[j]))), true
}

// Scored is a chunk and its cosine similarity to the query.
type Scored struct {
	ID    int64
	Score float32
}

// TopK returns the k vectors most similar to query with a cosine of at least
// minScore, best first. Ties are broken by chunk id so the order is stable.
//
// Cosine is computed on the dequantized values. The per-vector scale
// multiplies both the dot product and the norm, so it cancels and the scan
// reads the int8 values directly. The scan is split across goroutines and
// stops early when ctx is cancelled.
func (s *Set) TopK(ctx context.Context, query []float32, k int, minScore float32) ([]Scored, error) {
	n := s.Len()
	if n == 0 || k <= 0 {
		return nil, nil
	}
	if len(query) != s.Dims {
		return nil, errors.New("query embedding size differs from the index")
	}
	var qsum float64
	for _, x := range query {
		qsum += float64(x) * float64(x)
	}
	qnorm := float32(math.Sqrt(qsum))
	if qnorm == 0 || math.IsNaN(float64(qnorm)) || math.IsInf(float64(qnorm), 0) {
		return nil, nil
	}

	workers := runtime.GOMAXPROCS(0)
	if max := n/2048 + 1; workers > max {
		workers = max
	}
	parts := make([][]Scored, workers)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		lo, hi := w*n/workers, (w+1)*n/workers
		wg.Add(1)
		go func(w, lo, hi int) {
			defer wg.Done()
			top := make([]Scored, 0, k+1)
			for i := lo; i < hi; i++ {
				if i&1023 == 0 && ctx.Err() != nil {
					return
				}
				if s.norms[i] == 0 {
					continue
				}
				row := s.Data[i*s.Dims : (i+1)*s.Dims]
				var dot float32
				for j, x := range row {
					dot += float32(x) * query[j]
				}
				score := dot / (qnorm * s.norms[i])
				if score < minScore {
					continue
				}
				top = insert(top, Scored{s.IDs[i], score}, k)
			}
			parts[w] = top
		}(w, lo, hi)
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var all []Scored
	for _, p := range parts {
		all = append(all, p...)
	}
	sort.Slice(all, func(i, j int) bool { return better(all[i], all[j]) })
	if len(all) > k {
		all = all[:k]
	}
	return all, nil
}

func better(a, b Scored) bool {
	if a.Score != b.Score {
		return a.Score > b.Score
	}
	return a.ID < b.ID
}

// insert keeps top sorted best first and at most k long.
func insert(top []Scored, c Scored, k int) []Scored {
	if len(top) == k && !better(c, top[k-1]) {
		return top
	}
	i := sort.Search(len(top), func(i int) bool { return better(c, top[i]) })
	top = append(top, Scored{})
	copy(top[i+1:], top[i:])
	top[i] = c
	if len(top) > k {
		top = top[:k]
	}
	return top
}

// Better reports whether a ranks before b: the higher score first, and the
// lower chunk id between equal scores. It is a total order, so the best k of
// any set of vectors is one list however the set was scanned.
func Better(a, b Scored) bool { return better(a, b) }

// Insert adds c to top, which is sorted best first and at most k long, and
// returns it. It is the accumulator of every scan.
func Insert(top []Scored, c Scored, k int) []Scored { return insert(top, c, k) }

// QueryNorm is the length of a query vector. ok is false for a query that
// cannot be ranked against anything: all zero, or not finite.
func QueryNorm(query []float32) (norm float32, ok bool) {
	var sum float64
	for _, x := range query {
		sum += float64(x) * float64(x)
	}
	norm = float32(math.Sqrt(sum))
	if norm == 0 || math.IsNaN(float64(norm)) || math.IsInf(float64(norm), 0) {
		return 0, false
	}
	return norm, true
}

// ScoreBlob is the cosine between a stored vector and a query, computed the
// way Set.TopK computes it, so a vector scores the same whether it is read
// from memory or from disk. blob is the stored form: one int8 per byte, and
// as long as query. qnorm comes from QueryNorm. ok is false for a zero
// vector, which has no direction.
func ScoreBlob(blob []byte, query []float32, qnorm float32) (score float32, ok bool) {
	query = query[:len(blob)]
	var (
		dot float32
		sq  int64
	)
	for j, b := range blob {
		x := int8(b)
		dot += float32(x) * query[j]
		sq += int64(x) * int64(x)
	}
	if sq == 0 {
		return 0, false
	}
	// The sum of squares is exact in an integer and in the float64 that Add
	// accumulates, so the norm is the same number.
	return dot / (qnorm * float32(math.Sqrt(float64(sq)))), true
}
