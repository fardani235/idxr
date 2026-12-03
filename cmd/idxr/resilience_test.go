package main

import (
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// A temporary fault is survived by both commands and leaves no trace in
// what they report; a fault that stays is reported once, with the attempts.
func TestCommandsSurviveATemporaryFault(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"))
	defer srv.Close()
	d.configure(hybridLocal(srv))

	// Indexing: the embedding service fails twice and then answers.
	srv.Fail("/api/embed", 2, 500, "")
	r := d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if w, _ := doc["warning"].(string); w != "" || strings.Contains(r.stderr, "Keyword search only") || strings.Contains(r.stdout+r.stderr, "attempts") {
		t.Fatalf("a retried success left a trace:\n%s\n%s", r.stdout, r.stderr)
	}
	if srv.Count("/api/embed") != 3 {
		t.Fatalf("%d embedding requests", srv.Count("/api/embed"))
	}

	// Asking: the question's embedding and the chat each fail first.
	srv.Fail("/api/embed", 1, 503, "")
	srv.Fail("/api/chat", 1, 429, "1")
	srv.Set(func(s *llmtest.Server) { s.DropChat, s.DropAfter = 1, 0 })
	chats := srv.Count("/api/chat")
	for _, args := range [][]string{{"ask", "--json", "pricing floor"}} {
		r = d.run(args...)
		wantStatus(t, r, exitOK)
		doc, _ = document(t, r.stdout)
		if doc["outcome"] != outcomeAnswered || doc["mode"] != "hybrid" || doc["answer"] != "The notes cover this [1]." || len(doc["warnings"].([]any)) != 0 {
			t.Fatalf("%v\n%s", doc, r.stderr)
		}
		if strings.Contains(r.stdout+r.stderr, "attempts") || strings.Contains(r.stdout+r.stderr, "failed") {
			t.Fatalf("a retried success left a trace:\n%s\n%s", r.stdout, r.stderr)
		}
	}
	if got := srv.Count("/api/chat") - chats; got != 3 {
		t.Fatalf("%d chat requests", got)
	}

	// The chat service stays down: the passages are kept, and the failure
	// says how often it was tried.
	srv.Fail("/api/chat", -1, 503, "")
	chats = srv.Count("/api/chat")
	r = d.run("ask", "--json", "pricing floor")
	wantStatus(t, r, exitFailure)
	doc, _ = document(t, r.stdout)
	// The command writes the cause as a sentence, so it starts with a capital.
	want := "The chat model failed: After 4 attempts: the backend answered HTTP 503: injected failure 503."
	if doc["outcome"] != outcomeModelFailed || doc["error"] != want || len(doc["citations"].([]any)) != 1 || !strings.Contains(r.stderr, want) {
		t.Fatalf("%v\n%s", doc, r.stderr)
	}
	if got := srv.Count("/api/chat") - chats; got != 4 {
		t.Fatalf("%d chat requests", got)
	}
	srv.ClearFaults()

	// The embedding service stays down: keyword search, one warning that
	// names the address and the attempts.
	srv.Fail("/api/embed", -1, 502, "")
	r = d.run("ask", "--json", "pricing floor")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	warnings := doc["warnings"].([]any)
	if doc["mode"] != "keyword" || len(warnings) != 1 {
		t.Fatalf("%v", doc)
	}
	if w := warnings[0].(string); strings.Count(w, srv.URL) != 1 || !strings.Contains(w, "after 4 attempts: the backend answered HTTP 502") {
		t.Fatalf("%q", w)
	}
	d.write(d.notes, "late.md", "# Late\n\nA note that arrives after the embedding service went down for good.\n")
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if w, _ := doc["warning"].(string); strings.Count(w, srv.URL) != 1 || !strings.Contains(w, "failed: after 4 attempts: the backend answered HTTP 502") {
		t.Fatalf("%q", w)
	}
}

// The key stays out of everything the commands print when the endpoint
// quotes it in every one of the retried attempts.
func TestKeyIsNotPrintedAfterRetries(t *testing.T) {
	const key = "sk-RETRIED-SECRET-0123456789abcdef"
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	srv.Key = key
	d.environ[llm.KeyEnvVar] = key
	d.confirm(d.configure(func(c *config.Config) {
		remoteChat(srv)(c)
		hybridRemote(srv)(c)
	}))
	quoting := `{"error":{"message":"temporarily unavailable for Authorization: Bearer ` + key + `"}}`
	srv.FailWith("/v1/embeddings", -1, 503, "", quoting)
	srv.FailWith("/v1/chat/completions", -1, 503, "", quoting)

	for _, args := range [][]string{{"index", "--json"}, {"index"}, {"ask", "--json", "pricing floor"}, {"ask", "pricing floor"}} {
		r := d.run(args...)
		out := r.stdout + r.stderr
		if strings.Contains(out, "SECRET") || strings.Contains(out, key[:8]) {
			t.Fatalf("%q printed the key:\n%s", args, out)
		}
		if !strings.Contains(strings.ToLower(out), "after 4 attempts") || !strings.Contains(out, "[API key removed]") {
			t.Fatalf("%q does not name the attempts:\n%s", args, out)
		}
	}
	if n := srv.Count("/v1/chat/completions"); n != 8 {
		t.Fatalf("%d chat requests for two questions", n)
	}
	for _, r := range srv.Requests() {
		if r.Auth != "Bearer "+key {
			t.Fatalf("a request to %s carried %q", r.Path, r.Auth)
		}
	}
}
