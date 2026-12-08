package search

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"idxr/internal/index"
	"idxr/internal/safetext"
	"idxr/internal/tokenizer"
	"idxr/internal/vec"
	"idxr/internal/vecindex"
)

// Mode is the search mode that produced a result.
type Mode string

const (
	ModeKeyword Mode = "keyword"
	ModeHybrid  Mode = "hybrid"
)

// Options tune retrieval.
type Options struct {
	// TopK bounds the chunks returned for one question, and so the chunks
	// placed in the prompt.
	TopK int
	// Candidates is how many results each ranking contributes to the merge.
	// It is wider than TopK by enough that the section and file caps still
	// have other files to draw from when one file leads both rankings.
	Candidates int
	// MinCosine is the relevance floor for meaning-based results. A chunk
	// below it is not returned even when it is the closest one.
	MinCosine float32
	// RRFK is the reciprocal rank fusion constant.
	RRFK int
}

// DefaultOptions returns the starting values. The keyword floor is a match on
// at least one question word that is not a stop word.
func DefaultOptions() Options {
	return Options{TopK: 6, Candidates: 60, MinCosine: 0.5, RRFK: 60}
}

// Hit is a retrieved chunk and how it was found.
type Hit struct {
	index.Hit
	InKeyword bool
	InVector  bool
	Score     float64
}

// Result is the outcome of one search. Hits is empty when nothing reached the
// relevance floor.
type Result struct {
	// Hits are the passages returned as sources: at most MaxPerSection from
	// one section and MaxPerFile from one file, in the diversity order, and
	// at most TopK of them.
	Hits []Hit
	// Dropped are the candidates set aside because their section or their
	// file already had its share, in rank order. They are not sources.
	Dropped []Hit
	// Mode is the mode that actually ran, which is keyword when
	// meaning-based search was unavailable.
	Mode Mode
	// Notice explains a degraded search. It is set at most once per cause.
	Notice string
	// Filters is the filter the search applied. It is empty for a question
	// without one.
	Filters index.Filter
}

// Query is a question to search for, with the filters taken out of it: Text
// is what is searched for, and Filter narrows the passages both rankings
// draw from. Parse makes one from a question.
type Query struct {
	Text   string
	Filter index.Filter
}

// Engine searches one index. It is safe for use by one question at a time.
type Engine struct {
	Store *index.Store
	// Embedder is nil for keyword-only search.
	Embedder index.Embedder
	Options  Options

	mu       sync.Mutex
	vindex   vecindex.Index  // opened by the first meaning-based query
	disabled bool            // meaning-based search is off for this run
	noticed  map[string]bool // causes already reported
}

// Invalidate closes the vector index and re-enables meaning-based search.
// Call it after the index was rebuilt; the next question opens the index
// that fits the corpus as it then is.
func (e *Engine) Invalidate() {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.vindex != nil {
		e.vindex.Close()
	}
	e.vindex, e.disabled, e.noticed = nil, false, nil
}

// VectorIndex is the kind of vector index in use, or "" before the first
// meaning-based question.
func (e *Engine) VectorIndex() vecindex.Kind {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.vindex == nil {
		return ""
	}
	return e.vindex.Kind()
}

// VectorState reports whether meaning-based search can run against the
// index, and if not, a sentence saying why. It names the recorded model when
// the configured one differs.
func VectorState(store *index.Store, e index.Embedder) (usable bool, why string, err error) {
	if e == nil {
		return false, "", nil
	}
	st, err := store.Embedding()
	if err != nil {
		return false, "", err
	}
	switch {
	case st.Model == "" || st.Vectors == 0:
		return false, "Meaning-based search is unavailable: the index holds no embeddings yet. Re-index to compute them.", nil
	case st.Model != e.Model() || st.Backend != e.Backend():
		return false, fmt.Sprintf("Meaning-based search is unavailable: the index was embedded with %s (%s) and the configured model is %s (%s). Re-index to re-embed.",
			safetext.Line(st.Model), safetext.Line(st.Backend), safetext.Line(e.Model()), safetext.Line(e.Backend())), nil
	case st.Vectors < st.Chunks:
		return true, fmt.Sprintf("Meaning-based search covers %d of %d chunks. Re-index to embed the rest.", st.Vectors, st.Chunks), nil
	}
	return true, "", nil
}

