package search

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strings"

	"idxr/internal/index"
	"idxr/internal/safetext"
	"idxr/internal/tokenizer"
	"idxr/internal/vec"
)

// ModeMeaning is the mode of a related lookup that ranked by the stored
// vectors. A related lookup that could not is ModeKeyword.
const ModeMeaning Mode = "meaning"

// The bounds of a related lookup. They are constants, not settings.
const (
	// RelatedCandidates is the most passages a related lookup examines: the
	// best of every file but the cited one.
	RelatedCandidates = 60
	// RelatedFiles is the most files a related lookup returns, one passage
	// each.
	RelatedFiles = 6
)

// Related is the outcome of a related lookup.
type Related struct {
	// Source is the passage the lookup started from.
	Source index.Hit
	// Hits are the related passages, best first: the best passage of each of
	// at most RelatedFiles files, none of them the file of Source. It is
	// empty when nothing qualifies.
	Hits []index.Hit
	// Mode is ModeMeaning when the stored vectors ranked the passages and
	// ModeKeyword when the words of the passage did.
	Mode Mode
	// Notice says why the lookup fell back to keywords, or that only a part
	// of the corpus has vectors. It is "" otherwise.
	Notice string
}

// The notices of a related lookup. A fallback notice is one sentence that
// starts the same way, so a reader sees the mode and the reason together.
const (
	relatedNoEmbeddings = "Related notes were matched by keyword: the index holds no embeddings."
	relatedNoVector     = "Related notes were matched by keyword: the cited passage has no stored embedding. Re-index to embed it."
	// relatedMatched starts every fallback notice, and relatedNotMatched
	// takes its place when the passage had no word to match with either.
	relatedMatched    = "Related notes were matched by keyword: "
	relatedNotMatched = "No related note was looked for. The cited passage has no searchable word, and meaning could not rank: "
)

func relatedDamaged(why string) string {
	return relatedMatched + "the stored embeddings cannot be used (" + why + ")."
}

// FindRelated finds the passages of other files that are nearest to source,
// a passage of the index of store, as Store.Passage returns it.
//
// It reads the index and nothing else. No model is asked: when the index
// records an embedding model and holds a vector for source, that stored
// vector is the query, scored exactly against the stored vectors of every
// other file, under the relevance floor of the recorded model, or under
// minCosine when it is above zero (search.min_cosine, as EffectiveFloor
// reads it). The embedding backend the configuration names is not looked at:
// the vectors in the index are the authority, whatever is configured now.
//
// When there is no usable stored vector the passage's own words are the
// query: a keyword search, built for the tokenizer the index records. The
// result then says so in Mode and Notice.
//
// Either way the cited file is left out by the query, before the limit, at
// most RelatedCandidates passages are examined, in rank order with the
// smaller chunk id first between equal scores, and the best passage of each
// of the first RelatedFiles files is returned. Near-identical copies of a
// file are separate files here.
func FindRelated(ctx context.Context, store *index.Store, source index.Hit, minCosine float64) (Related, error) {
	res := Related{Source: source, Mode: ModeKeyword}
	if store == nil || source.Path == "" {
		return res, errors.New("a related lookup needs an index and a passage of it")
	}
	if err := ctx.Err(); err != nil {
		return res, err
	}
	scored, notice, ran, err := relatedByMeaning(ctx, store, source, minCosine)
	if err != nil {
		return res, err
	}
	if ran {
		res.Mode, res.Notice = ModeMeaning, notice
		ids := make([]int64, len(scored))
		for i, s := range scored {
			ids[i] = s.ID
		}
		hits, err := store.HitsByIDOutsideFile(ctx, ids, source.Path)
		if err != nil {
			return res, ended(ctx, err)
		}
		res.Hits = bestPerFile(hits)
		return res, nil
	}

	// The fallback: the words of the passage, for the tokenizer of the
	// table that exists.
	searchable := false
	hits, err := store.SearchKeywordForOutsideFile(ctx, RelatedCandidates, source.Path, func(t tokenizer.Type) (string, bool) {
		match, ok := BuildMatch(passageQuery(source.Text), t)
		searchable = ok
		return match, ok
	})
	if err != nil {
		return res, ended(ctx, err)
	}
	res.Hits, res.Notice = bestPerFile(hits), notice
	if !searchable {
		// Nothing was matched, so the notice does not say that it was.
		res.Hits, res.Notice = nil, relatedNotMatched+strings.TrimPrefix(notice, relatedMatched)
	}
	return res, nil
}

