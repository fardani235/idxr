package mcp_test

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/conversation"
	"idxr/internal/llm/llmtest"
	"idxr/internal/mcp"
)

// relatedSession is an MCP session over the notes of a desk and the notes
// about prices, indexed.
func relatedSession(t *testing.T, fn func(*config.Config)) (*apitest.Desk, *api.Service, *client) {
	t.Helper()
	d := apitest.New(t)
	d.WriteRelated()
	d.Configure(fn)
	svc := d.Service()
	d.Index(svc, "")
	c := connect(t, svc)
	c.result("initialize", map[string]any{"protocolVersion": mcp.ProtocolVersion, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})
	c.raw(`{"jsonrpc":"2.0","method":"notifications/initialized"}`)
	return d, svc, c
}

// pricingArgs names the first passage of the pricing note.
func pricingArgs() map[string]any { return map[string]any{"path": "pricing.md", "heading": "Pricing"} }

func relatedOf(r called) []string {
	out := []string{}
	for _, e := range r.structured["related"].([]any) {
		out = append(out, e.(map[string]any)["path"].(string))
	}
	return out
}

func sameSet(got, want []string) bool {
	seen := map[string]bool{}
	for _, g := range got {
		seen[g] = true
	}
	for _, w := range want {
		if !seen[w] {
			return false
		}
	}
	return len(got) == len(want) && len(seen) == len(want)
}

