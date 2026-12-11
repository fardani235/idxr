package conversation

import (
	"errors"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/ask"
	"idxr/internal/llm"
	"idxr/internal/search"
)

func hit(path string, first, last, page int, heading, text string) search.Hit {
	var h search.Hit
	h.Path, h.Kind, h.FirstLine, h.LastLine, h.Page, h.HeadingPath, h.Text = path, "markdown", first, last, page, heading, text
	if page > 0 {
		h.Kind = "pdf"
	}
	return h
}

var threeHits = []search.Hit{
	hit("pricing.md", 5, 10, 0, "Pricing / Decision", "PASSAGE-ONE we decided on usage tiers"),
	hit("deploy.md", 7, 7, 0, "", "PASSAGE-TWO rollback"),
	hit("paper.pdf", 0, 0, 3, "", "PASSAGE-THREE tiers are common"),
}

var cost = llm.Cost{System: 100, Question: 20, Sources: 500, Prompt: 665, Context: 8192, Answer: 2048, Used: 3, Dropped: 2, Estimated: true}

// build is what both askers do with an outcome: settle it, then build the
// stored exchange.
func build(out ask.Outcome, hits []search.Hit, note, model string) Exchange {
	st := Settle(out, len(hits))
	f := Finished{Question: "the question", Body: st.Body, Answer: st.Text, Note: note, Partial: st.Partial,
		Cost: out.Cost, Hits: hits, Cited: st.Cited, At: at}
	if st.Body == Prose {
		f.Model, f.Origin = model, "local"
	}
	return f.Build()
}

// noPassageText fails when the exchange holds any of the passage text: only
// the place of a source is stored.
func noPassageText(t *testing.T, e Exchange) {
	t.Helper()
	all := e.Question + e.Answer + e.Note + e.Model + e.Origin
	for _, c := range e.Citations {
		all += c.Path + c.Kind + c.Heading
	}
	if strings.Contains(all, "PASSAGE-") {
		t.Fatalf("the exchange holds passage text: %+v", e)
	}
}

func TestBuildProse(t *testing.T) {
	out := ask.Outcome{Kind: ask.Answered, Cost: cost,
		Citations: llm.Citations{Text: "Usage tiers [1], as the paper says [3].", Cited: []int{1, 3}}}
	e := build(out, threeHits, "", "qwen-test")
	want := Exchange{Question: "the question", Answer: "Usage tiers [1], as the paper says [3].", Body: Prose,
		Model: "qwen-test", Origin: "local", At: at, Cost: Cost{Prompt: 665, Context: 8192, Answer: 2048, Used: 3, Dropped: 2},
		Citations: []Citation{
			{Number: 1, Path: "pricing.md", Kind: "markdown", FirstLine: 5, LastLine: 10, Heading: "Pricing / Decision"},
			{Number: 3, Path: "paper.pdf", Kind: "pdf", Page: 3},
		}}
	if !reflect.DeepEqual(e, want) {
		t.Fatalf("exchange:\n%+v\nwant:\n%+v", e, want)
	}
	if !e.Whole() {
		t.Fatal("a whole answer is not whole")
	}
	noPassageText(t, e)
	// The stored cost reads back as the prompt cost, marked as an estimate.
	if got := e.Cost.LLMCost(); got.Prompt != 665 || got.Context != 8192 || got.Used != 3 || got.Dropped != 2 || !got.Estimated {
		t.Fatalf("cost %+v", got)
	}
	if h := e.Citations[0].Hit(); h.Path != "pricing.md" || h.Locator() != "lines 5-10" || h.HeadingPath != "Pricing / Decision" || h.Text != "" {
		t.Fatalf("hit %+v", h)
	}
}

func TestBuildProseThatCitesNothingListsEverySource(t *testing.T) {
	out := ask.Outcome{Kind: ask.Answered, Cost: cost, Citations: llm.Citations{Text: "Tiers, I think."}}
	e := build(out, threeHits, "", "qwen-test")
	if e.Body != Prose || len(e.Citations) != 3 || e.Citations[1].Path != "deploy.md" || e.Citations[1].Locator() != "line 7" {
		t.Fatalf("exchange %+v", e)
	}
	noPassageText(t, e)
}

func TestBuildPassages(t *testing.T) {
	// No model: every passage found is listed, there is no answer text, and
	// no prompt was built, so there is no cost.
	e := build(ask.Outcome{Kind: ask.NoModel}, threeHits, "No chat model is configured.", "unused")
	if e.Body != Passages || e.Answer != "" || e.Model != "" || e.Origin != "" || len(e.Citations) != 3 || e.Cost != (Cost{}) ||
		e.Note != "No chat model is configured." || e.Partial || e.Whole() {
		t.Fatalf("exchange %+v", e)
	}
	noPassageText(t, e)
}

func TestBuildAModelFailure(t *testing.T) {
	for name, out := range map[string]ask.Outcome{
		"failed": {Kind: ask.ModelFailed, Err: errors.New("connection refused"), Cost: cost},
		"empty":  {Kind: ask.ModelEmpty, Cost: cost},
	} {
		t.Run(name, func(t *testing.T) {
			e := build(out, threeHits, "The chat model failed (connection refused).", "qwen-test")
			if e.Body != Passages || e.Answer != "" || e.Model != "" || len(e.Citations) != 3 || e.Cost.Prompt != 665 || e.Whole() {
				t.Fatalf("exchange %+v", e)
			}
			noPassageText(t, e)
		})
	}
}