// ended is the error of ctx when it has ended, and err otherwise: a read
// that was cut short is reported as cut short, not as a broken index.
func ended(ctx context.Context, err error) error {
	if cerr := ctx.Err(); cerr != nil {
		return cerr
	}
	return err
}

// relatedByMeaning scores the stored vectors of every other file against
// the stored vector of source. ran is false when that cannot be done, and
// notice then says why; when it ran, notice is "" or says that only a part
// of the corpus has vectors. Only an ended ctx or a failed read of the
// embedding record is an error: vector data that cannot be used is a reason
// to fall back, as it is for a question.
func relatedByMeaning(ctx context.Context, store *index.Store, source index.Hit, minCosine float64) (scored []vec.Scored, notice string, ran bool, err error) {
	st, err := store.Embedding()
	if err != nil {
		return nil, "", false, ended(ctx, err)
	}
	switch {
	case st.Model == "" || st.Vectors == 0:
		return nil, relatedNoEmbeddings, false, nil
	case st.Dims <= 0 || st.Dims > vec.MaxDims:
		return nil, relatedDamaged("the index records no usable embedding size"), false, nil
	}
	damaged := func(err error) ([]vec.Scored, string, bool, error) {
		if cerr := ctx.Err(); cerr != nil {
			return nil, "", false, cerr
		}
		return nil, relatedDamaged(safetext.Truncate(safetext.Line(err.Error()), 160)), false, nil
	}
	set, err := store.VectorsByID(ctx, []int64{source.ChunkID})
	if err != nil {
		return damaged(err)
	}
	if set.Len() != 1 || set.IDs[0] != source.ChunkID || len(set.Data) != st.Dims || set.Dims != st.Dims {
		return nil, relatedNoVector, false, nil
	}
	// The scale multiplies every value alike, so it does not change a
	// cosine; one that is not a positive number is not a scale.
	scale := set.Scales[0]
	if !(scale > 0) || math.IsInf(float64(scale), 0) {
		return damaged(errors.New("the embedding of the cited passage has no usable scale"))
	}
	query := vec.Dequantize(set.Data, scale)
	if _, ok := vec.QueryNorm(query); !ok {
		return damaged(errors.New("the embedding of the cited passage has no direction"))
	}
	// The vectors are the recorded model's, so the floor is that model's.
	floor, _ := EffectiveFloor(minCosine, st.Model)
	scored, err = store.ScoreVectorsOutsideFile(ctx, source.Path, query, RelatedCandidates, floor)
	if err != nil {
		return damaged(err)
	}
	if st.Vectors < st.Chunks {
		notice = fmt.Sprintf("Related notes were ranked over the %d of %d passages that have embeddings. Re-index to embed the rest.",
			st.Vectors, st.Chunks)
	}
	return scored, notice, true, nil
}

// bestPerFile keeps the first passage of each file of hits, which are in
// rank order, and at most RelatedFiles of them.
func bestPerFile(hits []index.Hit) []index.Hit {
	var out []index.Hit
	seen := map[string]bool{}
	for _, h := range hits {
		if seen[h.Path] {
			continue
		}
		seen[h.Path] = true
		out = append(out, h)
		if len(out) == RelatedFiles {
			break
		}
	}
	return out
}

// passageQuery is the text of a passage as a keyword query. A double quote
// in a question marks a phrase; in a passage it is prose, and a quoted
// sentence taken as one phrase would match nothing but itself. So the quotes
// are separators here and every word is a term.
func passageQuery(text string) string {
	return strings.ReplaceAll(text, `"`, " ")
}
