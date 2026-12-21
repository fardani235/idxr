package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/extract/doctest"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
	"idxr/internal/search"
)

// The notes of a related world. Those about prices are related to the
// pricing note: by meaning, because the fake embedding puts the words about
// prices on one dimension, and by keyword, because each shares a word with
// it.
const (
	relPricing = "# Pricing\n\nWe decided on usage tiers with a floor. Every account pays a minimum of twenty dollars a month.\n\n" +
		"## Billing\n\nBilling is charged monthly and the cost is priced in dollars, with a minimum charge for money owed.\n"
	relInvoices = "# Invoices\n\nWhat we charge each customer is the money owed for the month, as billed by finance.\n"
	relCosts    = "# Costs\n\nThe expensive plan costs more: prices and charges are billed with the cost of every tier.\n\n" +
		"## Detail\n\nA price is what a customer pays, and one cost here sits beside a long note on the weather of the hills.\n"
	relGarden = "# Garden\n\nTomatoes need six hours of sun and regular watering through the whole summer.\n"
)

// relatedWorld is a machine whose notes are the notes about prices, a note
// about a garden, a book whose one chapter holds several passages, and more
// notes about prices: enough related files to fill the list. With model the
// notes are embedded by a fake local service, which is returned.
func relatedWorld(t *testing.T, model bool, more int) (*world, *llmtest.Server) {
	t.Helper()
	w := newWorld(t)
	if err := os.RemoveAll(w.notes); err != nil {
		t.Fatal(err)
	}
	w.write("pricing.md", relPricing)
	w.write("invoices.md", relInvoices)
	w.write("costs.md", relCosts)
	w.write("garden.md", relGarden)
	w.write("book.epub", string(doctest.EPUB(doctest.Chapter{Name: "c1.xhtml",
		Body: "<p>" + strings.Join(doctest.Prose(7, 8, 70), "</p><p>") + "</p>"})))
	for i := 0; i < more; i++ {
		w.write(fmt.Sprintf("plans/plan-%d.md", i), fmt.Sprintf("# Plan %d\n\nThe price of plan %d is billed monthly, and its cost is charged in dollars.\n", i, i))
	}
	if !model {
		w.configure(nil)
		return w, nil
	}
	srv := llmtest.NewServer(llmtest.EmbedModel("nomic-embed-text:latest"))
	t.Cleanup(srv.Close)
	w.configure(func(c *config.Config) {
		c.Local.URL = srv.URL
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "nomic-embed-text"
	})
	return w, srv
}

// relatedChat is a chat over a related world with the passages of one
// question in the transcript, focused on the citation of the first passage
// of the pricing note.
func relatedChat(t *testing.T, model bool, more, width, height int) (*world, *harness, *llmtest.Server) {
	t.Helper()
	w, srv := relatedWorld(t, model, more)
	h := w.start(width, height)
	h.untilChat()
	h.ask("what is the minimum an account pays with a floor")
	h.keys("tab")
	if h.app.focus != focusTranscript {
		t.Fatalf("the transcript is not focused:\n%s", h.screen())
	}
	h.cite("pricing.md", "Pricing")
	return w, h, srv
}

// cite moves the selection of the focused answer to the citation of a
// passage.
func (h *harness) cite(path, heading string) search.Hit {
	h.t.Helper()
	ex := h.app.tr.selectedExchange()
	if ex == nil {
		h.t.Fatal("no answer is selected")
	}
	for i, n := range ex.cited {
		if hit := ex.hits[n-1]; hit.Path == path && hit.HeadingPath == heading {
			for ex.selCit < i {
				h.keys("j")
			}
			for ex.selCit > i {
				h.keys("k")
			}
			return hit
		}
	}
	h.t.Fatalf("no citation of %s %q among %v", path, heading, hitSummary(ex))
	return search.Hit{}
}

// openRelated presses the related key and waits for the list.
func (h *harness) openRelated() {
	h.t.Helper()
	h.keys("R")
	h.until("the related list", func() bool { return h.app.screen == scrRelated && !h.app.rel.loading })
}

// relatedRows are the paths of the rows of the related screen, in order.
func (h *harness) relatedRows() []string {
	out := []string{}
	for _, hit := range h.app.rel.res.Hits {
		out = append(out, hit.Path)
	}
	return out
}

// lookup is the related lookup of the first passage of the pricing note,
// made beside the program: what every other surface returns for it.
func (h *harness) lookup(floor float64) search.Related {
	h.t.Helper()
	source, err := h.app.store.Passage(bg, index.PassageLocator{Path: "pricing.md", Heading: ptrOf("Pricing")})
	if err != nil {
		h.t.Fatal(err)
	}
	res, err := search.FindRelated(bg, h.app.store, source, floor)
	if err != nil {
		h.t.Fatal(err)
	}
	return res
}

func ptrOf[T any](v T) *T { return &v }

const relKeywordNotice = "Related notes were matched by keyword: the index holds no embeddings."

