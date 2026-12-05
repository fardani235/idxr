package doctor

import (
	"context"
	"strings"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// Token budgeting, tasks 2.1 and 4.2: the chat model check names the context
// window the prompt is sized to and where the number came from, for a local
// model: the setting, the local service, or the fallback.
func TestChatModelCheckNamesTheLocalContextWindow(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.ChatModel("gpt-4o", 10))
	defer srv.Close()
	b := newBench(t)

	// The local service reports the window.
	srv.Set(func(s *llmtest.Server) { s.ContextLength = 40960 })
	b.configure(localChat(srv))
	want(t, b.run(), CheckChatModel, OK, "qwen-test (local); context window 40,960 tokens, reported by the local service", "")

	// A window below 8192 is named as the service reports it.
	srv.Set(func(s *llmtest.Server) { s.ContextLength = 2048 })
	want(t, b.run(), CheckChatModel, OK, "context window 2,048 tokens, reported by the local service", "")

	// The setting wins, and the service is then not asked for a description.
	before := srv.Count("/api/show")
	b.configure(func(c *config.Config) { localChat(srv)(c); c.Chat.ContextTokens = 16384 })
	want(t, b.run(), CheckChatModel, OK, "context window 16,384 tokens, from the setting chat.context_tokens", "")
	if n := srv.Count("/api/show") - before; n != 0 {
		t.Fatalf("the service was asked %d times though the window is set", n)
	}

	// The service reports nothing: the fallback, and the check says so. A
	// local model is not looked up in the table of API models.
	srv.Set(func(s *llmtest.Server) { s.ContextLength = 0 })
	for _, model := range []string{"qwen-test", "gpt-4o"} {
		b.configure(func(c *config.Config) { localChat(srv)(c); c.Chat.LocalModel = model })
		c := want(t, b.run(), CheckChatModel, OK, model+" (local); context window 8,192 tokens, the fallback", "")
		if !strings.Contains(c.Detail, "set chat.context_tokens") {
			t.Fatalf("the fallback does not say what to set: %q", c.Detail)
		}
	}

	// A description that is not one: still a report, with the fallback, and
	// nothing the service wrote reaches the line.
	srv.Set(func(s *llmtest.Server) {
		s.ShowBody = "{\"model_info\":{\"\x1b[2J.context_length\":\"\x1b]0;owned\x07\"}}"
	})
	b.configure(localChat(srv))
	c := want(t, b.run(), CheckChatModel, OK, "context window 8,192 tokens, the fallback", "")
	if strings.ContainsAny(c.Detail, "\x1b\x07") || strings.Contains(c.Detail, "owned") {
		t.Fatalf("the service's text is in the detail: %q", c.Detail)
	}
	srv.Set(func(s *llmtest.Server) { s.ShowBody = "" })

	// A check that fails names no window: there is no model to size.
	b.configure(func(c *config.Config) { localChat(srv)(c); c.Chat.LocalModel = "absent" })
	if c := want(t, b.run(), CheckChatModel, Fail, "absent is not offered", "ollama pull absent"); strings.Contains(c.Detail, "context window") {
		t.Fatalf("a failed check names a window: %q", c.Detail)
	}
	// No chat model: none either.
	b.configure(func(c *config.Config) {})
	if c := want(t, b.run(), CheckChatModel, OK, "none is configured", ""); strings.Contains(c.Detail, "context window") {
		t.Fatalf("no model, and a window: %q", c.Detail)
	}
}

// For a remote model the window comes from the setting, the table of known
// models, or the fallback, and resolving it contacts nothing: the endpoint
// gets its one model list request, and the local service gets none.
func TestChatModelCheckNamesTheRemoteContextWindow(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10), llmtest.ChatModel("gpt-4o-mini", 10))
	defer srv.Close()
	srv.ContextLength = 40960 // the local route must not be what answers
	b := newBench(t)

	// Not in the table: the fallback.
	b.build(b.configure(remoteChat(srv)))
	want(t, b.run(), CheckChatModel, OK, "listed by the endpoint; context window 8,192 tokens, the fallback", "")

	// A known model.
	b.build(b.configure(func(c *config.Config) { remoteChat(srv)(c); c.Chat.RemoteModel = "gpt-4o-mini" }))
	want(t, b.run(), CheckChatModel, OK, "context window 128,000 tokens, from the table of known models", "")

	// The setting wins over the table.
	b.build(b.configure(func(c *config.Config) {
		remoteChat(srv)(c)
		c.Chat.RemoteModel, c.Chat.ContextTokens = "gpt-4o-mini", 1000000
	}))
	want(t, b.run(), CheckChatModel, OK, "context window 1,000,000 tokens, from the setting chat.context_tokens", "")

	// A model the endpoint does not list may still work, so it has a window.
	b.build(b.configure(func(c *config.Config) { remoteChat(srv)(c); c.Chat.RemoteModel = "gpt-4-turbo" }))
	want(t, b.run(), CheckChatModel, Warn, "it may still work; context window 128,000 tokens, from the table of known models", "idxr --setup")

	if n := srv.Count("/api/show"); n != 0 {
		t.Fatalf("the local service was asked %d times for a remote model", n)
	}
	for _, r := range srv.Requests() {
		if r.Path != "/v1/models" {
			t.Fatalf("an unexpected request: %+v", r)
		}
	}

	// An endpoint that was not confirmed is not contacted, and no window is
	// named for a check that failed.
	b.configure(func(c *config.Config) {
		c.Chat.Backend, c.Chat.RemoteModel, c.Remote.URL = config.ChatRemote, "gpt-4o", "https://203.0.113.9/v1"
	})
	b.probes.ChatContext = func(context.Context, config.Config, *llm.Remote) (int, llm.ContextSource) {
		t.Error("a window was resolved for an endpoint that was not confirmed")
		return 0, llm.ContextFallback
	}
	if c := get(t, b.run(), CheckChatModel); c.Status != Fail || strings.Contains(c.Detail, "context window") {
		t.Fatalf("%+v", c)
	}
}

// A description request that fails gets the fallback, and is not retried.
func TestChatModelCheckWithAServiceThatDoesNotDescribeTheModel(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	b := newBench(t)
	b.configure(localChat(srv))

	// The description request fails: the fallback.
	srv.Fail("/api/show", -1, 500, "")
	want(t, b.run(), CheckChatModel, OK, "context window 8,192 tokens, the fallback", "")
	if n := srv.Count("/api/show"); n != 1 {
		t.Fatalf("a failed description request was made %d times", n)
	}
}

// A service that answers the description after the doctor's generic probe
// bound, but within the bound a question gives it, is used: the doctor names
// the window a question would use, not the fallback.
func TestChatModelCheckUsesASlowDescription(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	srv.Set(func(s *llmtest.Server) {
		s.ContextLength = 40960
		s.ShowDelay = 3200 * time.Millisecond
	})
	b := newBench(t)
	b.configure(localChat(srv))
	want(t, b.run(), CheckChatModel, OK, "context window 40,960 tokens, reported by the local service", "")
}

func TestGrouped(t *testing.T) {
	for n, want := range map[int]string{0: "0", 1: "1", 999: "999", 1000: "1,000", 8192: "8,192", 131072: "131,072", 1000000: "1,000,000"} {
		if got := grouped(n); got != want {
			t.Errorf("grouped(%d) = %q, want %q", n, got, want)
		}
	}
}
