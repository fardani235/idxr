package mcp_test

import (
	"slices"
	"testing"

	"idxr/internal/api/apitest"
	"idxr/internal/llm/llmtest"
	"idxr/internal/mcp"
)

func copiesIn(t *testing.T, doc map[string]any, key string) map[string]int {
	t.Helper()
	list, ok := doc[key].([]any)
	if !ok {
		t.Fatalf("no %s list: %v", key, doc)
	}
	out := map[string]int{}
	for _, item := range list {
		p, _ := item.(map[string]any)["path"].(string)
		if slices.Contains(apitest.DuplicateCopies, p) {
			out[p]++
		}
	}
	return out
}

// search-duplicate-suppression 3.1: through MCP, one document in three
// formats is one source file and its copies are in dropped; a file filter
// selects a named copy; an answer cites one copy.
func TestDuplicateFilesOverMCP(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d := apitest.New(t)
	d.WriteDuplicates()
	d.Configure(apitest.LocalChat(srv))
	svc := d.Service()
	d.Index(svc, "")
	c := connect(t, svc)
	c.result("initialize", map[string]any{"protocolVersion": mcp.ProtocolVersion, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})
	c.raw(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)

	r := c.ok("search", map[string]any{"question": apitest.DuplicateQuestion})
	hits, dropped := copiesIn(t, r.structured, "hits"), copiesIn(t, r.structured, "dropped")
	if len(hits) != 1 {
		t.Fatalf("sources hold copies %v", hits)
	}
	var rep string
	for p := range hits {
		rep = p
	}
	for _, p := range apitest.DuplicateCopies {
		if p != rep && dropped[p] == 0 {
			t.Fatalf("copy %s is not dropped: %v", p, dropped)
		}
	}
	for _, key := range []string{"mode", "notice", "filters", "hits", "dropped"} {
		if _, ok := r.structured[key]; !ok {
			t.Fatalf("search has no %s", key)
		}
	}
	if len(r.structured) != 5 {
		t.Fatalf("search keys: %v", r.structured)
	}

	r = c.ok("search", map[string]any{"question": `file:"doc.docx" ` + apitest.DuplicateQuestion})
	if got := copiesIn(t, r.structured, "hits"); len(got) != 1 || got["doc.docx"] == 0 {
		t.Fatalf("filtered hits %v", got)
	}

	r = c.ok("ask", map[string]any{"question": "what did the " + apitest.DuplicateQuestion + " decide?"})
	if r.structured["outcome"] != "answered" {
		t.Fatalf("ask: %v", r.structured)
	}
	// Another question can rank another copy first, but only one is cited.
	if got := copiesIn(t, r.structured, "citations"); len(got) > 1 {
		t.Fatalf("citations name copies %v", got)
	}
}
