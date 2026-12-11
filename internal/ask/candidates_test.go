package ask_test

import (
	"context"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/ask"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/search"
)

// passage is one passage of a file, in a section of its own.
func passage(id int64, path string, score float64) search.Hit {
	return search.Hit{Score: score, InKeyword: true, Hit: index.Hit{
		ChunkID: id, Path: path, Kind: "markdown", SectionID: id, SectionHeading: fmt.Sprintf("Part %d", id),
		Text: fmt.Sprintf("passage %d of %s\n", id, path), HeadingPath: fmt.Sprintf("Part %d", id),
		FirstLine: int(10 * id), LastLine: int(10*id + 4),
	}}
}

// organisation is the result of a search over one long page and two short
// ones: the fused order puts four passages of the page first, so the file
// cap keeps three and sets aside the fourth, the one that holds the answer.
func organisation() search.Result {
	candidates := []search.Hit{
		passage(1, "org.md", 0.060), passage(2, "org.md", 0.055), passage(3, "org.md", 0.050),
		passage(4, "org.md", 0.045), // the table: past the file cap
		passage(5, "other.md", 0.040), passage(6, "third.md", 0.035), passage(7, "org.md", 0.030),
	}
	kept, dropped := search.Cap(candidates)
	return search.Result{Hits: kept, Dropped: dropped, Candidates: candidates, Mode: search.ModeHybrid}
}

func chunkIDs(hits []search.Hit) []int64 {
	out := make([]int64, len(hits))
	for i, h := range hits {
		out[i] = h.ChunkID
	}
	return out
}

// conversation-aware-retrieval 4.2: the model orders the candidates before
// the caps, and the caps apply to its order. A passage the fused order put
// past the file cap becomes a source, and one that was kept is set aside.
func TestACappedPassageMovesIn(t *testing.T) {
	res := organisation()
	if got := chunkIDs(res.Hits); !reflect.DeepEqual(got, []int64{1, 2, 3, 5, 6}) {
		t.Fatalf("the fixture's capped order is %v", got)
	}
	s := &fakeSearcher{res: res}
	// The model puts the table first and the third passage of the page last.
	chat := &stagedChat{ranking: []string{"[4,1,2,5,6,7,3]"}}
	chat.tokens = []string{"The chairman is named in the table [1]."}
	rec := &recorder{}
	out := rerank(s, chat, nil).Answer(context.Background(), question("who is the chairman?"), rec.emit)
	wantKind(t, out, ask.Answered)
	if !out.Reranked || out.RerankNotice != "" {
		t.Fatalf("reranked %v, notice %q", out.Reranked, out.RerankNotice)
	}
	// Every candidate was shown to the model, in the fused order.
	sent := chat.rankMessages[1].Content
	if strings.Count(sent, "<passage number=") != len(res.Candidates) || !strings.Contains(sent, "<passage number=\"4\" section=\"Part 4\">\npassage 4 of org.md") {
		t.Fatalf("the request:\n%s", sent)
	}
	ev := rec.events[0]
	// The sources are the first passages of the model's order that pass the
	// caps, in that order: 4, 1, 2 fill the page's share; 7 and 3 are over.
	if got := chunkIDs(ev.Result.Hits); !reflect.DeepEqual(got, []int64{4, 1, 2, 5, 6}) {
		t.Fatalf("sources %v", got)
	}
	if got := chunkIDs(ev.Result.Dropped); !reflect.DeepEqual(got, []int64{7, 3}) {
		t.Fatalf("set aside %v", got)
	}
	if len(ev.Dropped) != 0 || ev.Result.Candidates != nil {
		t.Fatalf("the budget dropped %v; candidates reported: %v", chunkIDs(ev.Dropped), chunkIDs(ev.Result.Candidates))
	}
	// The candidates travel beside the result as the search fused them,
	// before the model ordered them: what a measurement of retrieval reads.
	if got := chunkIDs(ev.Candidates); !reflect.DeepEqual(got, []int64{1, 2, 3, 4, 5, 6, 7}) {
		t.Fatalf("the event's candidates are %v", got)
	}
	// Source 1 of the prompt, and of the citation, is the table.
	if got := sourceOrder(t, chat.messages); !reflect.DeepEqual(got, []string{"org.md", "org.md", "org.md", "other.md", "third.md"}) {
		t.Fatalf("prompt order %v", got)
	}
	if !strings.Contains(chat.messages[len(chat.messages)-1].Content, `<source number="1" file="org.md" location="lines 40-44"`) {
		t.Fatalf("the table is not source 1:\n%s", chat.messages[len(chat.messages)-1].Content)
	}
	if !reflect.DeepEqual(out.Citations.Cited, []int{1}) || out.Cost.Used != 5 {
		t.Fatalf("citations %+v, cost %+v", out.Citations, out.Cost)
	}
	// The searcher's result was not changed.
	if got := chunkIDs(s.res.Candidates); !reflect.DeepEqual(got, []int64{1, 2, 3, 4, 5, 6, 7}) {
		t.Fatalf("the searcher's candidates are now %v", got)
	}
}

