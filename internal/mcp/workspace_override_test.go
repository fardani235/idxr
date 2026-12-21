package mcp_test

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
	"idxr/internal/mcp"
	sess "idxr/internal/session"
)

// The two notes of a workspace added by spaces, and the questions of these
// tests. Each question finds both notes of its folder by keyword. By
// meaning, with the fake embedding, it is near one note of its folder: the
// cosine is about 0.75, above the automatic floor and below a floor of 0.99.
const (
	budgetNote     = "# Budget\n\nThe quarterly budget review is on the first Monday of the month.\n"
	travelNote     = "# Travel\n\nThe budget for travel is reviewed by the finance team every quarter.\n"
	budgetQuestion = "quarterly budget review monday travel"
	notesQuestion  = "tomatoes six hours sun regular watering summer account"
)

// space is one workspace of a test configuration and the search settings it
// sets for itself. The name "default" is the workspace of the desk's notes.
type space struct {
	name   string
	search *config.SearchOverride
	ocr    *config.OCROverride
}

func workspaceFolder(d *apitest.Desk, name string) string {
	if name == config.DefaultWorkspace || name == "" {
		return d.Notes
	}
	return filepath.Join(d.Base, "home", name)
}

// spaces makes the folder of every workspace but "default", with two notes,
// and returns a function that writes the workspaces and their overrides into
// a configuration.
func spaces(d *apitest.Desk, list ...space) func(*config.Config) {
	d.T.Helper()
	for _, s := range list {
		if s.name == config.DefaultWorkspace {
			continue
		}
		folder := workspaceFolder(d, s.name)
		if _, err := os.Stat(folder); err == nil {
			continue
		}
		d.Write(folder, "budget.md", budgetNote)
		d.Write(folder, "travel.md", travelNote)
	}
	return func(c *config.Config) {
		for _, s := range list {
			if s.name == config.DefaultWorkspace {
				c.Workspaces[0].Search, c.Workspaces[0].OCR = s.search, s.ocr
				continue
			}
			c.Workspaces = append(c.Workspaces, config.Workspace{Name: s.name, Folder: workspaceFolder(d, s.name), Search: s.search, OCR: s.ocr})
		}
	}
}

// both applies changes to a configuration, in order.
func both(fns ...func(*config.Config)) func(*config.Config) {
	return func(c *config.Config) {
		for _, fn := range fns {
			fn(c)
		}
	}
}

func ptr[T any](v T) *T { return &v }

// overrideModels is a fake service with a chat model and two embedding
// models, under both protocols. A re-ranking call is answered with the
// passages in reverse order, and counted.
func overrideModels(t *testing.T) (*llmtest.Server, *atomic.Int32) {
	t.Helper()
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"),
		llmtest.EmbedModel("other-embed:latest"))
	t.Cleanup(srv.Close)
	reranks := &atomic.Int32{}
	srv.Answer = func(messages []llmtest.ChatMessage) []string {
		if len(messages) < 2 || messages[0].Content != llm.RerankPrompt {
			return llmtest.DefaultAnswer(messages)
		}
		reranks.Add(1)
		var order []string
		for i := strings.Count(messages[1].Content, "<passage number="); i >= 1; i-- {
			order = append(order, strconv.Itoa(i))
		}
		return []string{"[" + strings.Join(order, ",") + "]"}
	}
	return srv, reranks
}

// embedded lists the models of the embedding requests the local protocol
// received after the first seen requests.
func embedded(t *testing.T, srv *llmtest.Server, seen int) string {
	t.Helper()
	var out []string
	for _, r := range srv.Requests()[seen:] {
		if r.Path != "/api/embed" {
			continue
		}
		var body struct {
			Model string `json:"model"`
		}
		if err := json.Unmarshal([]byte(r.Body), &body); err != nil {
			t.Fatalf("embedding request %q: %v", r.Body, err)
		}
		out = append(out, body.Model)
	}
	return strings.Join(out, ",")
}

