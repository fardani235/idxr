package tui

import (
	"fmt"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// sizedWorld is a local world whose chat model has the given context window
// set, with a model that answers with tokens.
func sizedWorld(t *testing.T, window int, tokens ...string) (*world, *llmtest.Server) {
	t.Helper()
	w, srv := localWorld(t, tokens...)
	w.configure(func(c *config.Config) {
		c.Local.URL = srv.URL
		c.Chat.Backend, c.Chat.LocalModel = config.ChatLocal, "qwen2.5-coder:3b"
		c.Chat.ContextTokens = window
	})
	return w, srv
}

// tightWindow is a context window that holds some of the passages the test
// questions retrieve and not all of them: 512 tokens are reserved, the rules
// and a short question take about 350, and each passage takes 60 to 100.
const tightWindow = 1024

// flat is a screen with its line breaks and indents removed, to look for a
// sentence that wraps.
func flat(screen string) string { return strings.Join(strings.Fields(screen), " ") }

// lastPrompt is the last message of the last chat request: the sources and
// the question as the model read them.
func lastPrompt(t *testing.T, srv *llmtest.Server) string {
	t.Helper()
	reqs := srv.Requests()
	for i := len(reqs) - 1; i >= 0; i-- {
		if reqs[i].Path == "/api/chat" {
			return reqs[i].Body
		}
	}
	t.Fatal("no chat request")
	return ""
}

// Token budgeting, task 4.2: an answer shows its prompt cost after the text
// and its other notes and above the rail, and names the count as an estimate.
func TestAnswerShowsItsPromptCost(t *testing.T) {
	needPdftotext(t)
	w, srv := localWorld(t)
	srv.ContextLength = 32768
	h := w.start(100, 40)
	h.untilChat()
	ex := h.ask("rollback of a deploy")
	c := ex.cost
	if c.Context != 32768 || c.Answer != 4096 || c.Used != len(ex.hits) || c.Dropped != 0 || !c.Estimated || c.Prompt <= 0 {
		t.Fatalf("cost %+v with %d hits", c, len(ex.hits))
	}
	line := fmt.Sprintf("· Prompt: about %s of 32,768 tokens; answer reserve 4,096; sources %d of %d.", grouped(c.Prompt), c.Used, c.Used)
	screen := h.screen()
	if !strings.Contains(screen, line) {
		t.Fatalf("screen lacks %q:\n%s", line, screen)
	}
	// It does not displace the answer or the rail: the answer is above it and
	// the sources are below it.
	answer, cost, rail := strings.Index(screen, "The notes cover this [1]."), strings.Index(screen, line), strings.Index(screen, "Sources\n")
	if answer < 0 || rail < 0 || !(answer < cost && cost < rail) {
		t.Fatalf("answer at %d, cost at %d, rail at %d:\n%s", answer, cost, rail, screen)
	}
	checkWidth(t, screen, 100)
	// The request asked for what the line says.
	if body := lastPrompt(t, srv); !strings.Contains(body, `"num_ctx":32768`) || !strings.Contains(body, `"num_predict":4096`) {
		t.Fatalf("request options: %s", body[len(body)-160:])
	}
	// The window was learned once, not once a question.
	h.ask("rollback of a deploy")
	if n := srv.Count("/api/show"); n != 1 {
		t.Fatalf("the local service was asked for the window %d times", n)
	}
}

// Token budgeting, task 3.2: a passage the prompt had no room for is not
// numbered, not shown in the rail, and cannot be opened; a marker that names
// it is removed as an unsupported reference; and the cost line counts it.
func TestDroppedSourcesAreNotShown(t *testing.T) {
	needPdftotext(t)
	// Find how many passages the question retrieves with room for all.
	w, _ := localWorld(t)
	h := w.start(100, 50)
	h.untilChat()
	all := h.ask("rollback of a deploy")
	total := len(all.hits)
	if total < 3 {
		t.Fatalf("the question retrieves %d passages; the test needs more", total)
	}

	// A window with room for some of them. The model cites the first, the
	// last one found, and one past the end.
	answer := fmt.Sprintf("Kept [1]. Dropped [%d]. Invented [%d].", total, total+3)
	w, srv := sizedWorld(t, tightWindow, answer)
	h = w.start(100, 50)
	h.untilChat()
	ex := h.ask("rollback of a deploy")
	used, dropped := ex.cost.Used, ex.cost.Dropped
	if used < 1 || dropped < 1 || used+dropped != total || len(ex.hits) != used {
		t.Fatalf("%d used and %d dropped of %d, with %d hits: the window does not exercise a drop", used, dropped, total, len(ex.hits))
	}
	// The kept passages are the best ones, in the same order.
	for i, hit := range ex.hits {
		if hit.ChunkID != all.hits[i].ChunkID {
			t.Fatalf("source %d is not the %d-th passage found", i+1, i+1)
		}
	}
	screen := h.screen()
	for _, want := range []string{
		"Kept [1].",
		"Unsupported reference",
		fmt.Sprintf("answer reserve 512; sources %d of %d.", used, total),
		"about ",
		fmt.Sprintf("of %s tokens", grouped(tightWindow)),
	} {
		if !strings.Contains(screen, want) {
			t.Errorf("screen lacks %q:\n%s", want, screen)
		}
	}
	// The markers of the dropped and of the invented passage are gone, and
	// the rail holds source 1 only.
	if strings.Contains(screen, fmt.Sprintf("[%d]", total)) || strings.Contains(screen, fmt.Sprintf("[%d]", total+3)) {
		t.Fatalf("a marker for a passage that was not in the prompt is shown:\n%s", screen)
	}
	if len(ex.cited) != 1 || ex.cited[0] != 1 {
		t.Fatalf("cited %v", ex.cited)
	}
	// The model read the kept passages and no other.
	body := lastPrompt(t, srv)
	for n := 1; n <= total; n++ {
		if strings.Contains(body, fmt.Sprintf(`source number=\"%d\"`, n)) != (n <= used) {
			t.Fatalf("source %d in the prompt, with %d kept", n, used)
		}
	}
	if !strings.Contains(body, fmt.Sprintf(`"num_ctx":%d`, tightWindow)) || !strings.Contains(body, `"num_predict":512`) {
		t.Fatalf("request options: %s", body[len(body)-160:])
	}
	// Every citation in the rail opens: none points past the kept passages.
	h.keys("tab", "enter")
	if h.app.screen != scrSource || h.app.src.number != 1 {
		t.Fatalf("the source view did not open source 1: screen %v", h.app.screen)
	}
}

// An answer that cites nothing lists the passages the model was given: the
// prompt set, not everything the search found.
func TestUncitedAnswerListsThePromptSet(t *testing.T) {
	needPdftotext(t)
	w, _ := sizedWorld(t, tightWindow, "It was decided.")
	h := w.start(100, 50)
	h.untilChat()
	ex := h.ask("rollback of a deploy")
	if ex.cost.Dropped < 1 {
		t.Fatalf("nothing was dropped: %+v", ex.cost)
	}
	if len(ex.cited) != ex.cost.Used || len(ex.hits) != ex.cost.Used {
		t.Fatalf("the rail lists %d sources, the prompt held %d", len(ex.cited), ex.cost.Used)
	}
	screen := h.screen()
	if !strings.Contains(screen, "This answer cites no source.") || strings.Contains(screen, fmt.Sprintf("[%d] ", ex.cost.Used+1)) {
		t.Fatalf("the rail:\n%s", screen)
	}
}

// When the model fails, the passages shown in its place are the prompt set
// as well, and the cost line still says how many were left out.
func TestModelFailureShowsThePromptSet(t *testing.T) {
	needPdftotext(t)
	w, srv := sizedWorld(t, tightWindow)
	h := w.start(100, 50)
	h.untilChat()
	srv.Fail("/api/chat", -1, 400, "")
	ex := h.ask("rollback of a deploy")
	if ex.body != bodyPassages || ex.cost.Dropped < 1 || len(ex.cited) != ex.cost.Used {
		t.Fatalf("body %v, cost %+v, cited %v", ex.body, ex.cost, ex.cited)
	}
	screen := h.screen()
	want := fmt.Sprintf("sources %d of %d.", ex.cost.Used, ex.cost.Used+ex.cost.Dropped)
	if !strings.Contains(screen, "The chat model failed") || !strings.Contains(screen, want) {
		t.Fatalf("screen lacks the failure or %q:\n%s", want, screen)
	}
	if strings.Contains(screen, fmt.Sprintf("[%d] ", ex.cost.Used+1)) {
		t.Fatalf("a dropped passage is listed:\n%s", screen)
	}
}

// Token budgeting, task 3.1: a window with no room for one passage. The model
// is not called, the note names the context as too small, nothing is listed
// as a source, and the exchange does not enter the next prompt's history.
func TestNoRoomInTheContextWindow(t *testing.T) {
	needPdftotext(t)
	w, srv := sizedWorld(t, 600, "never sent [1].")
	h := w.start(100, 40)
	h.untilChat()
	ex := h.ask("what did we decide about pricing")
	if ex.body != bodyNoRoom || ex.state != stDone || len(ex.hits) != 0 || len(ex.cited) != 0 || ex.model != "" {
		t.Fatalf("body %v, %d hits, cited %v, model %q", ex.body, len(ex.hits), ex.cited, ex.model)
	}
	if n := srv.Count("/api/chat"); n != 0 {
		t.Fatalf("the model was called %d times", n)
	}
	screen := h.screen()
	for _, want := range []string{
		"No answer was written.",
		"context window is too small for the prompt",
		"the window is 600 tokens, 512 are reserved for the answer",
		"idxr config set --context-tokens",
		"no answer",
	} {
		if !strings.Contains(flat(screen), want) {
			t.Errorf("screen lacks %q:\n%s", want, screen)
		}
	}
	for _, not := range []string{"Sources", "never sent", "Nothing relevant", "Prompt: about"} {
		if strings.Contains(screen, not) {
			t.Errorf("screen holds %q:\n%s", not, screen)
		}
	}
	checkWidth(t, screen, 100)
	// There is no source to open.
	h.keys("tab", "enter")
	if h.app.screen == scrSource {
		t.Fatal("a source view opened for an exchange with no source")
	}
	h.keys("esc")

	// The exchange is not history: it is neither an answer nor "the notes do
	// not cover that", which would tell the model something false.
	if got := h.app.tr.lastAnswered(8); len(got) != 1 || got[0].body != bodyNoRoom {
		t.Fatalf("answered exchanges: %d", len(got))
	}
}

// The exchange that had no room is left out of the next prompt.
func TestNoRoomIsNotHistory(t *testing.T) {
	needPdftotext(t)
	w, srv := sizedWorld(t, 600)
	h := w.start(100, 40)
	h.untilChat()
	if ex := h.ask("what did we decide about pricing"); ex.body != bodyNoRoom {
		t.Fatalf("body %v", ex.body)
	}
	// The window is set larger in the settings; the next question is answered
	// and its prompt holds no trace of the first as a previous exchange.
	cfg := h.app.cfg
	cfg.Chat.ContextTokens = 8192
	if err := h.app.sess.Apply(cfg, false); err != nil {
		t.Fatal(err)
	}
	h.app.be.chat = h.app.sess.Chat
	ex := h.ask("rollback of a deploy")
	if ex.body != bodyProse {
		t.Fatalf("body %v: %v", ex.body, noteTexts(ex))
	}
	body := lastPrompt(t, srv)
	if strings.Count(body, `"role":"user"`) != 1 || strings.Contains(body, `"role":"assistant"`) || strings.Contains(body, "decide about pricing") {
		t.Fatalf("the exchange with no room is in the next prompt: %s", body)
	}
}

// A question stopped part way still shows what its prompt cost: the prompt
// was sent.
func TestStoppedAnswerShowsItsPromptCost(t *testing.T) {
	needPdftotext(t)
	w, srv := sizedWorld(t, tightWindow, "Usage ", "tiers ", "never ", "seen")
	srv.BlockAfter = 2
	h := w.start(100, 40)
	h.untilChat()
	h.typeText("rollback of a deploy")
	h.keys("enter")
	h.until("two tokens", func() bool { return h.app.current != nil && h.app.current.raw == "Usage tiers " })
	h.keys("esc")
	h.settle()
	ex := h.lastExchange()
	screen := h.screen()
	want := fmt.Sprintf("sources %d of %d.", ex.cost.Used, ex.cost.Used+ex.cost.Dropped)
	if ex.cost.Dropped < 1 || !strings.Contains(screen, "Stopped. The text above is partial.") || !strings.Contains(screen, want) {
		t.Fatalf("cost %+v, screen:\n%s", ex.cost, screen)
	}
	if len(ex.hits) != ex.cost.Used {
		t.Fatalf("%d hits for %d used", len(ex.hits), ex.cost.Used)
	}
}

func TestCostNote(t *testing.T) {
	c := llm.Cost{Prompt: 1234, Context: 8192, Answer: 2048, Used: 4, Dropped: 2, Estimated: true}
	if got, want := costNote(c), "Prompt: about 1,234 of 8,192 tokens; answer reserve 2,048; sources 4 of 6."; got != want {
		t.Fatalf("%q, want %q", got, want)
	}
	// A count from a tokenizer is not named as an estimate.
	c.Estimated = false
	if got := costNote(c); strings.Contains(got, "about") || !strings.Contains(got, "Prompt: 1,234 of 8,192 tokens") {
		t.Fatalf("%q", got)
	}
	for n, want := range map[int]string{0: "0", 7: "7", 999: "999", 1000: "1,000", 131072: "131,072", 1000000: "1,000,000", -1234: "-1,234"} {
		if got := grouped(n); got != want {
			t.Errorf("grouped(%d) = %q, want %q", n, got, want)
		}
	}
}
