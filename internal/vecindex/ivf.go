package vecindex

import (
	"context"
	"errors"
	"math"
	"sort"
	"sync"
	"sync/atomic"

	"idxr/internal/index"
	"idxr/internal/vec"
)

// ivf is the approximate index. It holds the centroids, one int8 per value;
// the lists stay in the index file and are read through the map when a query
// probes them.
type ivf struct {
	store *index.Store
	st    index.EmbeddingState
	state index.VectorIndexState // the record the centroids were loaded under
	o     Options
	lists []index.VectorList
	norms []float32 // the length of each centroid
	// exact answers when the approximate index stopped being valid.
	exact *disk

	// For tests: the lists and the vectors read by the last query, and
	// whether it fell back.
	probed   atomic.Int64
	read     atomic.Int64
	fellBack atomic.Bool
}

func openIVF(ctx context.Context, store *index.Store, st index.EmbeddingState, plan index.VectorPlan, o Options) (*ivf, error) {
	lists, err := store.VectorLists(ctx, st.Dims)
	if err != nil {
		return nil, err
	}
	if len(lists) == 0 || len(lists) != plan.State.Lists {
		return nil, errors.New("the approximate index does not hold the lists it records")
	}
	x := &ivf{
		store: store, st: st, state: plan.State, o: o, lists: lists,
		norms: make([]float32, len(lists)),
		exact: &disk{store: store, dims: st.Dims, n: st.Vectors, o: o},
	}
	for i, l := range lists {
		var sq int64
		for _, b := range l.Centroid {
			sq += int64(int8(b)) * int64(int8(b))
		}
		x.norms[i] = float32(math.Sqrt(float64(sq)))
	}
	return x, nil
}

func (x *ivf) Dims() int    { return x.st.Dims }
func (x *ivf) Len() int     { return x.st.Vectors }
func (x *ivf) Kind() Kind   { return IVF }
func (x *ivf) Close() error { return nil }

// fresh reports whether the approximate index is still the one that was
// opened and still covers every stored vector. Another process can index
// while this one answers: it can be building the index again, or have
// embedded vectors it has not assigned yet. A stale index never answers.
func (x *ivf) fresh(ctx context.Context) (bool, error) {
	state, err := x.store.VectorIndexState(ctx)
	if err != nil {
		return false, err
	}
	if state != x.state {
		return false, nil
	}
	n, err := x.store.VectorCount(ctx)
	if err != nil {
		return false, err
	}
	return n == state.Count, nil
}

// TopK scores the centroids against the query, reads the Probes lists whose
// centroids are nearest, and scores the vectors in them exactly. The result
// is approximate only in what it can miss: every score is the exact cosine,
// and minScore applies to it.
//
// When the index is no longer valid, or cannot be read, the exact scan from
// disk answers this query.
func (x *ivf) TopK(ctx context.Context, query []float32, k int, minScore float32) ([]vec.Scored, error) {
	if len(query) != x.st.Dims {
		return nil, errors.New("query embedding size differs from the index")
	}
	if k <= 0 {
		return nil, nil
	}
	x.probed.Store(0)
	x.read.Store(0)
	x.fellBack.Store(false)
	fallback := func() ([]vec.Scored, error) {
		x.fellBack.Store(true)
		return x.exact.TopK(ctx, query, k, minScore)
	}
	if ok, err := x.fresh(ctx); err != nil || !ok {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return fallback()
	}
	probes := x.nearestLists(query)
	if len(probes) == 0 {
		return nil, nil
	}

	// The lists are handed out one at a time; a worker reads a list to its
	// end, a page at a time, before it takes the next.
	var (
		mu     sync.Mutex
		next   int
		worker = make([]struct {
			list int64
			r    index.VectorRange
			busy bool
		}, min(x.o.Workers, len(probes)))
	)
	scored, err := scan(ctx, len(worker), func(ctx context.Context, w int, page *index.VectorPage) error {
		st := &worker[w]
		for {
			if !st.busy || st.r.Done() {
				mu.Lock()
				if next == len(probes) {
					mu.Unlock()
					st.busy = false
					page.IDs, page.Data = page.IDs[:0], page.Data[:0]
					return nil
				}
				st.list, st.r, st.busy = probes[next], index.AllVectors(), true
				next++
				mu.Unlock()
				x.probed.Add(1)
			}
			if err := x.store.ReadVectorList(ctx, st.list, &st.r, x.o.Page, x.st.Dims, page); err != nil {
				return err
			}
			if page.Len() > 0 {
				x.read.Add(int64(page.Len()))
				return nil
			}
			// An empty list: take the next one.
		}
	}, query, k, minScore)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return fallback()
	}
	// A run that changed the index while the lists were read may have moved
	// vectors between them. The answer is kept only if nothing changed.
	if ok, err := x.fresh(ctx); err != nil || !ok {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return fallback()
	}
	return scored, nil
}

// nearestLists returns the ids of the Probes lists whose centroids are
// nearest to the query, nearest first. A list without vectors is not worth a
// probe. The length of the query does not change the order, so it is not
// divided out.
func (x *ivf) nearestLists(query []float32) []int64 {
	type cand struct {
		id    int64
		score float32
	}
	cands := make([]cand, 0, len(x.lists))
	for i, l := range x.lists {
		if l.Count <= 0 || x.norms[i] == 0 {
			continue
		}
		var dot float32
		for j, b := range l.Centroid {
			dot += float32(int8(b)) * query[j]
		}
		cands = append(cands, cand{l.ID, dot / x.norms[i]})
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].score != cands[j].score {
			return cands[i].score > cands[j].score
		}
		return cands[i].id < cands[j].id
	})
	if len(cands) > x.o.Probes {
		cands = cands[:x.o.Probes]
	}
	out := make([]int64, len(cands))
	for i, c := range cands {
		out[i] = c.id
	}
	return out
}