// related-notes 3.2: R on a selected citation of the transcript opens the
// related screen: the cited source, the mode, the notice, and the related
// notes in rank order, each with its path and its section and locator.
func TestRelatedOpensFromTheTranscript(t *testing.T) {
	for _, model := range []bool{false, true} {
		w, h, srv := relatedChat(t, model, 0, 100, 24)
		requests := 0
		if srv != nil {
			requests = len(srv.Requests())
		}
		ex, selected, selCit := h.app.tr.selectedExchange(), h.app.tr.selected, h.app.tr.selectedExchange().selCit
		number := ex.cited[selCit]
		draft := h.app.input.Value()

		h.openRelated()
		want := h.lookup(0)
		if !reflect.DeepEqual(h.app.rel.res, want) || len(want.Hits) != 2 {
			t.Fatalf("model %v: the screen holds %v, the lookup %v", model, h.relatedRows(), want.Hits)
		}
		lines := strings.Split(h.screen(), "\n")
		if lines[0] != " idxr · related · default" || lines[1] != fmt.Sprintf("  related to [%d] pricing.md · lines 1–4 · Pricing", number) {
			t.Fatalf("model %v: head:\n%s", model, h.screen())
		}
		mode, rows := "meaning", 3
		if !model {
			mode, rows = "keyword", 4
			if lines[3] != " ! "+relKeywordNotice {
				t.Fatalf("the notice:\n%s", h.screen())
			}
		}
		if lines[2] != "  mode: "+mode || !strings.HasPrefix(lines[rows], "────") {
			t.Fatalf("model %v: head:\n%s", model, h.screen())
		}
		// The rows, in rank order: the rank, the path, the section, and the
		// locator; the first is selected.
		for i, hit := range want.Hits {
			lead := "  "
			if i == 0 {
				lead = "> "
			}
			row := lines[rows+1+i]
			if !strings.HasPrefix(row, fmt.Sprintf("%s%d  %s  ", lead, i+1, hit.Path)) ||
				!strings.HasSuffix(row, hit.HeadingPath+" · "+hit.DisplayLocator()) {
				t.Fatalf("model %v: row %d is %q, want %s %s %s", model, i, row, hit.Path, hit.HeadingPath, hit.DisplayLocator())
			}
		}
		if got := lines[len(lines)-1]; got != " ↑/↓ move · pgup/pgdn page · enter open · esc back" {
			t.Fatalf("footer %q", got)
		}
		checkWidth(t, h.screen(), 100)
		// No passage of the cited file, and no passage text, is on screen.
		if strings.Contains(strings.Join(lines[rows+1:], "\n"), "pricing.md") || strings.Contains(h.screen(), "twenty dollars") {
			t.Fatalf("model %v: the list:\n%s", model, h.screen())
		}

		// esc returns to the transcript, on the same citation.
		h.keys("down", "esc")
		if h.app.screen != scrChat || h.app.focus != focusTranscript || h.app.tr.selected != selected ||
			h.app.tr.selectedExchange().selCit != selCit || h.app.input.Value() != draft {
			t.Fatalf("model %v: after esc: screen %v, focus %v, selection %d/%d", model, h.app.screen, h.app.focus, h.app.tr.selected,
				h.app.tr.selectedExchange().selCit)
		}
		// The screen is read again each time it is opened.
		h.openRelated()
		if h.app.rel.sel != 0 || !reflect.DeepEqual(h.app.rel.res, want) {
			t.Fatalf("model %v: opened again: selection %d, %v", model, h.app.rel.sel, h.relatedRows())
		}
		h.keys("esc")
		if srv != nil && len(srv.Requests()) != requests {
			t.Fatalf("%d requests reached the model service", len(srv.Requests())-requests)
		}
		_ = w
	}
}

// related-notes 3.2: R in the source view of a citation opens the related
// screen for that citation, and esc returns to the view as it was left.
func TestRelatedOpensFromTheSourceView(t *testing.T) {
	_, h, _ := relatedChat(t, true, 0, 100, 24)
	h.openSourceView()
	h.keys("j", "j")
	view := h.app.src
	if view.number == 0 || view.offset == 0 && len(view.doc().lines) > 3 {
		t.Fatalf("fixture: the source view: number %d, offset %d", view.number, view.offset)
	}
	h.openRelated()
	if lines := strings.Split(h.screen(), "\n"); lines[1] != fmt.Sprintf("  related to [%d] pricing.md · lines 1–4 · Pricing", view.number) ||
		!reflect.DeepEqual(h.app.rel.res, h.lookup(0)) {
		t.Fatalf("the related screen:\n%s", h.screen())
	}
	h.keys("esc")
	if h.app.screen != scrSource || !reflect.DeepEqual(h.app.src, view) {
		t.Fatalf("after esc: screen %v, view %+v", h.app.screen, h.app.src)
	}
	if !strings.Contains(h.screen(), fmt.Sprintf("citation [%d]", view.number)) {
		t.Fatalf("the source view:\n%s", h.screen())
	}
	// And from there to the transcript, as before.
	h.keys("esc")
	if h.app.screen != scrChat || h.app.focus != focusTranscript {
		t.Fatalf("screen %v, focus %v", h.app.screen, h.app.focus)
	}
}

