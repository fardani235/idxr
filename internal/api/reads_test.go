package api_test

import (
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/llm/llmtest"
)

// local-api-mcp 1.1: with no configuration, the reads that need none answer,
// and everything that is about a workspace is not found. Nothing is created.
func TestNoConfiguration(t *testing.T) {
	d := apitest.New(t)
	svc := d.Service()
	unchanged(t, "requests without a configuration", func() {
		ws, fail := svc.Workspaces()
		if fail != nil || ws.Active != "" || ws.Workspaces == nil || len(ws.Workspaces) != 0 {
			t.Fatalf("workspaces: %+v %v", ws, fail)
		}
		if text(t, ws) != `{"active":"","default":"","workspaces":[]}` {
			t.Fatalf("workspaces document: %s", text(t, ws))
		}
		m, fail := svc.Models()
		if fail != nil || text(t, m) != `{"chat":null,"embedding":null}` {
			t.Fatalf("models: %s %v", text(t, m), fail)
		}
		if f := svc.Filters(); len(f.Filters) != 7 || len(f.Kinds) != 8 {
			t.Fatalf("filters: %+v", f)
		}
		doc, _, fail := svc.Doctor(bg, api.WorkspaceRequest{})
		if fail != nil || doc.OK || len(doc.Checks) == 0 || doc.Error == "" {
			t.Fatalf("doctor: %+v %v", doc, fail)
		}
		failed := false
		for _, c := range doc.Checks {
			failed = failed || (c.Name == "configuration" && c.Status == "fail")
		}
		if !failed {
			t.Fatalf("doctor has no failed configuration check: %+v", doc.Checks)
		}
		list, _, fail := svc.Sessions(api.SessionsRequest{All: true})
		if fail != nil || list.Sessions == nil || len(list.Sessions) != 0 {
			t.Fatalf("all sessions: %+v %v", list, fail)
		}

		_, _, fail = svc.Search(bg, api.SearchRequest{Question: "pricing"})
		wantCode(t, "search", fail, api.CodeNotFound)
		_, _, fail = svc.Ask(bg, api.AskRequest{Question: "pricing"}, nil)
		wantCode(t, "ask", fail, api.CodeNotFound)
		_, _, fail = svc.Citation(bg, api.CitationRequest{Path: "pricing.md", Page: new(int)})
		wantCode(t, "citation", fail, api.CodeNotFound)
		_, _, fail = svc.Estimate(bg, api.WorkspaceRequest{})
		wantCode(t, "estimate", fail, api.CodeNotFound)
		_, _, fail = svc.StartIndex(bg, api.WorkspaceRequest{}, false)
		wantCode(t, "index start", fail, api.CodeNotFound)
		_, fail = svc.IndexStatus(api.WorkspaceRequest{})
		wantCode(t, "index status", fail, api.CodeNotFound)
		_, fail = svc.IndexEvents(api.WorkspaceRequest{})
		wantCode(t, "index events", fail, api.CodeNotFound)
		_, fail = svc.CancelIndex(api.WorkspaceRequest{})
		wantCode(t, "index cancel", fail, api.CodeNotFound)
		_, _, fail = svc.Sessions(api.SessionsRequest{})
		wantCode(t, "sessions", fail, api.CodeNotFound)
		_, _, fail = svc.Bookmarks(api.WorkspaceRequest{})
		wantCode(t, "bookmarks", fail, api.CodeNotFound)
		// A workspace that is named is unknown, for doctor as well.
		_, _, fail = svc.Doctor(bg, api.WorkspaceRequest{Workspace: "notes"})
		wantCode(t, "doctor of a named workspace", fail, api.CodeNotFound)
	}, d.Base)

	// A configuration with an empty workspace list is the same for a
	// workspace-scoped request.
	d.Configure(func(c *config.Config) { c.Workspaces, c.Active = nil, "" })
	_, _, fail := svc.Search(bg, api.SearchRequest{Question: "pricing"})
	wantCode(t, "search with no workspace", fail, api.CodeNotFound)
	if ws, fail := svc.Workspaces(); fail != nil || len(ws.Workspaces) != 0 || ws.Active != "" {
		t.Fatalf("workspaces: %+v %v", ws, fail)
	}
}