// indexMeta is a value the index of a workspace records.
func indexMeta(t *testing.T, d *apitest.Desk, workspace, key string) string {
	t.Helper()
	s, err := index.OpenReadOnly(d.IndexFile(workspaceFolder(d, workspace)))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	v, err := s.Meta(key)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// handshake starts an MCP session with a service.
func handshake(t *testing.T, svc *api.Service) *client {
	t.Helper()
	c := connect(t, svc)
	c.result("initialize", map[string]any{"protocolVersion": mcp.ProtocolVersion, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})
	c.raw(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return c
}

var runTokens atomic.Int32

// args are the arguments of a workspace-scoped tool call: nil when no
// workspace is named.
func args(workspace string, more ...any) any {
	m := map[string]any{}
	if workspace != "" {
		m["workspace"] = workspace
	}
	for i := 0; i+1 < len(more); i += 2 {
		m[more[i].(string)] = more[i+1]
	}
	if len(m) == 0 {
		return nil
	}
	return m
}

// run starts an index run with the index_start tool and waits for its last
// progress notification. It returns the workspace the tool named.
func run(t *testing.T, c *client, workspace string) string {
	t.Helper()
	name, _ := runWithPlan(t, c, workspace)
	return name
}

// runWithPlan is run, and also returns the last embedding plan a progress
// notification carried, or nil.
func runWithPlan(t *testing.T, c *client, workspace string) (string, map[string]any) {
	t.Helper()
	token := fmt.Sprintf("override-run-%d", runTokens.Add(1))
	r := c.toolWith("index_start", args(workspace), map[string]any{"progressToken": token})
	if r.isError {
		t.Fatalf("index_start for %q: %s", workspace, r.text)
	}
	c.drain("the end of the index run", func() bool {
		for _, n := range c.notifications("notifications/progress") {
			text, _ := n["message"].(string)
			if n["progressToken"] == token && strings.Contains(text, `"phase":"done"`) {
				return true
			}
		}
		return false
	})
	var plan map[string]any
	for _, n := range c.notifications("notifications/progress") {
		if n["progressToken"] != token {
			continue
		}
		text, _ := n["message"].(string)
		var msg map[string]any
		if json.Unmarshal([]byte(text), &msg) != nil {
			continue
		}
		if p, ok := msg["plan"].(map[string]any); ok {
			plan = p
		}
	}
	name, _ := r.structured["workspace"].(string)
	return name, plan
}

// inVector reports whether a hit of a search result was found by meaning.
func inVector(r called) bool {
	hits, _ := r.structured["hits"].([]any)
	for _, h := range hits {
		if h.(map[string]any)["in_vector"] == true {
			return true
		}
	}
	return false
}

// checkOf is the check of a doctor result with the name.
func checkOf(t *testing.T, r called, name string) map[string]any {
	t.Helper()
	checks, _ := r.structured["checks"].([]any)
	for _, c := range checks {
		if m := c.(map[string]any); m["name"] == name {
			return m
		}
	}
	t.Fatalf("the report has no %q check: %s", name, r.text)
	return nil
}

// workspace-search-settings 3.2, MCP: search, ask, index_start, estimate,
// and doctor run with the effective settings of the workspace they name;
// models and workspaces do not.
func TestWorkspaceOverrideTools(t *testing.T) {
	srv, reranks := overrideModels(t)
	d := apitest.New(t)
	d.Configure(both(apitest.LocalChat(srv), spaces(d,
		space{name: "work", search: &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingModel: "other-embed", Rerank: config.RerankOn,
			Tokenizer: "trigram"}, ocr: &config.OCROverride{Language: "deu"}},
		space{name: "strict", search: &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingModel: "nomic-embed-text", MinCosine: ptr(0.99)}},
	)))
	opts := d.Options()
	opts.OCR = extract.OCRExtractor{Tesseract: filepath.Join(d.Base, "bin", "tesseract"), Pdftoppm: filepath.Join(d.Base, "bin", "pdftoppm"),
		Version: func(context.Context, string) (string, error) { return "5.0.0", nil }}
	svc := api.New(opts)
	t.Cleanup(func() { _ = svc.Close() })
	c := handshake(t, svc)

	// index_start: the tokenizer, the mode, the model, and the OCR language
	// of the workspace.
	if name := run(t, c, ""); name != "default" {
		t.Fatalf("index_start with no workspace was for %q", name)
	}
	if got := embedded(t, srv, 0); got != "" {
		t.Fatalf("a keyword run embedded with %s", got)
	}
	run(t, c, "work")
	if got := embedded(t, srv, 0); got == "" || strings.ReplaceAll(got, "other-embed", "") != strings.Repeat(",", strings.Count(got, ",")) {
		t.Fatalf("the run of work embedded with %s", got)
	}
	if got := indexMeta(t, d, "work", index.MetaOCRLanguage); got != "deu" {
		t.Fatalf("the index of work records the OCR language %q, want deu", got)
	}
	if got := indexMeta(t, d, "", index.MetaOCRLanguage); got != extract.DefaultOCRLanguage {
		t.Fatalf("the index without overrides records the OCR language %q", got)
	}
	run(t, c, "strict")
	for _, w := range []struct{ name, want string }{{"", "english/"}, {"work", "trigram/other-embed"}, {"strict", "english/nomic-embed-text"}} {
		if got := indexMeta(t, d, w.name, index.MetaSearchTokenizer) + "/" + indexMeta(t, d, w.name, index.MetaEmbeddingModel); got != w.want {
			t.Errorf("the index of %q records %s, want %s", w.name, got, w.want)
		}
	}

	// search: the mode, the model of the question, and the floor.
	seen := len(srv.Requests())
	r := c.ok("search", args("", "question", notesQuestion))
	if r.structured["mode"] != "keyword" || inVector(r) || len(r.structured["hits"].([]any)) == 0 || len(srv.Requests()) != seen {
		t.Fatalf("search with no overrides: %v", r.structured)
	}
	r = c.ok("search", args("work", "question", budgetQuestion))
	if r.structured["mode"] != "hybrid" || !inVector(r) || embedded(t, srv, seen) != "other-embed" {
		t.Fatalf("search in work: %v, embedded with %s", r.structured, embedded(t, srv, seen))
	}
	// The trigram index of the workspace finds a part of a word.
	if r = c.ok("search", args("work", "question", "uarterl")); len(r.structured["hits"].([]any)) == 0 {
		t.Fatal("the index of work does not match a part of a word")
	}
	seen = len(srv.Requests())
	r = c.ok("search", args("strict", "question", budgetQuestion))
	if r.structured["mode"] != "hybrid" || inVector(r) || len(r.structured["hits"].([]any)) == 0 || embedded(t, srv, seen) != "nomic-embed-text" {
		t.Fatalf("search under a floor of 0.99: %v, embedded with %s", r.structured, embedded(t, srv, seen))
	}

	// ask: the mode and re-ranking.
	before := reranks.Load()
	r = c.ok("ask", args("", "question", notesQuestion))
	if r.structured["outcome"] != "answered" || r.structured["mode"] != "keyword" || r.structured["reranked"] != false || reranks.Load() != before {
		t.Fatalf("ask with no overrides: %v, %d re-ranking calls", r.structured, reranks.Load()-before)
	}
	r = c.ok("ask", args("work", "question", budgetQuestion))
	if r.structured["outcome"] != "answered" || r.structured["mode"] != "hybrid" || r.structured["reranked"] != true || reranks.Load() != before+1 {
		t.Fatalf("ask in work: %v, %d re-ranking calls", r.structured, reranks.Load()-before)
	}

	// doctor: the mode, the model, and the floor.
	r = c.ok("doctor", nil)
	if ck := checkOf(t, r, "embedding model"); ck["status"] != "skip" {
		t.Fatalf("doctor with no overrides: %v", ck)
	}
	r = c.ok("doctor", args("work"))
	if detail, _ := checkOf(t, r, "embedding model")["detail"].(string); !strings.Contains(detail, "other-embed (local)") ||
		strings.Contains(detail, "set by search.min_cosine") {
		t.Fatalf("doctor of work: %s", detail)
	}
	if detail, _ := checkOf(t, r, "index")["detail"].(string); !strings.Contains(detail, "trigram tokenizer") {
		t.Fatalf("doctor of work, index: %s", detail)
	}
	if detail, _ := checkOf(t, r, "folder")["detail"].(string); !strings.Contains(detail, "workspace work: "+workspaceFolder(d, "work")) {
		t.Fatalf("doctor of work, folder: %s", detail)
	}
	r = c.ok("doctor", args("strict"))
	if detail, _ := checkOf(t, r, "embedding model")["detail"].(string); !strings.Contains(detail, "nomic-embed-text (local)") ||
		!strings.Contains(detail, "relevance floor 0.99 for nomic-embed-text") || !strings.Contains(detail, "set by search.min_cosine") {
		t.Fatalf("doctor of strict: %s", detail)
	}

	// models and workspaces: global, and names and folders only.
	r = c.ok("models", nil)
	if chat, _ := r.structured["chat"].(map[string]any); chat["model"] != "qwen-test" || r.structured["embedding"] != nil {
		t.Fatalf("models: %v", r.structured)
	}
	r = c.ok("workspaces", nil)
	list, _ := r.structured["workspaces"].([]any)
	if len(list) != 3 || sortedKeys(r.structured) != "active default workspaces" {
		t.Fatalf("workspaces: %v", r.structured)
	}
	for i, name := range []string{"default", "work", "strict"} {
		w := list[i].(map[string]any)
		if sortedKeys(w) != "folder name" || w["name"] != name || w["folder"] != workspaceFolder(d, name) {
			t.Errorf("workspace %d: %v", i, w)
		}
	}
	for _, never := range []string{`"search"`, `"ocr"`, "min_cosine", "other-embed", "trigram", "rerank"} {
		if strings.Contains(r.text, never) || strings.Contains(fmt.Sprint(r.raw), never) {
			t.Errorf("the workspace list holds %s: %s", never, r.text)
		}
	}

	// The reverse: globally hybrid with re-ranking and a floor no passage
	// reaches; work turns each of them off.
	d.Configure(both(apitest.HybridLocal(srv), func(c *config.Config) { c.Search.Rerank = config.RerankOn; c.Search.MinCosine = 0.99 }, spaces(d,
		space{name: "work", search: &config.SearchOverride{Mode: config.SearchKeyword, Rerank: config.RerankOff}},
		space{name: "strict", search: &config.SearchOverride{MinCosine: ptr(0.0)}},
	)))
	run(t, c, "")
	seen = len(srv.Requests())
	r = c.ok("search", args("", "question", notesQuestion))
	if r.structured["mode"] != "hybrid" || inVector(r) || embedded(t, srv, seen) != "nomic-embed-text" {
		t.Fatalf("search under a global floor of 0.99: %v", r.structured)
	}
	if r = c.ok("search", args("strict", "question", budgetQuestion)); r.structured["mode"] != "hybrid" || !inVector(r) {
		t.Fatalf("search in a workspace with an explicit floor of 0: %v", r.structured)
	}
	seen = len(srv.Requests())
	if r = c.ok("search", args("work", "question", budgetQuestion)); r.structured["mode"] != "keyword" || inVector(r) || len(srv.Requests()) != seen {
		t.Fatalf("search in a keyword workspace under a global hybrid: %v", r.structured)
	}
	before = reranks.Load()
	r = c.ok("ask", args("work", "question", budgetQuestion))
	if r.structured["outcome"] != "answered" || r.structured["mode"] != "keyword" || r.structured["reranked"] != false || reranks.Load() != before {
		t.Fatalf("ask in a workspace that turns re-ranking off: %v", r.structured)
	}
	r = c.ok("ask", args("", "question", notesQuestion))
	if r.structured["outcome"] != "answered" || r.structured["reranked"] != true || reranks.Load() != before+1 {
		t.Fatalf("ask under a global re-ranking: %v", r.structured)
	}
	if ck := checkOf(t, c.ok("doctor", args("work")), "embedding model"); ck["status"] != "skip" {
		t.Fatalf("doctor of a keyword workspace under a global hybrid: %v", ck)
	}
	if detail, _ := checkOf(t, c.ok("doctor", nil), "embedding model")["detail"].(string); !strings.Contains(detail, "relevance floor 0.99") {
		t.Fatalf("doctor under a global floor: %s", detail)
	}
	r = c.ok("models", nil)
	if emb, _ := r.structured["embedding"].(map[string]any); emb["model"] != "nomic-embed-text" || emb["backend"] != "local" {
		t.Fatalf("models under a global hybrid: %v", r.structured)
	}
	// The environment is part of the global settings.
	d.Environ["IDXR_EMBED_MODEL"] = "env-embed"
	r = c.ok("models", nil)
	if emb, _ := r.structured["embedding"].(map[string]any); emb["model"] != "env-embed" {
		t.Fatalf("models with IDXR_EMBED_MODEL: %v", r.structured)
	}
}

