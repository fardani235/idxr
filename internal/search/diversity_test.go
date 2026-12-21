package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"idxr/internal/extract/doctest"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
	"idxr/internal/vec"
)

// candidate is a fused hit for the tests of the two pure stages.
func candidate(id int64, path string, section int64, score float64) Hit {
	return Hit{Hit: index.Hit{ChunkID: id, Path: path, SectionID: section}, Score: score}
}

func chunkIDs(hits []Hit) []int64 {
	out := make([]int64, len(hits))
	for i, h := range hits {
		out[i] = h.ChunkID
	}
	return out
}

func sameIDs(hits []Hit, want ...int64) bool {
	return reflect.DeepEqual(chunkIDs(hits), want)
}

// rerank-diversity-expansion 2.1: the caps, on a merged list.
func TestCap(t *testing.T) {
	// One long section: its six passages lead, and two are kept.
	var long []Hit
	for i := int64(1); i <= 6; i++ {
		long = append(long, candidate(i, "long.md", 7, 1/float64(i)))
	}
	long = append(long, candidate(20, "b.md", 8, 0.1), candidate(21, "c.md", 9, 0.05))
	kept, dropped := Cap(long)
	if !sameIDs(kept, 1, 2, 20, 21) || !sameIDs(dropped, 3, 4, 5, 6) {
		t.Fatalf("one long section: kept %v, dropped %v", chunkIDs(kept), chunkIDs(dropped))
	}

	// One file with several sections beside another file: three are kept,
	// from the sections in rank order, and the other file fills the rest.
	several := []Hit{
		candidate(1, "big.md", 1, 0.9), candidate(2, "big.md", 2, 0.8), candidate(3, "big.md", 1, 0.7),
		candidate(4, "big.md", 3, 0.6), candidate(5, "other.md", 4, 0.5), candidate(6, "big.md", 1, 0.4),
		candidate(7, "other.md", 4, 0.3), candidate(8, "other.md", 4, 0.2),
	}
	kept, dropped = Cap(several)
	if !sameIDs(kept, 1, 2, 3, 5, 7) || !sameIDs(dropped, 4, 6, 8) {
		t.Fatalf("one file: kept %v, dropped %v", chunkIDs(kept), chunkIDs(dropped))
	}

	// Passages that name no section are not one section: each counts alone,
	// so a third one is kept where a third of a section would not be, and
	// the file cap still stops the fourth.
	none := []Hit{
		candidate(1, "old.md", 0, 0.9), candidate(2, "old.md", 0, 0.8), candidate(3, "old.md", 0, 0.7),
		candidate(4, "old.md", 0, 0.6), candidate(5, "new.md", 0, 0.5), candidate(6, "new.md", -3, 0.4),
	}
	kept, dropped = Cap(none)
	if !sameIDs(kept, 1, 2, 3, 5, 6) || !sameIDs(dropped, 4) {
		t.Fatalf("no section: kept %v, dropped %v", chunkIDs(kept), chunkIDs(dropped))
	}

	// Nothing over a cap, and nothing at all.
	kept, dropped = Cap(several[:2])
	if !sameIDs(kept, 1, 2) || dropped != nil {
		t.Fatalf("under the caps: kept %v, dropped %v", chunkIDs(kept), chunkIDs(dropped))
	}
	if kept, dropped = Cap(nil); len(kept) != 0 || len(dropped) != 0 {
		t.Fatalf("no candidates: %v %v", kept, dropped)
	}
	// The input is not reordered or shortened.
	if !sameIDs(several, 1, 2, 3, 4, 5, 6, 7, 8) {
		t.Fatalf("Cap changed its input: %v", chunkIDs(several))
	}
}

// vectorSet is a set of quantized vectors by chunk id.
func vectorSet(dims int, vectors map[int64][]float32) *vec.Set {
	set := &vec.Set{Dims: dims}
	for id := int64(0); id < 100; id++ {
		if v, ok := vectors[id]; ok {
			q, scale := vec.Quantize(v)
			set.Add(id, q, scale)
		}
	}
	return set
}