func TestBuildRefused(t *testing.T) {
	_, _, err := search.Parse("kind:spreadsheet what was decided")
	if err == nil {
		t.Fatal("the filter was accepted")
	}
	st := Settle(ask.Outcome{Kind: ask.SearchFailed, Err: err}, 0)
	if st.Body != Refused || st.Refused == nil {
		t.Fatalf("settled %+v", st)
	}
	e := Finished{Question: "kind:spreadsheet what was decided", Body: st.Body, Answer: "never kept", Note: st.Refused.Error(), At: at}.Build()
	if e.Body != Refused || e.Answer != "" || e.Note == "" || len(e.Citations) != 0 || e.Whole() {
		t.Fatalf("exchange %+v", e)
	}
	// A search that failed for another reason is not a refusal.
	if st := Settle(ask.Outcome{Kind: ask.SearchFailed, Err: errors.New("disk")}, 0); st.Body != Nothing || st.Refused != nil {
		t.Fatalf("settled %+v", st)
	}
	if st := Settle(ask.Outcome{Kind: ask.NoPassages}, 0); st.Body != Nothing || len(st.Cited) != 0 {
		t.Fatalf("settled %+v", st)
	}
}

func TestBuildNoRoom(t *testing.T) {
	small := llm.Cost{Prompt: 900, Context: 1024, Answer: 512, Dropped: 3}
	e := build(ask.Outcome{Kind: ask.NoRoom, Cost: small}, nil, "The window is too small.", "qwen-test")
	if e.Body != NoRoom || e.Answer != "" || len(e.Citations) != 0 || e.Model != "" ||
		e.Cost != (Cost{Prompt: 900, Context: 1024, Answer: 512, Dropped: 3}) || e.Whole() {
		t.Fatalf("exchange %+v", e)
	}
}

func TestBuildAPartialAnswer(t *testing.T) {
	stopped := ask.Interrupted("Usage tiers [2] and [9]", 3)
	stopped.Cost = cost
	for name, out := range map[string]ask.Outcome{
		"stopped": stopped,
		"cut off": {Kind: ask.Answered, TooLong: true, Cost: cost, Citations: llm.Citations{Text: "Usage tiers [2]", Cited: []int{2}}},
		"broken":  {Kind: ask.Answered, Err: errors.New("stream closed"), Cost: cost, Citations: llm.Citations{Text: "Usage tiers [2]", Cited: []int{2}}},
	} {
		t.Run(name, func(t *testing.T) {
			e := build(out, threeHits, "Stopped. The text above is partial.", "qwen-test")
			if e.Body != Prose || !e.Partial || !strings.HasPrefix(e.Answer, "Usage tiers [2]") || e.Model != "qwen-test" ||
				len(e.Citations) != 1 || e.Citations[0].Number != 2 || e.Whole() {
				t.Fatalf("exchange %+v", e)
			}
			noPassageText(t, e)
		})
	}
	// Stopped before anything was found: still a partial exchange.
	e := build(ask.Interrupted("", 0), nil, "Stopped.", "qwen-test")
	if e.Body != Prose || !e.Partial || e.Answer != "" || len(e.Citations) != 0 || e.Whole() {
		t.Fatalf("exchange %+v", e)
	}
}

func TestBuildIgnoresANumberWithNoSource(t *testing.T) {
	e := Finished{Question: "q", Body: Prose, Answer: "a", Hits: threeHits, Cited: []int{0, 2, 9, -1, 2}}.Build()
	if len(e.Citations) != 1 || e.Citations[0].Number != 2 {
		t.Fatalf("citations %+v", e.Citations)
	}
}

func TestConversation(t *testing.T) {
	if h, p := Conversation(nil); h != nil || p != nil {
		t.Fatalf("%v, %q", h, p)
	}
	exs := []Exchange{
		{Question: "q1", Answer: "a1", Body: Prose},
		{Question: "q2", Body: Nothing},
		{Question: "q3", Body: Passages},
		{Question: "q4", Body: Refused},
		{Question: "q5", Body: NoRoom},
		{Question: "q6", Answer: "half", Body: Prose, Partial: true},
		{Question: "  and why?  ", Body: Refused},
	}
	history, previous := Conversation(exs)
	want := []llm.Exchange{{Question: "q1", Answer: "a1"}, {Question: "q2", Answer: NothingAnswer}, {Question: "q6", Answer: "half"}}
	// The last two questions asked, newest first, whatever they ended as.
	if !reflect.DeepEqual(history, want) || !reflect.DeepEqual(previous, []string{"and why?", "q6"}) {
		t.Fatalf("history %+v, previous %q", history, previous)
	}
	// One stored question gives one; an empty one is not a question.
	if _, p := Conversation(exs[:1]); !reflect.DeepEqual(p, []string{"q1"}) {
		t.Fatalf("previous %q", p)
	}
	if _, p := Conversation([]Exchange{{Question: "first"}, {Question: " \t"}, {Question: "third"}, {Question: ""}}); !reflect.DeepEqual(p, []string{"third", "first"}) {
		t.Fatalf("previous %q", p)
	}
	// Only the last eight exchanges are looked at, whatever they are.
	var long []Exchange
	for i := 0; i < 20; i++ {
		long = append(long, Exchange{Question: string(rune('a' + i)), Answer: "x", Body: Prose})
	}
	long = append(long, Exchange{Question: "refused", Body: Refused})
	history, previous = Conversation(long)
	if len(history) != HistoryTurns-1 || history[0].Question != "n" || !reflect.DeepEqual(previous, []string{"refused", "t"}) {
		t.Fatalf("history %+v, previous %q", history, previous)
	}
}

func TestBodySentences(t *testing.T) {
	for _, b := range []Body{Prose, Passages, Nothing, NoRoom, Refused} {
		if !b.Valid() || (b.Sentence() == "") != (b == Prose) {
			t.Errorf("%s: valid %v, sentence %q", b, b.Valid(), b.Sentence())
		}
	}
	if Body("x").Valid() || Body("").Valid() {
		t.Fatal("an unknown body is valid")
	}
}
