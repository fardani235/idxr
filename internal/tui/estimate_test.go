package tui

import (
	"regexp"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// indexingApp is an app on the indexing screen of run 1, fed through events
// as startIndexing feeds it.
func indexingApp(w, h int) (*App, chan tea.Msg) {
	a := New(Env{})
	a.w, a.h = w, h
	a.screen, a.rootPath = scrIndexing, "/home/you/notes"
	a.idxRun = 1
	a.idxEvents = make(chan tea.Msg, 256)
	a.idxProgress = index.Progress{Phase: "files"}
	return a, a.idxEvents
}

// deliver runs the real waitIndex once and hands the app the event it
// returns: the newest one queued.
func deliver(t *testing.T, a *App) {
	t.Helper()
	msg := waitIndex(a.idxEvents)()
	if _, cmd := a.Update(msg); cmd == nil {
		t.Fatal("the app stopped waiting for indexing events")
	}
}

// embedding-estimate 3.3: the indexing screen shows the estimate from the
// "embed" event that survives coalescing, keeps it while the count moves,
// and says what is unknown.
func TestIndexingScreenShowsTheEstimate(t *testing.T) {
	a, events := indexingApp(100, 30)
	plan := &index.EmbedPlan{Passages: 64, Tokens: 1920}
	const sentence = "Embedding 64 passages: about 1,920 tokens, time unknown, no cost."

	// While files are read there is no estimate.
	events <- indexProgressMsg{run: 1, p: index.Progress{Phase: "files", Done: 2, Total: 3}}
	deliver(t, a)
	if view := plain(a.indexingView()); strings.Contains(view, "Embedding 64") || !strings.Contains(view, "2/3 files") {
		t.Fatalf("the view:\n%s", view)
	}

	// The first embed event is queued behind the last file event. Only the
	// newest is delivered, and it carries the plan: the estimate is on
	// screen before any passage is counted as embedded.
	events <- indexProgressMsg{run: 1, p: index.Progress{Phase: "files", Done: 3, Total: 3}}
	events <- indexProgressMsg{run: 1, p: index.Progress{Phase: "embed", Done: 0, Total: 64, Plan: plan}}
	deliver(t, a)
	if len(events) != 0 {
		t.Fatalf("%d events were left queued", len(events))
	}
	view := plain(a.indexingView())
	if !strings.Contains(view, sentence) || !strings.Contains(view, "0/64 passages") {
		t.Fatalf("the view:\n%s", view)
	}
	// It says what is unknown, and shows no cost.
	if !strings.Contains(view, "time unknown") || strings.Contains(view, "$") {
		t.Fatalf("the view:\n%s", view)
	}

	// The first batch: two events are queued and the first is skipped. The
	// estimate is still there, with the count moved on.
	events <- indexProgressMsg{run: 1, p: index.Progress{Phase: "embed", Done: 32, Total: 64, Plan: plan}}
	deliver(t, a)
	view = plain(a.indexingView())
	if !strings.Contains(view, sentence) || !strings.Contains(view, "32/64 passages") {
		t.Fatalf("after the first batch:\n%s", view)
	}

	// The worst case for coalescing: the event with Done 0 never reaches the
	// app at all, because later ones were already queued behind it.
	b, events := indexingApp(100, 30)
	events <- indexProgressMsg{run: 1, p: index.Progress{Phase: "files", Done: 3, Total: 3}}
	events <- indexProgressMsg{run: 1, p: index.Progress{Phase: "embed", Done: 0, Total: 64, Plan: plan}}
	events <- indexProgressMsg{run: 1, p: index.Progress{Phase: "embed", Done: 32, Total: 64, Plan: plan}}
	events <- indexProgressMsg{run: 1, p: index.Progress{Phase: "embed", Done: 64, Total: 64, Plan: plan}}
	deliver(t, b)
	view = plain(b.indexingView())
	if !strings.Contains(view, sentence) || !strings.Contains(view, "64/64 passages") {
		t.Fatalf("after coalescing:\n%s", view)
	}
	// The whole screen shows it too, not only the view function.
	if screen := plain(b.View().Content); !strings.Contains(screen, sentence) {
		t.Fatalf("the screen:\n%s", screen)
	}

	// A run with nothing to embed shows no estimate, and neither does the
	// phase after embedding.
	for _, p := range []index.Progress{{Phase: "embed", Done: 0, Total: 0}, {Phase: "ivf", Done: 1, Total: 2}, {Phase: "maintain"}} {
		events <- indexProgressMsg{run: 1, p: p}
		deliver(t, b)
		if view := plain(b.indexingView()); strings.Contains(view, "Embedding 64") {
			t.Fatalf("phase %s:\n%s", p.Phase, view)
		}
	}
	// An event of another run changes nothing.
	events <- indexProgressMsg{run: 7, p: index.Progress{Phase: "embed", Done: 0, Total: 9, Plan: &index.EmbedPlan{Passages: 9, Tokens: 9}}}
	b.Update(waitIndex(events)())
	if view := plain(b.indexingView()); strings.Contains(view, "Embedding 9 ") {
		t.Fatalf("an old run's estimate:\n%s", view)
	}
}

// The numbers are the ones the commands write: the screen shows the shared
// sentence, with the time and the cost when they are known, and it fits a
// narrow terminal.
func TestIndexingScreenEstimateForms(t *testing.T) {
	for _, c := range []struct {
		plan index.EmbedPlan
		want []string
		not  []string
	}{
		{index.EmbedPlan{Passages: 48210, Tokens: 9655400, Seconds: 5040, CostUSD: 0.193108, PricePerMillion: 0.02, Remote: true},
			[]string{"48,210 passages", "about 9,655,400 tokens", "about 1h 24m", "about $0.19"}, []string{"unknown", "no cost"}},
		{index.EmbedPlan{Passages: 48210, Tokens: 9655400, Remote: true},
			[]string{"48,210 passages", "about 9,655,400 tokens", "time unknown"}, []string{"$", "cost"}},
		{index.EmbedPlan{Passages: 12, Tokens: 340, Seconds: 40},
			[]string{"12 passages", "about 340 tokens", "about 40s", "no cost"}, []string{"$", "unknown"}},
	} {
		for _, width := range []int{120, 80, 40} {
			a, events := indexingApp(width, 30)
			plan := c.plan
			events <- indexProgressMsg{run: 1, p: index.Progress{Phase: "embed", Done: 0, Total: plan.Passages, Plan: &plan}}
			deliver(t, a)
			raw := a.View().Content
			assertNoTerminalControl(t, "indexing screen", raw)
			screen := plain(raw)
			checkWidth(t, screen, width)
			// Wrapped or not, the words are the sentence's, in order.
			flat := strings.Join(strings.Fields(screen), " ")
			if !strings.Contains(flat, plan.Sentence()) {
				t.Fatalf("width %d: the screen lacks %q:\n%s", width, plan.Sentence(), screen)
			}
			for _, want := range c.want {
				if !strings.Contains(flat, want) {
					t.Errorf("width %d: no %q in:\n%s", width, want, screen)
				}
			}
			for _, not := range c.not {
				if strings.Contains(flat, not) {
					t.Errorf("width %d: %q in:\n%s", width, not, screen)
				}
			}
		}
	}
}

// A change of embedding model is estimated on the indexing screen, with the
// new model's unknown time and the local backend's absent cost.
func TestIndexingScreenEstimatesAChangedModel(t *testing.T) {
	w := newWorld(t)
	first := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	w.configure(func(c *config.Config) {
		c.Local.URL = first.URL
		c.Chat.Backend, c.Chat.LocalModel = config.ChatLocal, "qwen2.5-coder:3b"
		c.Search.Mode = config.SearchHybrid
	})
	h := w.start(120, 40)
	h.untilChat()
	h.app.Close()
	first.Close()

	second := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("all-minilm:latest"))
	defer second.Close()
	second.Release = make(chan struct{})
	second.BlockEmbed = true
	w.configure(func(c *config.Config) {
		c.Local.URL = second.URL
		c.Chat.Backend, c.Chat.LocalModel = config.ChatLocal, "qwen2.5-coder:3b"
		c.Search.Mode = config.SearchHybrid
		c.Search.EmbeddingModel = "all-minilm"
	})
	h = w.start(120, 40)
	h.untilScreen("Embedding ")
	flat := strings.Join(strings.Fields(h.screen()), " ")
	if !regexp.MustCompile(`Embedding (\d+) passages: about [\d,]+ tokens, time unknown, no cost\.`).MatchString(flat) {
		t.Fatalf("the changed model's estimate:\n%s", h.screen())
	}
	close(second.Release)
	h.app.Close()
}

