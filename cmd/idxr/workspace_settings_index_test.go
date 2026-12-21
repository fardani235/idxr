package main

import (
	"math"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// These tests cover the search and OCR settings a workspace sets for itself
// through indexing, questions, and the doctor report
// (workspace-search-settings 3.1). The index is kept for the folder, so what
// a run used is read from the index of each folder.

const planNote = "# Plan\n\nThe spring plan names three milestones for the sourdough bakery.\n"

// recordedIn is the value the index of folder records under key.
func (d *desk) recordedIn(folder, key string) string {
	d.t.Helper()
	root, err := index.ResolveRoot(folder)
	if err != nil {
		d.t.Fatal(err)
	}
	_, file := index.Location(d.cache, root)
	s, err := index.Open(file)
	if err != nil {
		d.t.Fatal(err)
	}
	defer s.Close()
	v, err := s.Meta(key)
	if err != nil {
		d.t.Fatal(err)
	}
	return v
}

// wantRecorded checks the tokenizer, the embedding model, and the OCR
// language the index of folder records.
func (d *desk) wantRecorded(what, folder, tok, model, language string) {
	d.t.Helper()
	got := []string{d.recordedIn(folder, index.MetaSearchTokenizer), d.recordedIn(folder, index.MetaEmbeddingModel),
		d.recordedIn(folder, index.MetaOCRLanguage)}
	if want := []string{tok, model, language}; !reflect.DeepEqual(got, want) {
		d.t.Fatalf("%s: the index of %s records tokenizer, model, OCR language %q, want %q", what, filepath.Base(folder), got, want)
	}
}

// settingsDesk is a desk with fake OCR programs and a second folder, work,
// that holds one note and the scanned PDF. The notes hold two notes and the
// same PDF. No configuration is written.
func settingsDesk(t *testing.T) (d *desk, work string, calls func() int, langs func() []string) {
	t.Helper()
	d, calls, langs, _ = ocrDeskLang(t, "91")
	work = filepath.Join(d.base, "home", "work")
	d.write(work, "plan.md", planNote)
	scan, err := os.ReadFile(filepath.Join(d.notes, "scan.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	d.write(work, "scan.pdf", string(scan))
	return d, work, calls, langs
}

// indexRun runs idxr index --json --quiet with args and returns its document.
func (d *desk) indexRun(args ...string) map[string]any {
	d.t.Helper()
	r := d.run(append([]string{"index", "--json", "--quiet"}, args...)...)
	wantStatus(d.t, r, exitOK)
	doc, _ := document(d.t, r.stdout)
	if doc["error"] != "" || doc["rebuilt"] != "" {
		d.t.Fatalf("index %v: %s", args, r.stdout)
	}
	return doc
}

// embedModels are the models the embedding requests a server received named,
// in order, without repeats next to each other.
func embedModels(t *testing.T, srv *llmtest.Server) []string {
	t.Helper()
	var out []string
	for _, r := range srv.Requests() {
		if r.Path != "/api/embed" && r.Path != "/v1/embeddings" {
			continue
		}
		model, _ := object(t, r.Body)["model"].(string)
		if len(out) == 0 || out[len(out)-1] != model {
			out = append(out, model)
		}
	}
	return out
}

// k: two workspaces with a tokenizer, a search mode and embedding model, a
// relevance floor, re-ranking, and an OCR language of their own. Each is
// indexed with its own; a search does not re-rank; ask re-ranks only where
// the workspace's setting is on.
func TestWorkspaceSettingsEachWorkspaceRunsWithItsOwn(t *testing.T) {
	d, work, calls, langs := settingsDesk(t)
	d.probes = steadyProbes()
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"), llmtest.EmbedModel("mxbai-embed-large"))
	defer srv.Close()
	srv.Answer = func(messages []llmtest.ChatMessage) []string {
		if len(messages) > 0 && messages[0].Content == llm.RerankPrompt {
			return []string{"[2,1]"}
		}
		return llmtest.DefaultAnswer(messages)
	}
	// The global settings: keyword search, the English tokenizer, no
	// re-ranking, the default OCR language.
	d.configure(localChat(srv))
	d.setWorkspaces("default",
		wsEntry("default", d.notes, `"search":{"tokenizer":"unicode","rerank":"off"},"ocr":{"language":"deu"}`),
		wsEntry("work", work, `"search":{"mode":"hybrid","embedding_model":"mxbai-embed-large","tokenizer":"trigram","rerank":"on","min_cosine":0.35},"ocr":{"language":"ind+eng"}`),
	)
	before := d.configStamp()

	// The active workspace: keyword only, its tokenizer, its OCR language.
	doc := d.indexRun()
	if doc["folder"] != d.notes || doc["tokenizer"] != "unicode" || doc["embedding"] != nil || doc["files"] != 3.0 {
		t.Fatalf("default: %v", doc)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"deu"}) {
		t.Fatalf("default: OCR languages %v", got)
	}
	if n := srv.Count("/api/embed"); n != 0 {
		t.Fatalf("default: %d embedding requests for a keyword workspace", n)
	}
	d.wantRecorded("default", d.notes, "unicode", "", "deu")

	// The other workspace: embeddings with its model, its tokenizer, its
	// OCR language.
	doc = d.indexRun("--workspace", "work")
	if doc["folder"] != work || doc["tokenizer"] != "trigram" || doc["files"] != 2.0 {
		t.Fatalf("work: %v", doc)
	}
	if e := embedding(t, doc); e["passages"] != doc["passages"] || e["remote"] != false {
		t.Fatalf("work: embedding %v of %v passages", e, doc["passages"])
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"ind+eng"}) {
		t.Fatalf("work: OCR languages %v", got)
	}
	if got := embedModels(t, srv); !reflect.DeepEqual(got, []string{"mxbai-embed-large"}) {
		t.Fatalf("work: embedded with %v", got)
	}
	d.wantRecorded("work", work, "trigram", "mxbai-embed-large", "ind+eng")
	d.wantRecorded("default after work", d.notes, "unicode", "", "deu")

	// Both are settled: nothing is read, rebuilt, embedded, or recognized.
	ocrCalls, embeds := calls(), srv.Count("/api/embed")
	for _, args := range [][]string{nil, {"--workspace", "work"}, nil} {
		doc = d.indexRun(args...)
		if doc["indexed"] != 0.0 || doc["keyword_rebuilt"] != false || doc["embedding"] != nil {
			t.Fatalf("a settled run %v: %v", args, doc)
		}
	}
	if calls() != ocrCalls || srv.Count("/api/embed") != embeds {
		t.Fatalf("a settled run recognized or embedded again: %d OCR calls, %d embedding requests", calls()-ocrCalls, srv.Count("/api/embed")-embeds)
	}

	// The doctor report examines the workspace's settings: the tokenizer of
	// its index, its embedding model, and its relevance floor.
	report := func(args ...string) map[string]map[string]any {
		t.Helper()
		r := d.run(append([]string{"doctor", "--json"}, args...)...)
		doc, _ := document(t, r.stdout)
		return checks(t, doc)
	}
	c := report("--workspace", "work")
	if got := c["index"]["detail"].(string); !strings.Contains(got, "trigram tokenizer") {
		t.Fatalf("doctor, work: index %q", got)
	}
	if got := c["embedding model"]["detail"].(string); !strings.Contains(got, "relevance floor 0.35 for mxbai-embed-large") || !strings.Contains(got, "set by search.min_cosine") {
		t.Fatalf("doctor, work: embedding model %q", got)
	}
	c = report()
	if got := c["index"]["detail"].(string); !strings.Contains(got, "unicode tokenizer") {
		t.Fatalf("doctor, default: index %q", got)
	}
	if got := c["embedding model"]["detail"].(string); strings.Contains(got, "mxbai") || strings.Contains(got, "0.35") {
		t.Fatalf("doctor, default: embedding model %q", got)
	}

	// The tokenizer of each index answers the keyword part of a question: a
	// substring matches in the trigram index and not in the other one.
	const both = "spring plan milestones and the quokka ledger audit"
	cited := func(args ...string) (map[string]any, []string) {
		t.Helper()
		r := d.run(append([]string{"ask", "--json", "--quiet", "--no-index"}, args...)...)
		doc, _ := document(t, r.stdout)
		return doc, citationPaths(t, doc)
	}
	// Searching only: with no chat model nothing is re-ranked, also where
	// the workspace turns re-ranking on, and no chat request is made.
	d.environ["IDXR_CHAT"] = "none"
	doc, paths := cited("--workspace", "work", "ourdoug")
	if !reflect.DeepEqual(paths, []string{"plan.md"}) || doc["reranked"] != false || doc["rerank_notice"] != "" || doc["outcome"] != outcomeNoModel {
		t.Fatalf("search, work: %v %v", paths, doc)
	}
	if doc, paths = cited("ricin"); len(paths) != 0 || doc["reranked"] != false {
		t.Fatalf("search, default: a substring matched in a unicode index: %v", paths)
	}
	if doc, paths = cited("pricing"); !reflect.DeepEqual(paths, []string{"pricing.md"}) || doc["reranked"] != false {
		t.Fatalf("search, default: %v", paths)
	}
	if doc, paths = cited("--workspace", "work", both); len(paths) != 2 || doc["reranked"] != false {
		t.Fatalf("search, work: %v %v", paths, doc)
	}
	fused := paths
	delete(d.environ, "IDXR_CHAT")
	if rerank, answer := chatBodies(t, srv); len(rerank) != 0 || len(answer) != 0 {
		t.Fatalf("a search made %d re-ranking and %d answer requests", len(rerank), len(answer))
	}
	// The question was embedded with the workspace's model, and the keyword
	// workspace embedded nothing.
	if got := embedModels(t, srv); !reflect.DeepEqual(got, []string{"mxbai-embed-large"}) {
		t.Fatalf("questions were embedded with %v", got)
	}

	// The local API's search does not re-rank either.
	s := d.serve()
	if status, body := s.call("POST", "/v1/search", `{"question":"`+both+`","workspace":"work"}`); status != 200 || len(object(t, body)["hits"].([]any)) != 2 {
		t.Fatalf("API search, work: %d %s", status, body)
	}
	if status, body := s.call("POST", "/v1/search", `{"question":"ourdoug","workspace":"work"}`); status != 200 || len(object(t, body)["hits"].([]any)) != 1 {
		t.Fatalf("API search, work, a substring: %d %s", status, body)
	}
	if status, body := s.call("POST", "/v1/search", `{"question":"ricin"}`); status != 200 || len(object(t, body)["hits"].([]any)) != 0 {
		t.Fatalf("API search, default, a substring: %d %s", status, body)
	}
	s.stop()
	if rerank, answer := chatBodies(t, srv); len(rerank) != 0 || len(answer) != 0 {
		t.Fatalf("an API search made %d re-ranking and %d answer requests", len(rerank), len(answer))
	}

	// ask with a chat model re-ranks where the workspace's setting is on.
	doc, paths = cited("--workspace", "work", both)
	if doc["reranked"] != true || doc["outcome"] != "answered" || !reflect.DeepEqual(paths, []string{fused[1], fused[0]}) {
		t.Fatalf("ask, work: reranked %v, outcome %v, citations %v (the search gave %v)", doc["reranked"], doc["outcome"], paths, fused)
	}
	if rerank, answer := chatBodies(t, srv); len(rerank) != 1 || len(answer) != 1 {
		t.Fatalf("ask, work: %d re-ranking and %d answer requests", len(rerank), len(answer))
	}
	// And not where it is off.
	const defaultBoth = "pricing floor and tomatoes in the sun"
	doc, paths = cited(defaultBoth)
	if doc["reranked"] != false || doc["rerank_notice"] != "" || doc["outcome"] != "answered" || len(paths) != 2 {
		t.Fatalf("ask, default: reranked %v, outcome %v, citations %v", doc["reranked"], doc["outcome"], paths)
	}
	if rerank, answer := chatBodies(t, srv); len(rerank) != 1 || len(answer) != 2 {
		t.Fatalf("ask, default: %d re-ranking and %d answer requests", len(rerank), len(answer))
	}
	d.sameStamp(before)

	// The global setting turned on: the workspace that says off stays off,
	// and a variable wins over a workspace's own setting.
	wantStatus(t, d.run("config", "set", "--rerank", "on"), exitOK)
	if doc, _ = cited(defaultBoth); doc["reranked"] != false {
		t.Fatalf("ask, default, with the global setting on: reranked %v", doc["reranked"])
	}
	d.environ["IDXR_RERANK"] = "off"
	if doc, _ = cited("--workspace", "work", both); doc["reranked"] != false {
		t.Fatalf("ask, work, with IDXR_RERANK=off: reranked %v", doc["reranked"])
	}
	// The fake order names two passages and this question finds more, so the
	// call is what is counted, not what it returned.
	asked, _ := chatBodies(t, srv)
	d.environ["IDXR_RERANK"] = "on"
	cited(defaultBoth)
	if now, _ := chatBodies(t, srv); len(now) != len(asked)+1 {
		t.Fatalf("ask, default, with IDXR_RERANK=on: %d re-ranking requests", len(now)-len(asked))
	}
	delete(d.environ, "IDXR_RERANK")
	// Nothing of this changed what the indexes record.
	d.wantRecorded("at the end", work, "trigram", "mxbai-embed-large", "ind+eng")
	d.wantRecorded("at the end", d.notes, "unicode", "", "deu")
}

// k: the embedding estimate of a run is made with the workspace's embedding
// backend, model, and price. A workspace that sends passages to the API
// endpoint is refused until its folder is confirmed, while the others run.
func TestWorkspaceSettingsEstimateUsesTheWorkspaceModelAndPrice(t *testing.T) {
	d := newDesk(t)
	work := filepath.Join(d.base, "home", "work")
	d.write(work, "plan.md", planNote)
	d.write(work, "budget.md", "# Budget\n\nThe budget review moved the kettle purchase to the autumn quarter.\n")
	local := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"))
	defer local.Close()
	remote := llmtest.NewServer(llmtest.EmbedModel("embed-test"))
	defer remote.Close()
	remote.Key = "sk-test-estimate"
	d.environ["IDXR_API_KEY"] = remote.Key
	// The global settings embed on this machine; a price is set that does
	// not apply there.
	d.configure(func(c *config.Config) {
		hybridLocal(local)(c)
		c.Remote.URL = remote.URL + "/v1"
		c.Search.EmbeddingPricePerMillion = 0.02
	})
	const price = 1500.0
	d.setWorkspaces("default", wsEntry("default", d.notes, ""),
		wsEntry("work", work, `"search":{"embedding_backend":"remote","remote_embedding_model":"embed-test","embedding_price_per_million":1500}`))

	// Not confirmed for the work folder: refused, and nothing is sent.
	r := d.run("index", "--json", "--quiet", "--workspace", "work")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "sends data off this machine") || len(remote.Requests()) != 0 {
		t.Fatalf("an unconfirmed workspace: %d requests\n%s", len(remote.Requests()), r.stderr)
	}
	// The active workspace runs with the global settings, and needs no
	// confirmation: local, and no cost whatever the price.
	doc := d.indexRun()
	e := embedding(t, doc)
	if e["passages"] != 2.0 || e["remote"] != false || e["cost_usd"] != 0.0 || e["price_per_million"] != 0.0 {
		t.Fatalf("default: %v", e)
	}
	if got := embedModels(t, local); !reflect.DeepEqual(got, []string{"nomic-embed-text"}) || len(remote.Requests()) != 0 {
		t.Fatalf("default: embedded with %v, %d requests to the endpoint", got, len(remote.Requests()))
	}
	localEmbeds := local.Count("/api/embed")

	// Confirmed for the work folder, as the setup screen does.
	cfg, _, err := config.Load(d.cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Select("work"); err != nil {
		t.Fatal(err)
	}
	d.confirm(cfg)
	r = d.run("index", "--json", "--workspace", "work")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	e = embedding(t, doc)
	tokens, _ := e["tokens"].(float64)
	wantCost := math.Round(tokens*price/1_000_000*1e6) / 1e6
	if e["passages"] != 2.0 || tokens < 2 || e["remote"] != true || e["price_per_million"] != price || e["cost_usd"] != wantCost || wantCost < 0.01 {
		t.Fatalf("work: %v, want the cost %v", e, wantCost)
	}
	if !strings.Contains(r.stderr, "idxr: Embedding 2 passages: about ") || !strings.Contains(r.stderr, ", about $") {
		t.Fatalf("work: standard error:\n%s", r.stderr)
	}
	if got := embedModels(t, remote); !reflect.DeepEqual(got, []string{"embed-test"}) {
		t.Fatalf("work: embedded with %v", got)
	}
	if local.Count("/api/embed") != localEmbeds {
		t.Fatal("work: passages were embedded on this machine")
	}
	if got := []string{d.recordedIn(work, index.MetaEmbeddingModel), d.recordedIn(work, index.MetaEmbeddingBackend),
		d.recordedIn(d.notes, index.MetaEmbeddingModel), d.recordedIn(d.notes, index.MetaEmbeddingBackend)}; got[0] != "embed-test" ||
		got[2] != "nomic-embed-text" || got[1] == got[3] {
		t.Fatalf("recorded models and backends %q", got)
	}

	// A new note in each: the estimate of each run is its workspace's.
	d.write(work, "kettle.md", "# Kettle\n\nThe kettle is descaled on the first Monday of every month.\n")
	d.write(d.notes, "bicycle.md", "# Bicycle\n\nA further note about bicycles and their maintenance schedule.\n")
	requests := len(remote.Requests())
	if e = embedding(t, d.indexRun()); e["passages"] != 1.0 || e["remote"] != false || e["price_per_million"] != 0.0 || e["cost_usd"] != 0.0 {
		t.Fatalf("default, a new note: %v", e)
	}
	if len(remote.Requests()) != requests {
		t.Fatal("default: a request reached the endpoint")
	}
	// A variable wins over the workspace's price.
	d.environ["IDXR_EMBED_PRICE"] = "3000"
	if e = embedding(t, d.indexRun("--workspace", "work")); e["passages"] != 1.0 || e["remote"] != true || e["price_per_million"] != 3000.0 {
		t.Fatalf("work, a new note, with IDXR_EMBED_PRICE: %v", e)
	}
	delete(d.environ, "IDXR_EMBED_PRICE")

	// A folder run on the workspace's folder uses the global settings: the
	// passages are embedded again on this machine, and nothing is sent.
	requests = len(remote.Requests())
	r = d.run("index", "--json", "--quiet", "--folder", work)
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if e = embedding(t, doc); e["passages"] != doc["passages"] || e["remote"] != false || e["price_per_million"] != 0.0 {
		t.Fatalf("a folder run: %v of %v passages", e, doc["passages"])
	}
	if len(remote.Requests()) != requests || d.recordedIn(work, index.MetaEmbeddingModel) != "nomic-embed-text" {
		t.Fatalf("a folder run: %d requests to the endpoint, model %q", len(remote.Requests())-requests, d.recordedIn(work, index.MetaEmbeddingModel))
	}
}

// l: a changed workspace setting is applied by the rule that was there, to
// that workspace's folder only: a tokenizer rebuilds the keyword index from
// the stored passages, an embedding model embeds again, an OCR language
// recognizes the scanned PDF again, and so does taking the language away.
func TestWorkspaceOverrideChangeAppliesToThatFolderOnlyOCR(t *testing.T) {
	d, work, calls, langs := settingsDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"), llmtest.EmbedModel("mxbai-embed-large"))
	defer srv.Close()
	d.configure(hybridLocal(srv)) // both workspaces embed, with the global model
	set := func(workSettings string) {
		t.Helper()
		d.setWorkspaces("default", wsEntry("default", d.notes, ""), wsEntry("work", work, workSettings))
	}
	set(`"search":{"tokenizer":"unicode"},"ocr":{"language":"ind"}`)

	if doc := d.indexRun(); doc["indexed"] != 3.0 || doc["tokenizer"] != "english" {
		t.Fatalf("default, first run: %v", doc)
	}
	if doc := d.indexRun("--workspace", "work"); doc["indexed"] != 2.0 || doc["tokenizer"] != "unicode" {
		t.Fatalf("work, first run: %v", doc)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"eng", "ind"}) {
		t.Fatalf("first runs: OCR languages %v", got)
	}
	d.wantRecorded("first run", d.notes, "english", "nomic-embed-text", "eng")
	d.wantRecorded("first run", work, "unicode", "nomic-embed-text", "ind")

	// untouched runs the other workspace and checks that nothing happened
	// to its index.
	untouched := func(what string) {
		t.Helper()
		ocr, embeds := calls(), srv.Count("/api/embed")
		doc := d.indexRun()
		if doc["folder"] != d.notes || doc["indexed"] != 0.0 || doc["keyword_rebuilt"] != false || doc["embedding"] != nil ||
			doc["tokenizer"] != "english" || doc["warning"] != "" {
			t.Fatalf("%s: the other workspace: %v", what, doc)
		}
		if calls() != ocr || srv.Count("/api/embed") != embeds {
			t.Fatalf("%s: the other workspace recognized or embedded again", what)
		}
		d.wantRecorded(what+", the other workspace", d.notes, "english", "nomic-embed-text", "eng")
	}

	// The tokenizer: the keyword index is rebuilt from the stored passages.
	// No file is read, nothing is recognized, nothing is embedded.
	set(`"search":{"tokenizer":"trigram"},"ocr":{"language":"ind"}`)
	// The files cannot be read at all during the rebuild.
	hidden := work + ".away"
	r := d.run("ask", "--json", "--quiet", "--no-index", "--workspace", "work", "ourdoug")
	if doc, _ := document(t, r.stdout); len(doc["citations"].([]any)) != 0 {
		t.Fatalf("before the run, a substring matched: %s", r.stdout)
	}
	ocr, embeds := calls(), srv.Count("/api/embed")
	r = d.run("index", "--json", "--quiet", "--workspace", "work")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["keyword_rebuilt"] != true || doc["tokenizer"] != "trigram" || doc["indexed"] != 0.0 || doc["unchanged"] != 2.0 ||
		doc["rebuilt"] != "" || doc["embedding"] != nil || doc["warning"] != "The keyword index was rebuilt for the trigram tokenizer." {
		t.Fatalf("after the tokenizer changed: %s", r.stdout)
	}
	if !strings.Contains(r.stderr, "idxr: The keyword index was rebuilt for the trigram tokenizer.\n") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	if calls() != ocr || srv.Count("/api/embed") != embeds {
		t.Fatalf("a keyword rebuild recognized (%d) or embedded (%d) again", calls()-ocr, srv.Count("/api/embed")-embeds)
	}
	d.wantRecorded("after the tokenizer changed", work, "trigram", "nomic-embed-text", "ind")
	// The stored passages answer with the new rules, with the files away.
	if err := os.Rename(work, hidden); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(work, 0o755); err != nil {
		t.Fatal(err)
	}
	r = d.run("ask", "--json", "--quiet", "--no-index", "--workspace", "work", "ourdoug")
	if !strings.Contains(r.stdout, `"path":"plan.md"`) {
		t.Fatalf("after the rebuild a substring does not match: %s", r.stdout)
	}
	if err := os.Remove(work); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(hidden, work); err != nil {
		t.Fatal(err)
	}
	untouched("after the tokenizer changed")
	// Settled.
	if doc := d.indexRun("--workspace", "work"); doc["keyword_rebuilt"] != false || doc["indexed"] != 0.0 || doc["warning"] != "" {
		t.Fatalf("the second run after the tokenizer changed: %v", doc)
	}

	// The embedding model: every passage of that folder is embedded again,
	// with the new model.
	set(`"search":{"tokenizer":"trigram","embedding_model":"mxbai-embed-large"},"ocr":{"language":"ind"}`)
	ocr = calls()
	r = d.run("index", "--json", "--quiet", "--workspace", "work")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if e := embedding(t, doc); e["passages"] != doc["passages"] || doc["passages"] != 2.0 || doc["keyword_rebuilt"] != false {
		t.Fatalf("after the model changed: %s", r.stdout)
	}
	if got := embedModels(t, srv); got[len(got)-1] != "mxbai-embed-large" {
		t.Fatalf("after the model changed: embedded with %v", got)
	}
	if calls() != ocr {
		t.Fatal("embedding again recognized the PDF again")
	}
	d.wantRecorded("after the model changed", work, "trigram", "mxbai-embed-large", "ind")
	models := embedModels(t, srv)
	untouched("after the model changed")
	if got := embedModels(t, srv); !reflect.DeepEqual(got, models) {
		t.Fatalf("the other workspace embedded: %v", got)
	}
	if doc := d.indexRun("--workspace", "work"); doc["embedding"] != nil || doc["indexed"] != 0.0 {
		t.Fatalf("the second run after the model changed: %v", doc)
	}

	// The OCR language: the scanned PDF of that folder, and nothing else, is
	// read again and recognized with it.
	langs()
	set(`"search":{"tokenizer":"trigram","embedding_model":"mxbai-embed-large"},"ocr":{"language":"deu"}`)
	if doc := d.indexRun("--workspace", "work"); doc["indexed"] != 1.0 || doc["unchanged"] != 1.0 || doc["keyword_rebuilt"] != false {
		t.Fatalf("after the OCR language changed: %v", doc)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"deu"}) {
		t.Fatalf("after the OCR language changed: languages %v", got)
	}
	d.wantRecorded("after the OCR language changed", work, "trigram", "mxbai-embed-large", "deu")
	untouched("after the OCR language changed")
	if doc := d.indexRun("--workspace", "work"); doc["indexed"] != 0.0 {
		t.Fatalf("the second run after the OCR language changed: %v", doc)
	}
	if got := langs(); len(got) != 0 {
		t.Fatalf("a settled language recognized again: %v", got)
	}

	// The OCR setting taken away: the workspace inherits the global
	// language, which is not the recorded one, so the PDF is read again.
	set(`"search":{"tokenizer":"trigram","embedding_model":"mxbai-embed-large"}`)
	if doc := d.indexRun("--workspace", "work"); doc["indexed"] != 1.0 || doc["unchanged"] != 1.0 {
		t.Fatalf("after the OCR setting was removed: %v", doc)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"eng"}) {
		t.Fatalf("after the OCR setting was removed: languages %v", got)
	}
	d.wantRecorded("after the OCR setting was removed", work, "trigram", "mxbai-embed-large", "eng")
	untouched("after the OCR setting was removed")

	// A setting given to the other workspace is applied to its folder only.
	d.setWorkspaces("default", wsEntry("default", d.notes, `"ocr":{"language":"fra"}`),
		wsEntry("work", work, `"search":{"tokenizer":"trigram","embedding_model":"mxbai-embed-large"}`))
	if doc := d.indexRun("--workspace", "work"); doc["indexed"] != 0.0 || doc["keyword_rebuilt"] != false || doc["embedding"] != nil {
		t.Fatalf("work, after the other workspace changed: %v", doc)
	}
	if got := langs(); len(got) != 0 {
		t.Fatalf("work recognized again: %v", got)
	}
	if doc := d.indexRun(); doc["indexed"] != 1.0 {
		t.Fatalf("default, after its OCR language was set: %v", doc)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"fra"}) {
		t.Fatalf("default: languages %v", got)
	}
	d.wantRecorded("at the end", d.notes, "english", "nomic-embed-text", "fra")
	d.wantRecorded("at the end", work, "trigram", "mxbai-embed-large", "eng")
}