// rerank-diversity-expansion 2.2: the diversity order.
func TestMMR(t *testing.T) {
	hits := func(scores ...float64) []Hit {
		out := make([]Hit, len(scores))
		for i, s := range scores {
			out[i] = candidate(int64(i+1), fmt.Sprintf("f%d.md", i), int64(i+1), s)
		}
		return out
	}

	// Near-duplicates: 1 and 2 say the same thing, 3 is different and a
	// little less relevant. The duplicate gives way to the different one,
	// and the more relevant of the pair is the one that stays first.
	near := vectorSet(3, map[int64][]float32{1: {1, 0, 0}, 2: {0.99, 0.05, 0}, 3: {0, 1, 0}, 4: {0, 0, 1}})
	if got := MMR(hits(1.0, 0.9, 0.8, 0.1), near, 4); !sameIDs(got, 1, 3, 2, 4) {
		t.Fatalf("near-duplicates: %v", chunkIDs(got))
	}
	// A candidate far less relevant does not jump ahead for being different.
	if got := MMR(hits(1.0, 0.9, 0.2), near, 3); !sameIDs(got, 1, 2, 3) {
		t.Fatalf("relevance still leads: %v", chunkIDs(got))
	}

	// A negative cosine is clamped to 0: the passage opposite to the first
	// is not rewarded over one that is merely unrelated and more relevant.
	opposite := vectorSet(2, map[int64][]float32{1: {1, 0}, 2: {0, 1}, 3: {-1, 0}})
	if got := MMR(hits(1.0, 0.6, 0.59), opposite, 3); !sameIDs(got, 1, 2, 3) {
		t.Fatalf("a negative cosine was rewarded: %v", chunkIDs(got))
	}

	// All scores equal: there is no relevance to trade, the fused order stays
	// even between duplicates.
	if got := MMR(hits(0.5, 0.5, 0.5, 0.5), near, 4); !sameIDs(got, 1, 2, 3, 4) {
		t.Fatalf("all-equal scores: %v", chunkIDs(got))
	}

	// A tie: 2 and 3 have one score and are equally far from 1, so the
	// earlier fused rank goes first; and with chunk ids in the other order
	// the rank still decides, not the id.
	tie := vectorSet(3, map[int64][]float32{1: {1, 0, 0}, 2: {0, 1, 0}, 3: {0, 0, 1}})
	if got := MMR(hits(1.0, 0.5, 0.5), tie, 3); !sameIDs(got, 1, 2, 3) {
		t.Fatalf("a tie: %v", chunkIDs(got))
	}
	swapped := []Hit{candidate(1, "a.md", 1, 1.0), candidate(3, "b.md", 2, 0.5), candidate(2, "c.md", 3, 0.5)}
	if got := MMR(swapped, tie, 3); !sameIDs(got, 1, 3, 2) {
		t.Fatalf("a tie is broken by rank before id: %v", chunkIDs(got))
	}

	// No vectors at all, a nil set, and a set without the candidates: the
	// fused order.
	for name, set := range map[string]*vec.Set{"empty": {Dims: 3}, "nil": nil, "others": vectorSet(3, map[int64][]float32{50: {1, 0, 0}})} {
		if got := MMR(hits(1.0, 0.9, 0.8, 0.1), set, 4); !sameIDs(got, 1, 2, 3, 4) {
			t.Fatalf("%s set: %v", name, chunkIDs(got))
		}
	}
	// One candidate without a vector: it contributes no similarity and is not
	// penalized, so its rank places it; the duplicate still gives way.
	partly := vectorSet(3, map[int64][]float32{1: {1, 0, 0}, 2: {1, 0, 0}, 4: {1, 0, 0}})
	if got := MMR(hits(1.0, 0.9, 0.8, 0.7), partly, 4); !sameIDs(got, 1, 3, 2, 4) {
		t.Fatalf("a candidate without a vector: %v", chunkIDs(got))
	}
	// A zero vector has no direction and is not compared.
	zero := vectorSet(3, map[int64][]float32{1: {0, 0, 0}, 2: {0, 0, 0}, 3: {0, 1, 0}})
	if got := MMR(hits(1.0, 0.9, 0.8), zero, 3); !sameIDs(got, 1, 2, 3) {
		t.Fatalf("zero vectors: %v", chunkIDs(got))
	}

	// The result fits k, is a prefix of the full order, and the input is
	// left as it was.
	in := hits(1.0, 0.9, 0.8, 0.1)
	full := MMR(in, near, 10)
	for k := 0; k <= 5; k++ {
		got := MMR(in, near, k)
		if len(got) != min(k, 4) || !reflect.DeepEqual(chunkIDs(got), chunkIDs(full[:len(got)])) {
			t.Fatalf("k=%d: %v", k, chunkIDs(got))
		}
	}
	if !sameIDs(in, 1, 2, 3, 4) || len(MMR(nil, near, 3)) != 0 || len(MMR(in, near, -1)) != 0 {
		t.Fatal("MMR changed its input or invented a result")
	}
	// Scores that are not numbers do not order anything.
	nan := hits(1.0, 0.9, 0.8)
	nan[1].Score = nanScore()
	if got := MMR(nan, near, 3); len(got) != 3 {
		t.Fatalf("a score that is not a number: %v", chunkIDs(got))
	}
}

