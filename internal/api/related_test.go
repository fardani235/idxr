package api_test

import (
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// relatedDesk is a desk with notes about prices beside the two of every
// desk, a configuration, a service, and an index.
func relatedDesk(t *testing.T, fn func(*config.Config)) (*apitest.Desk, *api.Service) {
	t.Helper()
	d := apitest.New(t)
	d.WriteRelated()
	d.Configure(fn)
	svc := d.Service()
	d.Index(svc, "")
	return d, svc
}

// pricing names the first passage of the pricing note.
func pricing() api.CitationRequest {
	return api.CitationRequest{Path: "pricing.md", Heading: ptr("Pricing")}
}

func relatedPaths(doc api.RelatedDocument) []string {
	out := []string{}
	for _, r := range doc.Related {
		out = append(out, r.Path)
	}
	return out
}

// sameSet reports whether got holds exactly the paths of want.
func sameSet(got, want []string) bool {
	if len(got) != len(want) {
		return false
	}
	seen := map[string]bool{}
	for _, g := range got {
		seen[g] = true
	}
	for _, w := range want {
		if !seen[w] {
			return false
		}
	}
	return len(seen) == len(want)
}

const (
	relatedKeys = "command error mode notice ok related source version workspace"
	passageKeys = "char_end char_start first_line heading kind last_line locator page path text"
	entryKeys   = "char_end char_start first_line heading kind last_line locator number page path text"
)

// related-notes 1.2: the related document of a keyword index and of an
// embedded one: its keys, its source, its numbered entries, and its mode.
func TestRelatedDocument(t *testing.T) {
	check := func(t *testing.T, d *apitest.Desk, svc *api.Service, mode string, notice string) api.RelatedDocument {
		t.Helper()
		var doc api.RelatedDocument
		unchanged(t, "a related read", func() {
			var (
				name string
				fail *api.Error
			)
			doc, name, fail = svc.Related(bg, pricing())
			if fail != nil || name != "default" {
				t.Fatalf("related: %v (%s)", fail, name)
			}
		}, d.Base)
		if got := keys(t, doc); got != relatedKeys {
			t.Fatalf("document keys: %s", got)
		}
		if doc.Version != 1 || doc.Command != "related" || !doc.OK || doc.Workspace != "default" || doc.Error != "" ||
			doc.Mode != mode || doc.Notice != notice {
			t.Fatalf("document: %s", text(t, doc))
		}
		// The source is the passage the locator names, as a citation read
		// returns it.
		cited, _, fail := svc.Citation(bg, pricing())
		if fail != nil || doc.Source == nil || *doc.Source != cited || !strings.Contains(doc.Source.Text, "twenty dollars") {
			t.Fatalf("source %+v, citation %+v, %v", doc.Source, cited, fail)
		}
		if got := keys(t, doc.Source); got != passageKeys {
			t.Fatalf("source keys: %s", got)
		}
		// The related notes: the two about prices, one passage each,
		// numbered from 1, and no passage of the cited file.
		if !sameSet(relatedPaths(doc), apitest.RelatedNotes) {
			t.Fatalf("related %v", relatedPaths(doc))
		}
		for i, r := range doc.Related {
			if got := keys(t, r); got != entryKeys {
				t.Fatalf("entry keys: %s", got)
			}
			if r.Number != i+1 || r.Text == "" || r.Kind != "markdown" || r.Locator == "" || r.FirstLine == 0 || r.CharEnd <= r.CharStart {
				t.Fatalf("entry %d: %+v", i, r)
			}
			// Every entry can be read again with its own fields.
			again, _, fail := svc.Citation(bg, api.CitationRequest{Path: r.Path, Kind: &r.Kind, Heading: &r.Heading, FirstLine: &r.FirstLine,
				LastLine: &r.LastLine, Page: &r.Page, CharStart: &r.CharStart, CharEnd: &r.CharEnd})
			if fail != nil || again != r.PassageDocument {
				t.Fatalf("entry %d read again: %+v %v", i, again, fail)
			}
		}
		// The same lookup gives the same document.
		again, _, fail := svc.Related(bg, pricing())
		if fail != nil || !reflect.DeepEqual(again, doc) {
			t.Fatalf("a second lookup: %s %v", text(t, again), fail)
		}
		return doc
	}

	t.Run("keyword", func(t *testing.T) {
		d, svc := relatedDesk(t, nil)
		check(t, d, svc, "keyword", "Related notes were matched by keyword: the index holds no embeddings.")
	})
	t.Run("meaning", func(t *testing.T) {
		srv := models(t)
		d, svc := relatedDesk(t, apitest.HybridLocal(srv))
		requests := len(srv.Requests())
		doc := check(t, d, svc, "meaning", "")
		// The best passage of the file with two: its first section.
		for _, r := range doc.Related {
			if r.Path == "costs.md" && r.Heading != "Costs" {
				t.Fatalf("the passage of costs.md is %q", r.Heading)
			}
		}
		// Nothing was embedded and no model was asked.
		if n := len(srv.Requests()); n != requests {
			t.Fatalf("%d requests reached the model service: %+v", n-requests, srv.Requests()[requests:])
		}
		// The model service can be gone altogether.
		srv.Close()
		if again, _, fail := svc.Related(bg, pricing()); fail != nil || !reflect.DeepEqual(again, doc) {
			t.Fatalf("with the model service gone: %s %v", text(t, again), fail)
		}
	})
	t.Run("nothing related", func(t *testing.T) {
		d, svc := indexed(t, nil)
		unchanged(t, "a related read", func() {
			doc, _, fail := svc.Related(bg, pricing())
			if fail != nil || !doc.OK || doc.Related == nil || len(doc.Related) != 0 || doc.Source == nil || doc.Mode != "keyword" || doc.Error != "" {
				t.Fatalf("related: %s %v", text(t, doc), fail)
			}
			if !strings.Contains(text(t, doc), `"related":[]`) {
				t.Fatalf("an empty list is not []: %s", text(t, doc))
			}
		}, d.Base)
	})
	t.Run("the failure document of the command", func(t *testing.T) {
		doc := api.FailedRelatedDocument("default", "The index cannot be used.")
		if got := keys(t, doc); got != relatedKeys {
			t.Fatalf("keys: %s", got)
		}
		if got := text(t, doc); got != `{"version":1,"command":"related","ok":false,"workspace":"default","mode":"","notice":"","source":null,"related":[],"error":"The index cannot be used."}` {
			t.Fatalf("document: %s", got)
		}
	})
}

// related-notes 1.2: the locator is checked by the rules of a citation
// read, before anything is opened, and exactly one passage must match.
func TestRelatedLocator(t *testing.T) {
	d, svc := relatedDesk(t, nil)
	// One field can be enough, and "md" names Markdown.
	doc, _, fail := svc.Related(bg, api.CitationRequest{Path: "pricing.md", Heading: ptr("Pricing / Billing"), Kind: ptr("md")})
	if fail != nil || doc.Source.Heading != "Pricing / Billing" || doc.Source.Kind != "markdown" {
		t.Fatalf("by heading: %s %v", text(t, doc), fail)
	}
	bad := []struct {
		name  string
		req   api.CitationRequest
		code  string
		field string
	}{
		{"no path", api.CitationRequest{Page: ptr(1)}, api.CodeBadRequest, "path"},
		{"no locator field", api.CitationRequest{Path: "pricing.md"}, api.CodeBadRequest, "locator"},
		{"ambiguous", api.CitationRequest{Path: "pricing.md", Kind: ptr("markdown")}, api.CodeBadRequest, "locator"},
		{"a chapter with several passages", api.CitationRequest{Path: apitest.RelatedBook, Kind: ptr("epub"), Page: ptr(1),
			Heading: ptr(""), FirstLine: ptr(0), LastLine: ptr(0)}, api.CodeBadRequest, "locator"},
		{"an unknown kind", api.CitationRequest{Path: "pricing.md", Kind: ptr("spreadsheet")}, api.CodeBadRequest, "kind"},
		{"a negative line", api.CitationRequest{Path: "pricing.md", FirstLine: ptr(-1)}, api.CodeBadRequest, "first_line"},
		{"a negative page", api.CitationRequest{Path: "pricing.md", Page: ptr(-3)}, api.CodeBadRequest, "page"},
		{"a negative character", api.CitationRequest{Path: "pricing.md", CharEnd: ptr(-3)}, api.CodeBadRequest, "char_end"},
		{"a path with a NUL", api.CitationRequest{Path: "pricing\x00.md", Page: ptr(0)}, api.CodeBadRequest, "path"},
		{"a path too long", api.CitationRequest{Path: strings.Repeat("a", 5000), Page: ptr(0)}, api.CodeBadRequest, "path"},
		{"a heading too long", api.CitationRequest{Path: "pricing.md", Heading: ptr(strings.Repeat("h", 20000))}, api.CodeBadRequest, "heading"},
		{"not in the index", api.CitationRequest{Path: "gone.md", FirstLine: ptr(1)}, api.CodeNotFound, ""},
		{"another line", api.CitationRequest{Path: "pricing.md", Heading: ptr("Pricing"), FirstLine: ptr(999)}, api.CodeNotFound, ""},
		{"a path outside the folder", api.CitationRequest{Path: "../../etc/passwd", FirstLine: ptr(1)}, api.CodeNotFound, ""},
		{"an absolute path", api.CitationRequest{Path: filepath.Join(d.Notes, "pricing.md"), Heading: ptr("Pricing")}, api.CodeNotFound, ""},
		{"a path that is query text", api.CitationRequest{Path: `pricing.md' OR '1'='1`, Heading: ptr("Pricing")}, api.CodeNotFound, ""},
		{"an unknown workspace", api.CitationRequest{Workspace: "nowhere", Path: "pricing.md", Heading: ptr("Pricing")}, api.CodeNotFound, ""},
	}
	unchanged(t, "refused related reads", func() {
		for _, c := range bad {
			doc, _, fail := svc.Related(bg, c.req)
			wantCode(t, c.name, fail, c.code)
			if c.field != "" && fail.Details["field"] != c.field {
				t.Errorf("%s: field %v, want %s", c.name, fail.Details["field"], c.field)
			}
			// A failure carries no part of a document, and quotes no passage.
			if doc.OK || doc.Source != nil || doc.Related != nil || doc.Workspace != "" {
				t.Errorf("%s: a failure returned the document %s", c.name, text(t, doc))
			}
			noLeak(t, c.name, fail)
		}
	}, d.Base)
	// An ambiguous match asks for more fields, and names them.
	_, _, fail = svc.Related(bg, api.CitationRequest{Path: apitest.RelatedBook, Page: ptr(1)})
	wantCode(t, "a chapter", fail, api.CodeBadRequest)
	for _, field := range []string{"kind", "heading", "first_line", "last_line", "page", "char_start", "char_end"} {
		if !strings.Contains(fail.Message, field) {
			t.Errorf("the ambiguous message does not name %s: %s", field, fail.Message)
		}
	}
	// With its character range the passage of the chapter is one passage.
	found, _, fail := svc.Search(bg, api.SearchRequest{Question: "kind:epub " + strings.Fields(bookWord(t, d))[0]})
	if fail != nil || len(found.Hits) == 0 {
		t.Fatalf("fixture: no passage of the book: %v", fail)
	}
	h := found.Hits[0]
	doc, _, fail = svc.Related(bg, api.CitationRequest{Path: h.Path, Page: &h.Page, CharStart: &h.CharStart, CharEnd: &h.CharEnd})
	if fail != nil || *doc.Source != h.PassageDocument {
		t.Fatalf("a passage of the chapter by its range: %s %v", text(t, doc), fail)
	}
}

// bookWord is a word of the first passage of the book.
func bookWord(t *testing.T, d *apitest.Desk) string {
	t.Helper()
	s, err := index.OpenReadOnly(d.IndexFile(d.Notes))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	files, err := s.Outline(bg)
	if err != nil || len(files) == 0 {
		t.Fatalf("outline: %v", err)
	}
	h, err := s.Passage(bg, index.PassageLocator{Path: apitest.RelatedBook, CharStart: ptr(0)})
	if err != nil {
		t.Fatalf("the first passage of the book: %v", err)
	}
	return h.Text
}

// related-notes 1.2: a request uses the workspace it names, else the
// server's, else the active one, with that workspace's own relevance floor.
func TestRelatedWorkspaceSelection(t *testing.T) {
	srv := models(t)
	d := apitest.New(t)
	d.WriteRelated()
	strict := spaces(d, space{name: "strict", search: &config.SearchOverride{MinCosine: ptr(0.999)}},
		space{name: "loose", search: &config.SearchOverride{MinCosine: ptr(0.0001)}})
	// The two workspaces hold the notes of the desk.
	for _, name := range []string{"strict", "loose"} {
		for _, file := range []string{"pricing.md", "garden.md", "costs.md", "invoices.md"} {
			data, err := os.ReadFile(filepath.Join(d.Notes, file))
			if err != nil {
				t.Fatal(err)
			}
			d.Write(workspaceFolder(d, name), file, string(data))
		}
	}
	d.Configure(both(apitest.HybridLocal(srv), strict))
	svc := d.Service()
	for _, name := range []string{"", "strict", "loose"} {
		d.Index(svc, name)
	}
	requests := len(srv.Requests())

	in := func(svc *api.Service, workspace string) api.RelatedDocument {
		t.Helper()
		req := pricing()
		req.Workspace = workspace
		doc, name, fail := svc.Related(bg, req)
		if fail != nil || doc.Workspace != name || doc.Mode != "meaning" {
			t.Fatalf("related in %q: %s %v", workspace, text(t, doc), fail)
		}
		return doc
	}
	// The active workspace has the automatic floor: the two notes about
	// prices.
	if doc := in(svc, ""); doc.Workspace != "default" || !sameSet(relatedPaths(doc), apitest.RelatedNotes) {
		t.Fatalf("the active workspace: %s %v", doc.Workspace, relatedPaths(doc))
	}
	// A floor nothing reaches, and one everything with any likeness does.
	if doc := in(svc, "strict"); doc.Workspace != "strict" || len(doc.Related) != 0 {
		t.Fatalf("strict: %s %v", doc.Workspace, relatedPaths(doc))
	}
	loose := in(svc, "loose")
	if loose.Workspace != "loose" || len(loose.Related) <= len(apitest.RelatedNotes) {
		t.Fatalf("loose: %s %v", loose.Workspace, relatedPaths(loose))
	}
	// The name is the configuration's, whatever the request wrote.
	if doc := in(svc, "  STRICT "); doc.Workspace != "strict" {
		t.Fatalf("a name in another case: %s", doc.Workspace)
	}
	// The server's default workspace is used by a request that names none.
	opts := d.Options()
	opts.Workspace = "strict"
	started := api.New(opts)
	defer started.Close()
	if doc := in(started, ""); doc.Workspace != "strict" || len(doc.Related) != 0 {
		t.Fatalf("the server's workspace: %s %v", doc.Workspace, relatedPaths(doc))
	}
	if doc := in(started, "loose"); doc.Workspace != "loose" || len(doc.Related) != len(loose.Related) {
		t.Fatalf("a named workspace of a server with a default: %s %v", doc.Workspace, relatedPaths(doc))
	}
	// A folder for one run and a workspace of the environment are not read.
	d.Environ["IDXR_FOLDER"] = workspaceFolder(d, "loose")
	d.Environ["IDXR_WORKSPACE"] = "loose"
	if doc := in(svc, ""); doc.Workspace != "default" || !sameSet(relatedPaths(doc), apitest.RelatedNotes) {
		t.Fatalf("with IDXR_FOLDER and IDXR_WORKSPACE set: %s %v", doc.Workspace, relatedPaths(doc))
	}
	if doc := in(svc, "strict"); len(doc.Related) != 0 {
		t.Fatalf("strict with IDXR_FOLDER set: %v", relatedPaths(doc))
	}
	// The floor of the environment is over the workspace's.
	d.Environ["IDXR_MIN_COSINE"] = "0.0001"
	if doc := in(svc, "strict"); len(doc.Related) != len(loose.Related) {
		t.Fatalf("strict with IDXR_MIN_COSINE set: %v", relatedPaths(doc))
	}
	if n := len(srv.Requests()); n != requests {
		t.Fatalf("%d requests reached the model service", n-requests)
	}
	// The active workspace is not changed by a request.
	if cfg, _, err := config.Load(d.ConfigPath); err != nil || cfg.Active != "default" {
		t.Fatalf("the active workspace: %q %v", cfg.Active, err)
	}
}

// related-notes 1.2: the configured embedding model need not be the one the
// index was embedded with, or be there at all: the stored vectors are used.
func TestRelatedIgnoresTheConfiguredModel(t *testing.T) {
	srv := models(t)
	d, svc := relatedDesk(t, apitest.HybridLocal(srv))
	want, _, fail := svc.Related(bg, pricing())
	if fail != nil || want.Mode != "meaning" {
		t.Fatalf("related: %s %v", text(t, want), fail)
	}
	requests := len(srv.Requests())
	for name, change := range map[string]func(*config.Config){
		"keyword search":      func(c *config.Config) { c.Search.Mode = config.SearchKeyword },
		"another model":       func(c *config.Config) { apitest.HybridLocal(srv)(c); c.Search.EmbeddingModel = "another-embedder" },
		"no model at all":     func(c *config.Config) { c.Search.Mode = config.SearchHybrid; c.Search.EmbeddingModel = "" },
		"a service not there": func(c *config.Config) { apitest.HybridLocal(srv)(c); c.Local.URL = "http://127.0.0.1:1" },
	} {
		d.Configure(change)
		got, _, fail := svc.Related(bg, pricing())
		if fail != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("%s: %s %v", name, text(t, got), fail)
		}
	}
	if n := len(srv.Requests()); n != requests {
		t.Fatalf("%d requests reached the model service", n-requests)
	}
}