// workspace-search-settings 3.2, MCP, "Estimate uses workspace embedding
// overrides": the model and the price of the workspace, and a price of 0.
func TestWorkspaceOverrideEstimateTool(t *testing.T) {
	srv, _ := overrideModels(t)
	d := apitest.New(t)
	d.Configure(both(apitest.HybridLocal(srv), spaces(d, space{name: "work"}, space{name: "pricey"}, space{name: "home"})))
	svc := d.Service()
	for _, w := range []string{"", "work", "pricey", "home"} {
		d.Index(svc, w)
	}
	c := handshake(t, svc)
	seen := len(srv.Requests())
	estimate := func(workspace string) map[string]any {
		t.Helper()
		return c.ok("estimate", args(workspace)).structured
	}
	if got := estimate("work"); got["passages"] != float64(0) {
		t.Fatalf("embedded with the global model: %v", got)
	}

	d.Configure(both(apitest.HybridLocal(srv), spaces(d, space{name: "work", search: &config.SearchOverride{EmbeddingModel: "other-embed"}},
		space{name: "pricey"}, space{name: "home"})))
	if got := estimate("work"); got["passages"] != float64(2) || got["remote"] != false {
		t.Fatalf("a workspace with another model: %v", got)
	}
	if got := estimate(""); got["passages"] != float64(0) {
		t.Fatalf("the workspace without overrides: %v", got)
	}

	d.Configure(both(apitest.HybridRemote(srv), func(c *config.Config) { c.Search.EmbeddingPricePerMillion = 5; c.Local.URL = srv.URL },
		spaces(d,
			space{name: "work", search: &config.SearchOverride{EmbeddingPricePerMillion: ptr(0.0)}},
			space{name: "pricey", search: &config.SearchOverride{EmbeddingPricePerMillion: ptr(9.0)}},
			space{name: "home", search: &config.SearchOverride{EmbeddingBackend: config.EmbedLocal, EmbeddingModel: "nomic-embed-text"}},
		)))
	if got := estimate(""); got["remote"] != true || got["price_per_million"] != float64(5) || got["cost_usd"].(float64) <= 0 {
		t.Fatalf("the global price: %v", got)
	}
	if got := estimate("work"); got["remote"] != true || got["price_per_million"] != float64(0) || got["cost_usd"] != float64(0) ||
		got["passages"] != float64(2) {
		t.Fatalf("a workspace price of 0: %v", got)
	}
	if got := estimate("pricey"); got["remote"] != true || got["price_per_million"] != float64(9) || got["cost_usd"].(float64) <= 0 {
		t.Fatalf("a workspace price of 9: %v", got)
	}
	if got := estimate("home"); got["remote"] != false || got["price_per_million"] != float64(0) || got["passages"] != float64(0) {
		t.Fatalf("a workspace that embeds locally: %v", got)
	}
	if n := len(srv.Requests()) - seen; n != 0 {
		t.Fatalf("the estimates made %d model requests", n)
	}
}