// m: a run that is given a folder uses the global settings, also when a
// workspace names that folder and sets its own. The next run of the
// workspace applies its own: the keyword index is rebuilt and the scanned
// PDF is recognized again.
func TestWorkspaceOverrideFolderRunUsesTheGlobalSettingsOCR(t *testing.T) {
	d, work, _, langs := settingsDesk(t)
	d.configure(nil) // keyword search, the English tokenizer, OCR in English
	d.setWorkspaces("default", wsEntry("default", d.notes, ""),
		wsEntry("work", work, `"search":{"tokenizer":"trigram"},"ocr":{"language":"ind"}`))
	before := d.configStamp()
	const rebuilt = "The keyword index was rebuilt for the %s tokenizer."

	// global checks a run that used the global settings; own, one that used
	// the workspace's. first says the index did not exist; flipped, that the
	// run before used the other settings.
	check := func(what string, doc map[string]any, tok, language string, first, flipped bool) {
		t.Helper()
		if doc["folder"] != work || doc["tokenizer"] != tok {
			t.Fatalf("%s: %v", what, doc)
		}
		wantIndexed, wantWarning := 0.0, ""
		switch {
		case first:
			wantIndexed = 2
		case flipped:
			wantIndexed, wantWarning = 1, strings.Replace(rebuilt, "%s", tok, 1)
		}
		if doc["indexed"] != wantIndexed || doc["keyword_rebuilt"] != (flipped && !first) || doc["warning"] != wantWarning {
			t.Fatalf("%s: indexed %v, keyword_rebuilt %v, warning %q; want %v, %v, %q", what, doc["indexed"], doc["keyword_rebuilt"],
				doc["warning"], wantIndexed, flipped && !first, wantWarning)
		}
		var wantLangs []string
		if first || flipped {
			wantLangs = []string{language}
		}
		if got := langs(); !reflect.DeepEqual(got, wantLangs) {
			t.Fatalf("%s: OCR languages %v, want %v", what, got, wantLangs)
		}
		d.wantRecorded(what, work, tok, "", language)
	}

	// --folder, first: the index is made with the global settings.
	check("--folder", d.indexRun("--folder", work), "english", "eng", true, false)
	// A substring finds nothing: the index is not a trigram one.
	r := d.run("ask", "--json", "--quiet", "--no-index", "--folder", work, "ourdoug")
	if doc, _ := document(t, r.stdout); len(doc["citations"].([]any)) != 0 {
		t.Fatalf("a folder run answered by the workspace's tokenizer: %s", r.stdout)
	}
	// The workspace's run applies its own settings.
	check("--workspace", d.indexRun("--workspace", "work"), "trigram", "ind", false, true)
	check("--workspace again", d.indexRun("--workspace", "work"), "trigram", "ind", false, false)
	r = d.run("ask", "--json", "--quiet", "--no-index", "--workspace", "work", "ourdoug")
	if !strings.Contains(r.stdout, `"path":"plan.md"`) {
		t.Fatalf("the workspace's run did not rebuild for its tokenizer: %s", r.stdout)
	}

	// A folder argument is a folder run too, and goes back to the global
	// settings.
	check("a folder argument", d.indexRun(work), "english", "eng", false, true)
	check("--folder again", d.indexRun("--folder", work), "english", "eng", false, false)
	// IDXR_FOLDER, alone and with the workspace named next to it.
	d.environ["IDXR_FOLDER"] = work
	check("IDXR_FOLDER", d.indexRun(), "english", "eng", false, false)
	check("--workspace and IDXR_FOLDER", d.indexRun("--workspace", "work"), "english", "eng", false, false)
	d.environ["IDXR_WORKSPACE"] = "work"
	check("IDXR_WORKSPACE and IDXR_FOLDER", d.indexRun(), "english", "eng", false, false)
	delete(d.environ, "IDXR_FOLDER")
	// IDXR_WORKSPACE alone selects the workspace, with its settings.
	check("IDXR_WORKSPACE", d.indexRun(), "trigram", "ind", false, true)
	// IDXR_WORKSPACE with --folder: the folder wins, with the global ones.
	check("IDXR_WORKSPACE and --folder", d.indexRun("--folder", work), "english", "eng", false, true)
	delete(d.environ, "IDXR_WORKSPACE")
	d.sameStamp(before)

	// The same when the workspace is the active one.
	wantStatus(t, d.run("workspace", "use", "work"), exitOK)
	check("the active workspace", d.indexRun(), "trigram", "ind", false, true)
	check("--folder with the workspace active", d.indexRun("--folder", work), "english", "eng", false, true)
	// ask brings the index up to date with the settings of its run.
	r = d.run("ask", "--json", "--quiet", "ourdoug")
	doc, _ := document(t, r.stdout)
	if !strings.Contains(r.stdout, `"path":"plan.md"`) {
		t.Fatalf("ask in the active workspace: %s", r.stdout)
	}
	found := false
	for _, w := range doc["warnings"].([]any) {
		found = found || w == "The keyword index was rebuilt for the trigram tokenizer."
	}
	if !found {
		t.Fatalf("ask did not report the rebuild: %v", doc["warnings"])
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"ind"}) {
		t.Fatalf("ask in the active workspace: OCR languages %v", got)
	}
	d.wantRecorded("after ask", work, "trigram", "", "ind")
}

