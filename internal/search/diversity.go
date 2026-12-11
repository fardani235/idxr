package search

import (
	"context"
	"errors"

	"idxr/internal/vec"
)

// The diversity rules. They are constants, not settings: one long section or
// one file must not fill the prompt, whatever the corpus.
const (
	// MaxPerSection is the most passages of one section a search returns, and
	// MaxPerFile the most of one file.
	MaxPerSection = 2
	MaxPerFile    = 3
	// RelevanceWeight is the share of relevance in the diversity order; the
	// rest is the penalty for being close to a passage already chosen.
	RelevanceWeight = 0.7
	// MaxCandidates is the most merged passages a search returns as
	// Result.Candidates, before the caps: as many as one re-ranking call
	// orders (llm.MaxRerankPassages).
	MaxCandidates = 20
	// SectionRunes is the most characters of a section offered in place of
	// one of its passages. A longer section is not cut: the passage is used.
	SectionRunes = 2000
)

// vectorReader reads the stored vectors of passages. *index.Store is one.
type vectorReader interface {
	VectorsByID(ctx context.Context, ids []int64) (*vec.Set, error)
}

// errNoVectors: there is no store to read vectors from.
var errNoVectors = errors.New("search: no vector store")

// Cap walks the merged candidates in rank order and keeps at most
// MaxPerSection from one section and MaxPerFile from one file. A candidate
// over a cap is set aside, in rank order. A passage that names no section is
// not grouped with the others that name none: each counts alone under the
// section cap, and the file cap still applies to it.
//
// Both results are new slices; hits is not changed.
func Cap(hits []Hit) (kept, dropped []Hit) {
	perSection := map[int64]int{}
	perFile := map[string]int{}
	kept = make([]Hit, 0, len(hits))
	for _, h := range hits {
		if perFile[h.Path] >= MaxPerFile || (h.HasSection() && perSection[h.SectionID] >= MaxPerSection) {
			dropped = append(dropped, h)
			continue
		}
		perFile[h.Path]++
		if h.HasSection() {
			perSection[h.SectionID]++
		}
		kept = append(kept, h)
	}
	return kept, dropped
}

// MMR orders candidates by maximal marginal relevance and returns the first k
// of that order: it repeatedly takes the candidate with the best
//
//	RelevanceWeight*relevance - (1-RelevanceWeight)*similarity
//
// where relevance is the fused score scaled to 0..1 over the candidates and
// similarity is the highest cosine, clamped to 0..1, between the candidate
// and the ones already taken. A near-duplicate of a chosen passage so gives
// way to different material, and a passage opposite in meaning is not
// rewarded for it.
//
// hits is in fused order, best first. A candidate without a vector in
// vectors, which may be nil, has similarity 0 to every other: its fused rank
// alone places it. When every score is the same there is no relevance to
// trade, and the fused order is kept. A tie is broken by fused rank, then by
// chunk id.
//
// The result is a new slice; hits is not changed.
func MMR(hits []Hit, vectors *vec.Set, k int) []Hit {
	if k <= 0 || len(hits) == 0 {
		return nil
	}
	k = min(k, len(hits))
	lo, hi := hits[0].Score, hits[0].Score
	for _, h := range hits {
		lo, hi = min(lo, h.Score), max(hi, h.Score)
	}
	if !(hi > lo) {
		// All equal, or not numbers: the fused order is the order.
		return append([]Hit(nil), hits[:k]...)
	}
	// row[i] is the row of candidate i in vectors, or -1 without a vector.
	row := make([]int, len(hits))
	for i := range row {
		row[i] = -1
	}
	if vectors != nil && vectors.Len() > 0 {
		byID := make(map[int64]int, vectors.Len())
		for r, id := range vectors.IDs {
			byID[id] = r
		}
		for i, h := range hits {
			if r, ok := byID[h.ChunkID]; ok {
				row[i] = r
			}
		}
	}
	relevance := make([]float64, len(hits))
	for i, h := range hits {
		relevance[i] = (h.Score - lo) / (hi - lo)
	}
	closest := make([]float64, len(hits)) // the highest similarity to a chosen candidate
	taken := make([]bool, len(hits))
	out := make([]Hit, 0, k)
	for len(out) < k {
		best, bestValue := -1, 0.0
		for i := range hits {
			if taken[i] {
				continue
			}
			value := RelevanceWeight*relevance[i] - (1-RelevanceWeight)*closest[i]
			// Candidates are visited in fused order and only a better value
			// replaces the best so far, so a tie goes to the earlier rank.
			// A rank is a position in hits and so never shared; the chunk id
			// would decide between two candidates at one rank.
			if best < 0 || value > bestValue {
				best, bestValue = i, value
			}
		}
		taken[best] = true
		out = append(out, hits[best])
		if row[best] < 0 {
			continue
		}
		for i := range hits {
			if taken[i] || row[i] < 0 {
				continue
			}
			if cos, ok := vectors.Cosine(row[best], row[i]); ok {
				closest[i] = max(closest[i], min(max(float64(cos), 0), 1))
			}
		}
	}
	return out
}