// related-notes 1.2: related is a local read. A remote configuration that
// was not confirmed does not stop it; it opens no model, sends nothing,
// records no confirmation, and creates no store.
func TestRelatedOpensNoModelAndAppliesNoEgressRule(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	d, svc := relatedDesk(t, nil)
	d.Configure(func(c *config.Config) {
		apitest.RemoteChat(srv)(c)
		apitest.HybridRemote(srv)(c)
	})
	d.Secrets.Value = "sk-secret-0123456789abcdef"
	// The same workspace is refused to a request that could send.
	_, _, fail := svc.Search(bg, api.SearchRequest{Question: "pricing"})
	wantCode(t, "search", fail, api.CodeForbiddenEgress)

	before := confirmation(t, d)
	unchanged(t, "a related read of an unconfirmed remote workspace", func() {
		doc, _, fail := svc.Related(bg, pricing())
		if fail != nil || !doc.OK || !sameSet(relatedPaths(doc), apitest.RelatedNotes) || doc.Mode != "keyword" {
			t.Fatalf("related: %s %v", text(t, doc), fail)
		}
		if strings.Contains(text(t, doc), "sk-secret") || strings.Contains(text(t, doc), srv.URL) {
			t.Fatalf("the document holds the key or the endpoint: %s", text(t, doc))
		}
	}, d.Base)
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint: %+v", n, srv.Requests())
	}
	if after := confirmation(t, d); after != before || after != "" {
		t.Fatalf("the confirmation changed from %q to %q", before, after)
	}
	if _, err := os.Stat(conversation.Path(d.State)); !os.IsNotExist(err) {
		t.Fatalf("a related read created the session store: %v", err)
	}
	// A failure of the read names no key either.
	d.RawIndex(d.Notes, `PRAGMA foreign_keys = OFF`, `DROP TABLE chunks_fts`)
	_, _, fail = svc.Related(bg, pricing())
	wantCode(t, "an unreadable index", fail, api.CodeInternal)
	noLeak(t, "an unreadable index", fail)
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint", n)
	}
}

