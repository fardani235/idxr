package ask_test

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/ask"
	"idxr/internal/extract"
	"idxr/internal/extract/doctest"
	"idxr/internal/index"
	"idxr/internal/search"
	"idxr/internal/settings"
)

// capturing is a real search engine that keeps the last result it returned.
type capturing struct {
	*search.Engine
	last search.Result
}

func (c *capturing) SearchQuery(ctx context.Context, q search.Query) (search.Result, error) {
	r, err := c.Engine.SearchQuery(ctx, q)
	c.last = r
	return r, err
}

// duplicateEngine indexes one document as Markdown, DOCX, and EPUB, and two
// other documents, and returns a keyword engine over them.
func duplicateEngine(t *testing.T) *capturing {
	t.Helper()
	dir := t.TempDir()
	put := func(rel string, data []byte) {
		if err := os.WriteFile(filepath.Join(dir, rel), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	doc := func(seed uint64) []string {
		paras := doctest.Prose(seed, 12, 70)
		for i := range paras {
			paras[i] += " The quorum met again."
		}
		return paras
	}
	paras := doc(1)
	var md strings.Builder
	for _, p := range paras {
		md.WriteString(p + "\n\n")
	}
	put("doc.md", []byte(md.String()))
	put("doc.docx", doctest.Paragraphs(paras...))
	var chapters []doctest.Chapter
	for i := 0; i < len(paras); i += 4 {
		chapters = append(chapters, doctest.Chapter{Name: fmt.Sprintf("c%d.xhtml", i),
			Body: "<p>" + strings.Join(paras[i:i+4], "</p><p>") + "</p>"})
	}
	put("doc.epub", doctest.EPUB(chapters...))
	put("other-a.md", []byte(strings.Join(doc(2), "\n\n")))
	put("other-b.md", []byte(strings.Join(doc(3), "\n\n")))

	rootPath, err := index.ResolveRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, file := index.Location(t.TempDir(), rootPath)
	store, err := index.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	ix := &index.Indexer{Store: store, Root: root, RootPath: rootPath, Settings: settings.Default(), OCR: extract.NoOCR()}
	if _, err := ix.Run(context.Background()); err != nil {
		t.Fatal(err)
	}
	return &capturing{Engine: &search.Engine{Store: store, Options: search.DefaultOptions()}}
}

var docCopies = map[string]bool{"doc.md": true, "doc.docx": true, "doc.epub": true}

// copiesIn is the copies of the document among the files of hits.
func copiesIn(hits []search.Hit) map[string]bool {
	out := map[string]bool{}
	for _, h := range hits {
		if docCopies[h.Path] {
			out[h.Path] = true
		}
	}
	return out
}

// search-duplicate-suppression 2.3: re-ranking is offered the candidates of
// one copy only; the prompt and the citations hold no other copy; and the
// copies stay in the dropped set after the re-ranked order is capped.
func TestRerankWithDuplicateFiles(t *testing.T) {
	eng := duplicateEngine(t)
	chat := &stagedChat{fakeChat: fakeChat{tokens: []string{"The quorum met [1]."}}, reverse: true}
	rec := &recorder{}
	out := rerank(eng, chat, nil).Answer(context.Background(), question("quorum"), rec.emit)
	if out.Kind != ask.Answered || !out.Reranked || chat.rankCalls != 1 {
		t.Fatalf("outcome %v, reranked %v, %d re-ranking calls, err %v", out.Kind, out.Reranked, chat.rankCalls, out.Err)
	}

	r := eng.last
	reps := copiesIn(r.Candidates)
	if len(reps) != 1 {
		t.Fatalf("the candidates hold copies %v", reps)
	}
	var rep string
	for p := range reps {
		rep = p
	}
	if len(r.Duplicates) == 0 || len(copiesIn(r.Duplicates)) != 2 || copiesIn(r.Duplicates)[rep] {
		t.Fatalf("duplicates %v", copiesIn(r.Duplicates))
	}
	// What was offered is the candidates: no passage of another copy. The
	// sources are among the candidates, so nothing is added.
	if got, want := strings.Count(chat.rankMessages[1].Content, "<passage number="), len(r.Candidates); got != want {
		t.Fatalf("%d passages offered, %d candidates", got, want)
	}

	var ev ask.Event
	for _, e := range rec.events {
		if e.Kind == ask.Retrieved {
			ev = e
		}
	}
	if c := copiesIn(ev.Candidates); len(c) != 1 || !c[rep] {
		t.Fatalf("event candidates hold copies %v", c)
	}
	if c := copiesIn(ev.Result.Hits); len(c) != 1 || !c[rep] {
		t.Fatalf("sources hold copies %v", c)
	}
	for _, f := range sourceOrder(t, chat.messages) {
		if docCopies[f] && f != rep {
			t.Fatalf("the prompt holds copy %s", f)
		}
	}
	// A citation is a source number: source n is Hits[n-1].
	for _, n := range out.Citations.Cited {
		if n < 1 || n > len(ev.Result.Hits) {
			t.Fatalf("citation %d of %d sources", n, len(ev.Result.Hits))
		}
		if p := ev.Result.Hits[n-1].Path; docCopies[p] && p != rep {
			t.Fatalf("a citation names copy %s", p)
		}
	}
	if len(out.Citations.Cited) == 0 {
		t.Fatal("no citation")
	}
	// The re-ranked order was capped again; the copies are still dropped,
	// after the passages the caps set aside, in their fused order.
	dropped := ev.Result.Dropped
	n := len(dropped) - len(r.Duplicates)
	if n < 0 {
		t.Fatalf("%d dropped, %d duplicates", len(dropped), len(r.Duplicates))
	}
	for i, h := range r.Duplicates {
		if dropped[n+i].ChunkID != h.ChunkID {
			t.Fatalf("dropped[%d] is not duplicate %d", n+i, i)
		}
	}
	for _, h := range dropped[:n] {
		if docCopies[h.Path] && h.Path != rep {
			t.Fatalf("the caps dropped a copy that was never a candidate: %s", h.Path)
		}
	}
}

// Without re-ranking the result is the search's: one copy is a source and
// the others are dropped.
func TestAnswerWithDuplicateFiles(t *testing.T) {
	eng := duplicateEngine(t)
	chat := &fakeChat{tokens: []string{"The quorum met [1]."}}
	out, rec := run(context.Background(), eng, chat, question("quorum"))
	if out.Kind != ask.Answered {
		t.Fatalf("outcome %v %v", out.Kind, out.Err)
	}
	ev := rec.events[0]
	if ev.Kind != ask.Retrieved || len(copiesIn(ev.Result.Hits)) != 1 || len(copiesIn(ev.Result.Dropped)) < 2 {
		t.Fatalf("sources %v, dropped %v", copiesIn(ev.Result.Hits), copiesIn(ev.Result.Dropped))
	}
}