// With the caps applied before the model orders, as they were, the table is
// not among the passages the model sees, and it cannot be a source: the
// regression this change fixes.
func TestTheCapsBeforeTheRerankLoseTheTable(t *testing.T) {
	res := organisation()
	res.Candidates = nil // a searcher that offers only its capped sources
	chat := &stagedChat{reverse: true}
	chat.tokens = []string{"Nothing names a chairman."}
	rec := &recorder{}
	out := rerank(&fakeSearcher{res: res}, chat, nil).Answer(context.Background(), question("who is the chairman?"), rec.emit)
	wantKind(t, out, ask.Answered)
	for _, h := range rec.events[0].Result.Hits {
		if h.ChunkID == 4 {
			t.Fatal("the table is a source without the candidates")
		}
	}
	if strings.Contains(chat.rankMessages[1].Content, "passage 4 of org.md") {
		t.Fatal("the table was shown to the model without the candidates")
	}
}

// When the call does not return an order, the sources are the ones the
// search chose: the fused order, capped. The outcome carries the reason.
func TestTheFallbackCapsTheFusedOrder(t *testing.T) {
	for name, c := range map[string]struct {
		chat *stagedChat
		code string
	}{
		"unreadable": {&stagedChat{ranking: []string{"the fourth one, definitely"}}, ask.RerankUnreadable},
		"incomplete": {&stagedChat{ranking: []string{"[4,1,2]"}}, ask.RerankUnreadable},
		"failed":     {&stagedChat{rankErr: fmt.Errorf("boom")}, ask.RerankFailed},
		"timeout":    {&stagedChat{hang: true}, ask.RerankTimeout},
	} {
		t.Run(name, func(t *testing.T) {
			if c.code == ask.RerankTimeout {
				defer ask.SetRerankLimitForTest(20_000_000)() // 20ms
			}
			res := organisation()
			c.chat.tokens = []string{"An answer [1]."}
			rec := &recorder{}
			out := rerank(&fakeSearcher{res: res}, c.chat, nil).Answer(context.Background(), question("who is the chairman?"), rec.emit)
			wantKind(t, out, ask.Answered)
			if out.Reranked || out.RerankNotice != c.code || rec.events[0].RerankNotice != c.code {
				t.Fatalf("reranked %v, notice %q", out.Reranked, out.RerankNotice)
			}
			ev := rec.events[0]
			if !reflect.DeepEqual(chunkIDs(ev.Result.Hits), chunkIDs(res.Hits)) || !reflect.DeepEqual(chunkIDs(ev.Result.Dropped), chunkIDs(res.Dropped)) {
				t.Fatalf("sources %v, set aside %v", chunkIDs(ev.Result.Hits), chunkIDs(ev.Result.Dropped))
			}
			if ev.Result.Candidates != nil {
				t.Fatal("the candidates were reported")
			}
		})
	}
}

// Re-ranking that is off uses the search's sources, and no call is made.
func TestRerankOffUsesTheSearchSources(t *testing.T) {
	res := organisation()
	chat := &stagedChat{ranking: []string{"[4,1,2,5,6,7,3]"}}
	chat.tokens = []string{"An answer [1]."}
	rec := &recorder{}
	out := ask.New(&fakeSearcher{res: res}, chat, ask.Options{}).Answer(context.Background(), question("who is the chairman?"), rec.emit)
	wantKind(t, out, ask.Answered)
	if chat.rankCalls != 0 || out.Reranked || out.RerankNotice != "" {
		t.Fatalf("%d calls, reranked %v, notice %q", chat.rankCalls, out.Reranked, out.RerankNotice)
	}
	if got := chunkIDs(rec.events[0].Result.Hits); !reflect.DeepEqual(got, chunkIDs(res.Hits)) || rec.events[0].Result.Candidates != nil {
		t.Fatalf("sources %v", got)
	}
}

