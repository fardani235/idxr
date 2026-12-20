package api_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

func ptr[T any](v T) *T { return &v }

// local-api-mcp 2.2: a citation is found by its path and the locator fields
// a hit carries, and only when exactly one stored passage matches.
func TestCitation(t *testing.T) {
	d, svc := indexed(t, nil)
	d.Write(d.Notes, "plan.md", "# Plan\n\n## Goals\n\nShip the local API before the end of the quarter.\n\n## Risks\n\nThe embedding backend may be slow for a large folder of notes.\n")
	d.Index(svc, "")

	// Every hit of a search can be asked for again with its own fields.
	found, _, fail := svc.Search(bg, api.SearchRequest{Question: "pricing floor local API embedding backend tomatoes"})
	if fail != nil || len(found.Hits) < 3 {
		t.Fatalf("fixture: %d hits, %v", len(found.Hits), fail)
	}
	unchanged(t, "citation reads", func() {
		for _, h := range found.Hits {
			got, name, fail := svc.Citation(bg, api.CitationRequest{Path: h.Path, Kind: &h.Kind, Heading: &h.Heading,
				FirstLine: &h.FirstLine, LastLine: &h.LastLine, Page: &h.Page, CharStart: &h.CharStart, CharEnd: &h.CharEnd})
			if fail != nil || name != "default" || got != h.PassageDocument {
				t.Fatalf("citation of %s %s: %+v %v", h.Path, h.Locator, got, fail)
			}
		}
	}, d.Base)
	if got := keys(t, found.Hits[0].PassageDocument); got != "char_end char_start first_line heading kind last_line locator page path text" {
		t.Fatalf("citation keys: %s", got)
	}

	// One field can be enough, and "md" names Markdown as it does in a
	// question.
	got, _, fail := svc.Citation(bg, api.CitationRequest{Path: "plan.md", Heading: ptr("Plan / Risks"), Kind: ptr("md")})
	if fail != nil || !strings.Contains(got.Text, "embedding backend") || got.Kind != "markdown" {
		t.Fatalf("by heading: %+v %v", got, fail)
	}

	bad := []struct {
		name  string
		req   api.CitationRequest
		code  string
		field string
	}{
		{"no path", api.CitationRequest{Page: ptr(1)}, api.CodeBadRequest, "path"},
		{"no locator field", api.CitationRequest{Path: "plan.md"}, api.CodeBadRequest, "locator"},
		{"ambiguous", api.CitationRequest{Path: "plan.md", Kind: ptr("markdown")}, api.CodeBadRequest, "locator"},
		{"an unknown kind", api.CitationRequest{Path: "plan.md", Kind: ptr("spreadsheet")}, api.CodeBadRequest, "kind"},
		{"a negative line", api.CitationRequest{Path: "plan.md", FirstLine: ptr(-1)}, api.CodeBadRequest, "first_line"},
		{"a negative page", api.CitationRequest{Path: "plan.md", Page: ptr(-3)}, api.CodeBadRequest, "page"},
		{"a path with a NUL", api.CitationRequest{Path: "plan\x00.md", Page: ptr(0)}, api.CodeBadRequest, "path"},
		{"a path too long", api.CitationRequest{Path: strings.Repeat("a", 5000), Page: ptr(0)}, api.CodeBadRequest, "path"},
		{"not in the index", api.CitationRequest{Path: "gone.md", FirstLine: ptr(1)}, api.CodeNotFound, ""},
		{"another line", api.CitationRequest{Path: "plan.md", Heading: ptr("Plan / Risks"), FirstLine: ptr(999)}, api.CodeNotFound, ""},
		{"a path outside the folder", api.CitationRequest{Path: "../../etc/passwd", FirstLine: ptr(1)}, api.CodeNotFound, ""},
		{"an absolute path", api.CitationRequest{Path: filepath.Join(d.Notes, "plan.md"), Heading: ptr("Plan / Risks")}, api.CodeNotFound, ""},
		{"an unknown workspace", api.CitationRequest{Workspace: "nowhere", Path: "plan.md", Page: ptr(0)}, api.CodeNotFound, ""},
	}
	for _, c := range bad {
		_, _, fail := svc.Citation(bg, c.req)
		wantCode(t, c.name, fail, c.code)
		if c.field != "" && fail.Details["field"] != c.field {
			t.Errorf("%s: field %v, want %s", c.name, fail.Details["field"], c.field)
		}
		// No error quotes a passage.
		if strings.Contains(fail.Message, "embedding backend") || strings.Contains(fail.Message, "twenty dollars") {
			t.Errorf("%s: the error quotes a passage: %s", c.name, fail.Message)
		}
	}

	// A passage that the folder no longer holds is gone from the index after
	// the next run, and then it is not found.
	if err := os.Remove(filepath.Join(d.Notes, "plan.md")); err != nil {
		t.Fatal(err)
	}
	d.Index(svc, "")
	_, _, fail = svc.Citation(bg, api.CitationRequest{Path: "plan.md", Heading: ptr("Plan / Risks")})
	wantCode(t, "a removed passage", fail, api.CodeNotFound)

	// A write-ahead log that holds changes is a conflict: reading through it
	// would mean writing beside the index.
	wal := d.IndexFile(d.Notes) + "-wal"
	if err := os.WriteFile(wal, []byte("pending"), 0o600); err != nil {
		t.Fatal(err)
	}
	unchanged(t, "reads of an index with a pending log", func() {
		_, _, fail = svc.Citation(bg, api.CitationRequest{Path: "pricing.md", Heading: ptr("Pricing")})
		wantCode(t, "citation with a pending log", fail, api.CodeConflict)
		if fail.Status() != 409 {
			t.Fatalf("status %d", fail.Status())
		}
		_, _, fail = svc.Estimate(bg, api.WorkspaceRequest{})
		wantCode(t, "estimate with a pending log", fail, api.CodeConflict)
	}, d.Cache)
}