// related-notes 3.2: enter opens the selected related passage in the source
// view, with no citation number and no citation actions; esc returns to the
// list, and from there to the screen that opened it.
func TestRelatedOpensAPassage(t *testing.T) {
	noClipboard(t)
	w, h, _ := relatedChat(t, true, 0, 100, 24)
	w.environ["EDITOR"] = "/opt/fake/edit"
	runs := h.recordEditor(nil)
	h.openSourceView()
	origin := h.app.src
	h.openRelated()
	h.keys("down")
	hit := h.app.rel.res.Hits[1]

	h.keys("enter")
	h.untilSource()
	v := h.app.src
	if !v.related || v.contents || v.stored || v.number != 0 || v.from != scrRelated || v.hit.ChunkID != hit.ChunkID || v.data.stale {
		t.Fatalf("the view: %+v", v)
	}
	lines := strings.Split(h.screen(), "\n")
	if lines[0] != " "+hit.Path+" · "+hit.HeadingPath+" · "+hit.DisplayLocator() || strings.Contains(h.screen(), "citation") {
		t.Fatalf("title %q", lines[0])
	}
	if got := lines[len(lines)-1]; got != " e edit · j/k scroll · g passage · G end · esc back" {
		t.Fatalf("footer %q", got)
	}
	// The passage is marked in the file as it is.
	if !strings.Contains(h.screen(), "▌") || !strings.Contains(h.screen(), strings.TrimSpace(strings.Split(hit.Text, "\n")[0])) {
		t.Fatalf("the passage is not marked:\n%s", h.screen())
	}
	// Copy and the related key do nothing, and nothing is said.
	h.keys("y")
	h.settle()
	if h.app.flash != "" || h.app.screen != scrSource {
		t.Fatalf("y: flash %q, screen %v", h.app.flash, h.app.screen)
	}
	h.keys("R")
	h.settle()
	if h.app.flash != "" || h.app.screen != scrSource || h.app.src.id != v.id || h.app.rel.loading {
		t.Fatalf("R: flash %q, screen %v", h.app.flash, h.app.screen)
	}
	if got := files(t, w.env.StateDir); len(got) != 0 {
		t.Fatalf("a copy was written: %v", got)
	}
	// Scrolling and the editor work.
	h.keys("G")
	if h.app.src.offset == v.offset && len(v.doc().lines) > 1 {
		t.Fatal("G did not scroll")
	}
	h.keys("g", "e")
	h.until("the editor to exit", func() bool { return len(*runs) == 1 && !h.app.src.loading })
	if want := []string{"/opt/fake/edit", "+" + itoa(hit.FirstLine), filepath.Join(h.app.rootPath, hit.Path)}; !reflect.DeepEqual((*runs)[0], want) {
		t.Fatalf("ran %q, want %q", (*runs)[0], want)
	}

	// esc: back to the list, as it was left.
	h.keys("esc")
	if h.app.screen != scrRelated || h.app.rel.sel != 1 || h.app.rel.loading || len(h.app.rel.res.Hits) != 2 {
		t.Fatalf("after esc: screen %v, selection %d", h.app.screen, h.app.rel.sel)
	}
	// Another passage, and back again.
	h.keys("up", "enter")
	h.untilSource()
	if h.app.src.hit.ChunkID != h.app.rel.res.Hits[0].ChunkID || !h.app.src.related {
		t.Fatalf("the first passage: %+v", h.app.src.hit)
	}
	h.keys("esc")
	// esc on the list: the source view of the citation, as it was left.
	h.keys("esc")
	if h.app.screen != scrSource || h.app.src.related || h.app.src.number != origin.number || h.app.src.hit.ChunkID != origin.hit.ChunkID ||
		h.app.src.loading || h.app.src.offset != origin.offset || h.app.rel.origin != nil {
		t.Fatalf("back in the citation's view: screen %v, %+v", h.app.screen, h.app.src)
	}
	if !strings.Contains(h.screen(), fmt.Sprintf("citation [%d]", origin.number)) {
		t.Fatalf("the citation's view:\n%s", h.screen())
	}
	// Copy works there again: this one is a citation.
	h.keys("y")
	if flash := h.untilFlash(); !strings.Contains(flash, "citation") {
		t.Fatalf("copy in the citation's view: %q", flash)
	}
	h.keys("esc")
	if h.app.screen != scrChat || h.app.focus != focusTranscript {
		t.Fatalf("screen %v", h.app.screen)
	}

	// Opened from the transcript, the passage returns to the list and the
	// list to the transcript.
	h.openRelated()
	h.keys("enter")
	h.untilSource()
	h.keys("esc", "esc")
	if h.app.screen != scrChat || h.app.focus != focusTranscript {
		t.Fatalf("screen %v", h.app.screen)
	}
}