// workspace-search-settings 3.2, MCP, "Omitted workspace uses the active
// workspace" and "Server default workspace uses its overrides".
func TestWorkspaceOverrideToolSelection(t *testing.T) {
	srv, _ := overrideModels(t)
	d := apitest.New(t)
	set := func(active string) {
		d.Configure(both(apitest.LocalChat(srv), spaces(d,
			space{name: "default", search: &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingModel: "nomic-embed-text"}},
			space{name: "work"},
			space{name: "side", search: &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingModel: "other-embed"}},
		), func(c *config.Config) { c.Active = active }))
	}
	set("default")
	svc := d.Service()
	for _, w := range []string{"default", "work", "side"} {
		d.Index(svc, w)
	}
	// uses is the mode and the embedding models of one search, and the path
	// of its first hit, which says whose folder was searched.
	uses := func(c *client, workspace, question string) string {
		t.Helper()
		seen := len(srv.Requests())
		r := c.ok("search", args(workspace, "question", question))
		hits := r.structured["hits"].([]any)
		if len(hits) == 0 {
			t.Fatalf("search in %q found nothing", workspace)
		}
		folder := "added"
		if p := hits[0].(map[string]any)["path"]; p == "garden.md" || p == "pricing.md" {
			folder = "notes"
		}
		return strings.TrimSpace(folder + " " + r.structured["mode"].(string) + " " + embedded(t, srv, seen))
	}

	// A server with no workspace of its own: the active one's overrides.
	c := handshake(t, svc)
	if got := uses(c, "", notesQuestion); got != "notes hybrid nomic-embed-text" {
		t.Errorf("the active workspace: %s", got)
	}
	if got := uses(c, "work", budgetQuestion); got != "added keyword" {
		t.Errorf("a named workspace without overrides: %s", got)
	}
	if got := uses(c, "side", budgetQuestion); got != "added hybrid other-embed" {
		t.Errorf("a named workspace with overrides: %s", got)
	}
	if detail, _ := checkOf(t, c.ok("doctor", nil), "embedding model")["detail"].(string); !strings.Contains(detail, "nomic-embed-text") {
		t.Errorf("doctor of the active workspace: %s", detail)
	}
	seen := len(srv.Requests())
	if r := c.ok("ask", args("", "question", notesQuestion)); r.structured["outcome"] != "answered" ||
		r.structured["mode"] != "hybrid" || !strings.Contains(embedded(t, srv, seen), "nomic-embed-text") {
		t.Errorf("ask of the active workspace: %v, embedded %s", r.structured, embedded(t, srv, seen))
	}

	// A server started for side: side's overrides when none is named.
	opts := d.Options()
	opts.Workspace = "side"
	sideSvc := api.New(opts)
	defer sideSvc.Close()
	side := handshake(t, sideSvc)
	if got := uses(side, "", budgetQuestion); got != "added hybrid other-embed" {
		t.Errorf("a server for side: %s", got)
	}
	if got := uses(side, "default", notesQuestion); got != "notes hybrid nomic-embed-text" {
		t.Errorf("a server for side, asked for default: %s", got)
	}
	if got := uses(side, "work", budgetQuestion); got != "added keyword" {
		t.Errorf("a server for side, asked for work: %s", got)
	}
	if detail, _ := checkOf(t, side.ok("doctor", nil), "embedding model")["detail"].(string); !strings.Contains(detail, "other-embed") {
		t.Errorf("doctor of a server for side: %s", detail)
	}
	if r := side.ok("estimate", nil); r.structured["passages"] != float64(0) {
		t.Errorf("estimate of a server for side: %v", r.structured)
	}
	seen = len(srv.Requests())
	if r := side.ok("ask", args("", "question", budgetQuestion)); r.structured["outcome"] != "answered" ||
		r.structured["mode"] != "hybrid" || !strings.Contains(embedded(t, srv, seen), "other-embed") {
		t.Errorf("ask of a server for side: %v, embedded %s", r.structured, embedded(t, srv, seen))
	}
	// A server started for work, which has no overrides: the global
	// settings, whatever the active workspace has.
	opts.Workspace = "work"
	workSvc := api.New(opts)
	defer workSvc.Close()
	work := handshake(t, workSvc)
	if got := uses(work, "", budgetQuestion); got != "added keyword" {
		t.Errorf("a server for work: %s", got)
	}
	if ck := checkOf(t, work.ok("doctor", nil), "embedding model"); ck["status"] != "skip" {
		t.Errorf("doctor of a server for work: %v", ck)
	}

	// Another workspace is made active.
	set("side")
	if got := uses(c, "", budgetQuestion); got != "added hybrid other-embed" {
		t.Errorf("with side active: %s", got)
	}
	set("work")
	if got := uses(c, "", budgetQuestion); got != "added keyword" {
		t.Errorf("with work active: %s", got)
	}
}

