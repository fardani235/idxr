package vecindex

import (
	"context"
	"errors"

	"idxr/internal/index"
	"idxr/internal/vec"
)

// disk is the exact scan that reads the vectors from the index file. It
// holds nothing between queries: the vectors it ranks are the ones stored
// when the query runs.
type disk struct {
	store *index.Store
	dims  int
	n     int
	o     Options
	// pageRead, when set by a test, is called after each page is read.
	pageRead func()
}

func (d *disk) Dims() int    { return d.dims }
func (d *disk) Len() int     { return d.n }
func (d *disk) Kind() Kind   { return Exact }
func (d *disk) Close() error { return nil }

// TopK scans every stored vector. The chunk ids are split into one range per
// worker; a worker reads its range by keyset, a page at a time, and scores
// each page before it reads the next.
func (d *disk) TopK(ctx context.Context, query []float32, k int, minScore float32) ([]vec.Scored, error) {
	if len(query) != d.dims {
		return nil, errors.New("query embedding size differs from the index")
	}
	if k <= 0 {
		return nil, nil
	}
	lo, hi, ok, err := d.store.VectorIDRange(ctx)
	if err != nil {
		return nil, err
	}
	if !ok {
		return nil, nil
	}
	ranges := splitRange(lo, hi, d.o.Workers)
	return scan(ctx, len(ranges), func(ctx context.Context, w int, page *index.VectorPage) error {
		err := d.store.ReadVectors(ctx, &ranges[w], d.o.Page, d.dims, page)
		if err == nil && d.pageRead != nil {
			d.pageRead()
		}
		return err
	}, query, k, minScore)
}

// splitRange cuts the chunk ids lo through hi into at most parts ranges that
// together cover each id exactly once. The ids come from a file, so the
// arithmetic is done on unsigned offsets from lo, which cannot overflow.
func splitRange(lo, hi int64, parts int) []index.VectorRange {
	if hi < lo {
		return nil
	}
	if parts < 1 {
		parts = 1
	}
	width := uint64(hi) - uint64(lo) // the last offset
	step := width/uint64(parts) + 1  // 0 only when one range covers every integer
	var out []index.VectorRange
	for off := uint64(0); ; off += step {
		from := int64(uint64(lo) + off)
		if rest := width - off; step == 0 || rest < step {
			return append(out, index.VectorRange{From: from, UpTo: hi})
		}
		out = append(out, index.VectorRange{From: from, UpTo: int64(uint64(lo) + off + step - 1)})
	}
}