// related-notes 1.2: an index that cannot be read is an error with the code
// of its cause, and no failure creates or changes anything.
func TestRelatedIndexFailures(t *testing.T) {
	refused := func(t *testing.T, d *apitest.Desk, svc *api.Service, code string, status int, says string) {
		t.Helper()
		unchanged(t, "a refused related read", func() {
			doc, name, fail := svc.Related(bg, pricing())
			wantCode(t, "related", fail, code)
			if fail.Status() != status || !strings.Contains(fail.Message, says) || fail.Details["workspace"] != "default" || name != "default" {
				t.Fatalf("%d %s %v (%s), want %d and %q", fail.Status(), fail.Message, fail.Details, name, status, says)
			}
			if doc.OK || doc.Source != nil || doc.Related != nil || doc.Workspace != "" {
				t.Fatalf("a failure returned the document %s", text(t, doc))
			}
			noLeak(t, "related", fail)
		}, d.Base)
	}

	t.Run("no index", func(t *testing.T) {
		d := apitest.New(t)
		d.Configure(nil)
		refused(t, d, d.Service(), api.CodeNoIndex, 404, "has no index")
		if _, err := os.Stat(d.Cache); !os.IsNotExist(err) {
			t.Fatalf("a read created the cache: %v", err)
		}
	})
	t.Run("an index file that was never filled", func(t *testing.T) {
		d := apitest.New(t)
		d.Configure(nil)
		file := d.IndexFile(d.Notes)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		svc := d.Service()
		refused(t, d, svc, api.CodeNoIndex, 404, "has no index")
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		unfilled, err := index.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		unfilled.Close()
		refused(t, d, svc, api.CodeNoIndex, 404, "has no index")
	})
	t.Run("a database that is not an index", func(t *testing.T) {
		d := apitest.New(t)
		d.Configure(nil)
		file := d.IndexFile(d.Notes)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file))
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{`CREATE TABLE other(x)`, `DROP TABLE other`} {
			if _, err := db.Exec(q); err != nil {
				t.Fatal(err)
			}
		}
		if err := db.Close(); err != nil {
			t.Fatal(err)
		}
		refused(t, d, d.Service(), api.CodeNoIndex, 404, "another version of idxr")
	})
	t.Run("an older schema", func(t *testing.T) {
		d, svc := relatedDesk(t, nil)
		d.RawIndex(d.Notes, `UPDATE meta SET value = '3' WHERE key = 'schema_version'`)
		refused(t, d, svc, api.CodeNoIndex, 404, "another version of idxr")
		d.RawIndex(d.Notes, `UPDATE meta SET value = char(27) || '[2J twenty dollars' WHERE key = 'schema_version'`)
		refused(t, d, svc, api.CodeNoIndex, 404, "another version of idxr")
	})
	t.Run("a newer schema", func(t *testing.T) {
		d, svc := relatedDesk(t, nil)
		d.RawIndex(d.Notes, `UPDATE meta SET value = '999' WHERE key = 'schema_version'`)
		refused(t, d, svc, api.CodeConflict, 409, "newer build")
	})
	t.Run("a pending write-ahead log", func(t *testing.T) {
		d, svc := relatedDesk(t, nil)
		if err := os.WriteFile(d.IndexFile(d.Notes)+"-wal", []byte("pending"), 0o600); err != nil {
			t.Fatal(err)
		}
		refused(t, d, svc, api.CodeConflict, 409, "write-ahead log pending")
	})
	t.Run("a damaged passage table", func(t *testing.T) {
		d, svc := relatedDesk(t, nil)
		d.RawIndex(d.Notes, `PRAGMA foreign_keys = OFF`, `DROP TABLE chunk_sections`)
		refused(t, d, svc, api.CodeInternal, 500, "cannot be read")
	})
	t.Run("a keyword table that is gone", func(t *testing.T) {
		d, svc := relatedDesk(t, nil)
		d.RawIndex(d.Notes, `DROP TABLE chunks_fts`)
		refused(t, d, svc, api.CodeInternal, 500, "cannot be read")
	})
	t.Run("a tokenizer this build does not know", func(t *testing.T) {
		d, svc := relatedDesk(t, nil)
		d.RawIndex(d.Notes, `INSERT INTO meta(key, value) VALUES ('search_tokenizer', char(27) || '[2J twenty dollars')
			ON CONFLICT(key) DO UPDATE SET value = excluded.value`)
		refused(t, d, svc, api.CodeInternal, 500, "cannot be read")
	})
	t.Run("a file that is not a database", func(t *testing.T) {
		d, svc := relatedDesk(t, nil)
		if err := os.WriteFile(d.IndexFile(d.Notes), []byte(strings.Repeat("twenty dollars is not a database ", 400)), 0o600); err != nil {
			t.Fatal(err)
		}
		refused(t, d, svc, api.CodeInternal, 500, "cannot be read")
	})
	t.Run("an index that is a symbolic link", func(t *testing.T) {
		d, svc := relatedDesk(t, nil)
		file := d.IndexFile(d.Notes)
		if err := os.Rename(file, file+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(file+".real", file); err != nil {
			t.Skip(err)
		}
		refused(t, d, svc, api.CodeNoIndex, 404, "has no index")
	})
}

