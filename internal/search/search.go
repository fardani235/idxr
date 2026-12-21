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
	// below it is not returned even when it is the closest one. 0 means
	// automatic: the floor follows the embedding model that produced the
	// vectors in the index, read when the question is asked; see FloorFor.
	// A value above 0 is the floor whatever the model.
	MinCosine float32
	// RRFK is the reciprocal rank fusion constant.
	RRFK int
}

// DefaultOptions returns the starting values. The keyword floor is a match on
// at least one question word that is not a stop word; the meaning-based floor
// follows the embedding model.
func DefaultOptions() Options {
	return Options{TopK: 6, Candidates: 60, MinCosine: 0, RRFK: 60}
}

// normalizedOptions fills the fields that were not set from the defaults. A
// zero MinCosine is meaningful (the floor follows the model) and is kept.
func (e *Engine) normalizedOptions() Options {
	opts := e.Options
	d := DefaultOptions()
	if opts.TopK <= 0 {
		opts.TopK = d.TopK
	}
	if opts.Candidates <= 0 {
		opts.Candidates = d.Candidates
	}
	if opts.RRFK <= 0 {
		opts.RRFK = d.RRFK
	}
	return opts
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
	// Candidates are the merged passages before the caps and the diversity
	// order, without the duplicate copies: the fused order, best first, and
	// at most MaxCandidates of them. A caller that re-orders passages orders
	// these and then calls Select; one that does not uses Hits. Every hit is
	// among the candidates when there are no more than MaxCandidates
	// passages in all.
	Candidates []Hit
	// Dropped are the passages found and set aside, in fused rank order:
	// those of a file that is a near-identical copy of a better-ranked file
	// (see Duplicates), and those whose section or file already had its
	// share. They are not sources.
	Dropped []Hit
	// Duplicates are the passages of the near-identical copies, in fused
	// rank order; each is also in Dropped. They are set aside before the
	// candidates, the caps, and the diversity order, so a caller that
	// re-orders the candidates and caps them again keeps these in what it
	// drops. See SuppressDuplicates.
	Duplicates []Hit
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
	_, usable, why, err = vectorState(store, e)
	return usable, why, err
}

// vectorState is VectorState, and the embedding record it was decided from.
// When usable is true the record's model is the embedder's: the vectors a
// question is scored against are that model's, and the floor is chosen for
// it.
func vectorState(store *index.Store, e index.Embedder) (st index.EmbeddingState, usable bool, why string, err error) {
	if e == nil {
		return st, false, "", nil
	}
	st, err = store.Embedding()
	if err != nil {
		return st, false, "", err
	}
	switch {
	case st.Model == "" || st.Vectors == 0:
		return st, false, "Meaning-based search is unavailable: the index holds no embeddings yet. Re-index to compute them.", nil
	case st.Model != e.Model() || st.Backend != e.Backend():
		return st, false, fmt.Sprintf("Meaning-based search is unavailable: the index was embedded with %s (%s) and the configured model is %s (%s). Re-index to re-embed.",
			safetext.Line(st.Model), safetext.Line(st.Backend), safetext.Line(e.Model()), safetext.Line(e.Backend())), nil
	case st.Vectors < st.Chunks:
		return st, true, fmt.Sprintf("Meaning-based search covers %d of %d chunks. Re-index to embed the rest.", st.Vectors, st.Chunks), nil
	}
	return st, true, "", nil
}

// floorOf is the relevance floor for vectors of the given model under opts:
// the option when it is above zero, else the model's floor.
func floorOf(opts Options, model string) (float32, FloorSource) {
	if opts.MinCosine > 0 {
		return opts.MinCosine, FloorFromSetting
	}
	return EffectiveFloor(0, model)
}

// Floor is the relevance floor the next meaning-based question runs with,
// the embedding model it was chosen for, and where it came from. The model
// is the one the index records, because its vectors are the ones scored;
// before the first indexing run it is the configured model, and "" for
// keyword search. The model name can come from an index file: a caller that
// shows it cleans it first.
func (e *Engine) Floor() (floor float32, model string, source FloorSource, err error) {
	if e.Embedder == nil {
		floor, source = floorOf(e.normalizedOptions(), "")
		return floor, "", source, nil
	}
	if e.Store != nil {
		st, err := e.Store.Embedding()
		if err != nil {
			return 0, "", "", err
		}
		model = st.Model
	}
	if model == "" && e.Embedder != nil {
		model = e.Embedder.Model()
	}
	opts := e.normalizedOptions()
	floor, source = floorOf(opts, model)
	return floor, model, source, nil
}

