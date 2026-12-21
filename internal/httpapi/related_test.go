package httpapi_test

import (
	"context"
	"fmt"
	"net/http"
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
	"idxr/internal/llm/llmtest"
)

// relatedServer is a running server over the notes of a desk and the notes
// about prices, indexed.
func relatedServer(t *testing.T, fn func(*config.Config)) *served {
	t.Helper()
	d := apitest.New(t)
	d.WriteRelated()
	d.Configure(fn)
	svc := d.Service()
	d.Index(svc, "")
	return serve(t, d, svc)
}

// pricingBody names the first passage of the pricing note.
const pricingBody = `{"path":"pricing.md","heading":"Pricing"}`

// relatedOf are the paths of the related entries of a response.
func relatedOf(t *testing.T, r reply) []string {
	t.Helper()
	if r.status != 200 {
		t.Fatalf("%d %s", r.status, r.body)
	}
	out := []string{}
	for _, e := range r.json(t)["related"].([]any) {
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

// related-notes 2.1: POST /v1/related is the service's document: the keys of
// idxr related --json, the source, and the ordered entries.
func TestRelatedOverHTTP(t *testing.T) {
	srv := llmtest.NewServer(llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()
	s := relatedServer(t, apitest.HybridLocal(srv))
	d := s.desk
	requests := len(srv.Requests())
	before := apitest.Tree(t, d.Base)

	r := s.want(s.post("/v1/related", pricingBody), 200, "")
	if r.header.Get("Content-Type") != "application/json" || r.header.Get("Cache-Control") != "no-store" ||
		r.header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("headers: %v", r.header)
	}
	if strings.Count(r.body, "\n") != 1 || !strings.HasSuffix(r.body, "\n") {
		t.Fatalf("the body is not one document on one line: %q", r.body)
	}
	if !strings.HasPrefix(r.body, `{"version":1,"command":"related","ok":true,"workspace":"default","mode":"meaning","notice":"","source":{"path":"pricing.md","kind":"markdown","heading":"Pricing","locator":"lines 1-4",`) ||
		!strings.HasSuffix(r.body, `}],"error":""}`+"\n") || strings.Contains(r.body, "null") {
		t.Fatalf("body: %s", r.body)
	}
	doc := r.json(t)
	if len(doc) != 9 {
		t.Fatalf("document keys: %s", r.body)
	}
	// The same read through the core is the same document, value for value.
	direct, _, fail := s.svc.Related(t.Context(), api.CitationRequest{Path: "pricing.md", Heading: ptr("Pricing")})
	if fail != nil || !reflect.DeepEqual(asJSON(t, direct), any(doc)) {
		t.Fatalf("HTTP differs from the core (%v):\n%s", fail, r.body)
	}
	entries := doc["related"].([]any)
	if !sameSet(relatedOf(t, r), apitest.RelatedNotes) {
		t.Fatalf("related: %s", r.body)
	}
	for i, raw := range entries {
		e := raw.(map[string]any)
		if len(e) != 11 || e["number"] != float64(i+1) || e["text"] == "" || e["kind"] != "markdown" {
			t.Fatalf("entry %d: %v", i, e)
		}
		for _, absent := range []string{"score", "in_keyword", "in_vector"} {
			if _, has := e[absent]; has {
				t.Fatalf("entry %d has %s: %v", i, absent, e)
			}
		}
		// The fields of an entry, sent back, are a citation and a source.
		body := fmt.Sprintf(`{"path":%q,"kind":%q,"heading":%q,"first_line":%v,"last_line":%v,"page":%v,"char_start":%v,"char_end":%v}`,
			e["path"], e["kind"], e["heading"], e["first_line"], e["last_line"], e["page"], e["char_start"], e["char_end"])
		if got := s.want(s.post("/v1/citation", body), 200, "").json(t); got["text"] != e["text"] {
			t.Fatalf("entry %d as a citation: %v", i, got)
		}
		if got := s.want(s.post("/v1/related", body), 200, "").json(t); got["source"].(map[string]any)["text"] != e["text"] {
			t.Fatalf("entry %d as a source: %v", i, got)
		}
	}
	// Nothing was embedded.
	if n := len(srv.Requests()); n != requests {
		t.Fatalf("%d requests reached the model service", n-requests)
	}

	// The path takes POST and nothing else.
	for _, method := range []string{"GET", "PUT", "DELETE", "PATCH", "HEAD"} {
		got := s.request(method, "/v1/related", "", nil)
		if got.status != 405 || got.header.Get("Allow") != "POST" {
			t.Fatalf("%s /v1/related: %d, Allow %q", method, got.status, got.header.Get("Allow"))
		}
	}
	// It needs the token like every other read, and the Host of the server.
	s.want(s.request("POST", "/v1/related", pricingBody, func(q *http.Request) { q.Header.Del("Authorization") }), 401, "unauthorized")
	s.want(s.request("POST", "/v1/related", pricingBody, func(q *http.Request) { q.Header.Set("Authorization", "Bearer wrong") }), 401, "unauthorized")
	s.want(s.request("POST", "/v1/related", pricingBody, func(q *http.Request) { q.Host = "evil.example" }), 400, "bad_request")
	for _, path := range []string{"/v1/related/", "/v1/related/pricing.md", "/v1//related"} {
		if got := s.post(path, pricingBody); got.status != 404 {
			t.Fatalf("POST %s is a route: %d %s", path, got.status, got.body)
		}
	}
	if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a related request changed something:\n%v\n%v", before, after)
	}
	if _, err := os.Stat(conversation.Path(d.State)); !os.IsNotExist(err) {
		t.Fatalf("a related request created the session store: %v", err)
	}
}

func ptr[T any](v T) *T { return &v }

// related-notes 2.1: a keyword index falls back with a notice, and a
// passage with nothing related is 200 with an empty list.
func TestRelatedOverHTTPFallbackAndEmpty(t *testing.T) {
	s := relatedServer(t, nil)
	r := s.want(s.post("/v1/related", pricingBody), 200, "")
	doc := r.json(t)
	if doc["mode"] != "keyword" || doc["notice"] != "Related notes were matched by keyword: the index holds no embeddings." ||
		!sameSet(relatedOf(t, r), apitest.RelatedNotes) {
		t.Fatalf("keyword fallback: %s", r.body)
	}
	r = s.want(s.post("/v1/related", `{"path":"garden.md","heading":"Garden"}`), 200, "")
	if !strings.HasSuffix(r.body, `,"related":[],"error":""}`+"\n") || r.json(t)["ok"] != true || r.json(t)["source"] == nil {
		t.Fatalf("nothing related: %s", r.body)
	}
}

// related-notes 2.1: "workspace" selects a workspace, and without it the
// server's default or the active one is used; the configuration stays.
func TestRelatedOverHTTPWorkspace(t *testing.T) {
	srv := llmtest.NewServer(llmtest.EmbedModel("nomic-embed-text:latest"))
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
	d.Configure(func(c *config.Config) {
		apitest.HybridLocal(srv)(c)
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "strict", Folder: strict, Search: &config.SearchOverride{MinCosine: &floor}})
	})
	svc := d.Service()
	d.Index(svc, "")
	d.Index(svc, "strict")
	configBefore, err := os.ReadFile(d.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	s := serve(t, d, svc)

	r := s.post("/v1/related", pricingBody)
	if r.json(t)["workspace"] != "default" || !sameSet(relatedOf(t, r), apitest.RelatedNotes) {
		t.Fatalf("the active workspace: %s", r.body)
	}
	// The workspace's own relevance floor applies: nothing reaches 0.999.
	r = s.post("/v1/related", `{"workspace":"strict","path":"pricing.md","heading":"Pricing"}`)
	if doc := r.json(t); doc["workspace"] != "strict" || doc["mode"] != "meaning" || len(relatedOf(t, r)) != 0 {
		t.Fatalf("a named workspace: %s", r.body)
	}
	if r = s.post("/v1/related", `{"workspace":"STRICT","path":"pricing.md","heading":"Pricing"}`); r.json(t)["workspace"] != "strict" {
		t.Fatalf("a name in another case: %s", r.body)
	}
	if r = s.post("/v1/related", `{"workspace":"","path":"pricing.md","heading":"Pricing"}`); r.json(t)["workspace"] != "default" {
		t.Fatalf("an empty name: %s", r.body)
	}
	// A server started with a workspace uses it.
	opts := d.Options()
	opts.Workspace = "strict"
	started := api.New(opts)
	t.Cleanup(func() { started.Close() })
	other := serve(t, d, started)
	r = other.post("/v1/related", pricingBody)
	if r.json(t)["workspace"] != "strict" || len(relatedOf(t, r)) != 0 {
		t.Fatalf("the server's workspace: %s", r.body)
	}
	r = other.post("/v1/related", `{"workspace":"default","path":"pricing.md","heading":"Pricing"}`)
	if r.json(t)["workspace"] != "default" || len(relatedOf(t, r)) != 2 {
		t.Fatalf("another workspace: %s", r.body)
	}
	if after, err := os.ReadFile(d.ConfigPath); err != nil || string(after) != string(configBefore) {
		t.Fatalf("the configuration was changed: %v", err)
	}
	for _, log := range []string{s.log.String(), other.log.String()} {
		if !strings.Contains(log, "POST /v1/related 200 ") || !strings.Contains(log, " workspace=strict ") || !strings.Contains(log, " workspace=default ") {
			t.Fatalf("the log:\n%s", log)
		}
	}
}

