package api_test

import (
	"context"
	"encoding/json"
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
	"idxr/internal/session"
)

// The two notes of a workspace added by spaces, and the questions of these
// tests. Each question finds both notes of its folder by keyword. By
// meaning, with the fake embedding, it is near one note of its folder: the
// cosine is about 0.75, above the automatic floor and below a floor of 0.99.
// Neither question holds a word of the fake embedding's synonym groups,
// which would put the cosine near 1.
const (
	budgetNote     = "# Budget\n\nThe quarterly budget review is on the first Monday of the month.\n"
	travelNote     = "# Travel\n\nThe budget for travel is reviewed by the finance team every quarter.\n"
	budgetQuestion = "quarterly budget review monday travel"
	notesQuestion  = "tomatoes six hours sun regular watering summer account"
)

// space is one workspace of a test configuration and the settings it sets
// for itself. The name "default" is the workspace of the desk's notes.
type space struct {
	name   string
	search *config.SearchOverride
	ocr    *config.OCROverride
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

func workspaceFolder(d *apitest.Desk, name string) string {
	if name == config.DefaultWorkspace || name == "" {
		return d.Notes
	}
	return filepath.Join(d.Base, "home", name)
}

// both applies two changes to a configuration, in order.
func both(fns ...func(*config.Config)) func(*config.Config) {
	return func(c *config.Config) {
		for _, fn := range fns {
			fn(c)
		}
	}
}

// overrideModels is a fake service with a chat model and two embedding
// models, under both protocols.
func overrideModels(t *testing.T) *llmtest.Server {
	t.Helper()
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"),
		llmtest.EmbedModel("other-embed:latest"))
	t.Cleanup(srv.Close)
	return srv
}