func nanScore() float64 {
	zero := 0.0
	return zero / zero
}

// longSection is a note with one heading whose text is cut into many
// passages that all hold word.
func longSection(title, word string, sentences int) string {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", title)
	for i := range sentences {
		fmt.Fprintf(&b, "Sentence %d of this long section says %s once more, with some other words around it. ", i, word)
	}
	b.WriteString("\n")
	return b.String()
}

// rerank-diversity-expansion 2.1: one long section cannot fill the result.
// Its passages lead the keyword ranking; two are kept, the next sections fill
// the rest, and the ones over the cap are in the dropped set in rank order.
func TestOneLongSectionCannotFillTheResult(t *testing.T) {
	files := map[string]string{"long.md": longSection("Zebras", "zebra", 150)}
	for i := range 5 {
		files[fmt.Sprintf("note%d.md", i)] = fmt.Sprintf("# Note %d\n\nA short note that names the zebra once, among plenty of other animals of the plain, number %d.\n", i, i)
	}
	c := newCorpus(t, files)
	c.index(t)
	e := &Engine{Store: c.store, Options: DefaultOptions()}
	r, err := e.Search(context.Background(), "zebra")
	if err != nil {
		t.Fatal(err)
	}
	perPath := map[string]int{}
	for _, h := range r.Hits {
		perPath[h.Path]++
		if !h.HasSection() {
			t.Fatalf("a hit without a section: %+v", h)
		}
	}
	if len(r.Hits) != 6 || perPath["long.md"] != MaxPerSection || len(perPath) != 5 {
		t.Fatalf("hits %v", hitPaths(r))
	}
	// Before this change the six best were all from the long section.
	fused, err := c.store.SearchKeyword(context.Background(), `"zebra"`, 6)
	if err != nil {
		t.Fatal(err)
	}
	for _, h := range fused {
		if h.Path != "long.md" {
			t.Fatalf("fixture: the long section does not lead the ranking: %s", h.Path)
		}
	}
	// The dropped set: every other passage of the long section the search
	// saw, best first, and none of them a source.
	if len(r.Dropped) < 4 {
		t.Fatalf("%d dropped", len(r.Dropped))
	}
	returned := map[int64]bool{}
	for _, h := range r.Hits {
		returned[h.ChunkID] = true
	}
	for i, h := range r.Dropped {
		if h.Path != "long.md" || returned[h.ChunkID] {
			t.Fatalf("dropped[%d] = %s, chunk %d", i, h.Path, h.ChunkID)
		}
		if i > 0 && h.Score > r.Dropped[i-1].Score {
			t.Fatalf("the dropped set is not in rank order at %d", i)
		}
	}
	if r.Dropped[0].ChunkID != fused[2].ChunkID {
		t.Fatalf("the first dropped passage is %d, the third of the ranking is %d", r.Dropped[0].ChunkID, fused[2].ChunkID)
	}
}