// related-notes 3.2: a citation's view that was still reading its file when
// a related passage took its place is read again when it comes back.
func TestRelatedRestoresAViewThatWasLoading(t *testing.T) {
	_, h, _ := relatedChat(t, true, 0, 100, 24)
	h.openSourceView()
	h.openRelated()
	// The view is put back in the state of a read under way.
	h.app.src.loading = true
	id := h.app.src.id
	h.keys("enter")
	h.untilSource()
	h.keys("esc", "esc")
	h.until("the citation's view", func() bool { return h.app.screen == scrSource && !h.app.src.loading })
	if h.app.src.related || h.app.src.id == id || len(h.app.src.doc().lines) == 0 || !strings.Contains(h.screen(), "citation [") {
		t.Fatalf("the view: %+v\n%s", h.app.src, h.screen())
	}
	// What the stopped read reports now is dropped.
	h.send(sourceLoadedMsg{data: sourceData{id: id}})
	if len(h.app.src.doc().lines) == 0 {
		t.Fatal("a stopped read replaced the view")
	}
}

// related-notes 3.2: R with no citation selected, in the question field, in
// a view the contents screen opened, and in a view a related row opened
// does nothing, and nothing is said.
func TestRelatedKeyWithoutACitation(t *testing.T) {
	w, _ := relatedWorld(t, false, 0)
	h := w.start(100, 24)
	h.untilChat()
	// In the question field R is a letter.
	h.keys("R")
	if h.app.screen != scrChat || h.app.input.Value() != "R" {
		t.Fatalf("R in the field: screen %v, field %q", h.app.screen, h.app.input.Value())
	}
	h.keys("backspace")
	// An answer with no passage has no citation.
	ex := h.ask("zzzzqqqq xxxxyyyy")
	if len(ex.cited) != 0 {
		t.Fatalf("fixture: the question found %v", hitSummary(ex))
	}
	h.keys("tab")
	if h.app.focus != focusTranscript {
		t.Fatal("the transcript is not focused")
	}
	h.keys("R")
	h.settle()
	if h.app.screen != scrChat || h.app.flash != "" || h.app.rel.loading {
		t.Fatalf("R with no citation: screen %v, flash %q", h.app.screen, h.app.flash)
	}
	h.keys("esc")

	// A view opened from the contents screen is not a citation.
	h.openContents()
	h.selectRow("garden.md")
	h.keys("enter")
	h.untilSource()
	h.keys("R")
	h.settle()
	if h.app.screen != scrSource || !h.app.src.contents || h.app.flash != "" || h.app.rel.loading {
		t.Fatalf("R in a contents view: screen %v, flash %q", h.app.screen, h.app.flash)
	}
	h.keys("esc")
	if h.app.screen != scrContents {
		t.Fatalf("screen %v", h.app.screen)
	}
}