// workspace-search-settings 3.2, MCP: index_start with the active workspace
// and with a server default workspace uses that workspace's overrides when
// the call names none.
func TestWorkspaceOverrideOmittedIndexStart(t *testing.T) {
	srv, _ := overrideModels(t)
	d := apitest.New(t)
	d.Configure(both(apitest.LocalChat(srv), spaces(d,
		space{name: "default", search: &config.SearchOverride{Tokenizer: "unicode"}},
		space{name: "side", search: &config.SearchOverride{Tokenizer: "trigram"}},
	)))
	svc := d.Service()
	c := handshake(t, svc)
	if name := run(t, c, ""); name != "default" {
		t.Fatalf("index_start with the active workspace was for %q", name)
	}
	if got := indexMeta(t, d, "default", index.MetaSearchTokenizer); got != "unicode" {
		t.Fatalf("the active workspace's index records %q", got)
	}
	opts := d.Options()
	opts.Workspace = "side"
	sideSvc := api.New(opts)
	defer sideSvc.Close()
	side := handshake(t, sideSvc)
	if name := run(t, side, ""); name != "side" {
		t.Fatalf("index_start with the server default was for %q", name)
	}
	if got := indexMeta(t, d, "side", index.MetaSearchTokenizer); got != "trigram" {
		t.Fatalf("the server default workspace's index records %q", got)
	}
}