// rerank-diversity-expansion 2.1: one file cannot fill the result. Several
// sections of one file lead; three passages of it are kept and the other
// files fill the rest. The wider candidate pool is what finds them: with 20
// candidates the other files are not among them.
func TestOneFileCannotFillTheResult(t *testing.T) {
	var big strings.Builder
	for i := range 12 {
		big.WriteString(longSection(fmt.Sprintf("Part %d", i), "okapi", 40))
	}
	files := map[string]string{"big.md": big.String()}
	// The other notes name the animal once in a long text, so every passage
	// of the big file outranks them. Each text is its own: notes that were
	// one text with a number changed would be near-identical copies, and
	// the search would keep only one of them.
	for i := range 4 {
		filler := strings.Join(doctest.Prose(uint64(500+i), 1, 140), " ")
		files[fmt.Sprintf("other%d.md", i)] = fmt.Sprintf("# Other %d\n\n%s The okapi is named here once, in note number %d.\n", i, filler, i)
	}
	c := newCorpus(t, files)
	c.index(t)
	e := &Engine{Store: c.store, Options: DefaultOptions()}
	r, err := e.Search(context.Background(), "okapi")
	if err != nil {
		t.Fatal(err)
	}
	perPath, perSection := map[string]int{}, map[int64]int{}
	for _, h := range r.Hits {
		perPath[h.Path]++
		perSection[h.SectionID]++
	}
	if len(r.Hits) != 6 || perPath["big.md"] != MaxPerFile || len(perPath) != 4 {
		t.Fatalf("hits %v", hitPaths(r))
	}
	for id, n := range perSection {
		if n > MaxPerSection {
			t.Fatalf("section %d has %d hits", id, n)
		}
	}
	if len(r.Dropped) == 0 {
		t.Fatal("nothing was dropped")
	}
	for _, h := range r.Dropped {
		if h.Path != "big.md" {
			t.Fatalf("dropped %s", h.Path)
		}
	}

	// The pool: 20 candidates are all from the big file, so the caps would
	// have nothing else to draw from.
	if DefaultOptions().Candidates != 60 {
		t.Fatalf("candidates %d", DefaultOptions().Candidates)
	}
	narrow := &Engine{Store: c.store, Options: Options{TopK: 6, Candidates: 20, MinCosine: 0.5, RRFK: 60}}
	nr, err := narrow.Search(context.Background(), "okapi")
	if err != nil {
		t.Fatal(err)
	}
	if len(nr.Hits) != MaxPerFile {
		t.Fatalf("with 20 candidates: %v", hitPaths(nr))
	}
}