// related-notes 3.2: a passage with nothing related says so, and esc
// returns; the workspace's own relevance floor decides what is related.
func TestRelatedNothingFoundAndTheWorkspaceFloor(t *testing.T) {
	w, _ := relatedWorld(t, true, 0)
	h := w.start(100, 24)
	h.untilChat()
	h.ask("tomatoes sun watering summer")
	h.keys("tab")
	h.cite("garden.md", "Garden")
	h.openRelated()
	s := h.screen()
	if !strings.Contains(s, "  No related notes were found.") || !strings.Contains(s, "  mode: meaning") || !strings.HasSuffix(s, "\n esc back") ||
		len(h.app.rel.res.Hits) != 0 {
		t.Fatalf("nothing related:\n%s", s)
	}
	h.keys("enter", "down", "pgdown", "end")
	if h.app.screen != scrRelated {
		t.Fatalf("a key acted on an empty list: %v", h.app.screen)
	}
	h.keys("esc")
	if h.app.screen != scrChat {
		t.Fatalf("screen %v", h.app.screen)
	}

	// The workspace sets a floor nothing reaches: the notes about prices
	// are not related any more.
	floor := 0.999
	w2, _ := relatedWorld(t, true, 0)
	cfg, _, err := config.Load(w2.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	cfg.Workspaces[0].Search = &config.SearchOverride{MinCosine: &floor}
	if err := config.Save(w2.cfgPath, cfg); err != nil {
		t.Fatal(err)
	}
	h = w2.start(100, 24)
	h.untilChat()
	h.ask("what is the minimum an account pays with a floor")
	h.keys("tab")
	h.cite("pricing.md", "Pricing")
	h.openRelated()
	if len(h.app.rel.res.Hits) != 0 || h.app.rel.res.Mode != search.ModeMeaning || !strings.Contains(h.screen(), "No related notes were found.") {
		t.Fatalf("with a floor of 0.999: %v\n%s", h.relatedRows(), h.screen())
	}
	if got := h.lookup(0); len(got.Hits) != 2 {
		t.Fatalf("with the model's floor the lookup finds %d", len(got.Hits))
	}
}

// related-notes 3.2: the screen says it is reading while the lookup runs;
// esc cancels it and returns, and a result that arrives late is dropped.
func TestRelatedLoadingCancelAndLateResult(t *testing.T) {
	_, h, _ := relatedChat(t, false, 0, 100, 24)
	// The key opens the screen at once; the lookup runs in a command.
	h.keys("R")
	if h.app.screen != scrRelated || !h.app.rel.loading {
		t.Fatalf("screen %v, loading %v", h.app.screen, h.app.rel.loading)
	}
	s := h.screen()
	if !strings.Contains(s, "  Reading the index…") || !strings.HasSuffix(s, "\n esc cancel") || strings.Contains(s, "mode:") {
		t.Fatalf("while reading:\n%s", s)
	}
	// Keys of the list do nothing yet.
	h.send(key("enter"))
	h.send(key("down"))
	if h.app.screen != scrRelated {
		t.Fatalf("a key acted on a list that is not read: %v", h.app.screen)
	}
	gen := h.app.rel.gen
	h.send(key("esc"))
	if h.app.screen != scrChat || h.app.focus != focusTranscript || h.app.rel.loading || h.app.relCancel != nil {
		t.Fatalf("after esc: screen %v, loading %v", h.app.screen, h.app.rel.loading)
	}
	// The result of the cancelled lookup, whatever it is, changes nothing.
	h.settle()
	h.send(relatedLoadedMsg{gen: gen, res: search.Related{Hits: []index.Hit{{Path: "late.md"}}}})
	if h.app.screen != scrChat || h.app.rel.loaded || len(h.app.rel.res.Hits) != 0 {
		t.Fatalf("a late result: screen %v, %v", h.app.screen, h.relatedRows())
	}
	// Nor does it replace the list of a later lookup.
	h.openRelated()
	want := h.relatedRows()
	h.send(relatedLoadedMsg{gen: gen, res: search.Related{Hits: []index.Hit{{Path: "late.md"}}}})
	h.send(relatedLoadedMsg{gen: h.app.rel.gen, res: search.Related{Hits: []index.Hit{{Path: "twice.md"}}}})
	if !reflect.DeepEqual(h.relatedRows(), want) || len(want) != 2 {
		t.Fatalf("a late result replaced the list: %v", h.relatedRows())
	}
	h.keys("esc")

	// A failure is one clean line, and esc still returns.
	h.keys("R")
	h.send(relatedLoadedMsg{gen: h.app.rel.gen, err: fmt.Errorf("disk\x1b[2J\nerror twenty dollars")})
	s = h.screen()
	if !strings.Contains(s, "  The index could not be read. Run idxr doctor to check it.") ||
		strings.Contains(h.raw(), "\x1b[2J") || strings.Contains(h.raw(), "twenty dollars") ||
		strings.Contains(h.raw(), "disk") || !strings.HasSuffix(s, "\n esc back") {
		t.Fatalf("a failed lookup:\n%s", s)
	}
	h.keys("down", "enter", "pgdown")
	if h.app.screen != scrRelated {
		t.Fatalf("a key acted on a failed lookup: %v", h.app.screen)
	}
	h.keys("esc")
	h.settle()
	if h.app.screen != scrChat || h.app.focus != focusTranscript {
		t.Fatalf("screen %v", h.app.screen)
	}
}

// related-notes 3.2: a citation of a stored conversation is looked up by
// its place. A place one passage holds is found; a chapter with several
// passages is ambiguous, and a place that is gone is said to be gone.
func TestRelatedOfAStoredCitation(t *testing.T) {
	w, _ := relatedWorld(t, false, 0)
	w.seed(time.Date(2026, 12, 1, 9, 0, 0, 0, time.Local), conversation.Exchange{
		Question: "what is the minimum", Answer: "Twenty dollars [1], says the book [2] and an old note [3], and so on [4].", Body: conversation.Prose,
		Model: "stored-model", Origin: "local",
		Citations: []conversation.Citation{
			{Number: 1, Path: "pricing.md", Kind: "markdown", FirstLine: 1, LastLine: 4, Heading: "Pricing"},
			{Number: 2, Path: "book.epub", Kind: "epub", Page: 1},
			{Number: 3, Path: "old.md", Kind: "markdown", FirstLine: 1, LastLine: 3, Heading: "Old"},
			// Stored before kinds were told apart: no kind.
			{Number: 4, Path: "invoices.md", FirstLine: 1, LastLine: 3, Heading: "Invoices"},
		}})
	h := w.start(100, 24)
	h.untilChat()
	h.history()
	h.keys("enter")
	h.until("the resumed chat", func() bool { return h.app.screen == scrChat })
	h.keys("tab")
	ex := h.app.tr.selectedExchange()
	if ex == nil || !ex.stored || len(ex.cited) != 4 {
		t.Fatalf("fixture: the resumed exchange %+v", ex)
	}

	// [1]: one passage is at lines 1-4 under Pricing.
	h.openRelated()
	if want := h.lookup(0); !reflect.DeepEqual(h.app.rel.res, want) || len(want.Hits) != 2 || h.app.rel.errText != "" {
		t.Fatalf("a stored citation: %v %q", h.relatedRows(), h.app.rel.errText)
	}
	if !strings.Contains(h.screen(), "  related to [1] pricing.md · lines 1–4 · Pricing") {
		t.Fatalf("head:\n%s", h.screen())
	}
	// Its related passage opens like any other.
	h.keys("enter")
	h.untilSource()
	if !h.app.src.related || h.app.src.stored {
		t.Fatalf("the view: %+v", h.app.src)
	}
	h.keys("esc", "esc")

	// [2]: the chapter holds several passages, and none is guessed.
	h.keys("j")
	h.openRelated()
	s := strings.Join(strings.Fields(h.screen()), " ")
	if !strings.Contains(s, "More than one passage of the index is at the cited place") || !strings.Contains(s, "not its character range") ||
		len(h.app.rel.res.Hits) != 0 || h.app.rel.loaded || !strings.HasSuffix(h.screen(), "\n esc back") {
		t.Fatalf("an ambiguous stored citation:\n%s", h.screen())
	}
	h.keys("enter")
	if h.app.screen != scrRelated {
		t.Fatalf("enter acted on an ambiguous lookup: %v", h.app.screen)
	}
	h.keys("esc")

	// [3]: the file is not in the index.
	h.keys("j")
	h.openRelated()
	if s := strings.Join(strings.Fields(h.screen()), " "); !strings.Contains(s, "The index holds no passage at the cited place") {
		t.Fatalf("a stored citation of a file that is gone:\n%s", h.screen())
	}
	h.keys("esc")

	// [4]: a citation with no kind is found by the rest of its place.
	h.keys("j")
	h.openRelated()
	if h.app.rel.errText != "" || h.app.rel.res.Source.Path != "invoices.md" || len(h.app.rel.res.Hits) == 0 {
		t.Fatalf("a stored citation with no kind: %q %v", h.app.rel.errText, h.relatedRows())
	}
	// From the source view of a stored citation too.
	h.keys("esc", "k", "k", "k")
	h.openSourceView()
	if !h.app.src.stored {
		t.Fatalf("the view: %+v", h.app.src)
	}
	h.openRelated()
	if len(h.app.rel.res.Hits) != 2 {
		t.Fatalf("from the source view of a stored citation: %v %q", h.relatedRows(), h.app.rel.errText)
	}
	h.keys("esc")
	if h.app.screen != scrSource || !h.app.src.stored {
		t.Fatalf("screen %v", h.app.screen)
	}
}

// related-notes 3.2: a list longer than the screen has a scrollbar, pages
// with pgup and pgdn, and scrolls under the mouse wheel, which does not
// reach the question field.
func TestRelatedPagingScrollbarAndMouseWheel(t *testing.T) {
	_, h, _ := relatedChat(t, true, 8, 100, 10)
	h.keys("esc")
	h.typeText("a draft")
	h.keys("tab")
	h.cite("pricing.md", "Pricing")
	h.openRelated()
	m := &h.app.rel
	body := h.app.relatedBody()
	if len(m.res.Hits) != search.RelatedFiles || body != 4 {
		t.Fatalf("%d rows in a body of %d:\n%s", len(m.res.Hits), body, h.screen())
	}
	checkWidth(t, h.screen(), 100)
	lines := strings.Split(h.screen(), "\n")
	if len(lines) != 10 {
		t.Fatalf("%d lines:\n%s", len(lines), h.screen())
	}
	// The scrollbar is the last column of the rows.
	bars := func() string {
		var b strings.Builder
		for _, l := range strings.Split(stripANSI(h.raw()), "\n")[4:8] {
			r := []rune(l)
			b.WriteRune(r[len(r)-1])
		}
		return b.String()
	}
	if got := bars(); got != "██││" {
		t.Fatalf("scrollbar %q:\n%s", got, h.screen())
	}
	shown := func() string { return strings.Join(strings.Split(h.screen(), "\n")[4:8], "\n") }
	if !strings.Contains(shown(), "> 1  ") || !strings.Contains(shown(), "  4  ") || strings.Contains(shown(), "  5  ") {
		t.Fatalf("the first page:\n%s", shown())
	}

	// The wheel moves the rows, and the question field keeps its text.
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelDown})
	if m.offset != 2 || m.sel != 0 || h.app.input.Value() != "a draft" || h.app.recall.at != -1 {
		t.Fatalf("wheel down: offset %d, selection %d, field %q", m.offset, m.sel, h.app.input.Value())
	}
	if !strings.Contains(shown(), "  6  ") || strings.Contains(shown(), "  2  ") || bars() != "││██" {
		t.Fatalf("after the wheel:\n%s", shown())
	}
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelUp})
	if m.offset != 0 || h.app.input.Value() != "a draft" {
		t.Fatalf("wheel up: offset %d", m.offset)
	}
	// A wheel of another direction does nothing.
	h.send(tea.MouseWheelMsg{Button: tea.MouseWheelLeft})
	if m.offset != 0 {
		t.Fatalf("wheel left: offset %d", m.offset)
	}

	// The page keys move the selection by a page, and the window with it.
	h.keys("pgdown")
	if m.sel != 3 || m.offset != 0 {
		t.Fatalf("pgdown: selection %d, offset %d", m.sel, m.offset)
	}
	h.keys("pgdown")
	if m.sel != 5 || m.offset != 2 || !strings.Contains(shown(), "> 6  ") {
		t.Fatalf("pgdown again: selection %d, offset %d\n%s", m.sel, m.offset, shown())
	}
	h.keys("pgdown", "down", "j")
	if m.sel != 5 {
		t.Fatalf("past the end: selection %d", m.sel)
	}
	h.keys("pgup")
	if m.sel != 2 || m.offset != 2 {
		t.Fatalf("pgup: selection %d, offset %d", m.sel, m.offset)
	}
	h.keys("home")
	if m.sel != 0 || m.offset != 0 {
		t.Fatalf("home: selection %d, offset %d", m.sel, m.offset)
	}
	h.keys("up", "k", "pgup")
	if m.sel != 0 {
		t.Fatalf("before the start: selection %d", m.sel)
	}
	h.keys("end")
	if m.sel != 5 || m.offset != 2 {
		t.Fatalf("end: selection %d, offset %d", m.sel, m.offset)
	}

	// A click on a row selects it; a click on the track pages; the thumb
	// drags.
	h.keys("home")
	h.click(10, 4+2)
	if m.sel != 2 {
		t.Fatalf("a click on the third row: selection %d", m.sel)
	}
	h.click(99, 4+3)
	if m.offset != 2 {
		t.Fatalf("a click below the thumb: offset %d", m.offset)
	}
	h.click(99, 4)
	if m.offset != 0 {
		t.Fatalf("a click above the thumb: offset %d", m.offset)
	}
	h.send(tea.MouseClickMsg{X: 99, Y: 4, Button: tea.MouseLeft})
	h.send(tea.MouseMotionMsg{X: 99, Y: 6})
	h.send(tea.MouseReleaseMsg{X: 99, Y: 6})
	if m.offset != 2 || h.app.scrollDrag {
		t.Fatalf("a drag of the thumb: offset %d", m.offset)
	}
	// A click outside the rows, and with another button, does nothing.
	sel, offset := m.sel, m.offset
	h.click(10, 0)
	h.click(10, 9)
	h.send(tea.MouseClickMsg{X: 10, Y: 5, Button: tea.MouseRight})
	if m.sel != sel || m.offset != offset || h.app.screen != scrRelated {
		t.Fatalf("a click outside the rows: selection %d, offset %d", m.sel, m.offset)
	}
	// The selected row opens, wherever the window is.
	h.keys("end", "enter")
	h.untilSource()
	if h.app.src.hit.ChunkID != m.res.Hits[5].ChunkID {
		t.Fatalf("the last row opened %s", h.app.src.hit.Path)
	}
	h.keys("esc")
	if m.sel != 5 || m.offset != 2 {
		t.Fatalf("back on the list: selection %d, offset %d", m.sel, m.offset)
	}
	h.keys("esc", "esc")
	if h.app.input.Value() != "a draft" {
		t.Fatalf("the field: %q", h.app.input.Value())
	}
}

