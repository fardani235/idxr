package vecindex

import (
	"context"
	"errors"
	"sort"
	"sync"

	"idxr/internal/index"
	"idxr/internal/vec"
)

// source hands out pages of vectors to one worker. next fills page with the
// worker's next vectors and leaves it empty when the worker has no more. It
// is called by one goroutine at a time per worker, and by several workers at
// once.
type source func(ctx context.Context, worker int, page *index.VectorPage) error

// scan is the exact scoring of everything a source yields. Each of workers
// goroutines owns one page: it reads, scores, and offers what clears
// minScore to the one shared top-k, so the memory of a scan is workers pages
// and k results, whatever the source holds.
//
// The score is vec.ScoreBlob, the cosine Set.TopK computes, and the order is
// vec.Better, a total order; the result therefore does not depend on how the
// vectors were split between the workers. ctx is checked between pages, and
// the first failure stops every worker.
func scan(ctx context.Context, workers int, next source, query []float32, k int, minScore float32) ([]vec.Scored, error) {
	if k <= 0 {
		return nil, nil
	}
	qnorm, ok := vec.QueryNorm(query)
	if !ok {
		return nil, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	var (
		mu    sync.Mutex
		top   = make([]vec.Scored, 0, k+1)
		first error
		wg    sync.WaitGroup
	)
	fail := func(err error) {
		mu.Lock()
		if first == nil {
			first = err
		}
		mu.Unlock()
		cancel()
	}
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func(w int) {
			defer wg.Done()
			var page index.VectorPage
			local := make([]vec.Scored, 0, k+1)
			for {
				if err := ctx.Err(); err != nil {
					fail(err)
					return
				}
				if err := next(ctx, w, &page); err != nil {
					fail(err)
					return
				}
				if page.Len() == 0 {
					return
				}
				if page.Dims != len(query) {
					fail(errors.New("query embedding size differs from the index"))
					return
				}
				// The page is scored into a list of its own, so the lock is
				// taken once a page and not once a vector.
				local = local[:0]
				for i, id := range page.IDs {
					score, ok := vec.ScoreBlob(page.Row(i), query, qnorm)
					if !ok || score < minScore {
						continue
					}
					local = vec.Insert(local, vec.Scored{ID: id, Score: score}, k)
				}
				if len(local) == 0 {
					continue
				}
				mu.Lock()
				for _, c := range local {
					top = vec.Insert(top, c, k)
				}
				mu.Unlock()
			}
		}(w)
	}
	wg.Wait()
	if first != nil {
		return nil, first
	}
	if len(top) == 0 {
		return nil, nil
	}
	sort.Slice(top, func(i, j int) bool { return vec.Better(top[i], top[j]) })
	return top, nil
}