// related-notes 2.1: the request takes the fields of a citation in a JSON
// body and no parameter. Anything else is 400, and no index is read for it.
func TestRelatedOverHTTPRefusesParameters(t *testing.T) {
	s := relatedServer(t, nil)
	reads := 0
	s.svc.SetReadingForTest(func() { reads++ })
	before := apitest.Tree(t, s.desk.Base)
	for _, path := range []string{"/v1/related?workspace=default", "/v1/related?path=pricing.md&heading=Pricing", "/v1/related?folder=/tmp",
		"/v1/related?x=1", "/v1/related?%zz"} {
		s.want(s.post(path, pricingBody), 400, "bad_request")
	}
	for name, body := range map[string]string{
		"a folder":              `{"folder":"/tmp","path":"pricing.md","heading":"Pricing"}`,
		"an unknown field":      `{"path":"pricing.md","heading":"Pricing","surprise":1}`,
		"a locator in words":    `{"path":"pricing.md","locator":"lines 1-3"}`,
		"a text field":          `{"path":"pricing.md","text":"twenty dollars"}`,
		"a number as text":      `{"path":"pricing.md","first_line":"1"}`,
		"text as a number":      `{"path":"pricing.md","heading":7}`,
		"a fraction":            `{"path":"pricing.md","first_line":1.5}`,
		"a number too large":    `{"path":"pricing.md","first_line":99999999999999999999}`,
		"a path that is a list": `{"path":["pricing.md"],"heading":"Pricing"}`,
		"a list":                `[{"path":"pricing.md","heading":"Pricing"}]`,
		"two documents":         pricingBody + pricingBody,
		"not JSON":              `path=pricing.md`,
		"cut short":             `{"path":"pricing.md"`,
		"no path":               `{"heading":"Pricing"}`,
		"an empty path":         `{"path":"","heading":"Pricing"}`,
		"no locator field":      `{"path":"pricing.md"}`,
		"a null locator":        `{"path":"pricing.md","heading":null}`,
		"an unknown kind":       `{"path":"pricing.md","kind":"spreadsheet"}`,
		"a negative line":       `{"path":"pricing.md","first_line":-1}`,
		"a negative page":       `{"path":"pricing.md","page":-1}`,
		"a path with a NUL":     `{"path":"pricing\u0000.md","heading":"Pricing"}`,
		"a path too long":       `{"path":"` + strings.Repeat("a", 5000) + `","heading":"Pricing"}`,
	} {
		r := s.post("/v1/related", body)
		if r.status != 400 || r.code() != "bad_request" {
			t.Errorf("%s: %d %s", name, r.status, r.body)
		}
		if strings.Contains(r.body, "twenty dollars") {
			t.Errorf("%s: the error quotes the body: %s", name, r.body)
		}
	}
	s.want(s.request("POST", "/v1/related", "", nil), 400, "bad_request")
	// A body over the limit is refused before it is read whole.
	s.want(s.post("/v1/related", `{"path":"pricing.md","heading":"`+strings.Repeat("h", 70<<10)+`"}`), 400, "bad_request")
	if reads != 0 {
		t.Fatalf("%d refused requests read an index", reads)
	}
	if after := apitest.Tree(t, s.desk.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a refused request changed something:\n%v\n%v", before, after)
	}
	// The missing field is named.
	if r := s.post("/v1/related", `{"heading":"Pricing"}`); r.json(t)["error"].(map[string]any)["details"].(map[string]any)["field"] != "path" {
		t.Fatalf("no path: %s", r.body)
	}
	if r := s.post("/v1/related", `{"path":"pricing.md"}`); r.json(t)["error"].(map[string]any)["details"].(map[string]any)["field"] != "locator" {
		t.Fatalf("no locator field: %s", r.body)
	}
	if r := s.post("/v1/related", pricingBody); r.status != 200 || reads != 1 {
		t.Fatalf("a request that is allowed: %d, %d reads", r.status, reads)
	}
}

