package httpapi_test

import (
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/llm/llmtest"
)

// workspace-search-settings 3.2, over HTTP: the workspace-scoped endpoints
// run with the effective settings of the workspace a request names, the
// egress rule follows them, and models and workspaces stay global.
func TestWorkspaceOverrideEndpoints(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("other-embed:latest"))
	defer srv.Close()
	d := apitest.New(t)
	folder := func(name string) string { return filepath.Join(d.Base, "home", name) }
	for _, name := range []string{"work", "far"} {
		d.Write(folder(name), "budget.md", "# Budget\n\nThe quarterly budget review is on the first Monday of the month.\n")
	}
	d.Configure(func(c *config.Config) {
		apitest.LocalChat(srv)(c)
		c.Remote.URL = srv.URL + "/v1"
		c.Workspaces = append(c.Workspaces,
			config.Workspace{Name: "work", Folder: folder("work"),
				Search: &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingModel: "other-embed", Tokenizer: "trigram"},
				OCR:    &config.OCROverride{Language: "deu"}},
			config.Workspace{Name: "far", Folder: folder("far"),
				Search: &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "embed-test"}})
	})
	svc := d.Service()
	d.Index(svc, "")
	d.Index(svc, "work")
	s := serve(t, d, svc)

	// Search: the global keyword mode, and the workspace's hybrid mode with
	// its model.
	r := s.want(s.post("/v1/search", `{"question":"tomatoes sun watering"}`), 200, "")
	if doc := r.json(t); doc["mode"] != "keyword" || len(doc["hits"].([]any)) == 0 {
		t.Fatalf("search with no overrides: %s", r.body)
	}
	embeds := srv.Count("/api/embed")
	r = s.want(s.post("/v1/search", `{"workspace":"work","question":"quarterly budget review monday"}`), 200, "")
	if doc := r.json(t); doc["mode"] != "hybrid" || !strings.Contains(r.body, `"in_vector":true`) || srv.Count("/api/embed") != embeds+1 {
		t.Fatalf("search in work: %s", r.body)
	}
	if reqs := srv.Requests(); !strings.Contains(reqs[len(reqs)-1].Body, `"model":"other-embed"`) {
		t.Fatalf("the question was embedded with %s", reqs[len(reqs)-1].Body)
	}
	// The trigram index of the workspace finds a part of a word.
	r = s.want(s.post("/v1/search", `{"workspace":"work","question":"uarterl"}`), 200, "")
	if len(r.json(t)["hits"].([]any)) == 0 {
		t.Fatalf("the index of work does not match a part of a word: %s", r.body)
	}

	// Doctor: the workspace's model.
	r = s.want(s.get("/v1/doctor?workspace=work"), 200, "")
	if !strings.Contains(r.body, "other-embed (local)") || !strings.Contains(r.body, "trigram tokenizer") {
		t.Fatalf("doctor of work: %s", r.body)
	}
	if r = s.want(s.get("/v1/doctor"), 200, ""); strings.Contains(r.body, "other-embed") {
		t.Fatalf("doctor with no overrides: %s", r.body)
	}

	// The egress rule: the workspace that turns remote embeddings on is
	// refused, and nothing is sent.
	for _, req := range []struct{ path, body string }{
		{"/v1/search", `{"workspace":"far","question":"budget"}`},
		{"/v1/ask", `{"workspace":"far","question":"budget"}`},
		{"/v1/index", `{"workspace":"far"}`},
	} {
		r = s.want(s.post(req.path, req.body), 403, "forbidden_egress")
		details := r.json(t)["error"].(map[string]any)["details"].(map[string]any)
		if details["workspace"] != "far" || details["folder"] != folder("far") {
			t.Fatalf("%s: details %v", req.path, details)
		}
	}
	if n := srv.Count("/v1/embeddings") + srv.Count("/v1/models") + srv.Count("/v1/chat/completions"); n != 0 {
		t.Fatalf("%d requests reached the endpoint", n)
	}

	// Models and workspaces are global: no embedding model, and names and
	// folders only.
	if r = s.get("/v1/models"); r.status != 200 ||
		r.body != `{"chat":{"backend":"local","model":"qwen-test","context_tokens":0,"context_source":"unknown","key_present":false},"embedding":null}`+"\n" {
		t.Fatalf("models: %d %s", r.status, r.body)
	}
	want := `{"active":"default","default":"default","workspaces":[{"name":"default","folder":"` + d.Notes + `"},{"name":"work","folder":"` +
		folder("work") + `"},{"name":"far","folder":"` + folder("far") + `"}]}` + "\n"
	if r = s.get("/v1/workspaces"); r.status != 200 || r.body != want {
		t.Fatalf("workspaces: %d %s", r.status, r.body)
	}
}