// Search retrieves the chunks for a question. The filters in the question
// are taken out and applied; an invalid filter is a *FilterError and nothing
// is searched.
func (e *Engine) Search(ctx context.Context, question string) (Result, error) {
	text, f, err := Parse(question)
	if err != nil {
		return Result{Mode: ModeKeyword}, err
	}
	return e.SearchQuery(ctx, Query{Text: text, Filter: f})
}

// SearchQuery retrieves the chunks for a query. A filter applies before
// ranking: keyword search adds it to its query, and meaning-based search
// scores only the matching passages, exactly, because the approximate index
// cannot apply it. Fusion and the diversity order then see only what matched.
// A filtered query with no word to search for is a *FilterError.
func (e *Engine) SearchQuery(ctx context.Context, q Query) (Result, error) {
	opts := e.Options
	if opts.TopK <= 0 {
		opts = DefaultOptions()
	}
	res := Result{Mode: ModeKeyword}
	filtered := !q.Filter.Empty()
	if filtered && len(words(q.Text)) == 0 {
		return res, &FilterError{}
	}
	question := q.Text

	// The expression is built for the tokenizer the index records, read at
	// query time and in the same read as the search. The configuration is
	// the input of the next indexing run; the index is the authority for the
	// table that exists, so a question asked after the setting changed and
	// before a run still uses the rules the table was built with.
	keyword, err := e.Store.SearchKeywordForFiltered(ctx, opts.Candidates, q.Filter, func(t tokenizer.Type) (string, bool) {
		return BuildMatch(question, t)
	})
	if err != nil {
		return res, err
	}

	var scored []vec.Scored
	if e.Embedder != nil && !e.isDisabled() {
		var (
			notice string
			ran    bool
			err    error
		)
		scored, notice, ran, err = e.vectorSearch(ctx, question, q.Filter, opts)
		if err != nil {
			return res, err
		}
		if ran {
			res.Mode = ModeHybrid
		}
		if notice != "" {
			res.Notice = e.once(notice)
		}
	}

	ids := make([]int64, len(scored))
	for i, s := range scored {
		ids[i] = s.ID
	}
	vector, err := e.Store.HitsByIDFiltered(ctx, ids, q.Filter)
	if err != nil {
		return res, err
	}
	res.Hits, res.Dropped, err = e.diversify(ctx, Fuse(keyword, vector, opts.RRFK), opts.TopK)
	if err != nil {
		return Result{Mode: res.Mode}, err
	}
	res.Filters = q.Filter
	return res, nil
}

func (e *Engine) isDisabled() bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.disabled
}

// once returns notice the first time it is seen and "" afterwards.
func (e *Engine) once(notice string) string {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.noticed[notice] {
		return ""
	}
	if e.noticed == nil {
		e.noticed = map[string]bool{}
	}
	e.noticed[notice] = true
	return notice
}

// vectorSearch returns the meaning-based ranking. ran is false when it could
// not run, and notice then says why. A backend failure turns meaning-based
// search off for the rest of the run, so the failure is reported once and
// later questions do not wait on a dead backend. A vector index that cannot
// be opened or read does the same: keyword search still answers.
//
// A filtered question does not use the vector index: it scores the vectors
// of the matching passages with an exact scan, whatever the corpus size.
func (e *Engine) vectorSearch(ctx context.Context, question string, f index.Filter, opts Options) (scored []vec.Scored, notice string, ran bool, err error) {
	if !f.Empty() {
		return e.filteredVectorSearch(ctx, question, f, opts)
	}
	usable, why, err := VectorState(e.Store, e.Embedder)
	if err != nil {
		return nil, "", false, err
	}
	if !usable {
		return nil, why, false, nil
	}
	disable := func(what string, err error) ([]vec.Scored, string, bool, error) { return e.disable(ctx, what, err) }
	idx, err := e.openIndex()
	if err != nil {
		return disable("The vector index", err)
	}
	vectors, err := e.Embedder.Embed(ctx, []string{question})
	if err == nil && (len(vectors) != 1 || vec.Validate(vectors[0], idx.Dims()) != nil) {
		err = fmt.Errorf("the backend returned an unusable embedding")
	}
	if err != nil {
		return disable("Embedding backend "+safetext.Line(e.Embedder.Address()), err)
	}
	scored, err = idx.TopK(ctx, vectors[0], opts.Candidates, opts.MinCosine)
	if err != nil {
		return disable("The vector index", err)
	}
	return scored, why, true, nil
}

