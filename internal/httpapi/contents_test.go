package httpapi_test

import (
	"encoding/json"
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
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// contentsServer is a running server over notes in nested folders and of
// every kind, indexed.
func contentsServer(t *testing.T, fn func(*config.Config)) *served {
	t.Helper()
	d := apitest.New(t)
	d.WriteContents()
	d.Configure(fn)
	svc := d.Service()
	d.Index(svc, "")
	return serve(t, d, svc)
}

// asJSON is a value as a client decodes it.
func asJSON(t *testing.T, v any) any {
	t.Helper()
	data, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

// find returns the folder or file with a path in decoded contents nodes.
func find(t *testing.T, nodes []any, path string) map[string]any {
	t.Helper()
	for _, raw := range nodes {
		n := raw.(map[string]any)
		if n["path"] == path {
			return n
		}
		if n["type"] == "folder" && strings.HasPrefix(path, n["path"].(string)+"/") {
			return find(t, n["children"].([]any), path)
		}
	}
	t.Fatalf("no node %q", path)
	return nil
}

// contents-api-mcp 1.2: GET /v1/contents is the service's document: the keys
// of idxr contents --json and the whole tree, with every children a list.
func TestContentsOverHTTP(t *testing.T) {
	s := contentsServer(t, nil)
	d := s.desk
	before := apitest.Tree(t, d.Base)

	r := s.want(s.get("/v1/contents"), 200, "")
	if r.header.Get("Content-Type") != "application/json" || r.header.Get("Cache-Control") != "no-store" ||
		r.header.Get("Access-Control-Allow-Origin") != "" {
		t.Fatalf("headers: %v", r.header)
	}
	if strings.Count(r.body, "\n") != 1 || !strings.HasSuffix(r.body, "\n") {
		t.Fatalf("the body is not one document on one line: %q", r.body)
	}
	if !strings.HasPrefix(r.body, `{"version":1,"command":"contents","ok":true,"workspace":"default","folder":"`+d.Notes+`","nodes":[{"type":"folder",`) ||
		!strings.HasSuffix(r.body, `],"error":""}`+"\n") || strings.Contains(r.body, "null") {
		t.Fatalf("body: %s", r.body)
	}
	doc := r.json(t)
	var keys []string
	for k := range doc {
		keys = append(keys, k)
	}
	if len(keys) != 7 || doc["version"] != 1.0 || doc["command"] != "contents" || doc["ok"] != true || doc["workspace"] != "default" ||
		doc["folder"] != d.Notes || doc["error"] != "" {
		t.Fatalf("document: %s", r.body)
	}
	// The same read through the core is the same document, value for value.
	direct, _, fail := s.svc.Contents(t.Context(), api.WorkspaceRequest{})
	if fail != nil || !reflect.DeepEqual(asJSON(t, direct), any(doc)) {
		t.Fatalf("HTTP differs from the core (%v):\n%s", fail, r.body)
	}

	nodes := doc["nodes"].([]any)
	projects := find(t, nodes, "projects")
	if !reflect.DeepEqual(projects, map[string]any{"type": "folder", "name": "projects", "path": "projects", "files": 2.0, "sections": 4.0,
		"children": projects["children"]}) {
		t.Fatalf("projects: %v", projects)
	}
	plan := find(t, nodes, "projects/alpha/plan.md")
	sections := plan["children"].([]any)
	if plan["kind"] != "markdown" || plan["status"] != "ok" || plan["pages"] != 0.0 || plan["name"] != "plan.md" || len(sections) != 3 ||
		!reflect.DeepEqual(sections[2], map[string]any{"type": "section", "name": "Alpha / Pricing", "file": "projects/alpha/plan.md",
			"heading": "Alpha / Pricing", "first_line": 7.0, "last_line": 9.0, "page": 0.0}) ||
		sections[0].(map[string]any)["heading"] != "" || sections[0].(map[string]any)["name"] != "(no heading)" {
		t.Fatalf("plan: %v", plan)
	}
	for path, kind := range map[string]string{"Archive/old.txt": "text", "page.html": "html", "report.docx": "docx", "book.epub": "epub"} {
		n := find(t, nodes, path)
		if children, isList := n["children"].([]any); n["type"] != "file" || n["kind"] != kind || !isList || len(children) != 0 {
			t.Fatalf("%s: %v", path, n)
		}
	}
	if !strings.Contains(r.body, `"path":"page.html","kind":"html","status":"ok","pages":0,"children":[]`) {
		t.Fatalf("a file without sections has no empty list: %s", r.body)
	}
	// No passage text is part of the tree.
	for _, passage := range []string{"twenty dollars", "ten dollars", "lighthouse", "sourdough"} {
		if strings.Contains(r.body, passage) {
			t.Fatalf("the body holds the passage text %q", passage)
		}
	}
	// The path takes GET and nothing else.
	for _, method := range []string{"POST", "PUT", "DELETE", "PATCH"} {
		got := s.request(method, "/v1/contents", "", nil)
		if got.status != 405 || got.header.Get("Allow") != "GET" {
			t.Fatalf("%s /v1/contents: %d, Allow %q", method, got.status, got.header.Get("Allow"))
		}
	}
	// HEAD is the GET without its body, as for every GET of the API, and
	// needs the token as the GET does.
	if got := s.request("HEAD", "/v1/contents", "", nil); got.status != 200 || got.body != "" {
		t.Fatalf("HEAD /v1/contents: %d %q", got.status, got.body)
	}
	if got := s.request("HEAD", "/v1/contents", "", func(q *http.Request) { q.Header.Del("Authorization") }); got.status != 401 {
		t.Fatalf("HEAD /v1/contents without the token: %d", got.status)
	}
	// It needs the token like every other read, and the Host of the server.
	s.want(s.request("GET", "/v1/contents", "", func(q *http.Request) { q.Header.Del("Authorization") }), 401, "unauthorized")
	s.want(s.request("GET", "/v1/contents", "", func(q *http.Request) { q.Host = "evil.example" }), 400, "bad_request")
	for _, path := range []string{"/v1/contents/", "/v1/contents/projects", "/v1/contents/../contents", "/v1//contents"} {
		if got := s.get(path); got.status != 404 {
			t.Fatalf("GET %s is a route: %d %s", path, got.status, got.body)
		}
	}
	if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a contents request changed something:\n%v\n%v", before, after)
	}
}

// contents-api-mcp 1.2: an index that holds no file is 200 with an empty
// list.
func TestContentsOverHTTPOfAnEmptyIndex(t *testing.T) {
	d := apitest.New(t)
	for _, name := range []string{"pricing.md", "garden.md"} {
		if err := os.Remove(filepath.Join(d.Notes, name)); err != nil {
			t.Fatal(err)
		}
	}
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	s := serve(t, d, svc)
	if r := s.get("/v1/contents"); r.status != 200 ||
		r.body != `{"version":1,"command":"contents","ok":true,"workspace":"default","folder":"`+d.Notes+`","nodes":[],"error":""}`+"\n" {
		t.Fatalf("an empty index: %d %s", r.status, r.body)
	}
}

// contents-api-mcp 1.2: ?workspace=NAME selects a workspace, and without it
// the server's default or the active one is used; the configuration stays.
func TestContentsOverHTTPWorkspace(t *testing.T) {
	d := apitest.New(t)
	work, addWork := d.AddWorkspace("work", "# Budget\n\nThe quarterly budget review is on the first Monday of the month.\n")
	d.Configure(addWork)
	svc := d.Service()
	d.Index(svc, "")
	d.Index(svc, "work")
	configBefore, err := os.ReadFile(d.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	s := serve(t, d, svc)
	top := func(r reply) string {
		t.Helper()
		if r.status != 200 {
			t.Fatalf("%d %s", r.status, r.body)
		}
		var names []string
		for _, n := range r.json(t)["nodes"].([]any) {
			names = append(names, n.(map[string]any)["name"].(string))
		}
		return strings.Join(names, " ")
	}
	r := s.get("/v1/contents")
	if doc := r.json(t); top(r) != "garden.md pricing.md" || doc["workspace"] != "default" || doc["folder"] != d.Notes {
		t.Fatalf("the active workspace: %s", r.body)
	}
	r = s.get("/v1/contents?workspace=work")
	if doc := r.json(t); top(r) != "note.md" || doc["workspace"] != "work" || doc["folder"] != work {
		t.Fatalf("a named workspace: %s", r.body)
	}
	if r = s.get("/v1/contents?workspace=WORK"); r.json(t)["workspace"] != "work" {
		t.Fatalf("a name in another case: %s", r.body)
	}
	// An empty name is no name: the default is used.
	if r = s.get("/v1/contents?workspace="); r.json(t)["workspace"] != "default" {
		t.Fatalf("an empty name: %s", r.body)
	}
	// A server started with a workspace uses it.
	opts := d.Options()
	opts.Workspace = "work"
	started := api.New(opts)
	t.Cleanup(func() { started.Close() })
	other := serve(t, d, started)
	r = other.get("/v1/contents")
	if doc := r.json(t); top(r) != "note.md" || doc["workspace"] != "work" || doc["folder"] != work {
		t.Fatalf("the server's workspace: %s", r.body)
	}
	if r = other.get("/v1/contents?workspace=default"); r.json(t)["workspace"] != "default" {
		t.Fatalf("another workspace: %s", r.body)
	}
	if after, err := os.ReadFile(d.ConfigPath); err != nil || string(after) != string(configBefore) {
		t.Fatalf("the configuration was changed: %v", err)
	}
	for _, log := range []string{s.log.String(), other.log.String()} {
		if !strings.Contains(log, "GET /v1/contents 200 ") || !strings.Contains(log, " workspace=work ") {
			t.Fatalf("the log:\n%s", log)
		}
	}
}

// contents-api-mcp 1.2: the request takes an optional workspace and nothing
// else. Anything more is 400, and no index is read for it.
func TestContentsOverHTTPRefusesParameters(t *testing.T) {
	s := contentsServer(t, nil)
	// Were an index read, the read would be seen.
	reads := 0
	s.svc.SetReadingForTest(func() { reads++ })
	before := apitest.Tree(t, s.desk.Base)
	for _, path := range []string{
		"/v1/contents?folder=/tmp",
		"/v1/contents?workspace=default&folder=" + s.desk.Notes,
		"/v1/contents?Folder=/tmp",
		"/v1/contents?surprise=1",
		"/v1/contents?depth=1",
		"/v1/contents?path=projects",
		"/v1/contents?workspace=default&workspace=default",
		"/v1/contents?workspace=default&workspace=other",
		"/v1/contents?%zz",
		"/v1/contents?workspace=%zz",
		"/v1/contents?workspace=default;x=1",
	} {
		r := s.want(s.get(path), 400, "bad_request")
		if strings.Contains(path, "older=") && !strings.Contains(r.body, "not a workspace") {
			t.Errorf("%s: %s", path, r.body)
		}
	}
	// A GET takes no body, however it is sent.
	s.want(s.request("GET", "/v1/contents", `{"workspace":"default"}`, nil), 400, "bad_request")
	s.want(s.request("GET", "/v1/contents", `{}`, nil), 400, "bad_request")
	s.want(s.request("GET", "/v1/contents?workspace=default", "x", nil), 400, "bad_request")
	if reads != 0 {
		t.Fatalf("%d refused requests read an index", reads)
	}
	if after := apitest.Tree(t, s.desk.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a refused request changed something:\n%v\n%v", before, after)
	}
	if r := s.get("/v1/contents?workspace=default"); r.status != 200 || reads != 1 {
		t.Fatalf("a request that is allowed: %d, %d reads", r.status, reads)
	}
}

// contents-api-mcp 1.2: the access log names the method, the path, the
// status, the duration, the workspace, and the byte counts, and nothing of
// the tree or of what the caller sent.
func TestContentsAccessLog(t *testing.T) {
	const marker = "zanzibar"
	d := apitest.New(t)
	d.Write(filepath.Join(d.Notes, marker), marker+".md", "# "+marker+" heading\n\nThe "+marker+" passage holds text that must never reach a log line.\n")
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	s := serve(t, d, svc)

	ok := s.want(s.get("/v1/contents"), 200, "")
	if !strings.Contains(ok.body, marker+".md") || !strings.Contains(ok.body, marker+" heading") {
		t.Fatalf("the fixture is not in the tree: %s", ok.body)
	}
	s.want(s.get("/v1/contents?workspace=default"), 200, "")
	s.want(s.get("/v1/contents?workspace="+marker), 404, "not_found")
	s.want(s.get("/v1/contents?"+marker+"=1"), 400, "bad_request")
	s.want(s.get("/v1/contents?folder=/"+marker), 400, "bad_request")
	s.want(s.request("GET", "/v1/contents", marker, nil), 400, "bad_request")
	s.request("GET", "/v1/contents", "", func(q *http.Request) { q.Header.Set("Authorization", "Bearer wrong-"+marker) })

	log := s.log.String()
	lines := strings.Split(strings.TrimSpace(log), "\n")
	if len(lines) != 7 {
		t.Fatalf("%d log lines:\n%s", len(lines), log)
	}
	for _, forbidden := range []string{marker, testToken, "Bearer", "pricing.md", "garden.md", "Pricing", "heading", "passage", "?", d.Notes} {
		if strings.Contains(log, forbidden) {
			t.Fatalf("the log holds %q:\n%s", forbidden, log)
		}
	}
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) != 8 || fields[0] != "idxr:" || fields[1] != "GET" || fields[2] != "/v1/contents" || !strings.HasPrefix(fields[5], "workspace=") ||
			!strings.HasPrefix(fields[6], "in=") || !strings.HasPrefix(fields[7], "out=") {
			t.Fatalf("log line %q", line)
		}
		if _, err := time.ParseDuration(fields[4]); err != nil {
			t.Fatalf("log line %q: the duration: %v", line, err)
		}
	}
	// The workspace is the configured name of a request that reached one, and
	// the bytes written are the body.
	want := fmt.Sprintf("workspace=default in=0 out=%d", len(ok.body))
	if !strings.HasPrefix(lines[0], "idxr: GET /v1/contents 200 ") || !strings.HasSuffix(lines[0], want) || !strings.HasSuffix(lines[1], want) {
		t.Fatalf("the lines of the reads:\n%s\n%s\nwant ... %s", lines[0], lines[1], want)
	}
	if !strings.HasPrefix(lines[2], "idxr: GET /v1/contents 404 ") || !strings.Contains(lines[2], " workspace=- in=0 ") {
		t.Fatalf("the line of an unknown workspace: %s", lines[2])
	}
	for _, line := range lines[3:6] {
		if !strings.HasPrefix(line, "idxr: GET /v1/contents 400 ") || !strings.Contains(line, " workspace=- ") {
			t.Fatalf("the line of a refused request: %s", line)
		}
	}
	if !strings.HasPrefix(lines[6], "idxr: GET /v1/contents 401 ") {
		t.Fatalf("the line of a request without the token: %s", lines[6])
	}
}