// n: remove takes the workspace's settings with it and keeps the index of
// its folder. The folder added again finds that index. With an effective OCR
// language that is not the recorded one the scanned PDF is read again; with
// the same one nothing is.
func TestWorkspaceOverrideRemoveAndAddOCR(t *testing.T) {
	d, work, calls, langs := settingsDesk(t)
	d.configure(nil)
	d.setWorkspaces("default", wsEntry("default", d.notes, ""), wsEntry("work", work, `"ocr":{"language":"ind"}`))

	if doc := d.indexRun("--workspace", "work"); doc["indexed"] != 2.0 {
		t.Fatalf("first run: %v", doc)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"ind"}) {
		t.Fatalf("first run: languages %v", got)
	}
	d.wantRecorded("first run", work, "english", "", "ind")

	// Removed, and added again under another name, without settings.
	wantStatus(t, d.run("workspace", "remove", "work"), exitOK)
	if text := d.configBytes(); strings.Contains(text, `"ind"`) || strings.Contains(text, work) {
		t.Fatalf("remove left the workspace or its settings in the file:\n%s", text)
	}
	// The index is kept, as it was.
	d.wantRecorded("after remove", work, "english", "", "ind")
	wantStatus(t, d.run("workspace", "add", "again", work), exitOK)
	if w := rawWorkspace(t, d.rawConfig(), "again"); len(w) != 2 {
		t.Fatalf("the added entry has settings: %v", w)
	}
	// The index is found: the note is not read again. The effective language
	// is now the global one, so the scanned PDF is.
	doc := d.indexRun("--workspace", "again")
	if doc["indexed"] != 1.0 || doc["unchanged"] != 1.0 || doc["files"] != 2.0 || doc["keyword_rebuilt"] != false {
		t.Fatalf("after remove and add: %v", doc)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"eng"}) {
		t.Fatalf("after remove and add: languages %v", got)
	}
	d.wantRecorded("after remove and add", work, "english", "", "eng")
	if doc := d.indexRun("--workspace", "again"); doc["indexed"] != 0.0 {
		t.Fatalf("the second run after remove and add: %v", doc)
	}

	// The same with a language that matches: the workspace sets deu, and
	// then the global setting is deu too. Removing and adding the workspace
	// changes nothing that is effective, and nothing is read.
	d.setWorkspaces("default", wsEntry("default", d.notes, ""), wsEntry("again", work, `"ocr":{"language":"deu"}`))
	if doc := d.indexRun("--workspace", "again"); doc["indexed"] != 1.0 {
		t.Fatalf("with the language set: %v", doc)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"deu"}) {
		t.Fatalf("with the language set: languages %v", got)
	}
	wantStatus(t, d.run("config", "set", "--ocr-language", "deu"), exitOK)
	if w := rawWorkspace(t, d.rawConfig(), "again"); !reflect.DeepEqual(w["ocr"], map[string]any{"language": "deu"}) {
		t.Fatalf("config set changed the workspace's settings: %v", w)
	}
	wantStatus(t, d.run("workspace", "remove", "again"), exitOK)
	wantStatus(t, d.run("workspace", "add", "work", work), exitOK)
	before := calls()
	doc = d.indexRun("--workspace", "work")
	if doc["indexed"] != 0.0 || doc["unchanged"] != 2.0 || doc["keyword_rebuilt"] != false {
		t.Fatalf("after remove and add with the same language: %v", doc)
	}
	if calls() != before || len(langs()) != 0 {
		t.Fatal("remove and add with the same language recognized the PDF again")
	}
	d.wantRecorded("at the end", work, "english", "", "deu")
	// The other workspace's folder now runs with the global language too:
	// its index did not exist, so this is its first run.
	if doc := d.indexRun(); doc["indexed"] != 3.0 {
		t.Fatalf("default: %v", doc)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"deu"}) {
		t.Fatalf("default: languages %v", got)
	}
}

// watch runs its initial index with the selected workspace's own settings.
func TestWatchUsesWorkspaceOverrides(t *testing.T) {
	d, work, calls, _ := settingsDesk(t)
	d.configure(nil)
	d.setWorkspaces("default", wsEntry("default", d.notes, ""),
		wsEntry("work", work, `"search":{"tokenizer":"trigram"},"ocr":{"language":"deu"}`))
	watching(t, time.Hour)
	w := d.startWatch(int(syscall.SIGINT), "watch", "--workspace", "work")
	w.waitFor("idxr: Indexed ", 1)
	r := w.stop()
	wantStatus(t, r, 130)
	if calls() == 0 {
		t.Fatal("watch did not recognize the PDF with the workspace OCR language")
	}
	d.wantRecorded("watch", work, "trigram", "", "deu")
}
