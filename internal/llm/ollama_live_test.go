package llm_test

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"idxr/internal/llm"
)

// TestLiveOllama talks to a real Ollama service on this machine. It is
// opt-in, because it needs the service and an installed chat model: set
// IDXR_LIVE_OLLAMA=1 to run it.
func TestLiveOllama(t *testing.T) {
	if os.Getenv("IDXR_LIVE_OLLAMA") != "1" {
		t.Skip("set IDXR_LIVE_OLLAMA=1 to test against a running Ollama service")
	}
	local, err := llm.NewLocal("")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	models, err := local.Models(ctx)
	if err != nil {
		t.Fatalf("the service at %s did not answer: %v", local.Address(), err)
	}
	name, ok := llm.PickChat(models, "")
	if !ok {
		t.Skip("the service has no chat model installed")
	}
	t.Logf("%d models installed; chat model %s", len(models), name)

	msgs := llm.BuildMessages(nil, []llm.Source{
		{Number: 1, Path: "pricing.md", Locator: "lines 5-10", Heading: "Pricing / Decision",
			Text: "We decided on usage tiers with a floor. Every account pays a minimum of twenty dollars a month."},
	}, "What is the minimum an account pays each month?")
	var answer strings.Builder
	tokens := 0
	if err := local.Chat(name).Stream(ctx, msgs, func(tok string) { answer.WriteString(tok); tokens++ }); err != nil {
		t.Fatal(err)
	}
	t.Logf("%d tokens: %s", tokens, answer.String())
	if tokens < 2 {
		t.Fatalf("the answer did not arrive as a stream: %d tokens", tokens)
	}
	if !strings.Contains(strings.ToLower(answer.String()), "twenty") && !strings.Contains(answer.String(), "20") {
		t.Errorf("the answer does not use the source: %q", answer.String())
	}
	c := llm.ProcessCitations(answer.String(), 1)
	t.Logf("cited %v, unsupported %v", c.Cited, c.Unsupported)

	if emb, ok := llm.PickEmbedding(models, ""); ok {
		vs, err := local.Embedder(emb).Embed(ctx, []string{"usage tiers with a floor", "tomatoes need sun"})
		if err != nil || len(vs) != 2 || len(vs[0]) == 0 {
			t.Fatalf("embedding with %s: %d vectors, err %v", emb, len(vs), err)
		}
		t.Logf("embedding model %s, %d dimensions", emb, len(vs[0]))
	} else {
		t.Log("no embedding model installed; embeddings not tested live")
	}
}
