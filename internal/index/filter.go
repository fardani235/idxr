package index

import (
	"context"
	"errors"
	"math"
	"strings"
	"time"

	"idxr/internal/tokenizer"
	"idxr/internal/vec"
)

// Filter narrows a question to a part of the corpus. Its zero value is no
// filter. Every field is matched against what the index already stores: the
// passage's path and heading path, and its file's kind and modification time.
//
// Values within one field are alternatives; fields are combined. The values
// are compiled into bound parameters, never into the text of a query, so a
// value cannot change the query that runs.
type Filter struct {
	// Folders are path prefixes, without a trailing slash. A passage matches
	// one when its path is the prefix or lies below it, at a "/" boundary.
	// The comparison is case-sensitive.
	Folders []string
	// Files are exact paths as the index stores them: relative to the indexed
	// folder, with "/" between the parts. A passage matches one when its path
	// is that path, byte for byte: the comparison is case-sensitive and is
	// not a prefix.
	Files []string
	// Kinds are file kinds as the index stores them: "markdown", "pdf",
	// "text", "html", "docx", or "epub".
	Kinds []string
	// Headings are parts of a heading path, matched as substrings with ASCII
	// case folding.
	Headings []string
	// Sections are whole heading paths as the index stores them, including
	// the empty path of the text before a file's first heading. They are
	// compared byte for byte, so a section is not a prefix of another.
	Sections []string
	// After is the first instant a file's modification time may have, and
	// Before the first it may not. A zero time is no bound.
	After  time.Time
	Before time.Time
}

// Empty reports that f narrows nothing.
func (f Filter) Empty() bool {
	return len(f.Folders) == 0 && len(f.Files) == 0 && len(f.Kinds) == 0 && len(f.Headings) == 0 &&
		len(f.Sections) == 0 && f.After.IsZero() && f.Before.IsZero()
}

// predicate compiles f into one SQL condition over the passage table c and
// the file table f, with its arguments. It is "" for an empty filter. Every
// value is a bound parameter.
func (f Filter) predicate() (string, []any) {
	var (
		parts []string
		args  []any
	)
	// anyOf joins the alternatives of one field with OR.
	anyOf := func(values []string, clause func(v string) string) {
		if len(values) == 0 {
			return
		}
		alts := make([]string, len(values))
		for i, v := range values {
			alts[i] = clause(v)
		}
		parts = append(parts, "("+strings.Join(alts, " OR ")+")")
	}
	// The folder is the path itself or a prefix of it that ends at a slash.
	// instr counts characters, so a non-ASCII path compares correctly, and
	// nothing in the value needs escaping, as it would for LIKE or GLOB.
	anyOf(f.Folders, func(v string) string {
		args = append(args, v, v+"/")
		return "(c.path = ? OR instr(c.path, ?) = 1)"
	})
	// The file is the whole path. The column has SQLite's default binary
	// collation, so the comparison is byte for byte: a path that differs in
	// case, or is only a prefix, is another path.
	anyOf(f.Files, func(v string) string {
		args = append(args, v)
		return "c.path = ?"
	})
	if len(f.Kinds) > 0 {
		parts = append(parts, "f.kind IN (?"+strings.Repeat(", ?", len(f.Kinds)-1)+")")
		for _, k := range f.Kinds {
			args = append(args, k)
		}
	}
	anyOf(f.Headings, func(v string) string {
		args = append(args, v)
		return "instr(lower(c.heading_path), lower(?)) > 0"
	})
	// A section is the whole heading path. The column has SQLite's default
	// binary collation, so the comparison is byte for byte: a section named
	// "Pricing" does not match "Pricing / Decision", and the empty path of
	// the text before a file's first heading matches only that text.
	anyOf(f.Sections, func(v string) string {
		args = append(args, v)
		return "c.heading_path = ?"
	})
	if !f.After.IsZero() {
		parts = append(parts, "f.mtime_ns >= ?")
		args = append(args, unixNanos(f.After))
	}
	if !f.Before.IsZero() {
		parts = append(parts, "f.mtime_ns < ?")
		args = append(args, unixNanos(f.Before))
	}
	return strings.Join(parts, " AND "), args
}

// unixNanos is t in nanoseconds since 1970, clamped to what an int64 holds:
// UnixNano is undefined outside the years 1678 to 2262, and a date typed in a
// question can be anywhere from year 0 to 9999. Every modification time the
// index stores is inside the range, so a clamped bound compares the same.
func unixNanos(t time.Time) int64 {
	switch {
	case t.Before(time.Unix(0, math.MinInt64)):
		return math.MinInt64
	case t.After(time.Unix(0, math.MaxInt64)):
		return math.MaxInt64
	}
	return t.UnixNano()
}

// and is the predicate of f prefixed with AND, or "" for an empty filter.
func (f Filter) and() (string, []any) {
	p, args := f.predicate()
	if p == "" {
		return "", nil
	}
	return " AND " + p, args
}