// related-notes 2.1: the failures of a lookup, each with its status and
// code, and nothing created or changed.
func TestRelatedOverHTTPFailures(t *testing.T) {
	s := relatedServer(t, nil)
	d := s.desk
	file := d.IndexFile(d.Notes)
	check := func(what string, r reply, status int, code string) {
		t.Helper()
		if r.status != status || r.code() != code {
			t.Fatalf("%s: %d %s, want %d %s\n%s", what, r.status, r.code(), status, code, r.body)
		}
		s.want(r, status, code)
		for _, secret := range []string{"twenty dollars", "Tomatoes", "\x1b", testToken} {
			if strings.Contains(r.body, secret) {
				t.Fatalf("%s: the error holds %q: %s", what, secret, r.body)
			}
		}
	}
	before := apitest.Tree(t, d.Base)
	// The locator.
	amb := s.post("/v1/related", `{"path":"pricing.md","kind":"markdown"}`)
	check("an ambiguous locator", amb, 400, "bad_request")
	if !strings.Contains(amb.body, "More than one passage matches") || !strings.Contains(amb.body, "char_start") {
		t.Fatalf("an ambiguous locator: %s", amb.body)
	}
	check("a chapter with several passages", s.post("/v1/related", `{"path":"book.epub","kind":"epub","page":1}`), 400, "bad_request")
	check("no passage", s.post("/v1/related", `{"path":"gone.md","first_line":1}`), 404, "not_found")
	check("a path outside the folder", s.post("/v1/related", `{"path":"../../etc/passwd","first_line":1}`), 404, "not_found")
	check("an unknown workspace", s.post("/v1/related", `{"workspace":"nowhere","path":"pricing.md","heading":"Pricing"}`), 404, "not_found")
	if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a failed request changed something:\n%v\n%v", before, after)
	}

	// The index, each state left as the request found it.
	state := func(what string, status int, code string, change func()) {
		t.Helper()
		change()
		before := apitest.Tree(t, d.Base)
		check(what, s.post("/v1/related", pricingBody), status, code)
		if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
			t.Fatalf("%s: the request changed something:\n%v\n%v", what, before, after)
		}
	}
	state("a pending write-ahead log", 409, "conflict", func() {
		if err := os.WriteFile(file+"-wal", []byte("pending"), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	// An index a run wrote while it was read: the write here is the test's,
	// standing in for the run.
	if err := os.Remove(file + "-wal"); err != nil {
		t.Fatal(err)
	}
	s.svc.SetReadingForTest(func() {
		later := time.Now().Add(time.Hour)
		if err := os.Chtimes(file, later, later); err != nil {
			t.Fatal(err)
		}
	})
	written := s.post("/v1/related", pricingBody)
	check("an index written during the read", written, 409, "conflict")
	if !strings.Contains(written.body, "while it was read") {
		t.Fatalf("an index written during the read: %s", written.body)
	}
	s.svc.SetReadingForTest(nil)
	state("a newer index", 409, "conflict", func() {
		d.RawIndex(d.Notes, `UPDATE meta SET value = '999' WHERE key = 'schema_version'`)
	})
	state("an older index", 404, "no_index", func() {
		d.RawIndex(d.Notes, `UPDATE meta SET value = '3' WHERE key = 'schema_version'`)
	})
	state("an index that cannot be read", 500, "internal", func() {
		d.RawIndex(d.Notes, `UPDATE meta SET value = '6' WHERE key = 'schema_version'`, `DROP TABLE chunks_fts`)
	})
	state("a file that is not a database", 500, "internal", func() {
		if err := os.WriteFile(file, []byte(strings.Repeat("twenty dollars is not a database ", 400)), 0o600); err != nil {
			t.Fatal(err)
		}
	})
	state("an index that was never filled", 404, "no_index", func() {
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
	})
	state("no index", 404, "no_index", func() {
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
	})
	// A folder that holds idxr's own directories.
	state("a folder that holds the cache", 409, "conflict", func() {
		d.Configure(func(c *config.Config) { c.Workspaces[0].Folder = d.Base })
	})
	state("a folder that is gone", 404, "not_found", func() {
		d.Configure(func(c *config.Config) { c.Workspaces[0].Folder = filepath.Join(d.Base, "home", "gone") })
	})
	state("no workspace", 404, "not_found", func() {
		d.Configure(func(c *config.Config) { c.Workspaces, c.Active = nil, "" })
	})
	state("no configuration", 404, "not_found", func() {
		if err := os.Remove(d.ConfigPath); err != nil {
			t.Fatal(err)
		}
	})
}

// related-notes 2.1: a request that ended is the timeout, and a server that
// is stopping says so.
func TestRelatedOverHTTPEndedRequests(t *testing.T) {
	s := relatedServer(t, nil)
	// A caller that went away gets nothing; the server logs it and goes on.
	ctx, cancel := context.WithCancel(context.Background())
	s.svc.SetReadingForTest(cancel)
	req, err := http.NewRequestWithContext(ctx, "POST", s.base+"/v1/related", strings.NewReader(pricingBody))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+testToken)
	if resp, err := http.DefaultTransport.RoundTrip(req); err == nil {
		resp.Body.Close()
		t.Fatalf("a cancelled request was answered: %d", resp.StatusCode)
	}
	s.svc.SetReadingForTest(nil)
	s.want(s.post("/v1/related", pricingBody), 200, "")
	// A server that is stopping answers what is in flight with its error.
	s.svc.SetReadingForTest(func() { s.svc.Close() })
	r := s.want(s.post("/v1/related", pricingBody), 500, "internal")
	if !strings.Contains(r.body, "stopping") {
		t.Fatalf("a stopping server: %s", r.body)
	}
}

// related-notes 2.1: related is a local read. A remote configuration that
// was not confirmed is not 403, and nothing is sent.
func TestRelatedOverHTTPWithoutEgress(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	s := relatedServer(t, nil)
	d := s.desk
	d.Configure(func(c *config.Config) {
		apitest.RemoteChat(srv)(c)
		apitest.HybridRemote(srv)(c)
	})
	d.Secrets.Value = "sk-secret-0123456789abcdef"
	s.want(s.post("/v1/search", `{"question":"pricing"}`), 403, "forbidden_egress")
	before := apitest.Tree(t, d.Base)
	r := s.want(s.post("/v1/related", pricingBody), 200, "")
	if !sameSet(relatedOf(t, r), apitest.RelatedNotes) || strings.Contains(r.body, "sk-secret") || strings.Contains(r.body, srv.URL) {
		t.Fatalf("related: %s", r.body)
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint: %+v", n, srv.Requests())
	}
	if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a related request changed something:\n%v\n%v", before, after)
	}
}