// EmbedQuestion embeds one question as a search embeds it, cut to
// MaxQueryRunes. It is what the calibration measures a floor with.
func EmbedQuestion(ctx context.Context, e index.Embedder, question string) ([]float32, error) {
	vectors, err := embedQuery(ctx, e, question)
	if err != nil {
		return nil, err
	}
	if len(vectors) != 1 {
		return nil, fmt.Errorf("the backend returned %d embeddings for one question", len(vectors))
	}
	return vectors[0], nil
}

// embedQuery embeds a question as a document is embedded.
//
// The text is cut to MaxQueryRunes first. A retrieval query carries earlier
// questions after the current one, and a stored question can be long; the
// current question leads the text, so it is what is kept. Without the bound a
// long conversation could send a backend more than it accepts, and a refused
// request turns meaning-based search off for the run.
func embedQuery(ctx context.Context, e index.Embedder, question string) ([][]float32, error) {
	question = cutRunes(question, MaxQueryRunes)
	return e.Embed(ctx, []string{question})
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
// After fusion the passages of near-identical copies of a better-ranked file
// are set aside (see SuppressDuplicates); a filter that leaves one file
// leaves nothing to group, so it can select any copy.
// A filtered query with no word to search for is a *FilterError.
func (e *Engine) SearchQuery(ctx context.Context, q Query) (Result, error) {
	opts := e.normalizedOptions()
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
	fused := Fuse(keyword, vector, opts.RRFK)
	// Copies of a better-ranked file leave first, so neither the caps, nor
	// the diversity order, nor a re-ranking call spends room on them.
	kept, suppressed, err := suppressDuplicates(ctx, e.Store, fused)
	if err != nil {
		return Result{Mode: res.Mode}, err
	}
	var capped []Hit
	res.Hits, capped, err = e.diversify(ctx, kept, opts.TopK)
	if err != nil {
		return Result{Mode: res.Mode}, err
	}
	res.Dropped = mergeByRank(fused, capped, suppressed)
	res.Duplicates = suppressed
	res.Candidates = kept[:min(len(kept), MaxCandidates):min(len(kept), MaxCandidates)]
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
	st, usable, why, err := vectorState(e.Store, e.Embedder)
	if err != nil {
		return nil, "", false, err
	}
	if !usable {
		return nil, why, false, nil
	}
	// The vectors are the recorded model's, so the floor is that model's.
	floor, _ := floorOf(opts, st.Model)
	disable := func(what string, err error) ([]vec.Scored, string, bool, error) { return e.disable(ctx, what, err) }
	idx, err := e.openIndex()
	if err != nil {
		return disable("The vector index", err)
	}
	vectors, err := embedQuery(ctx, e.Embedder, question)
	if err == nil && (len(vectors) != 1 || vec.Validate(vectors[0], idx.Dims()) != nil) {
		err = fmt.Errorf("the backend returned an unusable embedding")
	}
	if err != nil {
		return disable("Embedding backend "+safetext.Line(e.Embedder.Address()), err)
	}
	scored, err = idx.TopK(ctx, vectors[0], opts.Candidates, floor)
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
	st, usable, why, err := vectorState(e.Store, e.Embedder)
	if err != nil {
		return nil, "", false, err
	}
	if !usable {
		return nil, why, false, nil
	}
	floor, _ := floorOf(opts, st.Model)
	disable := func(what string, err error) ([]vec.Scored, string, bool, error) { return e.disable(ctx, what, err) }
	vectors, err := embedQuery(ctx, e.Embedder, question)
	if err == nil && (len(vectors) != 1 || vec.Validate(vectors[0], st.Dims) != nil) {
		err = fmt.Errorf("the backend returned an unusable embedding")
	}
	if err != nil {
		return disable("Embedding backend "+safetext.Line(e.Embedder.Address()), err)
	}
	scored, err = e.Store.ScoreFilteredVectors(ctx, f, vectors[0], opts.Candidates, floor)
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

// MaxQueryRunes is the most characters of a retrieval query that are embedded:
// three questions of the length a command accepts. A longer text is cut at a
// character boundary.
const MaxQueryRunes = 6000

// cutRunes is s cut to at most n characters. Bytes that are not valid text
// count as one character each.
func cutRunes(s string, n int) string {
	if len(s) <= n {
		return s
	}
	count := 0
	for i := range s {
		if count == n {
			return s[:i]
		}
		count++
	}
	return s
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
