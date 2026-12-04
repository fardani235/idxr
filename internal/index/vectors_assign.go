package index

import (
	"context"
	"database/sql"
	"errors"
	"math/rand/v2"
	"sync"

	"idxr/internal/vec"
)

// execerContext is the part of a transaction the vector index writes through.
type execerContext interface {
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// newBuildRand is the random source of a build. The seed is fixed: the same
// vectors give the same index, which is what makes a build testable, and
// nothing here is a secret.
func newBuildRand() *rand.Rand {
	return rand.New(rand.NewPCG(ivfSeed, ivfSeed^0x9e3779b97f4a7c15))
}

// assigner puts vectors into the lists of the approximate index.
type assigner struct {
	s       *Store
	dims    int
	unit    []float32 // the stored centroids, as directions
	workers int
}

type assignment struct{ chunk, list int64 }

// run reads the vectors in pages, finds the nearest centroid of each, and
// writes the pairs in transactions of ivfBatch. With onlyNew it reads the
// vectors that are in no list. ctx is checked between pages. It returns the
// number of vectors assigned.
func (a *assigner) run(ctx context.Context, onlyNew bool, progress func(done int)) (int, error) {
	if len(a.unit) < a.dims {
		return 0, errors.New("the approximate index has no lists")
	}
	var (
		page    VectorPage
		pending = make([]assignment, 0, ivfBatch)
		lists   = make([]int32, ivfBuildPage)
		done    int
	)
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		if err := a.write(ctx, pending); err != nil {
			return err
		}
		done += len(pending)
		pending = pending[:0]
		if progress != nil {
			progress(done)
		}
		return nil
	}
	all := AllVectors()
	for !all.Done() {
		if err := ctx.Err(); err != nil {
			return done, err
		}
		var err error
		if onlyNew {
			err = a.s.readUnmapped(ctx, &all, ivfBuildPage, a.dims, &page)
		} else {
			err = a.s.ReadVectors(ctx, &all, ivfBuildPage, a.dims, &page)
		}
		if err != nil {
			return done, err
		}
		if page.Len() == 0 {
			continue // nothing usable in this stretch of ids
		}
		a.nearest(&page, lists[:page.Len()])
		for i, id := range page.IDs {
			pending = append(pending, assignment{id, int64(lists[i]) + 1})
			if len(pending) == ivfBatch {
				if err := flush(); err != nil {
					return done, err
				}
			}
		}
	}
	err := flush()
	return done, err
}

// nearest finds the list of every vector of a page; the page is split into
// one piece per worker.
func (a *assigner) nearest(page *VectorPage, out []int32) {
	n := page.Len()
	workers := min(a.workers, n)
	var wg sync.WaitGroup
	for w := 0; w < workers; w++ {
		lo, hi := w*n/workers, (w+1)*n/workers
		wg.Add(1)
		go func(lo, hi int) {
			defer wg.Done()
			buf := make([]float32, a.dims)
			for i := lo; i < hi; i++ {
				out[i] = int32(vec.Nearest(a.unit, a.dims, page.Row(i), buf))
			}
		}(lo, hi)
	}
	wg.Wait()
}

func (a *assigner) write(ctx context.Context, pairs []assignment) error {
	tx, err := a.s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	stmt, err := tx.PrepareContext(ctx, `INSERT OR REPLACE INTO vector_map(chunk_id, list_id) VALUES (?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, p := range pairs {
		if _, err := stmt.ExecContext(ctx, p.chunk, p.list); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// readUnmapped is ReadVectors for the vectors that are in no list. The ids
// are found first, from the index on the vectors and the map alone, and only
// the vectors that are new are then read: a run that added a few passages to
// a large corpus does not read the corpus.
func (s *Store) readUnmapped(ctx context.Context, r *VectorRange, limit, dims int, page *VectorPage) error {
	if err := checkPage(dims, limit); err != nil {
		return err
	}
	page.Dims, page.IDs, page.Data = dims, page.IDs[:0], page.Data[:0]
	if r.Done() {
		return nil
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT v.chunk_id FROM vectors v
		WHERE v.dims = ? AND v.chunk_id >= ? AND v.chunk_id <= ?
		  AND NOT EXISTS (SELECT 1 FROM vector_map m WHERE m.chunk_id = v.chunk_id)
		ORDER BY v.chunk_id LIMIT ?`, dims, r.From, r.UpTo, limit)
	if err != nil {
		return err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if err := rows.Err(); err != nil {
		return err
	}
	if len(ids) == 0 {
		r.done = true
		return nil
	}
	stmt, err := s.db.PrepareContext(ctx, `SELECT blob FROM vectors WHERE chunk_id = ? AND dims = ? AND typeof(blob) = 'blob' AND length(blob) = ?`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, id := range ids {
		var blob []byte
		switch err := stmt.QueryRowContext(ctx, id, dims, dims).Scan(&blob); {
		case errors.Is(err, sql.ErrNoRows):
			continue // a vector that cannot be compared is in no list
		case err != nil:
			return err
		}
		page.IDs = append(page.IDs, id)
		page.Data = append(page.Data, blob...)
	}
	// The range moves past every id that was looked at, also the skipped.
	if last := ids[len(ids)-1]; len(ids) < limit || last >= r.UpTo {
		r.done = true
	} else {
		r.From = last + 1
	}
	return nil
}
