package search

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/extract/doctest"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// sketchWith is a sketch whose minimums are i, except at the positions in
// differ, which hold a value unique to tag.
func sketchWith(tag uint64, differ ...int) index.Sketch {
	sk := index.Sketch{Tokens: index.MinSketchTokens}
	for i := range sk.Mins {
		sk.Mins[i] = uint64(i)
	}
	for _, d := range differ {
		sk.Mins[d] = tag<<32 | uint64(d) + 1<<20
	}
	return sk
}

func span(from, n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = from + i
	}
	return out
}

func hit(id int64, path string, score float64) Hit {
	return Hit{Hit: index.Hit{ChunkID: id, Path: path}, Score: score}
}

func paths(hits []Hit) []string {
	out := make([]string, len(hits))
	for i, h := range hits {
		out[i] = h.Path
	}
	return out
}

// 2.1: the copies of the best-ranked file are set aside, in fused order; a
// file without a sketch is kept and groups nothing.
func TestDuplicateGroupingKeepsTheBestRankedFile(t *testing.T) {
	doc := sketchWith(1)
	hits := []Hit{
		hit(1, "b.docx", 0.9),
		hit(2, "a.md", 0.8),
		hit(3, "b.docx", 0.7),
		hit(4, "other.md", 0.6),
		hit(5, "c.epub", 0.5),
		hit(6, "nosketch.md", 0.4),
		hit(7, "a.md", 0.3),
	}
	sketches := map[string]index.Sketch{
		"a.md": doc, "b.docx": doc, "c.epub": sketchWith(3, span(0, 10)...), "other.md": sketchWith(4, span(0, 128)...),
	}
	kept, suppressed := SuppressDuplicates(hits, sketches)
	if got := ids(kept); !reflect.DeepEqual(got, []int64{1, 3, 4, 6}) {
		t.Fatalf("kept %v", got)
	}
	if got := ids(suppressed); !reflect.DeepEqual(got, []int64{2, 5, 7}) {
		t.Fatalf("suppressed %v", got)
	}
	// The input is not changed.
	if hits[1].Path != "a.md" || len(hits) != 7 {
		t.Fatal("hits changed")
	}
	// Without sketches, or with one, nothing is grouped.
	for _, sk := range []map[string]index.Sketch{nil, {"a.md": doc}} {
		if kept, suppressed := SuppressDuplicates(hits, sk); len(kept) != len(hits) || suppressed != nil {
			t.Fatal("grouped without two sketches")
		}
	}
	// A file without a sketch never represents a group, even when it ranks
	// first and the files after it are copies of each other.
	kept, suppressed = SuppressDuplicates([]Hit{hit(1, "x.md", 1), hit(2, "y.md", 0.5), hit(3, "z.md", 0.4)},
		map[string]index.Sketch{"y.md": doc, "z.md": doc})
	if !reflect.DeepEqual(paths(kept), []string{"x.md", "y.md"}) || !reflect.DeepEqual(paths(suppressed), []string{"z.md"}) {
		t.Fatalf("kept %v suppressed %v", paths(kept), paths(suppressed))
	}
}

// 2.1: a file joins a group only through the representative. A is close to
// B, and B to C, and A is not close to C.
func TestDuplicateChainDoesNotGroupUnrelatedFiles(t *testing.T) {
	a := sketchWith(1)
	// b differs from a in the first 20 minimums; c has b's first 20 and
	// differs in the next 20, so it matches b on 108 and a on 88.
	b := sketchWith(2, span(0, 20)...)
	c := sketchWith(3, span(20, 20)...)
	for i := range 20 {
		c.Mins[i] = b.Mins[i]
	}
	if !a.NearIdentical(&b) || !b.NearIdentical(&c) || a.NearIdentical(&c) {
		t.Fatalf("fixture: ab %d bc %d ac %d", a.Matches(&b), b.Matches(&c), a.Matches(&c))
	}
	sketches := map[string]index.Sketch{"a.md": a, "b.md": b, "c.md": c}

	// A leads: B joins A, and C, close only to B, stays.
	kept, suppressed := SuppressDuplicates([]Hit{hit(1, "a.md", 3), hit(2, "b.md", 2), hit(3, "c.md", 1)}, sketches)
	if !reflect.DeepEqual(paths(kept), []string{"a.md", "c.md"}) || !reflect.DeepEqual(paths(suppressed), []string{"b.md"}) {
		t.Fatalf("A first: kept %v suppressed %v", paths(kept), paths(suppressed))
	}
	// B leads: both are close to it, and both join.
	kept, suppressed = SuppressDuplicates([]Hit{hit(1, "b.md", 3), hit(2, "a.md", 2), hit(3, "c.md", 1)}, sketches)
	if !reflect.DeepEqual(paths(kept), []string{"b.md"}) || !reflect.DeepEqual(paths(suppressed), []string{"a.md", "c.md"}) {
		t.Fatalf("B first: kept %v suppressed %v", paths(kept), paths(suppressed))
	}
}