// related-notes 2.2: related is listed right after citation, takes the
// workspace and the locator fields of a citation and nothing else, is
// annotated as a local read, and declares the related document.
func TestRelatedToolSchema(t *testing.T) {
	_, _, c := relatedSession(t, nil)
	var entry, citation map[string]any
	list := c.result("tools/list", nil)["tools"].([]any)
	for i, item := range list {
		tool := item.(map[string]any)
		switch tool["name"] {
		case "citation":
			citation = tool
		case "related":
			entry = tool
			if i != 5 || list[4].(map[string]any)["name"] != "citation" || list[6].(map[string]any)["name"] != "index_status" {
				t.Fatalf("related is tool %d of the catalog", i+1)
			}
		}
	}
	if entry == nil || citation == nil || len(list) != 18 || len(list) != len(toolNames) {
		t.Fatalf("%d tools, related %v", len(list), entry != nil)
	}
	for _, say := range []string{"related", "six other files", "never a passage of the cited file", "locator", "opens no model", "embeds nothing", "sends nothing"} {
		if !strings.Contains(entry["description"].(string), say) {
			t.Errorf("the description does not say %q: %s", say, entry["description"])
		}
	}
	if !reflect.DeepEqual(entry["annotations"], map[string]any{"readOnlyHint": true, "idempotentHint": true, "destructiveHint": false, "openWorldHint": false}) {
		t.Fatalf("annotations: %v", entry["annotations"])
	}

	// The input: the inputs of citation, and nothing else.
	in := entry["inputSchema"].(map[string]any)
	if !reflect.DeepEqual(in, citation["inputSchema"]) {
		t.Fatalf("the input is not the input of citation:\n%v\n%v", in, citation["inputSchema"])
	}
	inProps := in["properties"].(map[string]any)
	if in["type"] != "object" || in["additionalProperties"] != false ||
		sortedKeys(inProps) != "char_end char_start first_line heading kind last_line page path workspace" ||
		!reflect.DeepEqual(in["required"], []any{"path"}) {
		t.Fatalf("input schema: %v", in)
	}
	for args, want := range map[string]bool{
		`{"path":"pricing.md","heading":"Pricing"}`:               true,
		`{"path":"pricing.md","first_line":1,"workspace":"work"}`: true,
		`{"heading":"Pricing"}`:                                   false,
		`{"path":"pricing.md","folder":"/tmp"}`:                   false,
		`{"path":"pricing.md","locator":"lines 1-3"}`:             false,
		`{"path":"pricing.md","first_line":"1"}`:                  false,
		`{"path":7,"heading":"Pricing"}`:                          false,
	} {
		var v any
		if err := json.Unmarshal([]byte(args), &v); err != nil {
			t.Fatal(err)
		}
		if problem := validate(in, in, v, "arguments"); (problem == "") != want {
			t.Errorf("arguments %s: %q", args, problem)
		}
	}

	// The output: the nine keys of the document, all required.
	out := entry["outputSchema"].(map[string]any)
	outProps := out["properties"].(map[string]any)
	var required []string
	for _, r := range out["required"].([]any) {
		required = append(required, r.(string))
	}
	sort.Strings(required)
	const keys = "command error mode notice ok related source version workspace"
	if out["type"] != "object" || sortedKeys(outProps) != keys || strings.Join(required, " ") != keys {
		t.Fatalf("output schema: %v", out)
	}
	for key, typ := range map[string]string{"version": "integer", "command": "string", "ok": "boolean", "workspace": "string", "mode": "string",
		"notice": "string", "source": "object", "related": "array", "error": "string"} {
		if p := outProps[key].(map[string]any); p["type"] != typ || (typ != "object" && (p["description"] == nil || p["description"] == "")) {
			t.Errorf("%s: %v, want %s", key, p, typ)
		}
	}
	const passage = "char_end char_start first_line heading kind last_line locator page path text"
	if got := sortedKeys(outProps["source"].(map[string]any)["properties"].(map[string]any)); got != passage {
		t.Fatalf("source: %s", got)
	}
	item := outProps["related"].(map[string]any)["items"].(map[string]any)
	if got := sortedKeys(item["properties"].(map[string]any)); got != passage+" number" && got != "char_end char_start first_line heading kind last_line locator number page path text" {
		t.Fatalf("a related entry: %s", got)
	}
	for _, absent := range []string{"score", "in_keyword", "in_vector"} {
		if _, has := item["properties"].(map[string]any)[absent]; has {
			t.Fatalf("a related entry declares %s", absent)
		}
	}

	// What the tool returns is what its schema describes, and the schema
	// tells a document that is not one apart.
	r := c.ok("related", pricingArgs())
	if problem := validate(out, out, any(r.structured), "related"); problem != "" {
		t.Fatalf("the result does not match the output schema: %s", problem)
	}
	empty := c.ok("related", map[string]any{"path": "garden.md", "heading": "Garden"})
	if problem := validate(out, out, any(empty.structured), "related"); problem != "" {
		t.Fatalf("an empty result does not match the output schema: %s", problem)
	}
	broken := func(change func(doc map[string]any)) string {
		doc := viaJSON(t, r.structured).(map[string]any)
		change(doc)
		return validate(out, out, any(doc), "related")
	}
	first := func(doc map[string]any) map[string]any { return doc["related"].([]any)[0].(map[string]any) }
	for what, change := range map[string]func(map[string]any){
		"related that is null":          func(doc map[string]any) { doc["related"] = nil },
		"no error key":                  func(doc map[string]any) { delete(doc, "error") },
		"no mode":                       func(doc map[string]any) { delete(doc, "mode") },
		"a source that is null":         func(doc map[string]any) { doc["source"] = nil },
		"a source without its text":     func(doc map[string]any) { delete(doc["source"].(map[string]any), "text") },
		"an entry without its number":   func(doc map[string]any) { delete(first(doc), "number") },
		"an entry without its path":     func(doc map[string]any) { delete(first(doc), "path") },
		"a number that is text":         func(doc map[string]any) { first(doc)["number"] = "1" },
		"an entry that is not one":      func(doc map[string]any) { doc["related"] = append(doc["related"].([]any), "x") },
		"a version that is not a whole": func(doc map[string]any) { doc["version"] = 1.5 },
	} {
		if broken(change) == "" {
			t.Errorf("the output schema accepts %s", what)
		}
	}
	if broken(func(map[string]any) {}) != "" {
		t.Fatal("the copy of the result does not match the schema")
	}
}