// related-notes 1.2: the read takes no lock, so a run can write the index
// while it is read. Whether the lookup then fails or not, it is a conflict
// to try again after.
func TestRelatedOfAnIndexWrittenMeanwhile(t *testing.T) {
	for name, write := range map[string]func(t *testing.T, file string){
		"the file was written": func(t *testing.T, file string) {
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(file, later, later); err != nil {
				t.Fatal(err)
			}
		},
		"a run started writing": func(t *testing.T, file string) {
			if err := os.WriteFile(file+"-wal", []byte("pending"), 0o600); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, svc := relatedDesk(t, nil)
			file := d.IndexFile(d.Notes)
			svc.SetReadingForTest(func() { write(t, file) })
			doc, name, fail := svc.Related(bg, pricing())
			wantCode(t, "a related read across a write", fail, api.CodeConflict)
			if fail.Status() != 409 || !strings.Contains(fail.Message, "while it was read") || name != "default" || doc.Source != nil {
				t.Fatalf("%d %s (%s) %s", fail.Status(), fail.Message, name, text(t, doc))
			}
			// A lookup that matches nothing across a write is a conflict
			// too: what it did not find may be what the run was writing.
			_, _, fail = svc.Related(bg, api.CitationRequest{Path: "gone.md", Page: ptr(0)})
			wantCode(t, "a lookup of nothing across a write", fail, api.CodeConflict)
		})
	}
	// An index nothing wrote is read.
	_, svc := relatedDesk(t, nil)
	calls := 0
	svc.SetReadingForTest(func() { calls++ })
	if _, _, fail := svc.Related(bg, pricing()); fail != nil || calls != 1 {
		t.Fatalf("an index nothing wrote: %v, %d reads", fail, calls)
	}
}