// related-notes 3.2: the screen holds at every size the program draws, and
// a row gives up its section before its path.
func TestRelatedAtEverySize(t *testing.T) {
	_, h, _ := relatedChat(t, false, 8, 100, 24)
	h.openRelated()
	for _, size := range [][2]int{{40, 10}, {41, 11}, {60, 12}, {80, 24}, {120, 40}, {200, 60}} {
		h.send(tea.WindowSizeMsg{Width: size[0], Height: size[1]})
		s := h.screen()
		checkWidth(t, s, size[0])
		if n := len(strings.Split(s, "\n")); n != size[1] {
			t.Fatalf("%v: %d lines:\n%s", size, n, s)
		}
		if !strings.Contains(s, "related to [") || !strings.Contains(s, "mode: keyword") || !strings.Contains(s, "> 1  ") {
			t.Fatalf("%v:\n%s", size, s)
		}
		for i := 0; i < 8; i++ {
			h.keys("down")
		}
		for i := 0; i < 8; i++ {
			h.keys("up")
		}
		checkWidth(t, h.screen(), size[0])
	}
	// A window that shrinks keeps the selected note on screen.
	h.send(tea.WindowSizeMsg{Width: 100, Height: 24})
	h.keys("end")
	h.send(tea.WindowSizeMsg{Width: 40, Height: 10})
	if m := &h.app.rel; m.sel != 5 || !strings.Contains(h.screen(), "> 6  ") {
		t.Fatalf("after shrinking: selection %d, offset %d\n%s", m.sel, m.offset, h.screen())
	}
	// Below the least size nothing of the list is drawn.
	h.send(tea.WindowSizeMsg{Width: 30, Height: 8})
	if !strings.Contains(h.screen(), "at least 40 by 10") {
		t.Fatalf("a small terminal:\n%s", h.screen())
	}
}