// Without a chat model the passages shown are the search's sources: capped,
// and never the uncapped candidates.
func TestNoModelListsTheCappedSources(t *testing.T) {
	// Twenty candidates, of which the search returned its six.
	var candidates []search.Hit
	for i := 1; i <= llm.MaxRerankPassages; i++ {
		candidates = append(candidates, passage(int64(i), fmt.Sprintf("n%d.md", i%7), 1/float64(60+i)))
	}
	kept, dropped := search.Cap(candidates)
	const topK = 6
	res := search.Result{Hits: kept[:topK], Dropped: dropped, Candidates: candidates, Mode: search.ModeKeyword}
	for _, on := range []bool{false, true} {
		rec := &recorder{}
		out := ask.New(&fakeSearcher{res: res}, nil, ask.Options{Rerank: on}).Answer(context.Background(), question("anything"), rec.emit)
		wantKind(t, out, ask.NoModel)
		ev := rec.events[0]
		if len(rec.events) != 1 || len(ev.Result.Hits) != topK || !reflect.DeepEqual(chunkIDs(ev.Result.Hits), chunkIDs(kept[:topK])) {
			t.Fatalf("rerank %v: %d events, hits %v", on, len(rec.events), chunkIDs(ev.Result.Hits))
		}
		if ev.Result.Candidates != nil || len(ev.Dropped) != 0 || out.Reranked || out.RerankNotice != "" {
			t.Fatalf("rerank %v: candidates %d, budget-dropped %d, outcome %+v", on, len(ev.Result.Candidates), len(ev.Dropped), out)
		}
		perFile := map[string]int{}
		for _, h := range ev.Result.Hits {
			if perFile[h.Path]++; perFile[h.Path] > search.MaxPerFile {
				t.Fatalf("rerank %v: %s has more than its share", on, h.Path)
			}
		}
	}
	// Nothing found: the candidates are not reported either.
	rec := &recorder{}
	out := ask.New(&fakeSearcher{res: search.Result{Mode: search.ModeKeyword}}, nil, ask.Options{}).Answer(context.Background(), question("anything"), rec.emit)
	wantKind(t, out, ask.NoPassages)
	if rec.events[0].Result.Candidates != nil {
		t.Fatal("candidates on an empty result")
	}
}

// The sources of a re-ranked order are at most the TopK of the search.
func TestRerankedSourcesAreAtMostTopK(t *testing.T) {
	var candidates []search.Hit
	for i := 1; i <= 12; i++ {
		candidates = append(candidates, passage(int64(i), fmt.Sprintf("n%d.md", i), 1/float64(60+i)))
	}
	res := search.Result{Hits: candidates[:6], Candidates: candidates, Mode: search.ModeKeyword}
	chat := &stagedChat{reverse: true}
	chat.tokens, chat.window = []string{"An answer [1]."}, 100_000
	rec := &recorder{}
	svc := ask.New(&fakeSearcher{res: res}, chat, ask.Options{Rerank: true})
	out := svc.Answer(context.Background(), question("anything"), rec.emit)
	wantKind(t, out, ask.Answered)
	got := chunkIDs(rec.events[0].Result.Hits)
	if len(got) != 6 || got[0] != 12 || !out.Reranked {
		t.Fatalf("sources %v", got)
	}
	// The candidates of a search are as many as one call orders.
	if search.MaxCandidates != llm.MaxRerankPassages {
		t.Fatalf("a search returns %d candidates and a call orders %d", search.MaxCandidates, llm.MaxRerankPassages)
	}
}

// A window too small for every candidate: the call orders the ones that
// fit, the rest keep the fused order behind them, and the caps then apply.
func TestASmallWindowOrdersTheCandidatesThatFit(t *testing.T) {
	var candidates []search.Hit
	for i := 1; i <= 10; i++ {
		h := passage(int64(i), fmt.Sprintf("n%d.md", i), 1/float64(60+i))
		h.Text = strings.Repeat(string(rune('a'+i)), 600) + "\n"
		candidates = append(candidates, h)
	}
	res := search.Result{Hits: candidates[:6], Candidates: candidates, Mode: search.ModeKeyword}
	chat := &stagedChat{reverse: true}
	chat.tokens, chat.window = []string{"An answer [1]."}, 1400
	rec := &recorder{}
	out := rerank(&fakeSearcher{res: res}, chat, nil).Answer(context.Background(), question("q"), rec.emit)
	if chat.rankCalls != 1 || !out.Reranked || out.RerankNotice != "" {
		t.Fatalf("%d calls, reranked %v, notice %q", chat.rankCalls, out.Reranked, out.RerankNotice)
	}
	sent := strings.Count(chat.rankMessages[1].Content, "<passage number=")
	if sent < 2 || sent >= len(candidates) || !llm.RerankFits(chat.rankMessages, chat.Budget()) {
		t.Fatalf("%d of %d candidates were sent", sent, len(candidates))
	}
	// The first source is the last candidate that fit, and the first one
	// that did not fit follows the ones that did.
	got := chunkIDs(append(append([]search.Hit(nil), rec.events[0].Result.Hits...), rec.events[0].Dropped...))
	for i, id := range got {
		want := int64(i + 1)
		if i < sent {
			want = int64(sent - i)
		}
		if id != want {
			t.Fatalf("position %d holds %d, want %d (sent %d): %v", i, id, want, sent, got)
		}
	}
	if len(got) != 6 {
		t.Fatalf("%d sources and budget-dropped passages, want the search's TopK of 6: %v", len(got), got)
	}
}