// local-api-mcp 1.1: a request uses the workspace it names, else the one the
// server was started with, else the active one; nothing is saved.
func TestWorkspaceSelection(t *testing.T) {
	d := apitest.New(t)
	_, addWork := d.AddWorkspace("work", "# Budget\n\nThe quarterly budget review is on the first Monday of the month.\n")
	d.Configure(addWork)
	svc := d.Service()
	d.Index(svc, "")
	d.Index(svc, "work")
	before, err := os.ReadFile(d.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}

	find := func(svc *api.Service, workspace, q string) (string, int) {
		doc, name, fail := svc.Search(bg, api.SearchRequest{Workspace: workspace, Question: q})
		if fail != nil {
			t.Fatalf("search %q in %q: %v", q, workspace, fail)
		}
		return name, len(doc.Hits)
	}
	if name, n := find(svc, "", "pricing floor"); name != "default" || n == 0 {
		t.Fatalf("the active workspace: %s, %d hits", name, n)
	}
	if name, n := find(svc, "work", "budget review"); name != "work" || n == 0 {
		t.Fatalf("a named workspace: %s, %d hits", name, n)
	}
	if _, n := find(svc, "work", "pricing floor"); n != 0 {
		t.Fatal("the named workspace was searched in the active one's index")
	}
	// The name is found whatever its case, and reported as it is stored.
	if name, _ := find(svc, " WORK ", "budget"); name != "work" {
		t.Fatalf("a name in another case: %s", name)
	}
	_, _, fail := svc.Search(bg, api.SearchRequest{Workspace: "nowhere", Question: "pricing"})
	wantCode(t, "an unknown workspace", fail, api.CodeNotFound)
	if fail.Details["workspace"] != "nowhere" {
		t.Fatalf("details: %v", fail.Details)
	}
	// A name is the caller's text: it is cleaned and cut before it is shown.
	_, _, fail = svc.Search(bg, api.SearchRequest{Workspace: strings.Repeat("x", 500) + "\x1b[2J\n", Question: "pricing"})
	wantCode(t, "a hostile workspace name", fail, api.CodeNotFound)
	if strings.ContainsAny(fail.Message, "\x1b\n") || len(fail.Message) > 300 {
		t.Fatalf("message: %q", fail.Message)
	}

	// A server started with a workspace uses it by default; a request may
	// still name another.
	opts := d.Options()
	opts.Workspace = "work"
	started := api.New(opts)
	defer started.Close()
	if name, n := find(started, "", "budget review"); name != "work" || n == 0 {
		t.Fatalf("the server's workspace: %s, %d hits", name, n)
	}
	if name, n := find(started, "default", "pricing floor"); name != "default" || n == 0 {
		t.Fatalf("another workspace: %s, %d hits", name, n)
	}
	if ws, fail := started.Workspaces(); fail != nil || ws.Active != "default" || ws.Default != "work" || len(ws.Workspaces) != 2 ||
		ws.Workspaces[0] != (api.WorkspaceDocument{Name: "default", Folder: d.Notes}) {
		t.Fatalf("workspaces: %+v %v", ws, fail)
	}
	if fail := started.CheckWorkspace(); fail != nil {
		t.Fatalf("a configured default workspace: %v", fail)
	}
	opts.Workspace = "nowhere"
	unknown := api.New(opts)
	defer unknown.Close()
	wantCode(t, "a default workspace that is not configured", unknown.CheckWorkspace(), api.CodeNotFound)

	// The two variables that choose what a run is about are not read: a
	// folder for one run is not a workspace.
	d.Environ["IDXR_FOLDER"] = filepath.Join(d.Base, "home", "work")
	d.Environ["IDXR_WORKSPACE"] = "work"
	if name, n := find(svc, "", "pricing floor"); name != "default" || n == 0 {
		t.Fatalf("with IDXR_FOLDER and IDXR_WORKSPACE set: %s, %d hits", name, n)
	}
	after, err := os.ReadFile(d.ConfigPath)
	if err != nil || string(after) != string(before) {
		t.Fatalf("the configuration was changed: %v", err)
	}
}