// contents-api-mcp 1.2: every failure is the error envelope with the status
// of its code, never a 200 document with ok false, and none writes anything.
func TestContentsOverHTTPErrors(t *testing.T) {
	refused := func(t *testing.T, s *served, path string, status int, code, says string) {
		t.Helper()
		before := apitest.Tree(t, s.desk.Base)
		r := s.want(s.get(path), status, code)
		doc := r.json(t)
		if _, has := doc["ok"]; has || len(doc) != 1 || !strings.Contains(r.body, says) {
			t.Fatalf("%s: %s, want %q", path, r.body, says)
		}
		for _, secret := range []string{"twenty dollars", "Tomatoes", "\x1b"} {
			if strings.Contains(r.body, secret) {
				t.Fatalf("%s: the error holds %q: %s", path, secret, r.body)
			}
		}
		if after := apitest.Tree(t, s.desk.Base); fmt.Sprint(after) != fmt.Sprint(before) {
			t.Fatalf("%s changed something:\n%v\n%v", path, before, after)
		}
	}
	bare := func(t *testing.T, fn func(*config.Config)) *served {
		t.Helper()
		d := apitest.New(t)
		d.Configure(fn)
		return serve(t, d, d.Service())
	}

	t.Run("no index", func(t *testing.T) {
		s := bare(t, nil)
		refused(t, s, "/v1/contents", 404, "no_index", "has no index")
		if _, err := os.Stat(s.desk.Cache); !os.IsNotExist(err) {
			t.Fatalf("a request created the cache: %v", err)
		}
	})
	t.Run("an unfilled index", func(t *testing.T) {
		s := bare(t, nil)
		file := s.desk.IndexFile(s.desk.Notes)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		refused(t, s, "/v1/contents", 404, "no_index", "has no index")
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		unfilled, err := index.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		unfilled.Close()
		refused(t, s, "/v1/contents", 404, "no_index", "has no index")
	})
	t.Run("an older schema", func(t *testing.T) {
		s := start(t, nil)
		s.desk.RawIndex(s.desk.Notes, `UPDATE meta SET value = '3' WHERE key = 'schema_version'`)
		refused(t, s, "/v1/contents", 404, "no_index", "another version of idxr")
	})
	t.Run("a newer schema", func(t *testing.T) {
		s := start(t, nil)
		s.desk.RawIndex(s.desk.Notes, `UPDATE meta SET value = '999' WHERE key = 'schema_version'`)
		refused(t, s, "/v1/contents", 409, "conflict", "newer build")
	})
	t.Run("a pending write-ahead log", func(t *testing.T) {
		s := start(t, nil)
		if err := os.WriteFile(s.desk.IndexFile(s.desk.Notes)+"-wal", []byte("pending"), 0o600); err != nil {
			t.Fatal(err)
		}
		refused(t, s, "/v1/contents", 409, "conflict", "write-ahead log pending")
	})
	t.Run("an index written while it is read", func(t *testing.T) {
		s := start(t, nil)
		file := s.desk.IndexFile(s.desk.Notes)
		s.svc.SetReadingForTest(func() {
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(file, later, later); err != nil {
				t.Error(err)
			}
		})
		r := s.want(s.get("/v1/contents"), 409, "conflict")
		if !strings.Contains(r.body, "while it was read") || strings.Contains(r.body, `"nodes"`) {
			t.Fatalf("body: %s", r.body)
		}
	})
	t.Run("an unreadable index", func(t *testing.T) {
		s := start(t, nil)
		s.desk.RawIndex(s.desk.Notes, `PRAGMA foreign_keys = OFF`, `DROP TABLE chunk_sections`)
		refused(t, s, "/v1/contents", 500, "internal", "cannot be read")
	})
	t.Run("a workspace that is not there", func(t *testing.T) {
		s := start(t, nil)
		refused(t, s, "/v1/contents?workspace=nowhere", 404, "not_found", "nowhere")
		// The name is the caller's: it is cleaned before it is sent back.
		r := s.want(s.get("/v1/contents?workspace=%1b%5b2J%0a"+strings.Repeat("x", 500)), 404, "not_found")
		if strings.ContainsAny(r.body, "\x1b") || strings.Count(r.body, "\n") != 1 || len(r.body) > 700 {
			t.Fatalf("a hostile name: %q", r.body)
		}
		// A path is not a workspace.
		refused(t, s, "/v1/contents?workspace="+s.desk.Notes, 404, "not_found", "GET /v1/workspaces")
		refused(t, s, "/v1/contents?workspace=../notes", 404, "not_found", "GET /v1/workspaces")

		s.desk.Configure(func(c *config.Config) { c.Workspaces[0].Folder = filepath.Join(s.desk.Base, "home", "gone") })
		refused(t, s, "/v1/contents", 404, "not_found", "cannot be used")
		s.desk.Configure(func(c *config.Config) { c.Workspaces, c.Active = nil, "" })
		refused(t, s, "/v1/contents", 404, "not_found", "holds no workspace")
		if err := os.Remove(s.desk.ConfigPath); err != nil {
			t.Fatal(err)
		}
		refused(t, s, "/v1/contents", 404, "not_found", "no configuration")
	})
	t.Run("a folder that holds idxr's directories", func(t *testing.T) {
		s := start(t, nil)
		reads := 0
		s.svc.SetReadingForTest(func() { reads++ })
		s.desk.Configure(func(c *config.Config) { c.Workspaces[0].Folder = s.desk.Base })
		refused(t, s, "/v1/contents", 409, "conflict", "cannot be used")
		if reads != 0 {
			t.Fatal("an index was read for a folder that holds idxr's directories")
		}
	})
}