// related-notes 2.2: the tool returns the service's document as structured
// content, and the related paths with locator and section as its text.
func TestRelatedTool(t *testing.T) {
	srv := llmtest.NewServer(llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	d, svc, c := relatedSession(t, apitest.HybridLocal(srv))
	requests := len(srv.Requests())
	before := apitest.Tree(t, d.Base)

	r := c.ok("related", pricingArgs())
	if r.raw["isError"] != false {
		t.Fatalf("isError: %v", r.raw["isError"])
	}
	doc := r.structured
	if sortedKeys(doc) != "command error mode notice ok related source version workspace" || doc["version"] != 1.0 || doc["command"] != "related" ||
		doc["ok"] != true || doc["workspace"] != "default" || doc["mode"] != "meaning" || doc["notice"] != "" || doc["error"] != "" {
		t.Fatalf("document: %v", doc)
	}
	// The same read through the core is the same document.
	direct, _, fail := svc.Related(t.Context(), api.CitationRequest{Path: "pricing.md", Heading: ptr("Pricing")})
	if fail != nil || !reflect.DeepEqual(viaJSON(t, direct), any(doc)) {
		t.Fatalf("MCP differs from the core (%v):\n%v", fail, doc)
	}
	if !sameSet(relatedOf(r), apitest.RelatedNotes) {
		t.Fatalf("related: %v", relatedOf(r))
	}
	// The text: one numbered line for each related note, in rank order,
	// with its path, its locator, and its section, and no passage text.
	var want []string
	for _, e := range direct.Related {
		want = append(want, fmt.Sprintf("[%d] %s %s %s", e.Number, e.Path, e.Locator, e.Heading))
		for _, absent := range []string{"score", "in_keyword", "in_vector"} {
			if _, has := doc["related"].([]any)[e.Number-1].(map[string]any)[absent]; has {
				t.Fatalf("entry %d has %s", e.Number, absent)
			}
		}
	}
	if r.text != strings.Join(want, "\n") || len(want) != 2 || strings.Contains(r.text, "twenty dollars") {
		t.Fatalf("text:\n%s\nwant:\n%s", r.text, strings.Join(want, "\n"))
	}
	if n := len(srv.Requests()); n != requests {
		t.Fatalf("%d requests reached the model service", n-requests)
	}

	// Nothing related: the sentence that says so, and an empty list.
	empty := c.ok("related", map[string]any{"path": "garden.md", "heading": "Garden"})
	if empty.text != "No related notes were found." || len(empty.structured["related"].([]any)) != 0 || empty.structured["source"] == nil {
		t.Fatalf("nothing related: %q %v", empty.text, empty.structured)
	}
	// A workspace may be named; an empty name is none.
	if r = c.ok("related", map[string]any{"workspace": "DEFAULT", "path": "pricing.md", "heading": "Pricing"}); r.structured["workspace"] != "default" {
		t.Fatalf("a named workspace: %v", r.structured["workspace"])
	}

	// Arguments the tool does not take are a tool error, and nothing is read.
	reads := 0
	svc.SetReadingForTest(func() { reads++ })
	c.fails("related", map[string]any{"path": "pricing.md", "heading": "Pricing", "folder": d.Notes}, "folder")
	c.fails("related", map[string]any{"path": "pricing.md", "locator": "lines 1-3"}, "locator")
	c.fails("related", map[string]any{"path": "pricing.md", "first_line": "1"}, "first_line")
	c.fails("related", map[string]any{"heading": "Pricing"}, "path")
	c.fails("related", map[string]any{"path": "pricing.md"}, "locator field")
	c.fails("related", nil, "path")
	if reads != 0 {
		t.Fatalf("%d refused calls read an index", reads)
	}
	svc.SetReadingForTest(nil)
	if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a related call changed something:\n%v\n%v", before, after)
	}
	if _, err := os.Stat(conversation.Path(d.State)); !os.IsNotExist(err) {
		t.Fatalf("a related call created the session store: %v", err)
	}
	// The log names the tool and how it ended, and nothing of a passage.
	log := logged(t, c, "idxr: mcp related ok ", "idxr: mcp related bad_request ")
	for _, forbidden := range []string{"pricing.md", "costs.md", "Pricing", "twenty", d.Notes} {
		if strings.Contains(log, forbidden) {
			t.Fatalf("the log holds %q:\n%s", forbidden, log)
		}
	}
}