// local-api-mcp 2.1: the models document names what is configured, resolves
// the context window without asking a model service, and carries no key.
func TestModels(t *testing.T) {
	srv := models(t)
	d := apitest.New(t)
	svc := d.Service()
	const key = "sk-secret-0123456789abcdef"

	cases := []struct {
		name string
		cfg  func(*config.Config)
		key  string
		want string
	}{
		{"keyword and no chat", nil, "", `{"chat":null,"embedding":null}`},
		{"local chat with no window", apitest.LocalChat(srv), "",
			`{"chat":{"backend":"local","model":"qwen-test","context_tokens":0,"context_source":"unknown","key_present":false},"embedding":null}`},
		{"local chat with a window set", func(c *config.Config) { apitest.LocalChat(srv)(c); c.Chat.ContextTokens = 8192 }, "",
			`{"chat":{"backend":"local","model":"qwen-test","context_tokens":8192,"context_source":"setting","key_present":false},"embedding":null}`},
		{"local chat and embeddings", apitest.HybridLocal(srv), key,
			`{"chat":{"backend":"local","model":"qwen-test","context_tokens":0,"context_source":"unknown","key_present":false},` +
				`"embedding":{"backend":"local","model":"nomic-embed-text","key_present":false}}`},
		{"a local backend with no model named", func(c *config.Config) { c.Chat.Backend = config.ChatLocal; c.Local.URL = srv.URL }, "",
			`{"chat":null,"embedding":null}`},
		{"remote chat the table knows", func(c *config.Config) { apitest.RemoteChat(srv)(c); c.Chat.RemoteModel = "gpt-4.1" }, key,
			`{"chat":{"backend":"remote","model":"gpt-4.1","context_tokens":1000000,"context_source":"known_model","key_present":true},"embedding":null}`},
		{"remote chat the table does not know, no key", apitest.RemoteChat(srv), "",
			`{"chat":{"backend":"remote","model":"gpt-test","context_tokens":0,"context_source":"unknown","key_present":false},"embedding":null}`},
		{"remote embeddings", apitest.HybridRemote(srv), key,
			`{"chat":null,"embedding":{"backend":"remote","model":"embed-test","key_present":true}}`},
	}
	for _, c := range cases {
		d.Configure(c.cfg)
		d.Secrets.Value = c.key
		doc, fail := svc.Models()
		got := text(t, doc)
		if fail != nil || got != c.want {
			t.Errorf("%s:\n got %s (%v)\nwant %s", c.name, got, fail, c.want)
		}
		if strings.Contains(got, key) {
			t.Errorf("%s: the document holds the key", c.name)
		}
	}
	// A key in the environment counts as present, and is not in the document.
	d.Configure(apitest.RemoteChat(srv))
	d.Secrets.Value = ""
	d.Environ["IDXR_API_KEY"] = key
	doc, fail := svc.Models()
	if fail != nil || doc.Chat == nil || !doc.Chat.KeyPresent || strings.Contains(text(t, doc), key) {
		t.Fatalf("a key in the environment: %s %v", text(t, doc), fail)
	}
	// No request reached the model service for any of it.
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("the models document contacted the model service %d times: %+v", n, srv.Requests())
	}
	if svc.RemoteEmbeddings() {
		t.Fatal("remote chat alone is not remote embeddings")
	}
	d.Configure(apitest.HybridRemote(srv))
	if !svc.RemoteEmbeddings() {
		t.Fatal("remote embeddings were not reported")
	}
}

// local-api-mcp 2.1: the filter list is the parser's.
func TestFilters(t *testing.T) {
	svc := apitest.New(t).Service()
	got := text(t, svc.Filters())
	want := `{"filters":["folder","file","kind","heading","section","after","before"],"kinds":["markdown","md","pdf","text","txt","html","docx","epub"]}`
	if got != want {
		t.Fatalf("filters:\n got %s\nwant %s", got, want)
	}
	// Every name and kind listed is one the parser takes.
	d, svc := indexed(t, nil)
	_ = d
	for _, kind := range svc.Filters().Kinds {
		if _, _, fail := svc.Search(bg, api.SearchRequest{Question: "kind:" + kind + " pricing"}); fail != nil {
			t.Errorf("kind:%s is listed and refused: %v", kind, fail)
		}
	}
}