// related-notes 1.2: a read whose context ended is the timeout, the
// cancellation, or the stopping error of every other request.
func TestRelatedEndedContext(t *testing.T) {
	for _, mode := range []string{"keyword", "meaning"} {
		var fn func(*config.Config)
		if mode == "meaning" {
			fn = apitest.HybridLocal(models(t))
		}
		d, svc := relatedDesk(t, fn)
		cancelled, cancel := context.WithCancel(bg)
		cancel()
		unchanged(t, "an ended related read", func() {
			doc, name, fail := svc.Related(cancelled, pricing())
			wantCode(t, "a cancelled read", fail, api.CodeCancelled)
			if name != "default" || doc.Source != nil || doc.Related != nil {
				t.Fatalf("a cancelled read: %s %s", name, text(t, doc))
			}
			late, stop := context.WithDeadline(bg, time.Now().Add(-time.Second))
			defer stop()
			_, _, fail = svc.Related(late, pricing())
			wantCode(t, "a read past its deadline", fail, api.CodeTimeout)
			if fail.Status() != 504 {
				t.Fatalf("a read past its deadline: %d", fail.Status())
			}
		}, d.Base)
		// A read the server ended because it is stopping is told so.
		svc.BeginShutdown()
		_, _, fail := svc.Related(cancelled, pricing())
		wantCode(t, "a read of a stopping server", fail, api.CodeInternal)
		if fail.Status() != 500 || !strings.Contains(fail.Message, "stopping") {
			t.Fatalf("a read of a stopping server: %d %s", fail.Status(), fail.Message)
		}
		// A service that was closed ends a lookup that is still on its way.
		svc.Close()
		if _, _, fail := svc.Related(bg, pricing()); fail == nil || fail.Code != api.CodeInternal {
			t.Fatalf("a read of a closed service: %v", fail)
		}
	}
}