// related-notes 2.2: a keyword index falls back, and the text says why
// before the related notes.
func TestRelatedToolKeywordFallback(t *testing.T) {
	_, _, c := relatedSession(t, nil)
	r := c.ok("related", pricingArgs())
	const notice = "Related notes were matched by keyword: the index holds no embeddings."
	if r.structured["mode"] != "keyword" || r.structured["notice"] != notice || !sameSet(relatedOf(r), apitest.RelatedNotes) {
		t.Fatalf("document: %v", r.structured)
	}
	lines := strings.Split(r.text, "\n")
	if len(lines) != 4 || lines[0] != notice || lines[1] != "" || !strings.HasPrefix(lines[2], "[1] ") || !strings.HasPrefix(lines[3], "[2] ") {
		t.Fatalf("text: %q", r.text)
	}
}

// related-notes 2.2: the workspace's own relevance floor applies, and the
// lookup is a local read: an unconfirmed remote configuration does not stop
// it, and nothing is sent.
func TestRelatedToolWorkspaceFloorAndEgress(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	d := apitest.New(t)
	d.WriteRelated()
	strict := filepath.Join(d.Base, "home", "strict")
	for _, file := range []string{"pricing.md", "costs.md", "invoices.md"} {
		data, err := os.ReadFile(filepath.Join(d.Notes, file))
		if err != nil {
			t.Fatal(err)
		}
		d.Write(strict, file, string(data))
	}
	floor := 0.999
	workspaces := func(c *config.Config) {
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "strict", Folder: strict, Search: &config.SearchOverride{MinCosine: &floor}})
	}
	d.Configure(func(c *config.Config) {
		apitest.HybridLocal(srv)(c)
		workspaces(c)
	})
	svc := d.Service()
	d.Index(svc, "")
	d.Index(svc, "strict")
	c := connect(t, svc)
	c.result("initialize", map[string]any{"protocolVersion": mcp.ProtocolVersion, "capabilities": map[string]any{},
		"clientInfo": map[string]any{"name": "test", "version": "1"}})

	if r := c.ok("related", pricingArgs()); r.structured["mode"] != "meaning" || !sameSet(relatedOf(r), apitest.RelatedNotes) {
		t.Fatalf("the active workspace: %v", r.structured)
	}
	r := c.ok("related", map[string]any{"workspace": "strict", "path": "pricing.md", "heading": "Pricing"})
	if r.structured["workspace"] != "strict" || r.structured["mode"] != "meaning" || len(relatedOf(r)) != 0 || r.text != "No related notes were found." {
		t.Fatalf("a workspace with a floor of 0.999: %v %q", r.structured, r.text)
	}

	// The configuration now sends passages off the machine, and was never
	// confirmed: search is refused, related is not.
	d.Configure(func(c *config.Config) {
		apitest.RemoteChat(srv)(c)
		apitest.HybridRemote(srv)(c)
		workspaces(c)
	})
	d.Secrets.Value = "sk-secret-0123456789abcdef"
	requests := len(srv.Requests())
	c.fails("search", map[string]any{"question": "pricing"}, "idxr --setup")
	before := apitest.Tree(t, d.Base)
	for _, args := range []map[string]any{pricingArgs(), {"workspace": "strict", "path": "pricing.md", "heading": "Pricing"}} {
		r := c.ok("related", args)
		if r.structured["mode"] != "meaning" || strings.Contains(fmt.Sprint(r.raw), "sk-secret") {
			t.Fatalf("related with an unconfirmed remote configuration: %v", r.structured)
		}
	}
	if n := len(srv.Requests()); n != requests {
		t.Fatalf("%d requests reached the endpoint", n-requests)
	}
	if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a related call changed something:\n%v\n%v", before, after)
	}
}