// local-api-mcp 2.2: search returns the passages with every locator field,
// asks no chat model, stores nothing, and writes nothing.
func TestSearch(t *testing.T) {
	srv := models(t)
	d, svc := indexed(t, apitest.LocalChat(srv))
	seen := len(srv.Requests())

	var doc api.SearchDocument
	unchanged(t, "a search", func() {
		var fail *api.Error
		var name string
		doc, name, fail = svc.Search(bg, api.SearchRequest{Question: "what is the pricing floor?"})
		if fail != nil || name != "default" {
			t.Fatalf("search: %v (%s)", fail, name)
		}
	}, d.Cache, d.Notes, filepath.Dir(d.ConfigPath))
	if doc.Mode != "keyword" || doc.Notice != "" || len(doc.Hits) == 0 || doc.Dropped == nil {
		t.Fatalf("document: %+v", doc)
	}
	h := doc.Hits[0]
	if h.Number != 1 || h.Path != "pricing.md" || h.Kind != "markdown" || h.Heading != "Pricing" || h.Locator == "" ||
		h.FirstLine == 0 || h.LastLine < h.FirstLine || h.CharEnd <= h.CharStart || !strings.Contains(h.Text, "twenty dollars") ||
		h.Score <= 0 || !h.InKeyword || h.InVector {
		t.Fatalf("hit: %+v", h)
	}
	const hitKeys = "char_end char_start first_line heading in_keyword in_vector kind last_line locator number page path score text"
	if got := keys(t, h); got != hitKeys {
		t.Fatalf("hit keys: %s", got)
	}
	if got := keys(t, doc); got != "dropped filters hits mode notice" {
		t.Fatalf("document keys: %s", got)
	}
	if got := keys(t, doc.Filters); got != "after before file folder heading kind section" {
		t.Fatalf("filter keys: %s", got)
	}
	// No model was asked: not the chat model, and keyword search embeds
	// nothing.
	if n := len(srv.Requests()); n != seen {
		t.Fatalf("a keyword search made %d model requests: %+v", n-seen, srv.Requests()[seen:])
	}
	// No store was created.
	if _, err := os.Stat(conversation.Path(d.State)); !os.IsNotExist(err) {
		t.Fatalf("a search created the session store: %v", err)
	}

	// The filters are applied and reported as applied.
	doc, _, fail := svc.Search(bg, api.SearchRequest{Question: "kind:md folder:nowhere pricing"})
	if fail != nil || len(doc.Hits) != 0 || text(t, doc.Filters.Kind) != `["markdown"]` || text(t, doc.Filters.Folder) != `["nowhere"]` {
		t.Fatalf("filtered: %+v %v", doc, fail)
	}
	if text(t, doc.Hits) != "[]" || text(t, doc.Dropped) != "[]" {
		t.Fatalf("empty lists are not []: %s %s", text(t, doc.Hits), text(t, doc.Dropped))
	}

	// An invalid filter names the field, the value, and the reason.
	_, _, fail = svc.Search(bg, api.SearchRequest{Question: "kind:spreadsheet pricing"})
	wantCode(t, "an invalid filter", fail, api.CodeBadRequest)
	if fail.Details["field"] != "kind" || fail.Details["value"] != "spreadsheet" || fail.Details["reason"] == "" {
		t.Fatalf("details: %v", fail.Details)
	}
	_, _, fail = svc.Search(bg, api.SearchRequest{Question: "folder:notes"})
	wantCode(t, "filters and no question", fail, api.CodeBadRequest)

	// The question is cleaned and bounded as the ask command does.
	for name, q := range map[string]string{"empty": "", "space": " \n ", "control": "\x00\x01", "long": strings.Repeat("x", 2001), "not text": "a\xff"} {
		_, _, fail = svc.Search(bg, api.SearchRequest{Question: q})
		wantCode(t, name+" question", fail, api.CodeBadRequest)
		if fail.Details["field"] != "question" {
			t.Fatalf("%s: details %v", name, fail.Details)
		}
	}
	if _, _, fail = svc.Search(bg, api.SearchRequest{Question: strings.Repeat("x", 2000)}); fail != nil {
		t.Fatalf("a question of the bound: %v", fail)
	}
}