// related-notes 3.2: the hints name the key where the row has room.
func TestRelatedHints(t *testing.T) {
	_, h, _ := relatedChat(t, false, 0, 80, 24)
	const narrow = "  j/k source · [/] answer · y copy · w export · b/B mark · enter open · esc back"
	const wide = "  j/k source · [/] answer · y copy · w export · b/B mark · R related · enter open · esc back"
	if got := h.lastLines(2)[0]; got != narrow {
		t.Fatalf("hint row at 80 columns %q", got)
	}
	h.send(tea.WindowSizeMsg{Width: len([]rune(wide)), Height: 24})
	if got := h.lastLines(2)[0]; got != wide {
		t.Fatalf("hint row with room %q", got)
	}
	h.send(tea.WindowSizeMsg{Width: len([]rune(wide)) - 1, Height: 24})
	if got := h.lastLines(2)[0]; got != narrow {
		t.Fatalf("hint row one column short %q", got)
	}
	// The source view of a citation names it too, where it fits.
	h.send(tea.WindowSizeMsg{Width: 80, Height: 24})
	h.openSourceView()
	const footer = " e edit · y copy · R related · j/k scroll · g cited passage · G end · esc back"
	if got := h.lastLines(1)[0]; got != footer {
		t.Fatalf("footer at 80 columns %q", got)
	}
	h.send(tea.WindowSizeMsg{Width: len([]rune(footer)) - 1, Height: 24})
	if got := h.lastLines(1)[0]; !strings.HasPrefix(" e edit · y copy · j/k scroll · g cited passage · G end · esc back", strings.TrimRight(got, " ")) {
		t.Fatalf("footer one column short %q", got)
	}
	// A view the contents screen opened does not: it has no citation.
	h.send(tea.WindowSizeMsg{Width: 120, Height: 24})
	h.keys("esc", "esc")
	h.openContents()
	h.selectRow("garden.md")
	h.keys("enter")
	h.untilSource()
	if got := h.lastLines(1)[0]; strings.Contains(got, "related") {
		t.Fatalf("the footer of a contents view %q", got)
	}
}