// local-api-mcp 2.3: the estimate follows the configured embedding model,
// states a cost only for a remote backend with a price, and starts nothing.
func TestEstimate(t *testing.T) {
	srv := models(t)
	d := apitest.New(t)
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	chunks := 0
	if found, _, fail := svc.Search(bg, api.SearchRequest{Question: "pricing floor tomatoes"}); fail != nil {
		t.Fatal(fail)
	} else {
		chunks = len(found.Hits)
	}
	if chunks == 0 {
		t.Fatal("the fixture has no passage")
	}
	const estimateKeys = "cost_usd passages price_per_million remote seconds tokens"
	seen := len(srv.Requests())

	// Keyword only: nothing is embedded.
	doc, name, fail := svc.Estimate(bg, api.WorkspaceRequest{})
	if fail != nil || name != "default" || doc != (api.EmbeddingDocument{}) || keys(t, doc) != estimateKeys {
		t.Fatalf("keyword only: %+v %v", doc, fail)
	}

	// A local embedding model, and an index that has no vector: every
	// passage, no cost, and no time, because no rate was recorded.
	d.Configure(apitest.HybridLocal(srv))
	unchanged(t, "an estimate", func() {
		doc, _, fail = svc.Estimate(bg, api.WorkspaceRequest{})
	}, d.Base)
	if fail != nil || doc.Passages != chunks || doc.Tokens == 0 || doc.Remote || doc.CostUSD != 0 || doc.PricePerMillion != 0 || doc.Seconds != 0 {
		t.Fatalf("local: %+v %v", doc, fail)
	}
	local := doc

	// Embedded with the local model: nothing is left.
	d.Index(svc, "")
	if doc, _, fail = svc.Estimate(bg, api.WorkspaceRequest{}); fail != nil || doc.Passages != 0 || doc.Tokens != 0 {
		t.Fatalf("after embedding: %+v %v", doc, fail)
	}
	seen = len(srv.Requests())

	// Another model: the next run discards every vector, so every passage
	// is counted again.
	d.Configure(func(c *config.Config) { apitest.HybridLocal(srv)(c); c.Search.EmbeddingModel = "another-embed" })
	if doc, _, fail = svc.Estimate(bg, api.WorkspaceRequest{}); fail != nil || doc.Passages != chunks || doc.Tokens != local.Tokens || doc.Remote {
		t.Fatalf("a changed model: %+v %v, want %d passages", doc, fail, chunks)
	}
	// Another backend with a price: every passage, and a cost. The estimate
	// is a local read, so a remote configuration that was not confirmed does
	// not stop it, and nothing is sent.
	d.Configure(func(c *config.Config) { apitest.HybridRemote(srv)(c); c.Search.EmbeddingPricePerMillion = 5 })
	unchanged(t, "an estimate for a remote backend", func() {
		doc, _, fail = svc.Estimate(bg, api.WorkspaceRequest{})
	}, d.Base)
	if fail != nil || doc.Passages != chunks || !doc.Remote || doc.PricePerMillion != 5 || doc.CostUSD <= 0 {
		t.Fatalf("remote with a price: %+v %v", doc, fail)
	}
	// Remote without a price: no cost is shown.
	d.Configure(apitest.HybridRemote(srv))
	if doc, _, fail = svc.Estimate(bg, api.WorkspaceRequest{}); fail != nil || !doc.Remote || doc.CostUSD != 0 || doc.PricePerMillion != 0 || doc.Passages != chunks {
		t.Fatalf("remote without a price: %+v %v", doc, fail)
	}
	// A local model with a price set: the price does not apply.
	d.Configure(func(c *config.Config) { apitest.HybridLocal(srv)(c); c.Search.EmbeddingPricePerMillion = 5 })
	if doc, _, fail = svc.Estimate(bg, api.WorkspaceRequest{}); fail != nil || doc.Remote || doc.CostUSD != 0 || doc.PricePerMillion != 0 {
		t.Fatalf("local with a price: %+v %v", doc, fail)
	}
	if n := len(srv.Requests()); n != seen {
		t.Fatalf("an estimate made %d model requests: %+v", n-seen, srv.Requests()[seen:])
	}
	if _, fail := svc.IndexStatus(api.WorkspaceRequest{}); fail != nil {
		t.Fatal(fail)
	} else if st, _ := svc.IndexStatus(api.WorkspaceRequest{}); st.Active {
		t.Fatal("an estimate started an index run")
	}
}