// A workspace with no index is no_index, and the read creates none.
func TestReadsWithNoIndex(t *testing.T) {
	d := apitest.New(t)
	d.Configure(nil)
	svc := d.Service()
	unchanged(t, "reads of a workspace with no index", func() {
		_, _, fail := svc.Search(bg, api.SearchRequest{Question: "pricing"})
		wantCode(t, "search", fail, api.CodeNoIndex)
		if fail.Status() != 404 || fail.Details["workspace"] != "default" {
			t.Fatalf("search: %d %v", fail.Status(), fail.Details)
		}
		_, _, fail = svc.Citation(bg, api.CitationRequest{Path: "pricing.md", Page: new(int)})
		wantCode(t, "citation", fail, api.CodeNoIndex)
		_, _, fail = svc.Estimate(bg, api.WorkspaceRequest{})
		wantCode(t, "estimate", fail, api.CodeNoIndex)
		_, fail = svc.IndexStatus(api.WorkspaceRequest{})
		wantCode(t, "index status", fail, api.CodeNoIndex)
		_, _, fail = svc.Ask(bg, api.AskRequest{Question: "pricing"}, nil)
		wantCode(t, "ask", fail, api.CodeNoIndex)
	}, d.Base)
	if _, err := os.Stat(d.Cache); !os.IsNotExist(err) {
		t.Fatalf("a read created the cache: %v", err)
	}

	// An index file that was created and never filled is no index either.
	file := d.IndexFile(d.Notes)
	if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(file, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	unchanged(t, "reads of an empty index file", func() {
		_, _, fail := svc.Search(bg, api.SearchRequest{Question: "pricing"})
		wantCode(t, "search", fail, api.CodeNoIndex)
		_, _, fail = svc.Citation(bg, api.CitationRequest{Path: "pricing.md", Page: new(int)})
		wantCode(t, "citation", fail, api.CodeNoIndex)
		_, fail = svc.IndexStatus(api.WorkspaceRequest{})
		wantCode(t, "index status", fail, api.CodeNoIndex)
	}, d.Cache)

	// A non-empty SQLite database with no idxr tables is no index either.
	// Ask and search refuse it without writing the schema into it.
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE other(x)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE other`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	unchanged(t, "reads of a database without idxr tables", func() {
		_, _, fail := svc.Search(bg, api.SearchRequest{Question: "pricing"})
		wantCode(t, "search", fail, api.CodeNoIndex)
		_, _, fail = svc.Ask(bg, api.AskRequest{Question: "pricing"}, nil)
		wantCode(t, "ask", fail, api.CodeNoIndex)
	}, d.Cache)
}

// local-api-mcp 2.2: hybrid search embeds the question with the configured
// model, and falls back to keyword search with a notice when that fails.
func TestSearchHybrid(t *testing.T) {
	srv := models(t)
	d, svc := indexed(t, apitest.HybridLocal(srv))
	_ = d
	chats := srv.Count("/api/chat")
	embeds := srv.Count("/api/embed")

	doc, _, fail := svc.Search(bg, api.SearchRequest{Question: "what is the pricing floor?"})
	if fail != nil || doc.Mode != "hybrid" || doc.Notice != "" || len(doc.Hits) == 0 {
		t.Fatalf("hybrid: %+v %v", doc, fail)
	}
	inVector := false
	for _, h := range doc.Hits {
		inVector = inVector || h.InVector
	}
	if !inVector {
		t.Fatalf("no hit was found by meaning: %+v", doc.Hits)
	}
	if srv.Count("/api/embed") != embeds+1 {
		t.Fatalf("the question was embedded %d times", srv.Count("/api/embed")-embeds)
	}
	if srv.Count("/api/chat") != chats {
		t.Fatal("a search asked the chat model")
	}

	// The embedding backend fails: keyword results and a notice, not an
	// error.
	srv.Set(func(s *llmtest.Server) { s.FailEmbed = true })
	doc, _, fail = svc.Search(bg, api.SearchRequest{Question: "what is the pricing floor?"})
	if fail != nil || doc.Mode != "keyword" || doc.Notice == "" || len(doc.Hits) == 0 {
		t.Fatalf("degraded: %+v %v", doc, fail)
	}
	for _, h := range doc.Hits {
		if h.InVector {
			t.Fatalf("a hit of a degraded search was found by meaning: %+v", h)
		}
	}
}