// diversify is the stage between the fusion and the result: the caps, then
// the diversity order over the stored vectors of what the caps kept, then
// the cut to k.
//
// Only the vectors of the candidates are read. When they cannot be read, or
// one of them cannot be compared, the fused order is kept and the search
// does not fail: the order is a refinement, and the passages are sound
// without it. The one error returned is an ended ctx.
func (e *Engine) diversify(ctx context.Context, fused []Hit, k int) (hits, dropped []Hit, err error) {
	return e.Select(ctx, fused, k)
}

// Select applies the caps and then the diversity order to passages given
// best first, and returns the first k: the stage a search runs over its fused
// order, for a caller that holds a list of its own. kept are the sources;
// dropped are the passages a cap set aside, in the order given. hits is not
// changed.
//
// This form reads no stored vectors, so the diversity order is the order of
// the scores; Engine.Select compares the passages' vectors as a search does.
// The relevance traded is each hit's Score, so the list is to be in the order
// of its scores. An order that is not, such as the one a re-ranking call
// returns, is not passed here: its caller applies Cap and keeps the order.
//
// The one error is an ended ctx.
func Select(ctx context.Context, hits []Hit, k int) (kept, dropped []Hit, err error) {
	return selectFrom(ctx, nil, hits, k)
}

// Select is the package's Select with the diversity order computed over the
// stored vectors of the passages, as SearchQuery computes it.
func (e *Engine) Select(ctx context.Context, hits []Hit, k int) (kept, dropped []Hit, err error) {
	if e.Store == nil {
		return selectFrom(ctx, nil, hits, k)
	}
	return selectFrom(ctx, e.Store, hits, k)
}

// selectFrom is the caps, the diversity order over the vectors store holds
// for what the caps kept, and the cut to k. A k that is not positive is the
// default TopK. A nil store has no vectors.
func selectFrom(ctx context.Context, store vectorReader, fused []Hit, k int) (hits, dropped []Hit, err error) {
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	if k <= 0 {
		k = DefaultOptions().TopK
	}
	kept, dropped := Cap(fused)
	if len(kept) <= 1 {
		return kept, dropped, nil
	}
	ids := make([]int64, len(kept))
	for i, h := range kept {
		ids[i] = h.ChunkID
	}
	var vectors *vec.Set
	verr := errNoVectors
	if store != nil {
		vectors, verr = store.VectorsByID(ctx, ids)
	}
	if verr != nil {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		if len(kept) > k {
			kept = kept[:k]
		}
		return kept, dropped, nil
	}
	return MMR(kept, vectors, k), dropped, nil
}

// Section returns the text of the section a hit names, for a prompt that
// offers the section in place of the passage: the text, where the section
// sits in its file, and its heading path. complete is false when the hit
// names no section, when the section is longer than SectionRunes, or when it
// does not read back whole; the caller then uses the passage.
func (e *Engine) Section(ctx context.Context, h Hit) (text, locator, heading string, complete bool, err error) {
	if !h.HasSection() {
		return "", "", "", false, nil
	}
	// The section must still be the one the passage was found in: same
	// file, same heading. Otherwise the passage itself is used.
	text, complete, err = e.Store.SectionTextOf(ctx, h.SectionID, h.Path, h.SectionHeading, SectionRunes)
	if err != nil || !complete {
		return "", "", "", false, err
	}
	return text, h.SectionLocator(), h.SectionHeading, true, nil
}