// local-api-mcp 1.4: ask, search, and index start are refused for a
// configuration that sends data off the machine and was not confirmed, before
// a missing index is reported and before anything is sent or created. The
// local reads and doctor are not refused. No request records a confirmation.
func TestEgressRule(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	d := apitest.New(t)
	cfg := d.Configure(func(c *config.Config) {
		apitest.RemoteChat(srv)(c)
		apitest.HybridRemote(srv)(c)
	})
	d.Secrets.Value = "sk-secret-0123456789abcdef"
	svc := d.Service()

	refused := func(what string, fail *api.Error) {
		t.Helper()
		wantCode(t, what, fail, api.CodeForbiddenEgress)
		if fail.Status() != 403 || !strings.Contains(fail.Message, "idxr --setup") || !strings.Contains(fail.Message, "Nothing has been sent") ||
			fail.Details["workspace"] != "default" || fail.Details["folder"] != d.Notes {
			t.Fatalf("%s: %d %s %v", what, fail.Status(), fail.Message, fail.Details)
		}
		// The refusal names the folder, never where the data would go or
		// the key.
		if strings.Contains(fail.Message, srv.URL) || strings.Contains(fail.Message, "sk-secret") || strings.Contains(text(t, fail.Document()), "sk-secret") {
			t.Fatalf("%s: the refusal names the recipient or the key: %s", what, fail.Message)
		}
	}
	// With no index: the egress refusal comes before the missing index, and
	// nothing is created.
	unchanged(t, "refused requests", func() {
		_, _, fail := svc.Ask(bg, api.AskRequest{Question: "pricing"}, nil)
		refused("ask", fail)
		_, _, fail = svc.Search(bg, api.SearchRequest{Question: "pricing"})
		refused("search", fail)
		_, _, fail = svc.StartIndex(bg, api.WorkspaceRequest{}, false)
		refused("index start", fail)
	}, d.Base)
	if st, fail := svc.IndexStatus(api.WorkspaceRequest{}); fail == nil {
		t.Fatalf("a refused start left a run or an index: %+v", st)
	}
	// An index file that was created and never filled holds no confirmation
	// either: the egress refusal still comes first.
	empty := d.IndexFile(d.Notes)
	if err := os.MkdirAll(filepath.Dir(empty), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(empty, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	_, _, fail := svc.Ask(bg, api.AskRequest{Question: "pricing"}, nil)
	refused("ask with an empty index file", fail)
	_, _, fail = svc.Search(bg, api.SearchRequest{Question: "pricing"})
	refused("search with an empty index file", fail)
	// An index file created by opening the index has a SQLite schema but no
	// recorded folder. It was never filled either, so the refusal still comes
	// before the missing-index answer.
	if err := os.Remove(empty); err != nil {
		t.Fatal(err)
	}
	unfilled, err := index.Open(empty)
	if err != nil {
		t.Fatal(err)
	}
	unfilled.Close()
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "pricing"}, nil)
	refused("ask with an unfilled index file", fail)
	_, _, fail = svc.Search(bg, api.SearchRequest{Question: "pricing"})
	refused("search with an unfilled index file", fail)
	if err := os.RemoveAll(d.Cache); err != nil {
		t.Fatal(err)
	}

	// With an index made by a configuration that sends nothing: still
	// refused, and still nothing is sent.
	d.Configure(nil)
	d.Index(svc, "")
	d.Configure(func(c *config.Config) {
		apitest.RemoteChat(srv)(c)
		apitest.HybridRemote(srv)(c)
	})
	before := confirmation(t, d)
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "pricing"}, nil)
	refused("ask with an index", fail)
	_, _, fail = svc.Ask(bg, api.AskRequest{Question: "pricing", Session: api.NewSession}, &api.AskHooks{})
	refused("streamed ask with a session", fail)
	_, _, fail = svc.Search(bg, api.SearchRequest{Question: "pricing"})
	refused("search with an index", fail)
	_, _, fail = svc.StartIndex(bg, api.WorkspaceRequest{}, true)
	refused("index start with an index", fail)

	// The local reads go on, and send nothing.
	if _, _, fail := svc.Citation(bg, api.CitationRequest{Path: "pricing.md", Heading: ptr("Pricing")}); fail != nil {
		t.Fatalf("citation: %v", fail)
	}
	if _, _, fail := svc.Estimate(bg, api.WorkspaceRequest{}); fail != nil {
		t.Fatalf("estimate: %v", fail)
	}
	if _, fail := svc.IndexStatus(api.WorkspaceRequest{}); fail != nil {
		t.Fatalf("index status: %v", fail)
	}
	if _, _, fail := svc.Sessions(api.SessionsRequest{}); fail != nil {
		t.Fatalf("sessions: %v", fail)
	}
	if _, _, fail := svc.Bookmarks(api.WorkspaceRequest{}); fail != nil {
		t.Fatalf("bookmarks: %v", fail)
	}
	if _, fail := svc.Models(); fail != nil {
		t.Fatalf("models: %v", fail)
	}
	// Doctor reports the endpoint that was not confirmed as a failed check,
	// and does not contact it.
	doc, _, fail := svc.Doctor(bg, api.WorkspaceRequest{})
	if fail != nil || doc.OK {
		t.Fatalf("doctor: %+v %v", doc, fail)
	}
	said := false
	for _, c := range doc.Checks {
		said = said || (c.Status == "fail" && strings.Contains(c.Detail+c.Hint, "confirm"))
	}
	if !said {
		t.Fatalf("doctor does not report the unconfirmed endpoint: %+v", doc.Checks)
	}
	if strings.Contains(text(t, doc), "sk-secret") {
		t.Fatal("the doctor report holds the key")
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint: %+v", n, srv.Requests())
	}
	// Nothing recorded a confirmation, and no store was made.
	if after := confirmation(t, d); after != before || after != "" {
		t.Fatalf("the confirmation changed from %q to %q", before, after)
	}
	if _, err := os.Stat(conversation.Path(d.State)); !os.IsNotExist(err) {
		t.Fatalf("a refused request created the session store: %v", err)
	}

	// Once a person confirmed it in the setup screen, the same requests
	// work, and the confirmation is still only the setup screen's.
	d.Confirm(cfg)
	confirmed := confirmation(t, d)
	if confirmed == "" {
		t.Fatal("the fixture recorded no confirmation")
	}
	d.Index(svc, "")
	found, _, fail := svc.Search(bg, api.SearchRequest{Question: "what is the pricing floor?"})
	if fail != nil || found.Mode != "hybrid" || len(found.Hits) == 0 {
		t.Fatalf("search after confirmation: %+v %v", found, fail)
	}
	res, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, nil)
	if fail != nil || res.Document.Outcome != api.OutcomeAnswered {
		t.Fatalf("ask after confirmation: %+v %v", res, fail)
	}
	if after := confirmation(t, d); after != confirmed {
		t.Fatalf("a request changed the confirmation from %q to %q", confirmed, after)
	}
	if strings.Contains(text(t, res.Document), "sk-secret") || strings.Contains(text(t, found), "sk-secret") {
		t.Fatal("a response holds the key")
	}
}

