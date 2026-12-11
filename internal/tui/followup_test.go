package tui

import (
	"encoding/json"
	"reflect"
	"testing"

	"idxr/internal/config"
	"idxr/internal/llm/llmtest"
	"idxr/internal/search"
)

// embeddedQuestions are the single texts the embedding route received: the
// retrieval queries. An indexing run sends its passages in batches.
func embeddedQuestions(t *testing.T, srv *llmtest.Server) []string {
	t.Helper()
	var out []string
	for _, r := range srv.Requests() {
		if r.Path != "/api/embed" {
			continue
		}
		var body struct {
			Input []string `json:"input"`
		}
		if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
			t.Fatal(err)
		}
		if len(body.Input) == 1 {
			out = append(out, body.Input[0])
		}
	}
	return out
}

// conversation-aware-retrieval 5.2: the terminal chat searches with the
// question and the two questions before it, newest first and once each. The
// line the tool adds after the first answer is a notice, not a question.
func TestChatRetrievalUsesTheLastTwoQuestions(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen2.5-coder:3b", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	w.configure(func(c *config.Config) {
		c.Local.URL = srv.URL
		c.Chat.Backend, c.Chat.LocalModel = config.ChatLocal, "qwen2.5-coder:3b"
		c.Search.Mode = config.SearchHybrid
	})
	h := w.start(100, 40)
	h.untilChat()
	before := len(embeddedQuestions(t, srv))

	h.ask("what did we decide about pricing")
	notices := 0
	for _, item := range h.app.tr.items {
		if item.notice {
			notices++
		}
	}
	if notices == 0 {
		t.Fatal("the transcript holds no notice; the test would not show that one is skipped")
	}
	h.ask("and why")
	h.ask("who decided it")
	// A repeated question is searched once.
	h.ask("who decided it")
	// A fourth turn no longer carries the first question.
	h.ask("and when")

	want := []string{
		"what did we decide about pricing",
		"and why what did we decide about pricing",
		"who decided it and why what did we decide about pricing",
		"who decided it and why",
		"and when who decided it",
	}
	if got := embeddedQuestions(t, srv)[before:]; !reflect.DeepEqual(got, want) {
		t.Fatalf("retrieval queries\n got %q\nwant %q", got, want)
	}
	// The prompt still carries two exchanges: the system rules, two
	// question and answer pairs, and the question.
	reqs := srv.Requests()
	var last struct {
		Messages []llmtest.ChatMessage `json:"messages"`
	}
	for _, r := range reqs {
		if r.Path == "/api/chat" {
			if err := json.Unmarshal([]byte(r.Body), &last); err != nil {
				t.Fatal(err)
			}
		}
	}
	if len(last.Messages) != 6 || last.Messages[1].Content != "who decided it" || last.Messages[3].Content != "who decided it" {
		t.Fatalf("the last prompt holds %d messages: %+v", len(last.Messages), last.Messages)
	}
}

// conversation-aware-retrieval 1.3: the chat's engine runs with the floor of
// the model the index was embedded with, and with the setting when it is set.
func TestChatUsesTheEffectiveFloor(t *testing.T) {
	needPdftotext(t)
	for _, c := range []struct {
		name    string
		setting float64
		floor   float32
		source  search.FloorSource
	}{
		{"the model's floor", 0, 0.50, search.FloorFromTable},
		{"the setting", 0.35, 0.35, search.FloorFromSetting},
	} {
		t.Run(c.name, func(t *testing.T) {
			w := newWorld(t)
			srv := llmtest.NewServer(llmtest.EmbedModel("nomic-embed-text:latest"))
			defer srv.Close()
			w.configure(func(cfg *config.Config) {
				cfg.Local.URL = srv.URL
				cfg.Search.Mode, cfg.Search.MinCosine = config.SearchHybrid, c.setting
			})
			h := w.start(100, 40)
			h.untilChat()
			floor, model, source, err := h.app.engine.Floor()
			if err != nil || floor != c.floor || model != "nomic-embed-text" || source != c.source {
				t.Fatalf("Floor() = %v, %q, %s, %v", floor, model, source, err)
			}
			if got := h.app.engine.Options.MinCosine; got != float32(c.setting) {
				t.Fatalf("the engine's floor option is %v", got)
			}
		})
	}
}