// embedded lists the models of the embedding requests the local protocol
// received after the first seen requests.
func embedded(t *testing.T, srv *llmtest.Server, seen int) []string {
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
	return out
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

// found is a search that must succeed: its mode, its hits, and whether a hit
// was found by meaning.
func found(t *testing.T, svc *api.Service, workspace, question string) (doc api.SearchDocument, name string, inVector bool) {
	t.Helper()
	doc, name, fail := svc.Search(bg, api.SearchRequest{Workspace: workspace, Question: question})
	if fail != nil {
		t.Fatalf("search %q in %q: %v", question, workspace, fail)
	}
	for _, h := range doc.Hits {
		inVector = inVector || h.InVector
	}
	return doc, name, inVector
}

// check is the check of a doctor report with the name.
func check(t *testing.T, doc api.DoctorDocument, name string) api.DoctorCheckDocument {
	t.Helper()
	for _, c := range doc.Checks {
		if c.Name == name {
			return c
		}
	}
	t.Fatalf("the report has no %q check: %s", name, text(t, doc))
	return api.DoctorCheckDocument{}
}

// workspace-search-settings 3.2, "Search uses workspace overrides": the
// search mode, the query embedding model, and the relevance floor are the
// workspace's own, and a workspace without overrides uses the global ones.
func TestWorkspaceOverrideSearch(t *testing.T) {
	srv := overrideModels(t)
	d := apitest.New(t)
	set := func(global func(*config.Config), strict float64) {
		d.Configure(both(apitest.HybridLocal(srv), global, spaces(d,
			space{name: "kw", search: &config.SearchOverride{Mode: config.SearchKeyword}},
			space{name: "alt", search: &config.SearchOverride{EmbeddingModel: "other-embed"}},
			space{name: "strict", search: &config.SearchOverride{MinCosine: &strict}},
		)))
	}
	set(func(*config.Config) {}, 0.99)
	svc := d.Service()
	for _, w := range []string{"", "kw", "alt", "strict"} {
		d.Index(svc, w)
	}

	// No overrides: the global hybrid search with the global model.
	seen := len(srv.Requests())
	doc, name, inVector := found(t, svc, "", notesQuestion)
	if name != "default" || doc.Mode != "hybrid" || !inVector || len(doc.Hits) == 0 {
		t.Fatalf("no overrides: %s", text(t, doc))
	}
	if got := embedded(t, srv, seen); len(got) != 1 || got[0] != "nomic-embed-text" {
		t.Fatalf("no overrides: the question was embedded with %v", got)
	}

	// mode: keyword. Nothing is embedded, and no hit is found by meaning.
	seen = len(srv.Requests())
	doc, name, inVector = found(t, svc, "kw", budgetQuestion)
	if name != "kw" || doc.Mode != "keyword" || doc.Notice != "" || inVector || len(doc.Hits) == 0 {
		t.Fatalf("mode keyword: %s", text(t, doc))
	}
	if n := len(srv.Requests()) - seen; n != 0 {
		t.Fatalf("a keyword workspace made %d model requests: %+v", n, srv.Requests()[seen:])
	}

	// embedding_model: the question is embedded with the workspace's model.
	seen = len(srv.Requests())
	doc, _, inVector = found(t, svc, "alt", budgetQuestion)
	if doc.Mode != "hybrid" || doc.Notice != "" || !inVector {
		t.Fatalf("another model: %s", text(t, doc))
	}
	if got := embedded(t, srv, seen); len(got) != 1 || got[0] != "other-embed" {
		t.Fatalf("another model: the question was embedded with %v", got)
	}
	if got := indexMeta(t, d, "alt", index.MetaEmbeddingModel); got != "other-embed" {
		t.Fatalf("the index of alt records the model %q", got)
	}

	// min_cosine: a floor no passage reaches leaves the keyword hits only.
	doc, _, inVector = found(t, svc, "strict", budgetQuestion)
	if doc.Mode != "hybrid" || inVector || len(doc.Hits) == 0 {
		t.Fatalf("a floor of 0.99: %s", text(t, doc))
	}

	// The reverse: the global floor is the one no passage reaches, and the
	// workspace sets an explicit 0, which is the automatic floor.
	set(func(c *config.Config) { c.Search.MinCosine = 0.99 }, 0)
	if doc, _, inVector = found(t, svc, "", notesQuestion); doc.Mode != "hybrid" || inVector || len(doc.Hits) == 0 {
		t.Fatalf("a global floor of 0.99: %s", text(t, doc))
	}
	if doc, _, inVector = found(t, svc, "strict", budgetQuestion); doc.Mode != "hybrid" || !inVector {
		t.Fatalf("an explicit floor of 0 over a global 0.99: %s", text(t, doc))
	}
}

// workspace-search-settings 3.2, "Omitted workspace uses the active
// workspace" and "Server default workspace uses its overrides": the
// overrides are those of the workspace the request means, and the
// environment is above them.
func TestWorkspaceOverrideSelection(t *testing.T) {
	srv := overrideModels(t)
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
	// uses is the workspace, the mode, and the embedding models of one search.
	uses := func(svc *api.Service, workspace string) string {
		t.Helper()
		seen := len(srv.Requests())
		question := budgetQuestion
		if workspace == "default" || (workspace == "" && svc.WorkspaceName("") == "default") {
			question = notesQuestion
		}
		doc, name, _ := found(t, svc, workspace, question)
		if len(doc.Hits) == 0 {
			t.Fatalf("search in %q found nothing", workspace)
		}
		return strings.TrimSpace(name + " " + doc.Mode + " " + strings.Join(embedded(t, srv, seen), ","))
	}

	// The active workspace has overrides, and a request that names none
	// uses them; one that names another uses that one's, or the global
	// settings when it has none.
	for _, c := range []struct{ workspace, want string }{
		{"", "default hybrid nomic-embed-text"},
		{"default", "default hybrid nomic-embed-text"},
		{"work", "work keyword"},
		{"side", "side hybrid other-embed"},
		{" SIDE ", "side hybrid other-embed"},
	} {
		if got := uses(svc, c.workspace); got != c.want {
			t.Errorf("workspace %q: %s, want %s", c.workspace, got, c.want)
		}
	}
	// The other workspace-scoped requests follow the same selection.
	if doc, name, fail := svc.Estimate(bg, api.WorkspaceRequest{}); fail != nil || name != "default" || doc.Passages != 0 {
		t.Fatalf("estimate of the active workspace: %+v %v", doc, fail)
	}
	if doc, name, fail := svc.Doctor(bg, api.WorkspaceRequest{}); fail != nil || name != "default" ||
		!strings.Contains(check(t, doc, "embedding model").Detail, "nomic-embed-text") {
		t.Fatalf("doctor of the active workspace: %s %v", text(t, doc), fail)
	}
	seen := len(srv.Requests())
	if res, name, fail := svc.Ask(bg, api.AskRequest{Question: notesQuestion}, nil); fail != nil || name != "default" ||
		res.Document.Mode != "hybrid" || !strings.Contains(strings.Join(embedded(t, srv, seen), ","), "nomic-embed-text") {
		t.Fatalf("ask of the active workspace: %+v %v, embedded %v", res.Document, fail, embedded(t, srv, seen))
	}

	// A server started with a workspace uses that workspace's overrides
	// when a request names none, whatever the active workspace has.
	opts := d.Options()
	opts.Workspace = "side"
	side := api.New(opts)
	defer side.Close()
	if got := uses(side, ""); got != "side hybrid other-embed" {
		t.Errorf("a server for side: %s", got)
	}
	if got := uses(side, "work"); got != "work keyword" {
		t.Errorf("a server for side, asked for work: %s", got)
	}
	if got := uses(side, "default"); got != "default hybrid nomic-embed-text" {
		t.Errorf("a server for side, asked for default: %s", got)
	}
	if doc, name, fail := side.Doctor(bg, api.WorkspaceRequest{}); fail != nil || name != "side" ||
		!strings.Contains(check(t, doc, "embedding model").Detail, "other-embed") {
		t.Fatalf("doctor of a server for side: %s %v", text(t, doc), fail)
	}
	seen = len(srv.Requests())
	if res, name, fail := side.Ask(bg, api.AskRequest{Question: budgetQuestion}, nil); fail != nil || name != "side" ||
		res.Document.Mode != "hybrid" || !strings.Contains(strings.Join(embedded(t, srv, seen), ","), "other-embed") {
		t.Fatalf("ask of a server for side: %+v %v, embedded %v", res.Document, fail, embedded(t, srv, seen))
	}
	opts.Workspace = "work"
	work := api.New(opts)
	defer work.Close()
	if got := uses(work, ""); got != "work keyword" {
		t.Errorf("a server for work, which has no overrides: %s", got)
	}

	// Another workspace is made active: its overrides are the ones used.
	set("side")
	if got := uses(svc, ""); got != "side hybrid other-embed" {
		t.Errorf("with side active: %s", got)
	}
	if got := uses(svc, "default"); got != "default hybrid nomic-embed-text" {
		t.Errorf("with side active, asked for default: %s", got)
	}
	set("work")
	if got := uses(svc, ""); got != "work keyword" {
		t.Errorf("with work active: %s", got)
	}

	// A setting of the environment is above a workspace's own.
	d.Environ["IDXR_SEARCH"] = config.SearchKeyword
	if got := uses(svc, "side"); got != "side keyword" {
		t.Errorf("with IDXR_SEARCH=keyword: %s", got)
	}
}

// workspace-search-settings 3.2: index_start with the active workspace and
// with a server default workspace uses that workspace's overrides when the
// request names none.
func TestWorkspaceOverrideOmittedIndexStart(t *testing.T) {
	srv := overrideModels(t)
	d := apitest.New(t)
	d.Configure(both(apitest.LocalChat(srv), spaces(d,
		space{name: "default", search: &config.SearchOverride{Tokenizer: "unicode"}},
		space{name: "side", search: &config.SearchOverride{Tokenizer: "trigram"}},
	)))
	svc := d.Service()
	if doc := d.Index(svc, ""); doc.Workspace != "default" || doc.Tokenizer != "unicode" {
		t.Fatalf("the active workspace: %s", text(t, doc))
	}
	opts := d.Options()
	opts.Workspace = "side"
	side := api.New(opts)
	defer side.Close()
	if doc := d.Index(side, ""); doc.Workspace != "side" || doc.Tokenizer != "trigram" {
		t.Fatalf("the server default workspace: %s", text(t, doc))
	}
}

// workspace-search-settings 3.2, "Ask uses workspace overrides": the search
// mode, the embedding model, and re-ranking are the workspace's own, with
// re-ranking turned on by a workspace and turned off by one.
func TestWorkspaceOverrideAsk(t *testing.T) {
	srv := overrideModels(t)
	var reranks atomic.Int32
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
	d := apitest.New(t)
	// ask returns the document and how many re-ranking calls reached the
	// chat model.
	ask := func(svc *api.Service, workspace, question string) (api.AskDocument, int) {
		t.Helper()
		before := reranks.Load()
		res, name, fail := svc.Ask(bg, api.AskRequest{Workspace: workspace, Question: question}, nil)
		if fail != nil || res.Document.Outcome != api.OutcomeAnswered || res.Document.SourcesUsed < 2 || res.Document.RerankNotice != "" {
			t.Fatalf("ask in %q: %s %v", workspace, text(t, res.Document), fail)
		}
		if want := workspace; want != "" && name != want {
			t.Fatalf("ask in %q was for %q", workspace, name)
		}
		return res.Document, int(reranks.Load() - before)
	}

	// Globally keyword and no re-ranking; the workspace turns both on.
	d.Configure(both(apitest.LocalChat(srv), spaces(d,
		space{name: "work", search: &config.SearchOverride{Rerank: config.RerankOn, Mode: config.SearchHybrid, EmbeddingModel: "other-embed"}})))
	svc := d.Service()
	d.Index(svc, "")
	d.Index(svc, "work")
	seen := len(srv.Requests())
	if doc, n := ask(svc, "", notesQuestion); doc.Reranked || n != 0 || doc.Mode != "keyword" {
		t.Fatalf("global off, no overrides: reranked %v, %d calls, mode %s", doc.Reranked, n, doc.Mode)
	}
	if got := embedded(t, srv, seen); len(got) != 0 {
		t.Fatalf("a keyword ask embedded with %v", got)
	}
	seen = len(srv.Requests())
	if doc, n := ask(svc, "work", budgetQuestion); !doc.Reranked || n != 1 || doc.Mode != "hybrid" {
		t.Fatalf("global off, workspace on: reranked %v, %d calls, mode %s", doc.Reranked, n, doc.Mode)
	}
	if got := embedded(t, srv, seen); len(got) != 1 || got[0] != "other-embed" {
		t.Fatalf("the workspace's question was embedded with %v", got)
	}

	// Globally re-ranking; the workspace turns it off.
	d.Configure(both(apitest.LocalChat(srv), func(c *config.Config) { c.Search.Rerank = config.RerankOn },
		spaces(d, space{name: "work", search: &config.SearchOverride{Rerank: config.RerankOff}})))
	if doc, n := ask(svc, "", notesQuestion); !doc.Reranked || n != 1 {
		t.Fatalf("global on, no overrides: reranked %v, %d calls", doc.Reranked, n)
	}
	if doc, n := ask(svc, "work", budgetQuestion); doc.Reranked || n != 0 || doc.Mode != "keyword" {
		t.Fatalf("global on, workspace off: reranked %v, %d calls, mode %s", doc.Reranked, n, doc.Mode)
	}
}

// workspace-search-settings 3.2, "Index start uses workspace overrides": a
// run builds the index with the workspace's tokenizer, search mode,
// embedding model, and OCR language.
func TestWorkspaceOverrideIndexStart(t *testing.T) {
	srv := overrideModels(t)
	d := apitest.New(t)
	d.Configure(both(apitest.LocalChat(srv), spaces(d,
		space{name: "work", search: &config.SearchOverride{Tokenizer: "trigram", Mode: config.SearchHybrid, EmbeddingModel: "other-embed"},
			ocr: &config.OCROverride{Language: "deu"}},
		space{name: "plain", search: &config.SearchOverride{Tokenizer: "unicode"}},
	)))
	svc := d.Service()

	// No overrides: the global tokenizer, and nothing is embedded.
	doc := d.Index(svc, "")
	if doc.Workspace != "default" || doc.Tokenizer != "english" || doc.Embedding != nil {
		t.Fatalf("no overrides: %s", text(t, doc))
	}
	if got := indexMeta(t, d, "", index.MetaSearchTokenizer) + "/" + indexMeta(t, d, "", index.MetaEmbeddingModel); got != "english/" {
		t.Fatalf("no overrides: the index records %s", got)
	}
	if got := embedded(t, srv, 0); len(got) != 0 {
		t.Fatalf("a keyword run embedded with %v", got)
	}

	// The workspace's tokenizer, mode, and model.
	doc = d.Index(svc, "work")
	if doc.Workspace != "work" || doc.Tokenizer != "trigram" || doc.Embedding == nil || doc.Embedding.Remote || doc.Passages != 2 {
		t.Fatalf("the workspace's run: %s", text(t, doc))
	}
	if got := indexMeta(t, d, "work", index.MetaSearchTokenizer) + "/" + indexMeta(t, d, "work", index.MetaEmbeddingModel); got != "trigram/other-embed" {
		t.Fatalf("the workspace's index records %s", got)
	}
	if got := embedded(t, srv, 0); len(got) == 0 || strings.Join(got, "") != strings.Repeat("other-embed", len(got)) {
		t.Fatalf("the workspace's run embedded with %v", got)
	}
	// The trigram index finds a part of a word, which the others do not.
	if found, _, _ := found(t, svc, "work", "uarterl"); len(found.Hits) == 0 {
		t.Fatal("the workspace's index does not match a part of a word")
	}
	if found, _, _ := found(t, svc, "", "omatoe"); len(found.Hits) != 0 {
		t.Fatal("the index of a workspace without overrides matches a part of a word")
	}
	if est, _, fail := svc.Estimate(bg, api.WorkspaceRequest{Workspace: "work"}); fail != nil || est.Passages != 0 {
		t.Fatalf("every passage of the workspace is embedded with its model: %+v %v", est, fail)
	}

	// A workspace that sets the tokenizer alone keeps the global mode.
	doc = d.Index(svc, "plain")
	if doc.Tokenizer != "unicode" || doc.Embedding != nil || indexMeta(t, d, "plain", index.MetaSearchTokenizer) != "unicode" ||
		indexMeta(t, d, "plain", index.MetaEmbeddingModel) != "" {
		t.Fatalf("a tokenizer override alone: %s", text(t, doc))
	}

	// The OCR language. The desk's service finds no OCR program and so
	// records no language; this one is given two programs, which no run
	// starts, because the folders hold no PDF.
	opts := d.Options()
	opts.OCR = extract.OCRExtractor{Tesseract: filepath.Join(d.Base, "bin", "tesseract"), Pdftoppm: filepath.Join(d.Base, "bin", "pdftoppm"),
		Version: func(context.Context, string) (string, error) { return "5.0.0", nil }}
	withOCR := api.New(opts)
	defer withOCR.Close()
	if got := indexMeta(t, d, "work", index.MetaOCRLanguage) + "/" + indexMeta(t, d, "", index.MetaOCRLanguage); got != "/" {
		t.Fatalf("a run without the OCR programs recorded the languages %s", got)
	}
	d.Index(withOCR, "work")
	d.Index(withOCR, "")
	if got := indexMeta(t, d, "work", index.MetaOCRLanguage); got != "deu" {
		t.Fatalf("the workspace's index records the OCR language %q, want deu", got)
	}
	if got := indexMeta(t, d, "", index.MetaOCRLanguage); got != extract.DefaultOCRLanguage {
		t.Fatalf("the index of a workspace without overrides records the OCR language %q", got)
	}

	// A run through StartIndex, as a transport starts it, is the same.
	d.Configure(both(apitest.LocalChat(srv), spaces(d, space{name: "work"},
		space{name: "plain", search: &config.SearchOverride{Tokenizer: "trigram"}})))
	_, sub, fail := svc.StartIndex(bg, api.WorkspaceRequest{Workspace: "plain"}, true)
	if fail != nil {
		t.Fatal(fail)
	}
	done := waitDone(t, sub)
	sub.Close()
	if done.Error != "" || done.Tokenizer != "trigram" || !done.KeywordRebuilt {
		t.Fatalf("a changed override: %s", text(t, done))
	}
	// The override is gone: the next run of work goes back to the global
	// tokenizer.
	if doc = d.Index(svc, "work"); doc.Tokenizer != "english" || !doc.KeywordRebuilt {
		t.Fatalf("a removed override: %s", text(t, doc))
	}
}

// workspace-search-settings 3.2, "Estimate uses workspace embedding
// overrides": the model and the price are the workspace's own, and a price
// of 0 is a value.
func TestWorkspaceOverrideEstimate(t *testing.T) {
	srv := overrideModels(t)
	d := apitest.New(t)
	d.Configure(both(apitest.HybridLocal(srv), spaces(d, space{name: "work"}, space{name: "pricey"}, space{name: "home"})))
	svc := d.Service()
	for _, w := range []string{"", "work", "pricey", "home"} {
		d.Index(svc, w)
	}
	estimate := func(workspace string) api.EmbeddingDocument {
		t.Helper()
		var doc api.EmbeddingDocument
		var fail *api.Error
		unchanged(t, "an estimate", func() { doc, _, fail = svc.Estimate(bg, api.WorkspaceRequest{Workspace: workspace}) }, d.Base)
		if fail != nil {
			t.Fatalf("estimate of %q: %v", workspace, fail)
		}
		return doc
	}
	for _, w := range []string{"", "work"} {
		if doc := estimate(w); doc.Passages != 0 {
			t.Fatalf("%q, embedded with the global model: %+v", w, doc)
		}
	}
	seen := len(srv.Requests())

	// The workspace names another model: its next run embeds every passage
	// again, and the others' runs embed nothing.
	d.Configure(both(apitest.HybridLocal(srv), spaces(d, space{name: "work", search: &config.SearchOverride{EmbeddingModel: "other-embed"}},
		space{name: "pricey"}, space{name: "home"})))
	if doc := estimate("work"); doc.Passages != 2 || doc.Tokens == 0 || doc.Remote {
		t.Fatalf("a workspace with another model: %+v", doc)
	}
	if doc := estimate(""); doc.Passages != 0 {
		t.Fatalf("the workspace without overrides: %+v", doc)
	}

	// The global backend is remote with a price. One workspace sets the
	// price to 0, one sets another price, and one embeds locally.
	d.Configure(both(apitest.HybridRemote(srv), func(c *config.Config) { c.Search.EmbeddingPricePerMillion = 5; c.Local.URL = srv.URL },
		spaces(d,
			space{name: "work", search: &config.SearchOverride{EmbeddingPricePerMillion: ptr(0.0)}},
			space{name: "pricey", search: &config.SearchOverride{EmbeddingPricePerMillion: ptr(9.0), RemoteEmbeddingModel: "embed-other"}},
			space{name: "home", search: &config.SearchOverride{EmbeddingBackend: config.EmbedLocal, EmbeddingModel: "nomic-embed-text"}},
		)))
	global := estimate("")
	if !global.Remote || global.PricePerMillion != 5 || global.CostUSD <= 0 || global.Passages != 2 {
		t.Fatalf("the global price: %+v", global)
	}
	if doc := estimate("work"); !doc.Remote || doc.PricePerMillion != 0 || doc.CostUSD != 0 || doc.Passages != 2 {
		t.Fatalf("a workspace price of 0: %+v", doc)
	}
	pricey := estimate("pricey")
	if !pricey.Remote || pricey.PricePerMillion != 9 || pricey.CostUSD <= 0 || pricey.Passages != 2 {
		t.Fatalf("a workspace price of 9: %+v", pricey)
	}
	if want := float64(pricey.Tokens) * 9 / 1e6; pricey.CostUSD < want*0.99 || pricey.CostUSD > want*1.01 {
		t.Fatalf("the cost %v is not %d tokens at 9 a million", pricey.CostUSD, pricey.Tokens)
	}
	if doc := estimate("home"); doc.Remote || doc.PricePerMillion != 0 || doc.CostUSD != 0 || doc.Passages != 0 {
		t.Fatalf("a workspace that embeds locally with the model of its index: %+v", doc)
	}
	if n := len(srv.Requests()) - seen; n != 0 {
		t.Fatalf("the estimates made %d model requests", n)
	}
}

// workspace-search-settings 3.2, "Doctor uses workspace overrides": the
// report is about the workspace's folder, search mode, embedding model, and
// relevance floor.
func TestWorkspaceOverrideDoctor(t *testing.T) {
	srv := overrideModels(t)
	d := apitest.New(t)
	d.Configure(both(apitest.LocalChat(srv), spaces(d,
		space{name: "work", search: &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingModel: "other-embed", MinCosine: ptr(0.9),
			Tokenizer: "trigram"}})))
	svc := d.Service()
	d.Index(svc, "")
	d.Index(svc, "work")
	doctor := func(workspace string) api.DoctorDocument {
		t.Helper()
		doc, name, fail := svc.Doctor(bg, api.WorkspaceRequest{Workspace: workspace})
		if want := workspaceName(workspace); fail != nil || name != want {
			t.Fatalf("doctor of %q: %v (%s)", workspace, fail, name)
		}
		return doc
	}

	// Globally keyword: no embedding model is examined.
	doc := doctor("")
	if c := check(t, doc, "embedding model"); c.Status != "skip" || strings.Contains(c.Detail, "other-embed") || strings.Contains(c.Detail, "relevance floor") {
		t.Fatalf("no overrides: %+v", c)
	}
	if c := check(t, doc, "index"); !strings.Contains(c.Detail, "english tokenizer") {
		t.Fatalf("no overrides: %+v", c)
	}

	// The workspace: its folder, its model, its floor, and its tokenizer.
	doc = doctor("work")
	if c := check(t, doc, "folder"); c.Status != "ok" || !strings.Contains(c.Detail, "workspace work: "+workspaceFolder(d, "work")) {
		t.Fatalf("the workspace's folder: %+v", c)
	}
	c := check(t, doc, "embedding model")
	if c.Status != "ok" || !strings.Contains(c.Detail, "other-embed (local)") ||
		!strings.Contains(c.Detail, "relevance floor 0.9 for other-embed") || !strings.Contains(c.Detail, "set by search.min_cosine") {
		t.Fatalf("the workspace's embedding model: %+v", c)
	}
	if c := check(t, doc, "index"); !strings.Contains(c.Detail, "trigram tokenizer") {
		t.Fatalf("the workspace's index: %+v", c)
	}

	// The reverse: globally hybrid with a floor, and the workspace is
	// keyword only.
	d.Configure(both(apitest.HybridLocal(srv), func(c *config.Config) { c.Search.MinCosine = 0.8 },
		spaces(d, space{name: "work", search: &config.SearchOverride{Mode: config.SearchKeyword}})))
	d.Index(svc, "")
	if c := check(t, doctor(""), "embedding model"); !strings.Contains(c.Detail, "nomic-embed-text (local)") ||
		!strings.Contains(c.Detail, "relevance floor 0.8 for nomic-embed-text") {
		t.Fatalf("global hybrid: %+v", c)
	}
	if c := check(t, doctor("work"), "embedding model"); c.Status != "skip" || strings.Contains(c.Detail, "nomic-embed-text") {
		t.Fatalf("a keyword workspace under a global hybrid: %+v", c)
	}
	// The workspace changes the floor alone, to the automatic one.
	d.Configure(both(apitest.HybridLocal(srv), func(c *config.Config) { c.Search.MinCosine = 0.8 },
		spaces(d, space{name: "work", search: &config.SearchOverride{MinCosine: ptr(0.0)}})))
	d.Index(svc, "work")
	if c := check(t, doctor("work"), "embedding model"); !strings.Contains(c.Detail, "nomic-embed-text (local)") ||
		!strings.Contains(c.Detail, "relevance floor 0.50 for nomic-embed-text") || !strings.Contains(c.Detail, "from the model table") {
		t.Fatalf("an explicit floor of 0 over a global 0.8: %+v", c)
	}
}