// related-notes 2.1: the access log names the method, the path, the status,
// the duration, the workspace, and the byte counts, and nothing of a
// passage or of what the caller sent.
func TestRelatedAccessLog(t *testing.T) {
	const marker = "zanzibar"
	d := apitest.New(t)
	d.WriteRelated()
	d.Write(filepath.Join(d.Notes, marker), marker+".md", "# "+marker+" heading\n\nThe "+marker+" account pays a minimum of twenty dollars a month, with a floor.\n")
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	s := serve(t, d, svc)

	ok := s.want(s.post("/v1/related", pricingBody), 200, "")
	if !strings.Contains(ok.body, marker+".md") || !strings.Contains(ok.body, marker+" heading") {
		t.Fatalf("the fixture is not among the related notes: %s", ok.body)
	}
	from := `{"path":"` + marker + `/` + marker + `.md","heading":"` + marker + ` heading"}`
	s.want(s.post("/v1/related", from), 200, "")
	s.want(s.post("/v1/related", `{"workspace":"`+marker+`","path":"pricing.md","heading":"Pricing"}`), 404, "not_found")
	s.want(s.post("/v1/related", `{"path":"`+marker+`.md","heading":"`+marker+`"}`), 404, "not_found")
	s.want(s.post("/v1/related", `{"path":"pricing.md","`+marker+`":1}`), 400, "bad_request")
	s.want(s.post("/v1/related?"+marker+"=1", pricingBody), 400, "bad_request")
	s.request("POST", "/v1/related", pricingBody, func(q *http.Request) { q.Header.Set("Authorization", "Bearer wrong-"+marker) })

	log := s.log.String()
	lines := strings.Split(strings.TrimSpace(log), "\n")
	if len(lines) != 7 {
		t.Fatalf("%d log lines:\n%s", len(lines), log)
	}
	for _, forbidden := range []string{marker, testToken, "Bearer", "pricing.md", "costs.md", "Pricing", "heading", "twenty", "?", d.Notes} {
		if strings.Contains(log, forbidden) {
			t.Fatalf("the log holds %q:\n%s", forbidden, log)
		}
	}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 8 || fields[0] != "idxr:" || fields[1] != "POST" || fields[2] != "/v1/related" || !strings.HasPrefix(fields[5], "workspace=") ||
			!strings.HasPrefix(fields[6], "in=") || !strings.HasPrefix(fields[7], "out=") {
			t.Fatalf("log line %q", line)
		}
		if _, err := time.ParseDuration(fields[4]); err != nil {
			t.Fatalf("log line %q: the duration: %v", line, err)
		}
	}
	want := fmt.Sprintf("workspace=default in=%d out=%d", len(pricingBody), len(ok.body))
	if !strings.HasPrefix(lines[0], "idxr: POST /v1/related 200 ") || !strings.HasSuffix(lines[0], want) {
		t.Fatalf("the line of the read:\n%s\nwant ... %s", lines[0], want)
	}
	if !strings.HasPrefix(lines[2], "idxr: POST /v1/related 404 ") || !strings.Contains(lines[2], " workspace=- ") {
		t.Fatalf("the line of an unknown workspace: %s", lines[2])
	}
	// A passage that is not there is a lookup that reached its workspace.
	if !strings.HasPrefix(lines[3], "idxr: POST /v1/related 404 ") || !strings.Contains(lines[3], " workspace=default ") {
		t.Fatalf("the line of a passage that is not there: %s", lines[3])
	}
	for _, line := range lines[4:6] {
		if !strings.HasPrefix(line, "idxr: POST /v1/related 400 ") || !strings.Contains(line, " workspace=- ") {
			t.Fatalf("the line of a refused request: %s", line)
		}
	}
	if !strings.HasPrefix(lines[6], "idxr: POST /v1/related 401 ") {
		t.Fatalf("the line of a wrong token: %s", lines[6])
	}
}