// A passage that names no section, as one a damaged index holds, is capped by
// its file alone.
func TestPassagesWithoutASectionAreCappedByFile(t *testing.T) {
	c := newCorpus(t, map[string]string{
		"long.md":  longSection("Tapirs", "tapir", 150),
		"other.md": "# Other\n\nA short note that names the tapir once, among plenty of other animals of the forest.\n",
	})
	c.index(t)
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(c.store.Path())+"?_pragma=foreign_keys(1)")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE chunks SET section_id = NULL`); err != nil {
		t.Fatal(err)
	}
	e := &Engine{Store: c.store, Options: DefaultOptions()}
	r, err := e.Search(context.Background(), "tapir")
	if err != nil {
		t.Fatal(err)
	}
	perPath := map[string]int{}
	for _, h := range r.Hits {
		perPath[h.Path]++
		if h.HasSection() {
			t.Fatalf("fixture: %+v", h)
		}
	}
	if perPath["long.md"] != MaxPerFile || perPath["other.md"] != 1 || len(r.Hits) != 4 || len(r.Dropped) == 0 {
		t.Fatalf("hits %v, %d dropped", hitPaths(r), len(r.Dropped))
	}
}

// duplicates is a corpus where two notes say the same thing about pricing
// and a third says something else about it.
var duplicates = map[string]string{
	"pricing-a.md": "# Pricing\n\nPricing pricing pricing: what a search of the plans costs every account.\n",
	"pricing-b.md": "# Pricing\n\nPricing pricing pricing: what a search of the plans costs every account!\n",
	"search.md":    "# Search\n\nSearch search search: retrieval by keyword and by meaning over the notes.\n",
	// These match the keyword "search" through its stem and share no concept
	// with the question, so they are candidates far below the three above.
	"garden.md":  "# Garden\n\nSearching for tomatoes that need six hours of sun and regular watering through the summer months.\n",
	"kitchen.md": "# Kitchen\n\nSearching for a sourdough that takes a long cold ferment overnight and a hot oven in the morning.\n",
	"travel.md":  "# Travel\n\nSearching for the night train that leaves at nine, with a sleeper berth, on a weekday in the autumn.\n",
}

const duplicateQuestion = "pricing search"

// rerank-diversity-expansion 2.2: near-duplicates give way. The two copies
// lead the fused ranking; the diversity order keeps the more relevant one
// first and puts the different note before its copy.
func TestNearDuplicatesGiveWay(t *testing.T) {
	c := newCorpus(t, duplicates)
	emb := &llmtest.Embedder{}
	c.ix.Embedder = emb
	c.index(t)
	ctx := context.Background()
	e := &Engine{Store: c.store, Embedder: emb, Options: DefaultOptions()}
	r, err := e.Search(ctx, duplicateQuestion)
	if err != nil || r.Mode != ModeHybrid {
		t.Fatalf("%v %v", r.Mode, err)
	}
	got := hitPaths(r)
	if len(got) != 6 || got[0] != "pricing-a.md" || got[1] != "search.md" || got[2] != "pricing-b.md" {
		t.Fatalf("diversity order %v", got)
	}
	// Without the vectors the order is the fused one: the copies together,
	// and the different note after them.
	fused := fusedPaths(t, c, e, duplicateQuestion)
	if len(fused) != 6 || fused[0] != "pricing-a.md" || fused[1] != "pricing-b.md" || fused[2] != "search.md" {
		t.Fatalf("fixture: fused order %v", fused)
	}
	// The same passages either way: the order is all that changed.
	if !reflect.DeepEqual(sortedCopy(fused), sortedCopy(got)) {
		t.Fatalf("the diversity order changed the passages: %v %v", fused, got)
	}
	if len(r.Dropped) != 0 {
		t.Fatalf("dropped %v", r.Dropped)
	}
}

// fusedPaths is the order a search gives when no vector can be read for the
// diversity order: the vectors are hidden from VectorsByID and nothing else.
func fusedPaths(t *testing.T, c *corpus, e *Engine, question string) []string {
	t.Helper()
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(c.store.Path()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`ALTER TABLE vectors RENAME COLUMN scale TO hidden`); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := db.Exec(`ALTER TABLE vectors RENAME COLUMN hidden TO scale`); err != nil {
			t.Fatal(err)
		}
	}()
	r, err := e.Search(context.Background(), question)
	if err != nil {
		t.Fatalf("the failed vector read failed the search: %v", err)
	}
	if r.Notice != "" {
		t.Fatalf("notice %q", r.Notice)
	}
	return hitPaths(r)
}

// rerank-diversity-expansion 2.2: a vector read that fails, or a vector that
// cannot be compared, keeps the fused order and does not fail the search or
// turn meaning-based search off. An ended context is still an error.
func TestDamagedVectorsKeepTheFusedOrder(t *testing.T) {
	c := newCorpus(t, duplicates)
	emb := &llmtest.Embedder{}
	c.ix.Embedder = emb
	c.index(t)
	ctx := context.Background()
	e := &Engine{Store: c.store, Embedder: emb, Options: DefaultOptions()}
	diverse, err := e.Search(ctx, duplicateQuestion)
	if err != nil {
		t.Fatal(err)
	}
	// The read fails: the fused order.
	fused := fusedPaths(t, c, e, duplicateQuestion)
	if reflect.DeepEqual(fused, hitPaths(diverse)) || len(fused) != len(diverse.Hits) {
		t.Fatalf("fixture: the fused order %v is the diversity order", fused)
	}

	// One candidate's vector is of another size. The exact scan skips it, so
	// the search still runs in hybrid mode; the diversity order cannot
	// compare it and keeps the fused order.
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(c.store.Path()))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`UPDATE vectors SET dims = 3, blob = zeroblob(3) WHERE chunk_id = (SELECT id FROM chunks WHERE path = 'garden.md')`); err != nil {
		t.Fatal(err)
	}
	e.Invalidate()
	r, err := e.Search(ctx, duplicateQuestion)
	if err != nil {
		t.Fatalf("an unreadable vector failed the search: %v", err)
	}
	if r.Mode != ModeHybrid || r.Notice != "" || !reflect.DeepEqual(hitPaths(r), fused) {
		t.Fatalf("mode %v, notice %q, hits %v, want the fused order %v", r.Mode, r.Notice, hitPaths(r), fused)
	}
	// A question whose candidates are all sound is still ordered: garden.md
	// does not hold the word, so it is not a candidate.
	r, err = e.Search(ctx, "pricing")
	if err != nil || contains(hitPaths(r), "garden.md") || len(r.Hits) != 2 {
		t.Fatalf("sound candidates: %v %v", hitPaths(r), err)
	}
	// Repaired, the order is the diversity order again.
	if _, err := db.Exec(`DELETE FROM vectors WHERE chunk_id = (SELECT id FROM chunks WHERE path = 'garden.md')`); err != nil {
		t.Fatal(err)
	}
	e.Invalidate()
	r, err = e.Search(ctx, duplicateQuestion)
	if err != nil || !reflect.DeepEqual(hitPaths(r), hitPaths(diverse)) {
		t.Fatalf("a candidate without a vector: %v %v, want %v", hitPaths(r), err, hitPaths(diverse))
	}

	// A question that is stopped is stopped.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := e.Search(cancelled, "pricing"); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled question: %v", err)
	}
}

// rerank-diversity-expansion 2.2: no vectors are stored. The fused rank
// places every candidate, nothing is penalized, and the caps still apply.
func TestNoVectorsKeepTheFusedOrder(t *testing.T) {
	files := map[string]string{"long.md": longSection("Zebras", "zebra", 150)}
	for k, v := range duplicates {
		files[k] = v
	}
	c := newCorpus(t, files)
	c.index(t)
	e := &Engine{Store: c.store, Options: DefaultOptions()}
	r, err := e.Search(context.Background(), duplicateQuestion)
	if err != nil || r.Mode != ModeKeyword {
		t.Fatalf("%v %v", r.Mode, err)
	}
	if len(r.Hits) != 6 {
		t.Fatalf("hits %v", hitPaths(r))
	}
	for i := 1; i < len(r.Hits); i++ {
		if r.Hits[i].Score >= r.Hits[i-1].Score {
			t.Fatalf("not the keyword order: %v", hitPaths(r))
		}
	}
	// The two copies stay together: nothing says they are alike.
	if got := hitPaths(r); got[0] != "pricing-a.md" || got[1] != "pricing-b.md" {
		t.Fatalf("keyword order %v", got)
	}
	r, err = e.Search(context.Background(), "zebra")
	if err != nil || len(r.Hits) != MaxPerSection || len(r.Dropped) == 0 {
		t.Fatalf("the caps without vectors: %v, %d dropped, %v", hitPaths(r), len(r.Dropped), err)
	}
}

// The result fits TopK whatever the pool holds.
func TestResultFitsTopK(t *testing.T) {
	files := map[string]string{}
	for i := range 30 {
		files[fmt.Sprintf("n%02d.md", i)] = fmt.Sprintf("# Note %d\n\nA short note that names the quokka once, among plenty of other animals of the island, number %d.\n", i, i)
	}
	c := newCorpus(t, files)
	emb := &llmtest.Embedder{}
	c.ix.Embedder = emb
	c.index(t)
	for _, k := range []int{1, 3, 6} {
		e := &Engine{Store: c.store, Embedder: emb, Options: Options{TopK: k, Candidates: 60, MinCosine: 0.5, RRFK: 60}}
		r, err := e.Search(context.Background(), "quokka")
		if err != nil || len(r.Hits) != k || len(r.Dropped) != 0 {
			t.Fatalf("TopK %d: %d hits, %d dropped, %v", k, len(r.Hits), len(r.Dropped), err)
		}
	}
}

// rerank-diversity-expansion 4.1: the engine offers the section of a hit when
// it reads back whole within the cap, and nothing otherwise.
func TestEngineSection(t *testing.T) {
	short := "# Deploy\n\nSteps for a production deploy of the billing service.\n\n## Rollback\n\nRollback is a redeploy of the previous image tag.\nDatabase migrations are forward only.\n"
	c := newCorpus(t, map[string]string{
		"deploy.md": short,
		"long.md":   longSection("Zebras", "zebra", 150),
	})
	c.index(t)
	e := &Engine{Store: c.store, Options: DefaultOptions()}
	ctx := context.Background()
	hit := func(question string) Hit {
		t.Helper()
		r, err := e.Search(ctx, question)
		if err != nil || len(r.Hits) == 0 {
			t.Fatalf("%q: %v %v", question, r.Hits, err)
		}
		return r.Hits[0]
	}

	h := hit("redeploy")
	text, locator, heading, complete, err := e.Section(ctx, h)
	if err != nil || !complete {
		t.Fatalf("%v %v", complete, err)
	}
	want := short[strings.Index(short, "## Rollback"):]
	if text != want || locator != "lines 5-8" || heading != "Deploy / Rollback" {
		t.Fatalf("section %q at %q under %q", text, locator, heading)
	}

	// Over the cap: nothing, and the caller keeps the passage.
	h = hit("zebra")
	if text, locator, heading, complete, err := e.Section(ctx, h); err != nil || complete || text != "" || locator != "" || heading != "" {
		t.Fatalf("over the cap: %q %q %q %v %v", text, locator, heading, complete, err)
	}
	// No section.
	h.SectionID = 0
	if text, _, _, complete, err := e.Section(ctx, h); err != nil || complete || text != "" {
		t.Fatalf("no section: %q %v %v", text, complete, err)
	}
	// A failed read is an error, not a section.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, _, _, complete, err := e.Section(cancelled, hit("redeploy")); err == nil || complete {
		t.Fatalf("a cancelled read: %v %v", complete, err)
	}
	if SectionRunes != 2000 {
		t.Fatalf("the cap is %d", SectionRunes)
	}
}

func sortedCopy(list []string) []string {
	out := slices.Clone(list)
	slices.Sort(out)
	return out
}