// confirm records the egress confirmation of a workspace, as the setup
// screen does when a person confirms it.
func confirm(t *testing.T, d *apitest.Desk, cfg config.Config, workspace string) {
	t.Helper()
	s, err := sess.Open(sess.Options{ConfigPath: d.ConfigPath, CacheBase: d.Cache, StateDir: d.State, Config: &cfg, Workspace: workspace,
		Confirmed: true, Getenv: d.Getenv, SecretsFor: d.SecretsFor})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}

func remoteRequests(srv *llmtest.Server) int {
	return srv.Count("/v1/embeddings") + srv.Count("/v1/models") + srv.Count("/v1/chat/completions")
}

// workspace-search-settings 3.2, MCP, "Egress confirmation follows the
// workspace": the tools that could send are refused for a workspace whose
// overrides turn remote embeddings on, until a person confirmed it.
func TestWorkspaceOverrideToolEgressEnabledByWorkspace(t *testing.T) {
	srv, _ := overrideModels(t)
	d := apitest.New(t)
	cfg := d.Configure(both(apitest.LocalChat(srv), func(c *config.Config) { c.Remote.URL = srv.URL + "/v1" }, spaces(d,
		space{name: "work", search: &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "embed-test", EmbeddingPricePerMillion: ptr(9.0)}})))
	d.Secrets.Value = "sk-secret-0123456789abcdef"
	svc := d.Service()
	c := handshake(t, svc)

	// The workspace without overrides is served.
	run(t, c, "")
	if r := c.ok("search", args("", "question", notesQuestion)); r.structured["mode"] != "keyword" || len(r.structured["hits"].([]any)) == 0 {
		t.Fatalf("search with no overrides: %v", r.structured)
	}
	if r := c.ok("ask", args("", "question", notesQuestion)); r.structured["outcome"] != "answered" {
		t.Fatalf("ask with no overrides: %v", r.structured)
	}

	before := apitest.Tree(t, d.Base)
	for _, tc := range []struct {
		tool string
		args any
	}{
		{"search", args("work", "question", budgetQuestion)},
		{"ask", args("work", "question", budgetQuestion)},
		{"ask", args("work", "question", budgetQuestion, "session", "new")},
		{"index_start", args("work")},
	} {
		r := c.fails(tc.tool, tc.args, "Run idxr --setup in a terminal")
		if !strings.Contains(r.text, "Nothing has been sent") || !strings.Contains(r.text, workspaceFolder(d, "work")) {
			t.Fatalf("%s: %s", tc.tool, r.text)
		}
		for _, secret := range []string{"sk-secret", srv.URL} {
			if strings.Contains(r.text, secret) {
				t.Fatalf("%s: the error holds %q: %s", tc.tool, secret, r.text)
			}
		}
	}
	logged(t, c, "idxr: mcp search "+api.CodeForbiddenEgress, "idxr: mcp ask "+api.CodeForbiddenEgress, "idxr: mcp index_start "+api.CodeForbiddenEgress)
	if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a refused call changed something:\n%v\n%v", before, after)
	}
	// doctor reports, and says so for that workspace only.
	unconfirmed := func(workspace string) bool {
		t.Helper()
		r := c.ok("doctor", args(workspace))
		for _, ck := range r.structured["checks"].([]any) {
			m := ck.(map[string]any)
			if m["status"] == "fail" && strings.Contains(fmt.Sprint(m["detail"], m["hint"]), "confirm") {
				return true
			}
		}
		return false
	}
	if !unconfirmed("work") || unconfirmed("") {
		t.Fatalf("doctor: unconfirmed for work %v, for default %v", unconfirmed("work"), unconfirmed(""))
	}
	if n := remoteRequests(srv); n != 0 {
		t.Fatalf("%d requests reached the endpoint: %+v", n, srv.Requests())
	}

	// Confirmed in the setup screen: the same calls work, with the remote
	// model and the workspace's price.
	confirm(t, d, cfg, "work")
	_, plan := runWithPlan(t, c, "work")
	if plan == nil || plan["remote"] != true || plan["price_per_million"] != float64(9) {
		t.Fatalf("the index run plan: %v", plan)
	}
	if got := indexMeta(t, d, "work", index.MetaEmbeddingModel); got != "embed-test" {
		t.Fatalf("the index of work records the model %q", got)
	}
	embeds := srv.Count("/v1/embeddings")
	if r := c.ok("search", args("work", "question", budgetQuestion)); r.structured["mode"] != "hybrid" || !inVector(r) ||
		srv.Count("/v1/embeddings") != embeds+1 {
		t.Fatalf("search after confirmation: %v", r.structured)
	}
	if got := indexMeta(t, d, "", index.MetaConfirmedEgress); got != "" {
		t.Fatalf("the index of the default workspace holds the confirmation %q", got)
	}
}