func workspaceName(requested string) string {
	if requested == "" {
		return config.DefaultWorkspace
	}
	return requested
}

// workspace-search-settings 3.2, "Models and workspaces stay global": the
// models are the global ones with the environment, and the workspace list
// holds names and folders only.
func TestWorkspaceOverrideModelsAndWorkspacesStayGlobal(t *testing.T) {
	srv := overrideModels(t)
	d := apitest.New(t)
	overrides := spaces(d,
		space{name: "default", search: &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingModel: "other-embed", Rerank: config.RerankOn,
			Tokenizer: "trigram", MinCosine: ptr(0.7), EmbeddingPricePerMillion: ptr(3.0)}, ocr: &config.OCROverride{Language: "deu"}},
		space{name: "work", search: &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "embed-test"}},
	)
	d.Configure(both(apitest.LocalChat(srv), func(c *config.Config) { c.Remote.URL = srv.URL + "/v1" }, overrides))
	d.Secrets.Value = "sk-secret-0123456789abcdef"
	svc := d.Service()
	opts := d.Options()
	opts.Workspace = "work"
	started := api.New(opts)
	defer started.Close()

	const keywordModels = `{"chat":{"backend":"local","model":"qwen-test","context_tokens":0,"context_source":"unknown","key_present":false},"embedding":null}`
	for name, s := range map[string]*api.Service{"no default workspace": svc, "a server for work": started} {
		doc, fail := s.Models()
		if got := text(t, doc); fail != nil || got != keywordModels {
			t.Errorf("%s, global keyword:\n got %s (%v)\nwant %s", name, got, fail, keywordModels)
		}
	}

	// A global embedding model is the one reported, not the active
	// workspace's or the server workspace's.
	d.Configure(both(apitest.HybridLocal(srv), func(c *config.Config) { c.Remote.URL = srv.URL + "/v1" }, overrides))
	const hybridModels = `{"chat":{"backend":"local","model":"qwen-test","context_tokens":0,"context_source":"unknown","key_present":false},` +
		`"embedding":{"backend":"local","model":"nomic-embed-text","key_present":false}}`
	for name, s := range map[string]*api.Service{"no default workspace": svc, "a server for work": started} {
		doc, fail := s.Models()
		if got := text(t, doc); fail != nil || got != hybridModels {
			t.Errorf("%s, global hybrid:\n got %s (%v)\nwant %s", name, got, fail, hybridModels)
		}
	}
	// The environment is part of the global settings.
	d.Environ["IDXR_EMBED_MODEL"] = "env-embed"
	for name, s := range map[string]*api.Service{"no default workspace": svc, "a server for work": started} {
		doc, fail := s.Models()
		if fail != nil || doc.Embedding == nil || doc.Embedding.Model != "env-embed" || doc.Embedding.Backend != config.EmbedLocal {
			t.Errorf("%s, with IDXR_EMBED_MODEL: %s (%v)", name, text(t, doc), fail)
		}
	}
	delete(d.Environ, "IDXR_EMBED_MODEL")

	// The file does hold the overrides; the workspace list does not.
	if file, err := os.ReadFile(d.ConfigPath); err != nil || !strings.Contains(string(file), `"min_cosine"`) || !strings.Contains(string(file), `"ocr"`) {
		t.Fatalf("the fixture wrote no overrides: %v\n%s", err, file)
	}
	for name, s := range map[string]*api.Service{"no default workspace": svc, "a server for work": started} {
		doc, fail := s.Workspaces()
		if fail != nil || keys(t, doc) != "active default workspaces" || len(doc.Workspaces) != 2 {
			t.Fatalf("%s: workspaces %s %v", name, text(t, doc), fail)
		}
		for i, w := range doc.Workspaces {
			want := api.WorkspaceDocument{Name: []string{"default", "work"}[i], Folder: workspaceFolder(d, []string{"default", "work"}[i])}
			if w != want || keys(t, w) != "folder name" {
				t.Errorf("%s: workspace %d is %s", name, i, text(t, w))
			}
		}
		for _, never := range []string{`"search"`, `"ocr"`, "min_cosine", "other-embed", "trigram", "embed-test", "deu"} {
			if strings.Contains(text(t, doc), never) {
				t.Errorf("%s: the workspace list holds %s: %s", name, never, text(t, doc))
			}
		}
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("the reads contacted the model service %d times", n)
	}
}