// local-api-mcp 2.3: doctor returns its report whatever the checks say, and
// an unknown workspace is not found.
// local-api-mcp A5/D8: an index written by a newer build is conflict for ask
// and search, not a missing index.
func TestNewerIndexIsConflictForAskAndSearch(t *testing.T) {
	srv := models(t)
	d, svc := indexed(t, apitest.LocalChat(srv))
	file := d.IndexFile(d.Notes)
	s, err := index.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta(index.MetaSchemaVersion, "999"); err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, _, fail := svc.Ask(bg, api.AskRequest{Question: "what is the pricing floor?"}, nil)
	wantCode(t, "ask on a newer index", fail, api.CodeConflict)
	if fail.Status() != 409 || !strings.Contains(fail.Message, "newer build") {
		t.Fatalf("ask conflict: %d %s", fail.Status(), fail.Message)
	}
	_, _, fail = svc.Search(bg, api.SearchRequest{Question: "pricing"})
	wantCode(t, "search on a newer index", fail, api.CodeConflict)
	if fail.Status() != 409 || !strings.Contains(fail.Message, "newer build") {
		t.Fatalf("search conflict: %d %s", fail.Status(), fail.Message)
	}
}

func TestDoctor(t *testing.T) {
	d, svc := indexed(t, nil)
	var doc api.DoctorDocument
	unchanged(t, "doctor", func() {
		var fail *api.Error
		var name string
		doc, name, fail = svc.Doctor(bg, api.WorkspaceRequest{})
		if fail != nil || name != "default" {
			t.Fatalf("doctor: %v (%s)", fail, name)
		}
	}, d.Base)
	if doc.Version != 1 || doc.Command != "doctor" || len(doc.Checks) == 0 || keys(t, doc) != "checks command error ok version" ||
		keys(t, doc.Checks[0]) != "detail hint name status" {
		t.Fatalf("document: %s", text(t, doc))
	}
	statuses := map[string]bool{}
	for _, c := range doc.Checks {
		statuses[c.Status] = true
		if c.Name == "" || c.Status == "" {
			t.Fatalf("check: %+v", c)
		}
	}
	if !statuses["ok"] || !statuses["skip"] {
		t.Fatalf("the report has no ok and skip checks: %+v", doc.Checks)
	}
	if doc.OK != (doc.Error == "") {
		t.Fatalf("ok %v with error %q", doc.OK, doc.Error)
	}
	_, _, fail := svc.Doctor(bg, api.WorkspaceRequest{Workspace: "nowhere"})
	wantCode(t, "an unknown workspace", fail, api.CodeNotFound)

	// A folder that is gone is a failed check in a report, not an error.
	if err := os.RemoveAll(d.Notes); err != nil {
		t.Fatal(err)
	}
	doc, _, fail = svc.Doctor(bg, api.WorkspaceRequest{})
	if fail != nil || doc.OK || doc.Error == "" {
		t.Fatalf("doctor of a missing folder: %+v %v", doc, fail)
	}
	// The other reads of that workspace are not found.
	_, _, fail = svc.Search(bg, api.SearchRequest{Question: "pricing"})
	wantCode(t, "search of a missing folder", fail, api.CodeNotFound)
}