// related-notes 1.2: a workspace that is not there is not found, and a
// folder that holds idxr's own directories is a conflict; no index is read.
func TestRelatedWorkspaceFailures(t *testing.T) {
	d := apitest.New(t)
	svc := d.Service()
	// With an index of the notes in the cache, a read that got past the
	// workspace would succeed: none of these may.
	d.Configure(nil)
	d.Index(svc, "")
	if err := os.Remove(d.ConfigPath); err != nil {
		t.Fatal(err)
	}
	notFound := func(what, says string) {
		t.Helper()
		unchanged(t, what, func() {
			doc, _, fail := svc.Related(bg, pricing())
			wantCode(t, what, fail, api.CodeNotFound)
			if fail.Status() != 404 || !strings.Contains(fail.Message, says) || doc.Source != nil {
				t.Fatalf("%s: %d %s", what, fail.Status(), fail.Message)
			}
			noLeak(t, what, fail)
		}, d.Base)
	}
	notFound("no configuration", "no configuration")
	d.Configure(func(c *config.Config) { c.Workspaces, c.Active = nil, "" })
	notFound("no workspace", "holds no workspace")
	d.Configure(func(c *config.Config) { c.Workspaces[0].Folder = filepath.Join(d.Base, "home", "gone") })
	notFound("a folder that is gone", "cannot be used")
	d.Configure(func(c *config.Config) { c.Workspaces[0].Folder = filepath.Join(d.Notes, "pricing.md") })
	notFound("a folder that is a file", "cannot be used")

	// An unknown workspace is named, cleaned.
	d.Configure(nil)
	req := pricing()
	req.Workspace = "no\x1b[2Jwhere"
	_, _, fail := svc.Related(bg, req)
	wantCode(t, "an unknown workspace", fail, api.CodeNotFound)
	noLeak(t, "an unknown workspace", fail)
	if !strings.Contains(fail.Message, "/v1/workspaces") {
		t.Fatalf("an unknown workspace: %s", fail.Message)
	}

	// A folder that holds idxr's cache, state, or configuration directory.
	if err := os.MkdirAll(d.State, 0o700); err != nil {
		t.Fatal(err)
	}
	for what, folder := range map[string]string{
		"everything":    d.Base,
		"the cache":     filepath.Dir(d.Cache),
		"the state":     filepath.Dir(d.State),
		"configuration": filepath.Dir(filepath.Dir(d.ConfigPath)),
	} {
		d.Configure(func(c *config.Config) { c.Workspaces[0].Folder = folder })
		unchanged(t, "a folder that holds "+what, func() {
			doc, name, fail := svc.Related(bg, pricing())
			wantCode(t, "a folder that holds "+what, fail, api.CodeConflict)
			if fail.Status() != 409 || fail.Details["workspace"] != "default" || name != "" || doc.Source != nil {
				t.Fatalf("a folder that holds %s: %d %s %v", what, fail.Status(), fail.Message, fail.Details)
			}
		}, d.Base)
	}
}