// contents-api-mcp 1.2: a remote configuration that was not confirmed does
// not stop the read: it is not 403, and nothing is sent.
func TestContentsOverHTTPWithoutEgress(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	s := start(t, nil)
	s.desk.Configure(func(c *config.Config) {
		apitest.RemoteChat(srv)(c)
		apitest.HybridRemote(srv)(c)
	})
	s.desk.Secrets.Value = "sk-secret-0123456789abcdef"
	s.want(s.post("/v1/search", `{"question":"pricing"}`), 403, "forbidden_egress")
	before := apitest.Tree(t, s.desk.Base)
	r := s.want(s.get("/v1/contents"), 200, "")
	if doc := r.json(t); doc["ok"] != true || len(doc["nodes"].([]any)) != 2 || strings.Contains(r.body, "sk-secret") || strings.Contains(r.body, srv.URL) {
		t.Fatalf("contents: %s", r.body)
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint: %+v", n, srv.Requests())
	}
	if after := apitest.Tree(t, s.desk.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("the read changed something:\n%v\n%v", before, after)
	}
}

// contents-api-mcp 1.2: a name in the index cannot write to a terminal or
// break the document. The body holds no raw control character, and a parser
// reads the exact path and heading back.
func TestContentsOverHTTPNamesAreClean(t *testing.T) {
	d := apitest.New(t)
	evil := "evil\x1b]0;title\x07\x1b[2J\nna\"me\u202e\\.md"
	if err := os.WriteFile(filepath.Join(d.Notes, evil), []byte("# Evil \x1b[31mheading \u2028 \"quoted\"\n\nA note whose name and heading carry escape sequences, long enough to index.\n"), 0o644); err != nil {
		t.Skip(err)
	}
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	s := serve(t, d, svc)
	r := s.want(s.get("/v1/contents"), 200, "")
	if strings.ContainsAny(r.body, "\x1b\x07\u202e\u2028") || strings.Count(r.body, "\n") != 1 {
		t.Fatalf("the body holds a raw control character: %q", r.body)
	}
	file := find(t, r.json(t)["nodes"].([]any), evil)
	if file["name"] != evil || len(file["children"].([]any)) != 1 {
		t.Fatalf("the file: %q", file)
	}
	if section := file["children"].([]any)[0].(map[string]any); section["file"] != evil ||
		!strings.Contains(section["heading"].(string), "heading \u2028 \"quoted\"") {
		t.Fatalf("the section: %q", section)
	}
}