// 2.1: between files of equal rank, one outside the managed folders
// represents the group, then the first path.
func TestDuplicateEqualRankTieBreak(t *testing.T) {
	doc := sketchWith(1)
	cases := []struct {
		order []string
		want  string
	}{
		{[]string{"Google Docs/plan.md", "plan.docx"}, "plan.docx"},
		{[]string{"Web/page.md", "Drive PDFs/plan.pdf", "Database/t/1.md", "z/plan.md"}, "z/plan.md"},
		{[]string{"b.md", "a.md"}, "a.md"},
		{[]string{"Web/b.md", "Google Docs/a.md"}, "Google Docs/a.md"},
		// A folder that only starts like a managed one is not managed.
		{[]string{"Webinar/a.md", "Web/a.md"}, "Webinar/a.md"},
		{[]string{"web/z.md", "Web/a.md"}, "web/z.md"},
	}
	for _, c := range cases {
		var hits []Hit
		sketches := map[string]index.Sketch{}
		for i, p := range c.order {
			hits = append(hits, hit(int64(i+1), p, 0.5))
			sketches[p] = doc
		}
		kept, suppressed := SuppressDuplicates(hits, sketches)
		if len(kept) != 1 || kept[0].Path != c.want || len(suppressed) != len(c.order)-1 {
			t.Errorf("%v: kept %v", c.order, paths(kept))
		}
	}
	// Rank comes before the folder: a better-ranked managed copy wins.
	kept, _ := SuppressDuplicates([]Hit{hit(1, "Google Docs/plan.md", 0.9), hit(2, "plan.docx", 0.5)},
		map[string]index.Sketch{"Google Docs/plan.md": doc, "plan.docx": doc})
	if kept[0].Path != "Google Docs/plan.md" {
		t.Fatalf("kept %v", paths(kept))
	}
}

// mergeByRank keeps the fused order across both lists.
func TestDuplicateDroppedMergeOrder(t *testing.T) {
	ranked := []Hit{hit(1, "a", 6), hit(2, "b", 5), hit(3, "a", 4), hit(4, "c", 3), hit(5, "b", 2), hit(6, "a", 1)}
	got := mergeByRank(ranked, []Hit{ranked[2], ranked[5]}, []Hit{ranked[1], ranked[4]})
	if !reflect.DeepEqual(ids(got), []int64{2, 3, 5, 6}) {
		t.Fatalf("merged %v", ids(got))
	}
	if got := mergeByRank(ranked, nil, []Hit{ranked[1]}); !reflect.DeepEqual(ids(got), []int64{2}) {
		t.Fatal(ids(got))
	}
	if got := mergeByRank(ranked, []Hit{ranked[3]}, nil); !reflect.DeepEqual(ids(got), []int64{4}) {
		t.Fatal(ids(got))
	}
	// The result never shares memory with an input.
	in := []Hit{ranked[1]}
	for _, got := range [][]Hit{mergeByRank(ranked, nil, in), mergeByRank(ranked, in, nil)} {
		got[0].ChunkID = -1
		if in[0].ChunkID != 2 {
			t.Fatal("the merge shares memory with its input")
		}
	}
}

type failingSketches struct{ err error }

func (f failingSketches) FileSketches(context.Context, []string) (map[string]index.Sketch, error) {
	return nil, f.err
}