// related-notes 1.2: a name in the index is data. A path and a heading with
// escape sequences, quotes, and a line break are in the document as the
// index stores them, and its JSON is one document.
func TestRelatedNamesAreData(t *testing.T) {
	d := apitest.New(t)
	evil := "evil\x1b]0;title\x07\x1b[2J\nna\"me\\.md"
	heading := "Pay\x1b[31ming \"up\""
	if err := os.WriteFile(filepath.Join(d.Notes, evil), []byte("# "+heading+"\n\nEvery account pays a minimum of twenty dollars a month, with a floor.\n"), 0o644); err != nil {
		t.Skip(err)
	}
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	doc, _, fail := svc.Related(bg, pricing())
	if fail != nil || len(doc.Related) != 1 || doc.Related[0].Path != evil || doc.Related[0].Heading != heading {
		t.Fatalf("related: %s %v", text(t, doc), fail)
	}
	if strings.ContainsAny(text(t, doc), "\x1b\n\x07") {
		t.Fatalf("the JSON holds a raw control character: %q", text(t, doc))
	}
	// And the evil passage is a source like any other.
	r := doc.Related[0]
	back, _, fail := svc.Related(bg, api.CitationRequest{Path: r.Path, Heading: &r.Heading})
	if fail != nil || back.Source.Path != evil || !sameSet(relatedPaths(back), []string{"pricing.md"}) {
		t.Fatalf("related to the evil note: %s %v", text(t, back), fail)
	}
}
