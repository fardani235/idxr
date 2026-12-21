package index

import (
	"context"
	"errors"

	"idxr/internal/tokenizer"
	"idxr/internal/vec"
)

// The reads of a related lookup: the same keyword search, vector scan, and
// load by id a question uses, over every passage that is not in one file.
// The file is left out by the query itself, before any limit applies, so its
// passages never take the place of another file's.

// outsideFile is the condition that leaves out every passage of the file at
// path, in the form the compiled filter has. The path is a bound parameter
// and is compared byte for byte, as the index stores it.
func outsideFile(path string) (pred string, args []any) {
	return " AND c.path <> ?", []any{path}
}

// ScoreVectorsOutsideFile is the exact scan of the stored vectors of every
// passage that is not in the file at path: the k best with a cosine of at
// least min, best first, ties broken by the smaller chunk id. It reads as
// ScoreFilteredVectors reads: only vectors of the recorded size, a page at a
// time, and nothing is written. A query of another size is an error.
func (s *Store) ScoreVectorsOutsideFile(ctx context.Context, path string, query []float32, k int, min float32) ([]vec.Scored, error) {
	if path == "" {
		return nil, errors.New("a scan outside a file needs the path of the file")
	}
	pred, args := outsideFile(path)
	return s.scoreVectorsWhere(ctx, pred, args, query, k, min)
}

// SearchKeywordForOutsideFile is SearchKeywordFor over every passage that is
// not in the file at path. The recorded tokenizer, the expression, and the
// search are one read.
func (s *Store) SearchKeywordForOutsideFile(ctx context.Context, limit int, path string, build func(tokenizer.Type) (match string, ok bool)) ([]Hit, error) {
	if path == "" {
		return nil, errors.New("a search outside a file needs the path of the file")
	}
	if limit <= 0 {
		return nil, nil
	}
	pred, args := outsideFile(path)
	return s.searchKeywordFor(ctx, limit, pred, args, build)
}

// HitsByIDOutsideFile is HitsByID that skips a passage of the file at path.
// A scan outside a file loads its hits with it, so a passage that an index
// run moved into the file between the scan and the load is not returned.
func (s *Store) HitsByIDOutsideFile(ctx context.Context, ids []int64, path string) ([]Hit, error) {
	if path == "" {
		return nil, errors.New("a load outside a file needs the path of the file")
	}
	pred, args := outsideFile(path)
	return s.hitsByIDWhere(ctx, ids, pred, args)
}