// confirm records the egress confirmation of a workspace, as the setup
// screen does when a person confirms it.
func confirm(t *testing.T, d *apitest.Desk, cfg config.Config, workspace string) {
	t.Helper()
	s, err := session.Open(session.Options{ConfigPath: d.ConfigPath, CacheBase: d.Cache, StateDir: d.State, Config: &cfg, Workspace: workspace,
		Confirmed: true, Getenv: d.Getenv, SecretsFor: d.SecretsFor})
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
}

// remoteEmbeds counts the embedding requests the remote protocol received.
func remoteEmbeds(srv *llmtest.Server) int { return srv.Count("/v1/embeddings") }

// workspace-search-settings 3.2, "Egress confirmation follows the
// workspace": a workspace whose overrides turn remote embeddings on is
// refused until a person confirmed it, and the others are not.
func TestWorkspaceOverrideEgressEnabledByWorkspace(t *testing.T) {
	srv := overrideModels(t)
	d := apitest.New(t)
	cfg := d.Configure(both(apitest.LocalChat(srv), func(c *config.Config) { c.Remote.URL = srv.URL + "/v1" }, spaces(d,
		space{name: "work", search: &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "embed-test", EmbeddingPricePerMillion: ptr(9.0)}},
		space{name: "plain"})))
	d.Secrets.Value = "sk-secret-0123456789abcdef"
	svc := d.Service()
	if !svc.RemoteEmbeddings() {
		t.Fatal("a workspace with remote embeddings is not reported")
	}

	refused := func(what string, fail *api.Error) {
		t.Helper()
		wantCode(t, what, fail, api.CodeForbiddenEgress)
		if fail.Status() != 403 || !strings.Contains(fail.Message, "idxr --setup") || fail.Details["workspace"] != "work" ||
			fail.Details["folder"] != workspaceFolder(d, "work") {
			t.Fatalf("%s: %d %s %v", what, fail.Status(), fail.Message, fail.Details)
		}
		if strings.Contains(text(t, fail.Document()), "sk-secret") || strings.Contains(fail.Message, srv.URL) {
			t.Fatalf("%s: the refusal names the recipient or the key: %s", what, fail.Message)
		}
	}
	workRefused := func(when string) {
		t.Helper()
		unchanged(t, "refused requests", func() {
			_, _, fail := svc.Search(bg, api.SearchRequest{Workspace: "work", Question: budgetQuestion})
			refused("search "+when, fail)
			_, _, fail = svc.Ask(bg, api.AskRequest{Workspace: "work", Question: budgetQuestion}, nil)
			refused("ask "+when, fail)
			_, _, fail = svc.StartIndex(bg, api.WorkspaceRequest{Workspace: "work"}, true)
			refused("index start "+when, fail)
		}, d.Base)
	}
	workRefused("with no index")

	// The workspaces without the override send nothing and are not refused.
	for _, w := range []string{"", "plain"} {
		if doc := d.Index(svc, w); doc.Embedding != nil {
			t.Fatalf("the run of %q embedded: %s", w, text(t, doc))
		}
	}
	if doc, _, inVector := found(t, svc, "", notesQuestion); doc.Mode != "keyword" || inVector || len(doc.Hits) == 0 {
		t.Fatalf("search without overrides: %s", text(t, doc))
	}
	if doc, _, _ := found(t, svc, "plain", budgetQuestion); doc.Mode != "keyword" || len(doc.Hits) == 0 {
		t.Fatalf("search in plain: %s", text(t, doc))
	}
	if res, _, fail := svc.Ask(bg, api.AskRequest{Workspace: "plain", Question: budgetQuestion}, nil); fail != nil ||
		res.Document.Outcome != api.OutcomeAnswered {
		t.Fatalf("ask in plain: %s %v", text(t, res.Document), fail)
	}

	// The confirmation of another workspace is not the workspace's.
	workRefused("after the others ran")
	// Doctor reports the workspace's endpoint as not confirmed, and only
	// for that workspace.
	unconfirmed := func(workspace string) bool {
		t.Helper()
		doc, _, fail := svc.Doctor(bg, api.WorkspaceRequest{Workspace: workspace})
		if fail != nil {
			t.Fatal(fail)
		}
		for _, c := range doc.Checks {
			if c.Status == "fail" && strings.Contains(c.Detail+c.Hint, "confirm") {
				return true
			}
		}
		return false
	}
	if !unconfirmed("work") {
		t.Fatal("doctor does not report the workspace's unconfirmed endpoint")
	}
	if unconfirmed("") || unconfirmed("plain") {
		t.Fatal("doctor reports an unconfirmed endpoint for a workspace that sends nothing")
	}
	if n := srv.Count("/v1/embeddings") + srv.Count("/v1/models") + srv.Count("/v1/chat/completions"); n != 0 {
		t.Fatalf("%d requests reached the endpoint: %+v", n, srv.Requests())
	}

	// A person confirms the workspace in the setup screen: its requests
	// work, with the remote model, and the others' indexes hold no
	// confirmation.
	confirm(t, d, cfg, "work")
	if got := indexMeta(t, d, "work", index.MetaConfirmedEgress); got == "" {
		t.Fatal("the fixture recorded no confirmation")
	}
	if doc := d.Index(svc, "work"); doc.Embedding == nil || !doc.Embedding.Remote || doc.Embedding.PricePerMillion != 9 {
		t.Fatalf("the confirmed run: %s", text(t, doc))
	}
	if got := indexMeta(t, d, "work", index.MetaEmbeddingModel); got != "embed-test" {
		t.Fatalf("the index of the workspace records the model %q", got)
	}
	embeds := remoteEmbeds(srv)
	if embeds == 0 {
		t.Fatal("the confirmed run sent nothing to the endpoint")
	}
	if doc, _, inVector := found(t, svc, "work", budgetQuestion); doc.Mode != "hybrid" || !inVector || remoteEmbeds(srv) != embeds+1 {
		t.Fatalf("search after confirmation: %s, %d requests", text(t, doc), remoteEmbeds(srv)-embeds)
	}
	if res, _, fail := svc.Ask(bg, api.AskRequest{Workspace: "work", Question: budgetQuestion}, nil); fail != nil ||
		res.Document.Outcome != api.OutcomeAnswered || res.Document.Mode != "hybrid" {
		t.Fatalf("ask after confirmation: %s %v", text(t, res.Document), fail)
	}
	for _, w := range []string{"", "plain"} {
		if got := indexMeta(t, d, w, index.MetaConfirmedEgress); got != "" {
			t.Fatalf("the index of %q holds the confirmation %q", w, got)
		}
	}
}