// A real run: the indexing screen names the passages and tokens while the
// first embedding request is still unanswered, and the run goes on to the
// chat when the backend answers.
func TestIndexingRunShowsTheEstimateBeforeAnyPassageIsEmbedded(t *testing.T) {
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	srv.Release = make(chan struct{})
	srv.BlockEmbed = true
	w.configure(func(c *config.Config) {
		c.Local.URL = srv.URL
		c.Chat.Backend, c.Chat.LocalModel = config.ChatLocal, "qwen2.5-coder:3b"
		c.Search.Mode = config.SearchHybrid
	})
	h := w.start(100, 30)
	h.untilScreen("Embedding ")
	screen := h.screen()
	flat := strings.Join(strings.Fields(screen), " ")
	m := regexp.MustCompile(`Embedding (\d+) passages: about [\d,]+ tokens, time unknown, no cost\.`).FindStringSubmatch(flat)
	if h.app.screen != scrIndexing || m == nil {
		t.Fatalf("the indexing screen:\n%s", screen)
	}
	// Nothing is embedded yet: the count is at zero of the passages named.
	if !strings.Contains(flat, "0/"+m[1]+" passages") {
		t.Fatalf("the indexing screen:\n%s", screen)
	}
	if plan := h.app.idxProgress.Plan; plan == nil || plan.Passages == 0 || plan.Tokens < plan.Passages || plan.Seconds != 0 || plan.Remote {
		t.Fatalf("plan %+v", plan)
	}
	close(srv.Release)
	h.untilChat()
}