// related-notes 3.2: a path and a heading of the index are drawn as text:
// an escape sequence or a line break in one cannot write to the terminal or
// add a row.
func TestRelatedNamesAreDrawnAsText(t *testing.T) {
	w, _ := relatedWorld(t, false, 0)
	evil := "evil\x1b]0;title\x07\x1b[2J\nfake.md"
	if err := os.WriteFile(filepath.Join(w.notes, evil), []byte("# Pay\x1b[31ming\n\nEvery account pays a minimum of twenty dollars a month, with a floor.\n"), 0o644); err != nil {
		t.Skip(err)
	}
	h := w.start(100, 24)
	h.untilChat()
	h.ask("what is the minimum an account pays with a floor")
	h.keys("tab")
	h.cite("pricing.md", "Pricing")
	h.openRelated()
	found := false
	for _, hit := range h.app.rel.res.Hits {
		found = found || hit.Path == evil
	}
	raw := h.app.View().Content
	if !found || strings.Contains(raw, "\x1b]0;") || strings.Contains(raw, "\x1b[2J") || strings.Contains(raw, "\x07") || strings.Contains(raw, "\x1b[31ming") {
		t.Fatalf("found %v; the screen:\n%q", found, raw)
	}
	if n := len(strings.Split(h.screen(), "\n")); n != 24 {
		t.Fatalf("%d lines:\n%s", n, h.screen())
	}
	checkWidth(t, h.screen(), 100)
	// The evil passage is a citation like any other.
	h.keys("esc")
	h.cite(evil, "Pay\x1b[31ming")
	h.openRelated()
	raw = h.app.View().Content
	if strings.Contains(raw, "\x1b]0;") || strings.Contains(raw, "\x1b[2J") || !strings.Contains(h.screen(), "related to [") || h.app.rel.errText != "" {
		t.Fatalf("the screen of the evil citation:\n%q", raw)
	}
}

// related-notes 3.2: the screen and the views it opens write nothing: not
// the folder, the index, the configuration, or the state, and ask no model.
func TestRelatedWritesNothingAndAsksNoModel(t *testing.T) {
	w, h, srv := relatedChat(t, true, 8, 100, 24)
	// The answer of the question is saved to the session store first.
	h.until("the exchange to be saved", func() bool { return !h.app.savingNow && len(h.app.saveQueue) == 0 })
	h.settle()
	base := filepath.Dir(w.home)
	before := snapshot(t, base)
	requests := len(srv.Requests())

	h.openRelated()
	h.keys("down", "enter")
	h.untilSource()
	h.keys("j", "G", "g", "y", "R", "esc", "pgdown", "end", "enter")
	h.untilSource()
	h.keys("esc", "esc")
	h.openSourceView()
	h.openRelated()
	h.keys("enter")
	h.untilSource()
	h.keys("esc", "esc", "esc")
	h.keys("R", "esc")
	h.settle()

	after := snapshot(t, base)
	for path, was := range before {
		if after[path] != was {
			t.Errorf("%s changed", path)
		}
	}
	for path := range after {
		if _, ok := before[path]; !ok {
			t.Errorf("%s was written", path)
		}
	}
	if n := len(srv.Requests()); n != requests {
		t.Fatalf("%d requests reached the model service: %+v", n-requests, srv.Requests()[requests:])
	}
}

// related-notes 3.2: the related screen does not stop an answer that is
// being written, and ctrl+c there ends the program as it does elsewhere.
func TestRelatedLeavesTheProgramAsItWas(t *testing.T) {
	_, h, _ := relatedChat(t, false, 0, 100, 24)
	h.openRelated()
	h.keys("ctrl+c")
	h.until("the program to end", func() bool { return h.quit })
	// Closing the program while a lookup runs stops it.
	_, h, _ = relatedChat(t, false, 0, 100, 24)
	h.keys("R")
	if h.app.relCancel == nil {
		t.Fatal("no lookup is running")
	}
	h.app.Close()
	if h.app.relCancel != nil {
		t.Fatal("the lookup was not stopped")
	}
}