// workspace-search-settings 3.2, "Disabled remote embeddings need no
// confirmation": with remote embeddings set globally and not confirmed, a
// workspace whose overrides turn them off is served, and sends nothing to
// the endpoint.
func TestWorkspaceOverrideEgressDisabledByWorkspace(t *testing.T) {
	srv := overrideModels(t)
	d := apitest.New(t)
	d.Configure(both(apitest.LocalChat(srv), apitest.HybridRemote(srv), spaces(d,
		space{name: "kw", search: &config.SearchOverride{Mode: config.SearchKeyword}},
		space{name: "home", search: &config.SearchOverride{EmbeddingBackend: config.EmbedLocal, EmbeddingModel: "nomic-embed-text"}})))
	d.Secrets.Value = "sk-secret-0123456789abcdef"
	svc := d.Service()
	if !svc.RemoteEmbeddings() {
		t.Fatal("global remote embeddings are not reported")
	}

	// The global settings still need the confirmation.
	_, _, fail := svc.Search(bg, api.SearchRequest{Question: notesQuestion})
	wantCode(t, "search without overrides", fail, api.CodeForbiddenEgress)
	if fail.Details["workspace"] != "default" {
		t.Fatalf("details: %v", fail.Details)
	}
	_, _, fail = svc.StartIndex(bg, api.WorkspaceRequest{}, true)
	wantCode(t, "index start without overrides", fail, api.CodeForbiddenEgress)
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: notesQuestion}, nil)
	wantCode(t, "ask without overrides", fail, api.CodeForbiddenEgress)

	// mode: keyword. Nothing is embedded anywhere.
	seen := len(srv.Requests())
	if doc := d.Index(svc, "kw"); doc.Embedding != nil || doc.Passages != 2 {
		t.Fatalf("the run of the keyword workspace: %s", text(t, doc))
	}
	if doc, name, inVector := found(t, svc, "kw", budgetQuestion); name != "kw" || doc.Mode != "keyword" || doc.Notice != "" || inVector || len(doc.Hits) == 0 {
		t.Fatalf("search in the keyword workspace: %s", text(t, doc))
	}
	if n := len(srv.Requests()) - seen; n != 0 {
		t.Fatalf("the keyword workspace made %d model requests", n)
	}
	if res, _, fail := svc.Ask(bg, api.AskRequest{Workspace: "kw", Question: budgetQuestion}, nil); fail != nil ||
		res.Document.Outcome != api.OutcomeAnswered || res.Document.Mode != "keyword" {
		t.Fatalf("ask in the keyword workspace: %s %v", text(t, res.Document), fail)
	}

	// embedding_backend: local. Passages and questions go to the local
	// service.
	seen = len(srv.Requests())
	if doc := d.Index(svc, "home"); doc.Embedding == nil || doc.Embedding.Remote {
		t.Fatalf("the run of the local workspace: %s", text(t, doc))
	}
	if doc, _, inVector := found(t, svc, "home", budgetQuestion); doc.Mode != "hybrid" || doc.Notice != "" || !inVector {
		t.Fatalf("search in the local workspace: %s", text(t, doc))
	}
	if got := embedded(t, srv, seen); len(got) < 2 || got[0] != "nomic-embed-text" || got[len(got)-1] != "nomic-embed-text" {
		t.Fatalf("the local workspace embedded with %v", got)
	}

	// Nothing went to the endpoint, and no index holds a confirmation: the
	// egress identity of these workspaces is that of one that sends nothing.
	if n := srv.Count("/v1/embeddings") + srv.Count("/v1/models") + srv.Count("/v1/chat/completions"); n != 0 {
		t.Fatalf("%d requests reached the endpoint: %+v", n, srv.Requests())
	}
	for _, w := range []string{"kw", "home"} {
		if got := indexMeta(t, d, w, index.MetaConfirmedEgress); got != "" {
			t.Fatalf("the index of %q holds the confirmation %q", w, got)
		}
	}
	// The workspace without overrides is still refused.
	_, _, fail = svc.Search(bg, api.SearchRequest{Question: notesQuestion})
	wantCode(t, "search without overrides, afterwards", fail, api.CodeForbiddenEgress)
}