// The previous questions reach the search as the last two, newest first,
// once each, with their filters taken out; the filter of the question is the
// only one applied.
func TestTheRetrievalQueryCarriesTwoPreviousQuestions(t *testing.T) {
	for _, c := range []struct {
		question string
		previous []string
		want     string
	}{
		{"what is ikagai?", nil, "what is ikagai?"},
		{"who is the chairman?", []string{"what is ikagai?"}, "who is the chairman? what is ikagai?"},
		{"and the secretary?", []string{"who is the chairman?", "what is ikagai?"}, "and the secretary? who is the chairman? what is ikagai?"},
		// Older turns than two are not used.
		{"and the treasurer?", []string{"and the secretary?", "who is the chairman?", "what is ikagai?"}, "and the treasurer? and the secretary? who is the chairman?"},
		// A repeated question is searched once.
		{"who is the chairman?", []string{"who is the chairman?", "what is ikagai?"}, "who is the chairman? what is ikagai?"},
		{"and the secretary?", []string{"what is ikagai?", "What is  Ikagai?"}, "and the secretary? what is ikagai?"},
		// The filters of earlier questions are taken out and not applied.
		{"kind:md and the secretary?", []string{"folder:Web who is the chairman?", "after:2026-01-01 what is ikagai?"}, "and the secretary? who is the chairman? what is ikagai?"},
		// An earlier question that does not parse is used as typed, as
		// before, and counts as one of the two.
		{"and the secretary?", []string{"kind:md", "what is ikagai?", "older"}, "and the secretary? kind:md what is ikagai?"},
		// An empty earlier question is not one of the two.
		{"and the secretary?", []string{" ", "what is ikagai?", "older"}, "and the secretary? what is ikagai? older"},
	} {
		s := found(1)
		run(context.Background(), s, nil, ask.Request{Question: c.question, Previous: c.previous})
		if len(s.queries) != 1 || s.queries[0] != c.want {
			t.Errorf("%q after %q: searched %q, want %q", c.question, c.previous, s.queries, c.want)
		}
		wantFilter := index.Filter{}
		if strings.HasPrefix(c.question, "kind:md") {
			wantFilter.Kinds = []string{"markdown"}
		}
		if !reflect.DeepEqual(s.filters[0], wantFilter) {
			t.Errorf("%q: filter %+v", c.question, s.filters[0])
		}
	}
}

// One long file fills every candidate. The search reached past them for the
// passages of other files; a re-ranked question keeps those, behind the
// candidates the model ordered, and has as many sources as the search gave.
func TestRerankKeepsTheSourcesBeyondTheCandidates(t *testing.T) {
	var candidates []search.Hit
	for i := 1; i <= llm.MaxRerankPassages; i++ {
		candidates = append(candidates, passage(int64(i), "long.md", 1/float64(60+i)))
	}
	deeper := []search.Hit{passage(101, "a.md", 0.004), passage(102, "b.md", 0.003), passage(103, "c.md", 0.002)}
	hits := append(append([]search.Hit(nil), candidates[:search.MaxPerFile]...), deeper...)
	res := search.Result{Hits: hits, Dropped: candidates[search.MaxPerFile:], Candidates: candidates, Mode: search.ModeKeyword}
	chat := &stagedChat{reverse: true}
	chat.tokens, chat.window = []string{"An answer [1]."}, 100_000
	rec := &recorder{}
	out := rerank(&fakeSearcher{res: res}, chat, nil).Answer(context.Background(), question("q"), rec.emit)
	wantKind(t, out, ask.Answered)
	if !out.Reranked {
		t.Fatalf("outcome %+v", out)
	}
	// Only the candidates were shown to the model.
	if got := strings.Count(chat.rankMessages[1].Content, "<passage number="); got != llm.MaxRerankPassages {
		t.Fatalf("%d passages were sent", got)
	}
	// The model's first three of the long file, then the other files.
	if got := chunkIDs(rec.events[0].Result.Hits); !reflect.DeepEqual(got, []int64{20, 19, 18, 101, 102, 103}) {
		t.Fatalf("sources %v", got)
	}
	if got := len(rec.events[0].Result.Dropped); got != llm.MaxRerankPassages-search.MaxPerFile {
		t.Fatalf("%d passages set aside", got)
	}
	// The searcher's slices were not written to.
	if len(res.Candidates) != llm.MaxRerankPassages || res.Candidates[0].ChunkID != 1 || res.Hits[3].ChunkID != 101 {
		t.Fatal("the searcher's result was changed")
	}
	if got := chunkIDs(rec.events[0].Candidates); len(got) != llm.MaxRerankPassages || got[0] != 1 {
		t.Fatalf("the event's candidates are %v", got)
	}
}