// filteredVectorSearch is vectorSearch for a filtered question: the query is
// embedded and checked against the recorded size, and the matching vectors
// are scanned exactly. A failure turns meaning-based search off for the run,
// as it does on the unfiltered path.
func (e *Engine) filteredVectorSearch(ctx context.Context, question string, f index.Filter, opts Options) (scored []vec.Scored, notice string, ran bool, err error) {
	usable, why, err := VectorState(e.Store, e.Embedder)
	if err != nil {
		return nil, "", false, err
	}
	if !usable {
		return nil, why, false, nil
	}
	disable := func(what string, err error) ([]vec.Scored, string, bool, error) { return e.disable(ctx, what, err) }
	st, err := e.Store.Embedding()
	if err != nil {
		return disable("The vector scan", err)
	}
	vectors, err := e.Embedder.Embed(ctx, []string{question})
	if err == nil && (len(vectors) != 1 || vec.Validate(vectors[0], st.Dims) != nil) {
		err = fmt.Errorf("the backend returned an unusable embedding")
	}
	if err != nil {
		return disable("Embedding backend "+safetext.Line(e.Embedder.Address()), err)
	}
	scored, err = e.Store.ScoreFilteredVectors(ctx, f, vectors[0], opts.Candidates, opts.MinCosine)
	if err != nil {
		return disable("The vector scan", err)
	}
	return scored, why, true, nil
}

// disable turns meaning-based search off for the run and says why. An ended
// ctx is not a failure of the backend and is returned as it is.
func (e *Engine) disable(ctx context.Context, what string, err error) ([]vec.Scored, string, bool, error) {
	if ctx.Err() != nil {
		return nil, "", false, ctx.Err()
	}
	e.mu.Lock()
	e.disabled = true
	e.mu.Unlock()
	return nil, fmt.Sprintf("%s failed (%s). Using keyword search for the rest of this run.",
		what, safetext.Truncate(safetext.Line(err.Error()), 160)), false, nil
}

// openIndex returns the vector index, opening it on the first call.
func (e *Engine) openIndex() (vecindex.Index, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.vindex != nil {
		return e.vindex, nil
	}
	st, err := e.Store.Embedding()
	if err != nil {
		return nil, err
	}
	idx, err := vecindex.Open(e.Store, st, vecindex.Defaults())
	if err != nil {
		return nil, err
	}
	e.vindex = idx
	return idx, nil
}

// Fuse merges two rankings with reciprocal rank fusion: each list adds
// 1/(k+rank) to a chunk's score. Ranks need no calibration between BM25 and
// cosine. A chunk in both lists outranks a chunk at the same rank in one.
func Fuse(keyword, vector []index.Hit, k int) []Hit {
	if k <= 0 {
		k = 60
	}
	byID := map[int64]*Hit{}
	var order []int64
	get := func(h index.Hit) *Hit {
		if m, ok := byID[h.ChunkID]; ok {
			return m
		}
		m := &Hit{Hit: h}
		byID[h.ChunkID] = m
		order = append(order, h.ChunkID)
		return m
	}
	for rank, h := range keyword {
		m := get(h)
		m.InKeyword = true
		m.Score += 1 / float64(k+rank+1)
	}
	for rank, h := range vector {
		m := get(h)
		m.InVector = true
		m.Score += 1 / float64(k+rank+1)
	}
	out := make([]Hit, 0, len(order))
	for _, id := range order {
		out = append(out, *byID[id])
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	return out
}