// related-notes 2.2: every failure is a tool error that names its cause,
// and never a passage, a key, or a protocol error.
func TestRelatedToolErrors(t *testing.T) {
	d, svc, c := relatedSession(t, nil)
	file := d.IndexFile(d.Notes)
	fails := func(what string, args map[string]any, say string) {
		t.Helper()
		before := apitest.Tree(t, d.Base)
		r := c.fails("related", args, say)
		for _, secret := range []string{"twenty dollars", "Tomatoes", "\x1b"} {
			if strings.Contains(r.text, secret) {
				t.Fatalf("%s: the error holds %q: %s", what, secret, r.text)
			}
		}
		if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
			t.Fatalf("%s: the call changed something", what)
		}
	}
	fails("an ambiguous locator", map[string]any{"path": "pricing.md", "kind": "markdown"}, "More than one passage matches")
	fails("a chapter with several passages", map[string]any{"path": apitest.RelatedBook, "kind": "epub", "page": 1}, "Give more locator fields")
	fails("no passage", map[string]any{"path": "gone.md", "first_line": 1}, "holds no passage")
	fails("an unknown kind", map[string]any{"path": "pricing.md", "kind": "spreadsheet"}, "kind must be")
	fails("a negative line", map[string]any{"path": "pricing.md", "first_line": -1}, "must not be negative")
	fails("an unknown workspace", map[string]any{"workspace": "no\x1b[2Jwhere", "path": "pricing.md", "heading": "Pricing"}, "workspace")

	if err := os.WriteFile(file+"-wal", []byte("pending"), 0o600); err != nil {
		t.Fatal(err)
	}
	fails("a pending write-ahead log", pricingArgs(), "write-ahead log pending")
	if err := os.Remove(file + "-wal"); err != nil {
		t.Fatal(err)
	}
	svc.SetReadingForTest(func() {
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(file, later, later); err != nil {
			t.Fatal(err)
		}
	})
	if r := c.fails("related", pricingArgs(), "while it was read"); strings.Contains(r.text, "twenty dollars") {
		t.Fatalf("an index written during the read: %s", r.text)
	}
	svc.SetReadingForTest(nil)
	d.RawIndex(d.Notes, `UPDATE meta SET value = '999' WHERE key = 'schema_version'`)
	fails("a newer index", pricingArgs(), "newer build")
	d.RawIndex(d.Notes, `UPDATE meta SET value = '3' WHERE key = 'schema_version'`)
	fails("an older index", pricingArgs(), "another version of idxr")
	d.RawIndex(d.Notes, `UPDATE meta SET value = '6' WHERE key = 'schema_version'`, `DROP TABLE chunks_fts`)
	fails("an index that cannot be read", pricingArgs(), "cannot be read")
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	fails("no index", pricingArgs(), "has no index")
	d.Configure(func(c *config.Config) { c.Workspaces[0].Folder = d.Base })
	fails("a folder that holds idxr's directories", pricingArgs(), "cannot be used")
	if err := os.Remove(d.ConfigPath); err != nil {
		t.Fatal(err)
	}
	fails("no configuration", pricingArgs(), "no configuration")
	// The session is still there: a failure of a tool is not one of the
	// protocol.
	if got := c.result("tools/list", nil)["tools"].([]any); len(got) != 18 {
		t.Fatalf("%d tools after the failures", len(got))
	}
}