// workspace-search-settings 3.2, MCP, "Disabled remote embeddings need no
// confirmation": under global remote embeddings that were not confirmed, a
// workspace whose overrides turn them off is served and sends nothing.
func TestWorkspaceOverrideToolEgressDisabledByWorkspace(t *testing.T) {
	srv, _ := overrideModels(t)
	d := apitest.New(t)
	d.Configure(both(apitest.LocalChat(srv), apitest.HybridRemote(srv), spaces(d,
		space{name: "kw", search: &config.SearchOverride{Mode: config.SearchKeyword}},
		space{name: "home", search: &config.SearchOverride{EmbeddingBackend: config.EmbedLocal, EmbeddingModel: "nomic-embed-text"}})))
	d.Secrets.Value = "sk-secret-0123456789abcdef"
	c := handshake(t, d.Service())

	c.fails("search", args("", "question", notesQuestion), "Run idxr --setup in a terminal")
	c.fails("ask", args("", "question", notesQuestion), "Run idxr --setup in a terminal")
	c.fails("index_start", nil, "Run idxr --setup in a terminal")

	run(t, c, "kw")
	seen := len(srv.Requests())
	r := c.ok("search", args("kw", "question", budgetQuestion))
	if r.structured["mode"] != "keyword" || r.structured["notice"] != "" || inVector(r) || len(r.structured["hits"].([]any)) == 0 ||
		len(srv.Requests()) != seen {
		t.Fatalf("search in the keyword workspace: %v", r.structured)
	}
	if r = c.ok("ask", args("kw", "question", budgetQuestion)); r.structured["outcome"] != "answered" || r.structured["mode"] != "keyword" {
		t.Fatalf("ask in the keyword workspace: %v", r.structured)
	}

	seen = len(srv.Requests())
	run(t, c, "home")
	r = c.ok("search", args("home", "question", budgetQuestion))
	if r.structured["mode"] != "hybrid" || r.structured["notice"] != "" || !inVector(r) {
		t.Fatalf("search in the local workspace: %v", r.structured)
	}
	if got := embedded(t, srv, seen); !strings.HasPrefix(got, "nomic-embed-text") || !strings.HasSuffix(got, ",nomic-embed-text") {
		t.Fatalf("the local workspace embedded with %s", got)
	}

	if n := remoteRequests(srv); n != 0 {
		t.Fatalf("%d requests reached the endpoint: %+v", n, srv.Requests())
	}
	for _, w := range []string{"kw", "home"} {
		if got := indexMeta(t, d, w, index.MetaConfirmedEgress); got != "" {
			t.Fatalf("the index of %q holds the confirmation %q", w, got)
		}
	}
	c.fails("search", args("", "question", notesQuestion), "Run idxr --setup in a terminal")
}

