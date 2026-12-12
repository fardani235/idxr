package tui

import (
	"reflect"
	"strings"
	"testing"

	"idxr/internal/ask"
	"idxr/internal/index"
	"idxr/internal/search"
)

// query-filters 5.2: the active filters are a row below the transcript; the
// transcript keeps the question as typed and gives up one row for it.
func TestFilterLine(t *testing.T) {
	needPdftotext(t)
	w, srv := localWorld(t)
	h := w.start(80, 24)
	h.untilChat()
	if h.app.transcriptHeight() != 20 {
		t.Fatalf("height %d before any filter", h.app.transcriptHeight())
	}

	h.ask(`folder:"" pricing`)
	ex := h.ask("kind:md what did we decide about pricing")
	if ex.question != "kind:md what did we decide about pricing" {
		t.Fatalf("question %q", ex.question)
	}
	if !reflect.DeepEqual(h.app.filters.Kinds, []string{"markdown"}) || h.app.transcriptHeight() != 19 {
		t.Fatalf("filters %+v, height %d", h.app.filters, h.app.transcriptHeight())
	}
	screen := h.screen()
	golden(t, "filters_80.golden", screen+"\n")
	lines := strings.Split(screen, "\n")
	if len(lines) != 24 {
		t.Fatalf("%d lines", len(lines))
	}
	if lines[19] != "  filters: kind:markdown" || !strings.HasPrefix(lines[20], "────") {
		t.Fatalf("the filter line is not above the rule:\n%s", screen)
	}
	if !strings.Contains(screen, "▌ kind:md what did we decide about pricing") {
		t.Fatalf("the transcript lost the typed question:\n%s", screen)
	}
	for _, p := range ex.hits {
		if p.Kind != "markdown" {
			t.Fatalf("a %s passage under kind:md", p.Kind)
		}
	}
	// The model saw the question without the filter.
	reqs := srv.Requests()
	if body := reqs[len(reqs)-1].Body; strings.Contains(body, "kind:md") || !strings.Contains(body, "what did we decide about pricing") {
		t.Fatalf("prompt: %s", body)
	}
	checkWidth(t, screen, 80)

	// A question with no filter has no line.
	h.ask("what did we decide about pricing")
	if !h.app.filters.Empty() || h.app.transcriptHeight() != 20 || strings.Contains(h.screen(), "filters:") {
		t.Fatalf("a filter line with no filter:\n%s", h.screen())
	}

	// A refused question clears the line and says why, without calling the
	// model.
	for _, c := range []struct{ q, says string }{
		{"kind:doc pricing", `The filter kind:"doc" cannot be used`},
		{"folder:projects kind:md", "Add a question after the filters"},
	} {
		h.ask("kind:md pricing")
		if h.app.filters.Empty() {
			t.Fatal("no filter before the refused question")
		}
		calls := srv.Count("/api/chat")
		ex = h.ask(c.q)
		screen = h.screen()
		if !h.app.filters.Empty() || strings.Contains(screen, "filters:") {
			t.Fatalf("%q left the line:\n%s", c.q, screen)
		}
		flat := strings.Join(strings.Fields(strings.NewReplacer("│", " ", "█", " ").Replace(screen)), " ")
		if !strings.Contains(flat, c.says) || strings.Contains(screen, "The search failed") {
			t.Fatalf("%q: screen:\n%s", c.q, screen)
		}
		if ex.question != c.q || srv.Count("/api/chat") != calls || ex.body != bodyRefused {
			t.Fatalf("%q: question %q, body %v, model called", c.q, ex.question, ex.body)
		}
	}
	// A refused question is not part of the conversation the model is
	// given, and a filter from an earlier turn never reaches it.
	h.ask("and what does it cost")
	reqs = srv.Requests()
	body := reqs[len(reqs)-1].Body
	for _, s := range []string{"kind:", "folder:", "The notes do not cover that"} {
		if strings.Contains(body, s) {
			t.Fatalf("the prompt holds %q: %s", s, body)
		}
	}
	if !strings.Contains(body, `"content":"pricing"`) {
		t.Fatalf("the earlier filtered question is not in the history as its words: %s", body)
	}
}

// The field is copied from the search result in onRetrieved, cleared when a
// question starts, and shown escaped.
func TestFilterFieldFollowsTheResult(t *testing.T) {
	a := New(Env{})
	a.w, a.h = 60, 20
	f := index.Filter{Folders: []string{"a b"}, Headings: []string{"\x1b[2Jx"}}
	a.onRetrieved(&exchange{}, ask.Event{Kind: ask.Retrieved, Result: search.Result{Filters: f}})
	if !reflect.DeepEqual(a.filters, f) || a.transcriptHeight() != 15 {
		t.Fatalf("filters %+v, height %d", a.filters, a.transcriptHeight())
	}
	line := a.filterLine()
	if strings.Contains(line, "\x1b[2J") || !strings.Contains(plain(line), `folder:"a b"`) || width(plain(line)) > 60 {
		t.Fatalf("line %q", line)
	}
	// A long filter is cut to the width.
	a.filters = index.Filter{Folders: []string{strings.Repeat("x", 200)}}
	if width(plain(a.filterLine())) > 60 {
		t.Fatalf("line of %d columns", width(plain(a.filterLine())))
	}
	// A question that starts clears it, before anything is searched.
	a.engine = &search.Engine{}
	a.filters = f
	a.ask("kind:doc pricing")
	if !a.filters.Empty() {
		t.Fatalf("filters %+v after a question started", a.filters)
	}
	a.cancelAsk()
}