// SearchKeywordFiltered is SearchKeyword over the passages f matches.
func (s *Store) SearchKeywordFiltered(ctx context.Context, match string, limit int, f Filter) ([]Hit, error) {
	return searchKeyword(ctx, s.db, match, limit, f)
}

// SearchKeywordForFiltered is SearchKeywordFor over the passages f matches.
// The record, the expression, and the filtered search are one read.
func (s *Store) SearchKeywordForFiltered(ctx context.Context, limit int, f Filter, build func(tokenizer.Type) (match string, ok bool)) ([]Hit, error) {
	pred, fargs := f.and()
	return s.searchKeywordFor(ctx, limit, pred, fargs, build)
}

// searchKeywordFor is SearchKeywordForFiltered with the condition already
// compiled, as searchKeywordWhere takes it.
func (s *Store) searchKeywordFor(ctx context.Context, limit int, pred string, fargs []any, build func(tokenizer.Type) (match string, ok bool)) ([]Hit, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	// Nothing is written; the rollback only ends the read.
	defer tx.Rollback()
	t, err := keywordTokenizer(tx, s.path)
	if err != nil {
		return nil, err
	}
	match, ok := build(t)
	if !ok {
		return nil, nil
	}
	return searchKeywordWhere(ctx, tx, match, limit, pred, fargs)
}

// HitsByIDFiltered is HitsByID that skips a passage f does not match. A
// filtered vector scan loads its hits with it, so a passage that an index run
// replaced between the scan and the load is not returned under the filter.
func (s *Store) HitsByIDFiltered(ctx context.Context, ids []int64, f Filter) ([]Hit, error) {
	return s.hitsByID(ctx, ids, f)
}

// ScoreFilteredVectors is the exact scan of the vectors whose passages f
// matches: it returns the k best with a cosine of at least min, best first,
// ties broken by chunk id. The approximate index cannot apply a filter, so a
// filtered question is always scanned exactly; the cost is one read of every
// matching vector.
//
// Only vectors of the recorded size are read: a query of another size is an
// error, and a stored row of another size is skipped. The rows are read a
// page at a time by chunk id, one query per page, so the scan sees the index
// as each page finds it, as the disk scan does. A query that has no
// direction, all zero or not finite, finds nothing. An empty filter is not a
// filter: the caller uses the vector index for it.
func (s *Store) ScoreFilteredVectors(ctx context.Context, f Filter, query []float32, k int, min float32) ([]vec.Scored, error) {
	if f.Empty() {
		return nil, errors.New("a filtered scan needs a filter")
	}
	pred, fargs := f.and()
	return s.scoreVectorsWhere(ctx, pred, fargs, query, k, min)
}

// scoreVectorsWhere is the exact scan of ScoreFilteredVectors with the
// condition already compiled: pred starts with " AND ", names the passage
// table c and the file table f, and takes fargs as its bound parameters.
func (s *Store) scoreVectorsWhere(ctx context.Context, pred string, fargs []any, query []float32, k int, min float32) ([]vec.Scored, error) {
	if k <= 0 {
		return nil, nil
	}
	st, err := s.Embedding()
	if err != nil {
		return nil, err
	}
	dims := st.Dims
	if dims <= 0 || dims > vec.MaxDims {
		return nil, nil // nothing stored can be compared
	}
	if len(query) != dims {
		return nil, errors.New("query embedding size differs from the index")
	}
	qnorm, ok := vec.QueryNorm(query)
	if !ok {
		return nil, nil
	}
	limit := DefaultVectorLimits().Page
	q := `
		SELECT v.chunk_id, v.blob FROM vectors v
		JOIN chunks c ON c.id = v.chunk_id
		JOIN files f ON f.id = c.file_id
		WHERE v.chunk_id >= ? AND v.dims = ? AND typeof(v.blob) = 'blob' AND length(v.blob) = ?` + pred + `
		ORDER BY v.chunk_id LIMIT ?`
	var (
		page VectorPage
		top  = make([]vec.Scored, 0, k+1)
		from = int64(math.MinInt64)
	)
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		args := make([]any, 0, len(fargs)+4)
		args = append(args, from, dims, dims)
		args = append(args, fargs...)
		args = append(args, limit)
		if err := s.fillPage(ctx, &page, dims, q, args...); err != nil {
			return nil, err
		}
		for i, id := range page.IDs {
			score, ok := vec.ScoreBlob(page.Row(i), query, qnorm)
			if !ok || score < min {
				continue
			}
			top = vec.Insert(top, vec.Scored{ID: id, Score: score}, k)
		}
		// A short page is the last one; so is a page that ends at the
		// largest id, past which there is nothing to read.
		n := page.Len()
		if n < limit || page.IDs[n-1] == math.MaxInt64 {
			break
		}
		from = page.IDs[n-1] + 1
	}
	if len(top) == 0 {
		return nil, nil
	}
	return top, nil
}