// workspace-search-settings 3.2, MCP, "Workspace override makes tools
// open-world" and "Search open-world only with remote embeddings": search
// and index_start are open-world when the global settings or any
// workspace's effective settings use remote embeddings; ask and doctor
// always are, and no other tool is.
func TestOpenWorldHintWithWorkspaceOverrides(t *testing.T) {
	srv, _ := overrideModels(t)
	d := apitest.New(t)
	d.Configure(nil)
	c := connect(t, d.Service())
	remote := &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "embed-test"}
	url := func(c *config.Config) { c.Remote.URL = srv.URL + "/v1" }
	cases := []struct {
		name string
		cfg  func(*config.Config)
		want bool // search and index_start
	}{
		{"global and every workspace local", both(apitest.HybridLocal(srv), url, spaces(d,
			space{name: "work", search: &config.SearchOverride{EmbeddingModel: "other-embed", Tokenizer: "trigram"}},
			space{name: "side", search: &config.SearchOverride{Mode: config.SearchKeyword}})), false},
		{"global keyword and no overrides", both(url, spaces(d, space{name: "work"})), false},
		{"a workspace that is not active", both(apitest.LocalChat(srv), url, spaces(d, space{name: "work"}, space{name: "side", search: remote})), true},
		{"the active workspace", both(url, spaces(d, space{name: "default", search: remote}, space{name: "work"})), true},
		{"a remote backend in a workspace that stays keyword", both(url, spaces(d,
			space{name: "work", search: &config.SearchOverride{EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "embed-test"}})), false},
		{"global", both(apitest.HybridRemote(srv), spaces(d, space{name: "work"})), true},
		{"global, turned off by every workspace", both(apitest.HybridRemote(srv), spaces(d,
			space{name: "default", search: &config.SearchOverride{Mode: config.SearchKeyword}},
			space{name: "work", search: &config.SearchOverride{EmbeddingBackend: config.EmbedLocal, EmbeddingModel: "nomic-embed-text"}})), true},
		{"remote chat alone", both(apitest.RemoteChat(srv), spaces(d, space{name: "work", search: &config.SearchOverride{Rerank: config.RerankOn}})), false},
	}
	for _, tc := range cases {
		d.Configure(tc.cfg)
		res := c.result("tools/list", nil)
		seen := 0
		for _, item := range res["tools"].([]any) {
			tool := item.(map[string]any)
			name := tool["name"].(string)
			want := name == "ask" || name == "doctor"
			if name == "search" || name == "index_start" {
				want = tc.want
			}
			if got := tool["annotations"].(map[string]any)["openWorldHint"]; got != want {
				t.Errorf("%s: %s has openWorldHint %v, want %v", tc.name, name, got, want)
			}
			seen++
		}
		if seen != len(toolNames) {
			t.Fatalf("%s: %d tools", tc.name, seen)
		}
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("listing the tools contacted the model service %d times", n)
	}
}
