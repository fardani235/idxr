package ask_test

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/ask"
	"idxr/internal/llm"
	"idxr/internal/search"
)

// noFilterText fails when a message sent to a model holds a filter.
func noFilterText(t *testing.T, what string, messages []llm.Message) {
	t.Helper()
	if len(messages) == 0 {
		t.Fatalf("no %s messages", what)
	}
	for _, m := range messages {
		for _, f := range []string{"folder:", "kind:", "heading:", "after:", "before:", "secret-folder"} {
			if strings.Contains(m.Content, f) {
				t.Fatalf("the %s call saw %q:\n%s", what, f, m.Content)
			}
		}
	}
}

// query-filters 4.1: the filter is taken out before the search, applied by
// it, carried in the event and the outcome, and seen by no model.
func TestFiltersAreParsedBeforeTheSearch(t *testing.T) {
	s := found(3)
	chat := &stagedChat{fakeChat: fakeChat{tokens: []string{"Ten dollars [1]."}}, ranking: []string{"[2, 1, 3]"}}
	rec := &recorder{}
	req := ask.Request{
		Question: "folder:secret-folder kind:md what is the price",
		Previous: []string{"heading:x after:2026-01-01 the pricing floor"},
		History: []llm.Exchange{
			{Question: "before:2026-02-01 folder:secret-folder who decided", Answer: "Ana did [1]."},
			{Question: "kind:doc what about this", Answer: "Nothing."},
		},
	}
	out := rerank(s, chat, nil).Answer(context.Background(), req, rec.emit)
	wantKind(t, out, ask.Answered)

	// The search got the clean text of the question and of the one before,
	// and the current question's filter only.
	if want := []string{"what is the price the pricing floor"}; !reflect.DeepEqual(s.queries, want) {
		t.Fatalf("queries %q, want %q", s.queries, want)
	}
	f := s.filters[0]
	if !reflect.DeepEqual(f.Folders, []string{"secret-folder"}) || !reflect.DeepEqual(f.Kinds, []string{"markdown"}) ||
		len(f.Headings) != 0 || !f.After.IsZero() {
		t.Fatalf("filter %+v", f)
	}
	// The event and the outcome carry it, even from a searcher that does
	// not set it.
	if !reflect.DeepEqual(rec.events[0].Result.Filters, f) || !reflect.DeepEqual(out.Filters, f) {
		t.Fatalf("event %+v, outcome %+v", rec.events[0].Result.Filters, out.Filters)
	}

	// Neither the re-ranking call nor the answer saw a valid filter.
	if chat.rankCalls != 1 {
		t.Fatalf("rank calls %d", chat.rankCalls)
	}
	noFilterText(t, "re-ranking", chat.rankMessages)
	if !strings.Contains(chat.rankMessages[len(chat.rankMessages)-1].Content, "what is the price") {
		t.Fatalf("the re-ranking call lost the question")
	}
	// An invalid filter in the history is text the user wrote; it stays.
	var kept bool
	scrubbed := make([]llm.Message, len(chat.messages))
	for i, m := range chat.messages {
		if strings.Contains(m.Content, "kind:doc what about this") {
			kept = true
			m.Content = strings.ReplaceAll(m.Content, "kind:doc", "")
		}
		scrubbed[i] = m
	}
	if !kept {
		t.Fatalf("the unparsed history question was dropped")
	}
	noFilterText(t, "answer", scrubbed)
	last := chat.messages[len(chat.messages)-1].Content
	if !strings.Contains(last, "what is the price") {
		t.Fatalf("the prompt lost the question:\n%s", last)
	}
	// The caller's history is not changed.
	if req.History[0].Question != "before:2026-02-01 folder:secret-folder who decided" {
		t.Fatalf("history changed: %q", req.History[0].Question)
	}
}

// A previous question that does not parse is used as typed: it cannot stop
// the current question, and its words still help the search.
func TestAPreviousQuestionThatDoesNotParse(t *testing.T) {
	s := found(1)
	out, _ := run(context.Background(), s, &fakeChat{tokens: []string{"Yes [1]."}},
		ask.Request{Question: "folder:notes and the floor", Previous: []string{"kind:doc pricing"}})
	wantKind(t, out, ask.Answered)
	if want := []string{"and the floor kind:doc pricing"}; !reflect.DeepEqual(s.queries, want) {
		t.Fatalf("queries %q", s.queries)
	}
	if !reflect.DeepEqual(s.filters[0].Folders, []string{"notes"}) {
		t.Fatalf("filter %+v", s.filters[0])
	}
}

// An invalid filter, or filters alone, ends the question before any search
// or model call, with the FilterError.
func TestAnInvalidFilterStopsBeforeAnyCall(t *testing.T) {
	for _, q := range []string{"kind:doc pricing", "after:yesterday pricing", "folder:notes kind:md", `folder:"open pricing`} {
		s := found(2)
		chat := &stagedChat{fakeChat: fakeChat{tokens: []string{"x"}}, ranking: []string{"[1, 2]"}}
		rec := &recorder{}
		out := rerank(s, chat, nil).Answer(context.Background(), question(q), rec.emit)
		wantKind(t, out, ask.SearchFailed)
		var ferr *search.FilterError
		if !errors.As(out.Err, &ferr) {
			t.Fatalf("%q: %v", q, out.Err)
		}
		if len(s.queries) != 0 || chat.calls != 0 || chat.rankCalls != 0 || len(rec.events) != 0 {
			t.Fatalf("%q: searched %d, answered %d, ranked %d, events %d", q, len(s.queries), chat.calls, chat.rankCalls, len(rec.events))
		}
		if !out.Filters.Empty() {
			t.Fatalf("%q: filters %+v", q, out.Filters)
		}
	}
}

// The filter is in every outcome after the search: no passages, no model.
func TestOutcomesCarryTheFilter(t *testing.T) {
	out, rec := run(context.Background(), found(0), &fakeChat{}, question("kind:pdf pricing"))
	wantKind(t, out, ask.NoPassages)
	if !reflect.DeepEqual(out.Filters.Kinds, []string{"pdf"}) || !reflect.DeepEqual(rec.events[0].Result.Filters.Kinds, []string{"pdf"}) {
		t.Fatalf("%+v", out.Filters)
	}
	out, _ = run(context.Background(), found(2), nil, question("kind:pdf pricing"))
	wantKind(t, out, ask.NoModel)
	if !reflect.DeepEqual(out.Filters.Kinds, []string{"pdf"}) {
		t.Fatalf("%+v", out.Filters)
	}
	out, _ = run(context.Background(), found(1), &fakeChat{tokens: []string{"a [1]"}}, question("pricing"))
	if !out.Filters.Empty() {
		t.Fatalf("%+v", out.Filters)
	}
}