// A failed sketch read keeps every candidate; an ended ctx is an error.
func TestDuplicateSketchReadFailure(t *testing.T) {
	hits := []Hit{hit(1, "a", 2), hit(2, "b", 1)}
	kept, suppressed, err := suppressDuplicates(context.Background(), failingSketches{errors.New("disk")}, hits)
	if err != nil || len(kept) != 2 || suppressed != nil {
		t.Fatalf("%v %v %v", kept, suppressed, err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := suppressDuplicates(ctx, failingSketches{ctx.Err()}, hits); !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
}

// docParagraphs is one made-up document whose every paragraph names the
// quorum, so a search for it matches every passage of every copy.
func docParagraphs(seed uint64) []string {
	paras := doctest.Prose(seed, 12, 70)
	for i := range paras {
		paras[i] += " The quorum met again."
	}
	return paras
}

func markdownOf(paras []string) string {
	var b strings.Builder
	for i, p := range paras {
		if i%4 == 0 {
			fmt.Fprintf(&b, "## Part %d\n\n", i/4+1)
		}
		b.WriteString(p + "\n\n")
	}
	return b.String()
}

func epubOf(paras []string) []byte {
	var chapters []doctest.Chapter
	for i := 0; i < len(paras); i += 4 {
		var body strings.Builder
		for _, p := range paras[i:min(i+4, len(paras))] {
			body.WriteString("<p>" + p + "</p>")
		}
		chapters = append(chapters, doctest.Chapter{Name: fmt.Sprintf("c%d.xhtml", i), Body: body.String()})
	}
	return doctest.EPUB(chapters...)
}

// duplicateCorpus holds one document as Markdown, DOCX, and EPUB, another
// document, two identical short notes, and two documents that share a
// heading and a paragraph of boilerplate.
func duplicateCorpus(t *testing.T) *corpus {
	t.Helper()
	paras := docParagraphs(101)
	// About thirty tokens: indexed, and too short to sketch.
	shortNote := "# Quorum\n\nThe quorum of the standing committee is five members, and a vote needs a simple majority of the members present at the meeting.\n"
	boiler := "## Confidential\n\nThis document is confidential and the quorum rules apply to every reader of it.\n\n"
	c := newCorpus(t, map[string]string{
		"doc.md":      markdownOf(paras),
		"doc.docx":    string(doctest.Paragraphs(paras...)),
		"doc.epub":    string(epubOf(paras)),
		"other.md":    markdownOf(docParagraphs(102)),
		"short-1.md":  shortNote,
		"short-2.md":  shortNote,
		"boiler-a.md": boiler + markdownOf(doctest.Prose(103, 6, 70)),
		"boiler-b.md": boiler + markdownOf(doctest.Prose(104, 6, 70)),
	})
	c.index(t)
	return c
}

var copies = map[string]bool{"doc.md": true, "doc.docx": true, "doc.epub": true}

func filesOf(hits []Hit) map[string]int {
	out := map[string]int{}
	for _, h := range hits {
		out[h.Path]++
	}
	return out
}

// checkOneCopy checks a search result over duplicateCorpus: one copy is a
// source and in the candidates, the other two only in the dropped set, in
// fused rank order, and the files that are not copies are all still there.
func checkOneCopy(t *testing.T, r Result) string {
	t.Helper()
	rep := ""
	for _, h := range r.Candidates {
		if copies[h.Path] {
			if rep != "" && h.Path != rep {
				t.Fatalf("candidates hold two copies: %s and %s", rep, h.Path)
			}
			rep = h.Path
		}
	}
	if rep == "" {
		t.Fatal("no copy among the candidates")
	}
	hits := filesOf(r.Hits)
	for p := range copies {
		if p != rep && hits[p] > 0 {
			t.Fatalf("copy %s is a source: %v", p, hits)
		}
	}
	if hits[rep] == 0 {
		t.Fatalf("the representative %s is not a source: %v", rep, hits)
	}
	dupFiles := filesOf(r.Duplicates)
	if len(dupFiles) != 2 || dupFiles[rep] != 0 {
		t.Fatalf("duplicates %v, representative %s", dupFiles, rep)
	}
	for p := range copies {
		if p != rep && dupFiles[p] == 0 {
			t.Fatalf("copy %s was not set aside", p)
		}
	}
	// Every duplicate is dropped, and the dropped set is in rank order.
	in := map[int64]bool{}
	for _, h := range r.Dropped {
		in[h.ChunkID] = true
	}
	for _, h := range r.Duplicates {
		if !in[h.ChunkID] {
			t.Fatal("a duplicate is not in the dropped set")
		}
	}
	for i := 1; i < len(r.Dropped); i++ {
		if r.Dropped[i].Score > r.Dropped[i-1].Score {
			t.Fatalf("dropped not in rank order at %d", i)
		}
	}
	for i := 1; i < len(r.Duplicates); i++ {
		if r.Duplicates[i].Score > r.Duplicates[i-1].Score {
			t.Fatalf("duplicates not in rank order at %d", i)
		}
	}
	return rep
}

// 2.2: the same document in three formats is one source file; the copies
// are dropped in rank order; boilerplate and short twins are not grouped;
// with no vectors at all.
func TestDuplicateFilesKeywordOnly(t *testing.T) {
	c := duplicateCorpus(t)
	if st, err := c.store.Embedding(); err != nil || st.Vectors != 0 {
		t.Fatalf("fixture has vectors: %+v %v", st, err)
	}
	e := &Engine{Store: c.store, Options: DefaultOptions()}
	e.Options.TopK = 20
	r, err := e.Search(context.Background(), "quorum")
	if err != nil {
		t.Fatal(err)
	}
	checkOneCopy(t, r)
	cands := filesOf(r.Candidates)
	all := filesOf(append(append([]Hit(nil), r.Candidates...), r.Dropped...))
	for _, p := range []string{"short-1.md", "short-2.md", "boiler-a.md", "boiler-b.md", "other.md"} {
		if all[p] == 0 {
			t.Errorf("%s was not found at all", p)
		}
		for _, h := range r.Duplicates {
			if h.Path == p {
				t.Errorf("%s was grouped", p)
			}
		}
	}
	if cands["short-1.md"] == 0 || cands["short-2.md"] == 0 {
		t.Errorf("identical short files are not both candidates: %v", cands)
	}
	if cands["boiler-a.md"] == 0 || cands["boiler-b.md"] == 0 {
		t.Errorf("files sharing boilerplate are not both candidates: %v", cands)
	}
	// The candidates are bounded and hold no duplicate.
	if len(r.Candidates) > MaxCandidates {
		t.Fatalf("%d candidates", len(r.Candidates))
	}
}

// 2.2: the same with meaning-based search on.
func TestDuplicateFilesHybrid(t *testing.T) {
	c := duplicateCorpus(t)
	emb := &llmtest.Embedder{}
	c.ix.Embedder = emb
	c.index(t)
	e := &Engine{Store: c.store, Embedder: emb, Options: DefaultOptions()}
	r, err := e.Search(context.Background(), "quorum")
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeHybrid {
		t.Fatalf("mode %s, notice %q", r.Mode, r.Notice)
	}
	checkOneCopy(t, r)
}

// 2.2: a filter that names one copy returns that copy's passages.
func TestDuplicateFilterSelectsACopy(t *testing.T) {
	c := duplicateCorpus(t)
	e := &Engine{Store: c.store, Options: DefaultOptions()}
	for p := range copies {
		r, err := e.Search(context.Background(), `file:"`+p+`" quorum`)
		if err != nil {
			t.Fatal(err)
		}
		if got := filesOf(r.Hits); len(got) != 1 || got[p] == 0 || len(r.Duplicates) != 0 {
			t.Fatalf("filter %s: hits %v, %d duplicates", p, got, len(r.Duplicates))
		}
	}
}

// 2.2: many copies of one document still leave room for other files: the
// candidates are bounded and none is a copy.
func TestDuplicateCandidatesBounded(t *testing.T) {
	paras := docParagraphs(201)
	files := map[string]string{}
	for i := range 25 {
		files[fmt.Sprintf("copy-%02d.md", i)] = markdownOf(paras)
	}
	for i := range 5 {
		files[fmt.Sprintf("distinct-%d.md", i)] = markdownOf(docParagraphs(300 + uint64(i)))
	}
	c := newCorpus(t, files)
	c.index(t)
	e := &Engine{Store: c.store, Options: DefaultOptions()}
	r, err := e.Search(context.Background(), "quorum")
	if err != nil {
		t.Fatal(err)
	}
	cands := filesOf(r.Candidates)
	copiesIn := 0
	for p := range cands {
		if strings.HasPrefix(p, "copy-") {
			copiesIn++
		}
	}
	if copiesIn != 1 || len(r.Candidates) > MaxCandidates {
		t.Fatalf("candidates from %d copies: %v", copiesIn, cands)
	}
	if len(filesOf(r.Hits)) < 3 {
		t.Fatalf("the sources are from %d files: %v", len(filesOf(r.Hits)), filesOf(r.Hits))
	}
	// Which copy leads is decided by rank and then path, so it is the same
	// on every search.
	again, err := e.Search(context.Background(), "quorum")
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(ids(again.Hits), ids(r.Hits)) || !reflect.DeepEqual(ids(again.Dropped), ids(r.Dropped)) {
		t.Fatal("two searches differ")
	}
}