// workspace-search-settings 3.2, "Workspace override makes tools
// open-world": remote embeddings are reported when the global settings or
// any workspace's effective settings use them.
func TestWorkspaceOverrideRemoteEmbeddings(t *testing.T) {
	srv := overrideModels(t)
	d := apitest.New(t)
	svc := d.Service()
	remote := &config.SearchOverride{Mode: config.SearchHybrid, EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "embed-test"}
	url := func(c *config.Config) { c.Remote.URL = srv.URL + "/v1" }
	cases := []struct {
		name string
		cfg  func(*config.Config)
		want bool
	}{
		{"all local", both(apitest.HybridLocal(srv), spaces(d, space{name: "work", search: &config.SearchOverride{EmbeddingModel: "other-embed"}})), false},
		{"a workspace that is not active", both(apitest.LocalChat(srv), url, spaces(d, space{name: "work", search: remote})), true},
		{"the active workspace", both(url, spaces(d, space{name: "default", search: remote}, space{name: "work"})), true},
		{"the backend alone, under a global keyword mode", both(url, spaces(d,
			space{name: "work", search: &config.SearchOverride{EmbeddingBackend: config.EmbedRemote, RemoteEmbeddingModel: "embed-test"}})), false},
		{"the mode alone, over a global remote backend", both(url, func(c *config.Config) {
			c.Search.EmbeddingBackend = config.EmbedRemote
			c.Search.RemoteEmbeddingModel = "embed-test"
		}, spaces(d, space{name: "work", search: &config.SearchOverride{Mode: config.SearchHybrid}})), true},
		{"global", both(apitest.HybridRemote(srv), spaces(d, space{name: "work"})), true},
		{"global, and every workspace turns it off", both(apitest.HybridRemote(srv), spaces(d,
			space{name: "default", search: &config.SearchOverride{Mode: config.SearchKeyword}},
			space{name: "work", search: &config.SearchOverride{Mode: config.SearchKeyword}})), true},
		{"remote chat alone", both(apitest.RemoteChat(srv), spaces(d, space{name: "work", search: &config.SearchOverride{Tokenizer: "trigram"}})), false},
	}
	for _, c := range cases {
		d.Configure(c.cfg)
		if got := svc.RemoteEmbeddings(); got != c.want {
			t.Errorf("%s: remote embeddings %v, want %v", c.name, got, c.want)
		}
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("the question contacted the model service %d times", n)
	}
}
