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
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// contentsSession is an MCP session over notes in nested folders and of
// every kind, indexed.
func contentsSession(t *testing.T) (*apitest.Desk, *api.Service, *client) {
	t.Helper()
	d := apitest.New(t)
	d.WriteContents()
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	return d, svc, connect(t, svc)
}

// viaJSON is a value as a client decodes it.
func viaJSON(t *testing.T, v any) any {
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

// nodeOf returns the folder or file with a path in decoded contents nodes.
func nodeOf(t *testing.T, nodes []any, path string) map[string]any {
	t.Helper()
	for _, raw := range nodes {
		n := raw.(map[string]any)
		if n["path"] == path {
			return n
		}
		if n["type"] == "folder" && strings.HasPrefix(path, n["path"].(string)+"/") {
			return nodeOf(t, n["children"].([]any), path)
		}
	}
	t.Fatalf("no node %q", path)
	return nil
}

// validate checks a decoded value against a JSON Schema, for the keywords
// the catalog uses: type, properties, required, additionalProperties false,
// items, enum, anyOf, oneOf, and a $ref into the $defs of root. It returns
// what is wrong, or "".
func validate(root, schema map[string]any, v any, where string) string {
	if ref, ok := schema["$ref"].(string); ok {
		name, found := strings.CutPrefix(ref, "#/$defs/")
		defs, _ := root["$defs"].(map[string]any)
		target, ok := defs[name].(map[string]any)
		if !found || !ok {
			return where + ": the reference " + ref + " names nothing"
		}
		return validate(root, target, v, where)
	}
	for _, key := range []string{"oneOf", "anyOf"} {
		options, ok := schema[key].([]any)
		if !ok {
			continue
		}
		matched, first := 0, ""
		for _, o := range options {
			problem := validate(root, o.(map[string]any), v, where)
			if problem == "" {
				matched++
			} else if first == "" {
				first = problem
			}
		}
		if matched == 0 || (key == "oneOf" && matched != 1) {
			return fmt.Sprintf("%s: %d of the %s schemas match (%s)", where, matched, key, first)
		}
	}
	if enum, ok := schema["enum"].([]any); ok {
		found := false
		for _, e := range enum {
			found = found || reflect.DeepEqual(e, v)
		}
		if !found {
			return fmt.Sprintf("%s: %v is not one of %v", where, v, enum)
		}
	}
	switch schema["type"] {
	case nil:
	case "object":
		obj, ok := v.(map[string]any)
		if !ok {
			return fmt.Sprintf("%s: %T is not an object", where, v)
		}
		props, _ := schema["properties"].(map[string]any)
		required, _ := schema["required"].([]any)
		for _, r := range required {
			if _, has := obj[r.(string)]; !has {
				return where + ": the required " + r.(string) + " is missing"
			}
		}
		for key, value := range obj {
			prop, known := props[key].(map[string]any)
			if !known {
				if schema["additionalProperties"] == false {
					return where + ": " + key + " is not a property"
				}
				continue
			}
			if problem := validate(root, prop, value, where+"."+key); problem != "" {
				return problem
			}
		}
	case "array":
		list, ok := v.([]any)
		if !ok {
			return fmt.Sprintf("%s: %T is not an array", where, v)
		}
		if items, ok := schema["items"].(map[string]any); ok {
			for i, item := range list {
				if problem := validate(root, items, item, fmt.Sprintf("%s[%d]", where, i)); problem != "" {
					return problem
				}
			}
		}
	case "string":
		if _, ok := v.(string); !ok {
			return fmt.Sprintf("%s: %T is not a string", where, v)
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			return fmt.Sprintf("%s: %T is not a boolean", where, v)
		}
	case "integer":
		if n, ok := v.(float64); !ok || n != float64(int64(n)) {
			return fmt.Sprintf("%s: %v is not an integer", where, v)
		}
	case "number":
		if _, ok := v.(float64); !ok {
			return fmt.Sprintf("%s: %T is not a number", where, v)
		}
	case "null":
		if v != nil {
			return fmt.Sprintf("%s: %T is not null", where, v)
		}
	default:
		return fmt.Sprintf("%s: the schema has the type %v", where, schema["type"])
	}
	return ""
}

func sortedKeys(m map[string]any) string {
	var out []string
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return strings.Join(out, " ")
}

// logged waits for the log of a session to hold every one of the lines: the
// server writes the line of a call after it has answered it.
func logged(t *testing.T, c *client, wants ...string) string {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		log, missing := c.log.String(), ""
		for _, want := range wants {
			if !strings.Contains(log, want) {
				missing = want
			}
		}
		if missing == "" {
			return log
		}
		if time.Now().After(deadline) {
			t.Fatalf("the log has no %q:\n%s", missing, log)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

// contents-api-mcp 2.1: contents is listed right after workspaces, takes an
// optional workspace and nothing else, is annotated as a local read, and
// declares the document and a recursive node: a folder, a file, or a section.
func TestContentsToolSchema(t *testing.T) {
	d, _, c := contentsSession(t)
	var entry map[string]any
	list := c.result("tools/list", nil)["tools"].([]any)
	for i, item := range list {
		if tool := item.(map[string]any); tool["name"] == "contents" {
			entry = tool
			if i != 1 || list[0].(map[string]any)["name"] != "workspaces" || list[2].(map[string]any)["name"] != "search" {
				t.Fatalf("contents is tool %d of the catalog", i+1)
			}
		}
	}
	if entry == nil || len(list) != 17 {
		t.Fatalf("%d tools, contents %v", len(list), entry != nil)
	}
	for _, say := range []string{"folders", "files", "sections", "Markdown", "file: filter", "folder: filter", "section: filter", "opens no model", "sends nothing"} {
		if !strings.Contains(entry["description"].(string), say) {
			t.Errorf("the description does not say %q: %s", say, entry["description"])
		}
	}
	if !reflect.DeepEqual(entry["annotations"], map[string]any{"readOnlyHint": true, "idempotentHint": true, "destructiveHint": false, "openWorldHint": false}) {
		t.Fatalf("annotations: %v", entry["annotations"])
	}

	// The input: an object with an optional workspace, and nothing else.
	in := entry["inputSchema"].(map[string]any)
	inProps := in["properties"].(map[string]any)
	if in["type"] != "object" || in["additionalProperties"] != false || sortedKeys(inProps) != "workspace" || len(in["required"].([]any)) != 0 ||
		inProps["workspace"].(map[string]any)["type"] != "string" {
		t.Fatalf("input schema: %v", in)
	}
	for args, want := range map[string]bool{
		`{}`: true, `{"workspace":"default"}`: true, `{"workspace":7}`: false, `{"folder":"/tmp"}`: false, `{"workspace":"default","depth":1}`: false,
	} {
		var v any
		json.Unmarshal([]byte(args), &v)
		if problem := validate(in, in, v, "arguments"); (problem == "") != want {
			t.Errorf("arguments %s: %q", args, problem)
		}
	}

	// The output: the seven keys of the document, all required, and the
	// three kinds of node, each with its own keys, all required.
	out := entry["outputSchema"].(map[string]any)
	if out["type"] != "object" || sortedKeys(out["properties"].(map[string]any)) != "command error folder nodes ok version workspace" ||
		len(out["required"].([]any)) != 7 {
		t.Fatalf("output schema: %v", out)
	}
	outProps := out["properties"].(map[string]any)
	for key, typ := range map[string]string{"version": "integer", "command": "string", "ok": "boolean", "workspace": "string", "folder": "string",
		"nodes": "array", "error": "string"} {
		if outProps[key].(map[string]any)["type"] != typ {
			t.Errorf("%s: %v, want %s", key, outProps[key], typ)
		}
	}
	nodeRef := map[string]any{"$ref": "#/$defs/node"}
	if !reflect.DeepEqual(outProps["nodes"].(map[string]any)["items"], nodeRef) {
		t.Fatalf("nodes: %v", outProps["nodes"])
	}
	defs := out["$defs"].(map[string]any)
	if sortedKeys(defs) != "file folder node section" {
		t.Fatalf("$defs: %s", sortedKeys(defs))
	}
	if !reflect.DeepEqual(defs["node"].(map[string]any)["oneOf"], []any{map[string]any{"$ref": "#/$defs/folder"},
		map[string]any{"$ref": "#/$defs/file"}, map[string]any{"$ref": "#/$defs/section"}}) {
		t.Fatalf("node: %v", defs["node"])
	}
	for name, keys := range map[string]string{
		"folder":  "children files name path sections type",
		"file":    "children kind name pages path status type",
		"section": "file first_line heading last_line name page type",
	} {
		def := defs[name].(map[string]any)
		props := def["properties"].(map[string]any)
		var required []string
		for _, r := range def["required"].([]any) {
			required = append(required, r.(string))
		}
		sort.Strings(required)
		if def["type"] != "object" || sortedKeys(props) != keys || strings.Join(required, " ") != keys ||
			!reflect.DeepEqual(props["type"].(map[string]any)["enum"], []any{name}) {
			t.Fatalf("%s: %v", name, def)
		}
		for key, prop := range props {
			if p := prop.(map[string]any); p["type"] == nil || p["description"] == "" || p["description"] == nil {
				t.Errorf("%s.%s: %v", name, key, p)
			}
		}
		// The children of a folder and of a file are nodes again; a section
		// has none.
		children, has := props["children"].(map[string]any)
		if has != (name != "section") || (has && (children["type"] != "array" || !reflect.DeepEqual(children["items"], nodeRef))) {
			t.Fatalf("%s.children: %v", name, children)
		}
	}

	// What the tool returns is what its schema describes, and the schema
	// tells a document that is not one apart.
	r := c.ok("contents", nil)
	if problem := validate(out, out, any(r.structured), "contents"); problem != "" {
		t.Fatalf("the result does not match the output schema: %s", problem)
	}
	broken := func(change func(doc map[string]any)) string {
		doc := viaJSON(t, r.structured).(map[string]any)
		change(doc)
		return validate(out, out, any(doc), "contents")
	}
	plan := func(doc map[string]any) map[string]any {
		return nodeOf(t, doc["nodes"].([]any), "projects/alpha/plan.md")
	}
	for what, change := range map[string]func(map[string]any){
		"nodes that are null":           func(doc map[string]any) { doc["nodes"] = nil },
		"no error key":                  func(doc map[string]any) { delete(doc, "error") },
		"children that are null":        func(doc map[string]any) { plan(doc)["children"] = nil },
		"a file without a status":       func(doc map[string]any) { delete(plan(doc), "status") },
		"a node of an unknown type":     func(doc map[string]any) { plan(doc)["type"] = "link" },
		"a section without its file":    func(doc map[string]any) { delete(plan(doc)["children"].([]any)[0].(map[string]any), "file") },
		"a line that is not a number":   func(doc map[string]any) { plan(doc)["children"].([]any)[0].(map[string]any)["first_line"] = "1" },
		"a folder whose count is text":  func(doc map[string]any) { nodeOf(t, doc["nodes"].([]any), "projects")["files"] = "2" },
		"a node that is not an object":  func(doc map[string]any) { doc["nodes"] = append(doc["nodes"].([]any), "x") },
		"a deep child that is not one":  func(doc map[string]any) { n := plan(doc); n["children"] = append(n["children"].([]any), 7) },
		"a version that is not a whole": func(doc map[string]any) { doc["version"] = 1.5 },
	} {
		if broken(change) == "" {
			t.Errorf("the output schema accepts %s", what)
		}
	}
	if broken(func(map[string]any) {}) != "" {
		t.Fatal("the copy of the result does not match the schema")
	}
	_ = d
}

// contents-api-mcp 2.1: the tool returns the service's document as
// structured content, and that document as compact JSON for its text.
func TestContentsTool(t *testing.T) {
	d, svc, c := contentsSession(t)
	before := apitest.Tree(t, d.Base)
	r := c.ok("contents", nil)
	if r.raw["isError"] != false {
		t.Fatalf("isError: %v", r.raw["isError"])
	}
	doc := r.structured
	if sortedKeys(doc) != "command error folder nodes ok version workspace" || doc["version"] != 1.0 || doc["command"] != "contents" ||
		doc["ok"] != true || doc["workspace"] != "default" || doc["folder"] != d.Notes || doc["error"] != "" {
		t.Fatalf("document: %v", doc)
	}
	// The same read through the core is the same document, and the text is
	// that document on one line.
	direct, _, fail := svc.Contents(t.Context(), api.WorkspaceRequest{})
	if fail != nil || !reflect.DeepEqual(viaJSON(t, direct), any(doc)) {
		t.Fatalf("MCP differs from the core (%v):\n%v", fail, doc)
	}
	compact, _ := json.Marshal(direct)
	if r.text != string(compact) || strings.Contains(r.text, "\n") {
		t.Fatalf("the text is not the compact document:\n%s\n%s", r.text, compact)
	}
	var again map[string]any
	if err := json.Unmarshal([]byte(r.text), &again); err != nil || !reflect.DeepEqual(again, doc) {
		t.Fatalf("the text does not decode to the structured content: %v", err)
	}

	nodes := doc["nodes"].([]any)
	projects := nodeOf(t, nodes, "projects")
	if projects["type"] != "folder" || projects["files"] != 2.0 || projects["sections"] != 4.0 || len(projects["children"].([]any)) != 2 {
		t.Fatalf("projects: %v", projects)
	}
	plan := nodeOf(t, nodes, "projects/alpha/plan.md")
	sections := plan["children"].([]any)
	if plan["kind"] != "markdown" || plan["status"] != "ok" || len(sections) != 3 ||
		!reflect.DeepEqual(sections[1], map[string]any{"type": "section", "name": "Alpha", "file": "projects/alpha/plan.md", "heading": "Alpha",
			"first_line": 3.0, "last_line": 6.0, "page": 0.0}) {
		t.Fatalf("plan: %v", plan)
	}
	for path, kind := range map[string]string{"Archive/old.txt": "text", "page.html": "html", "report.docx": "docx", "book.epub": "epub"} {
		n := nodeOf(t, nodes, path)
		if children, isList := n["children"].([]any); n["kind"] != kind || !isList || len(children) != 0 {
			t.Fatalf("%s: %v", path, n)
		}
	}
	if strings.Contains(r.text, "null") || !strings.Contains(r.text, `"children":[]`) {
		t.Fatalf("text: %s", r.text)
	}
	// A workspace may be named; an empty name is none.
	if r = c.ok("contents", map[string]any{"workspace": "DEFAULT"}); r.structured["workspace"] != "default" {
		t.Fatalf("a named workspace: %v", r.structured["workspace"])
	}
	if r = c.ok("contents", map[string]any{"workspace": ""}); r.structured["workspace"] != "default" {
		t.Fatalf("an empty name: %v", r.structured["workspace"])
	}
	c.raw(`{"jsonrpc":"2.0","id":"n","method":"tools/call","params":{"name":"contents","arguments":null}}`)
	if res, _ := c.read()["result"].(map[string]any); res == nil || res["isError"] != false {
		t.Fatalf("null arguments: %v", res)
	}

	// Arguments the tool does not take are a tool error, and nothing is read.
	reads := 0
	svc.SetReadingForTest(func() { reads++ })
	c.fails("contents", map[string]any{"folder": d.Notes}, "folder")
	c.fails("contents", map[string]any{"workspace": "default", "depth": 1}, "depth")
	c.fails("contents", map[string]any{"path": "projects"}, "path")
	c.fails("contents", map[string]any{"workspace": []string{"default"}}, "workspace")
	if reads != 0 {
		t.Fatalf("%d refused calls read an index", reads)
	}
	if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("a contents call changed something:\n%v\n%v", before, after)
	}
	// The log names the tool and how it ended, and nothing of the tree.
	// The server writes the line of a call after it answers it: wait for the
	// lines of the four refused calls before the log is searched.
	log := logged(t, c, "idxr: mcp contents ok ", "idxr: mcp contents bad_request ")
	for deadline := time.Now().Add(10 * time.Second); strings.Count(log, "idxr: mcp contents bad_request ") < 4; log = c.log.String() {
		if time.Now().After(deadline) {
			t.Fatalf("the log:\n%s", log)
		}
		time.Sleep(2 * time.Millisecond)
	}
	for _, forbidden := range []string{"plan.md", "projects", "Alpha", "Pricing", d.Notes} {
		if strings.Contains(log, forbidden) {
			t.Fatalf("the log holds %q:\n%s", forbidden, log)
		}
	}
}

// contents-api-mcp 2.1: an index that holds no file is a result with an
// empty list.
func TestContentsToolOfAnEmptyIndex(t *testing.T) {
	d := apitest.New(t)
	for _, name := range []string{"pricing.md", "garden.md"} {
		if err := os.Remove(filepath.Join(d.Notes, name)); err != nil {
			t.Fatal(err)
		}
	}
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	c := connect(t, svc)
	r := c.ok("contents", nil)
	nodes, isList := r.structured["nodes"].([]any)
	folder, _ := json.Marshal(d.Notes)
	if r.structured["ok"] != true || r.structured["error"] != "" || !isList || len(nodes) != 0 ||
		r.text != `{"version":1,"command":"contents","ok":true,"workspace":"default","folder":`+string(folder)+`,"nodes":[],"error":""}` {
		t.Fatalf("an empty index: %s", r.text)
	}
}

// contents-api-mcp 2.1: the workspace is the one named, the one the server
// was started with, or the active one.
func TestContentsToolWorkspace(t *testing.T) {
	d := apitest.New(t)
	work, addWork := d.AddWorkspace("work", "# Budget\n\nThe quarterly budget review is on the first Monday of the month.\n")
	d.Configure(addWork)
	opts := d.Options()
	opts.Workspace = "work"
	svc := api.New(opts)
	defer svc.Close()
	d.Index(svc, "")
	d.Index(svc, "default")
	configBefore, err := os.ReadFile(d.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	c := connect(t, svc)
	r := c.ok("contents", nil)
	if nodes := r.structured["nodes"].([]any); r.structured["workspace"] != "work" || r.structured["folder"] != work || len(nodes) != 1 ||
		nodes[0].(map[string]any)["path"] != "note.md" {
		t.Fatalf("the server's workspace: %v", r.structured)
	}
	r = c.ok("contents", map[string]any{"workspace": "default"})
	if r.structured["workspace"] != "default" || r.structured["folder"] != d.Notes || len(r.structured["nodes"].([]any)) != 2 {
		t.Fatalf("a named workspace: %v", r.structured)
	}
	if after, err := os.ReadFile(d.ConfigPath); err != nil || string(after) != string(configBefore) {
		t.Fatalf("the configuration was changed: %v", err)
	}
}

// contents-api-mcp 2.1: every failure HTTP answers with an error is a tool
// error that names the cause, with no structured content, and none writes.
func TestContentsToolErrors(t *testing.T) {
	refused := func(t *testing.T, d *apitest.Desk, c *client, args any, says ...string) {
		t.Helper()
		before := apitest.Tree(t, d.Base)
		r := c.fails("contents", args, says[0])
		for _, say := range says[1:] {
			if !strings.Contains(r.text, say) {
				t.Fatalf("the error does not say %q: %s", say, r.text)
			}
		}
		if r.raw["isError"] != true || r.raw["structuredContent"] != nil {
			t.Fatalf("a tool error: %v", r.raw)
		}
		for _, secret := range []string{"twenty dollars", "Tomatoes", "sk-secret", "\x1b", `"nodes"`} {
			if strings.Contains(r.text, secret) {
				t.Fatalf("the error holds %q: %s", secret, r.text)
			}
		}
		if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
			t.Fatalf("a refused call changed something:\n%v\n%v", before, after)
		}
	}
	bare := func(t *testing.T) (*apitest.Desk, *client) {
		t.Helper()
		d := apitest.New(t)
		d.Configure(nil)
		return d, connect(t, d.Service())
	}

	t.Run("no index", func(t *testing.T) {
		d, c := bare(t)
		refused(t, d, c, nil, "has no index", "default")
		if _, err := os.Stat(d.Cache); !os.IsNotExist(err) {
			t.Fatalf("a call created the cache: %v", err)
		}
		logged(t, c, "idxr: mcp contents no_index ")
	})
	t.Run("an unfilled index", func(t *testing.T) {
		d, c := bare(t)
		file := d.IndexFile(d.Notes)
		if err := os.MkdirAll(filepath.Dir(file), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(file, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		refused(t, d, c, nil, "has no index")
		if err := os.Remove(file); err != nil {
			t.Fatal(err)
		}
		unfilled, err := index.Open(file)
		if err != nil {
			t.Fatal(err)
		}
		unfilled.Close()
		refused(t, d, c, nil, "has no index")
	})
	t.Run("an older schema", func(t *testing.T) {
		d, _, c := session(t, nil)
		d.RawIndex(d.Notes, `UPDATE meta SET value = '3' WHERE key = 'schema_version'`)
		refused(t, d, c, nil, "another version of idxr", "idxr index")
	})
	t.Run("a pending write-ahead log", func(t *testing.T) {
		d, _, c := session(t, nil)
		if err := os.WriteFile(d.IndexFile(d.Notes)+"-wal", []byte("pending"), 0o600); err != nil {
			t.Fatal(err)
		}
		refused(t, d, c, nil, "write-ahead log pending")
		logged(t, c, "idxr: mcp contents conflict ")
	})
	t.Run("a newer schema", func(t *testing.T) {
		d, _, c := session(t, nil)
		d.RawIndex(d.Notes, `UPDATE meta SET value = '999' WHERE key = 'schema_version'`)
		refused(t, d, c, nil, "newer build")
	})
	t.Run("an index written while it is read", func(t *testing.T) {
		d, svc, c := session(t, nil)
		file := d.IndexFile(d.Notes)
		svc.SetReadingForTest(func() {
			later := time.Now().Add(time.Hour)
			if err := os.Chtimes(file, later, later); err != nil {
				t.Error(err)
			}
		})
		r := c.fails("contents", nil, "while it was read")
		if r.raw["structuredContent"] != nil || !strings.Contains(r.text, "Try again") {
			t.Fatalf("a conflict: %v", r.raw)
		}
	})
	t.Run("an unknown workspace", func(t *testing.T) {
		d, _, c := session(t, nil)
		refused(t, d, c, map[string]any{"workspace": "nowhere"}, "no workspace named", "nowhere")
		// The name is the caller's: it is cleaned and cut before it is said.
		r := c.fails("contents", map[string]any{"workspace": "\x1b[2J\n" + strings.Repeat("x", 500)}, "no workspace named")
		if strings.ContainsAny(r.text, "\x1b\n") || len(r.text) > 300 {
			t.Fatalf("a hostile name: %q", r.text)
		}
		refused(t, d, c, map[string]any{"workspace": d.Notes}, "no workspace named")
		d.Configure(func(c *config.Config) { c.Workspaces[0].Folder = d.Base })
		refused(t, d, c, nil, "cannot be used")
		if err := os.Remove(d.ConfigPath); err != nil {
			t.Fatal(err)
		}
		refused(t, d, c, nil, "no configuration")
	})
	t.Run("an unreadable index", func(t *testing.T) {
		d, _, c := session(t, nil)
		d.RawIndex(d.Notes, `PRAGMA foreign_keys = OFF`, `DROP TABLE chunk_sections`)
		refused(t, d, c, nil, "cannot be read")
		logged(t, c, "idxr: mcp contents internal ")
	})
}

// contents-api-mcp 2.1: a remote configuration that was not confirmed does
// not stop the tool, and nothing is sent.
func TestContentsToolWithoutEgress(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	d := apitest.New(t)
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	d.Configure(func(c *config.Config) { apitest.RemoteChat(srv)(c); apitest.HybridRemote(srv)(c) })
	d.Secrets.Value = "sk-secret-0123456789abcdef"
	c := connect(t, svc)
	c.fails("search", map[string]any{"question": "pricing"}, "Run idxr --setup in a terminal")
	before := apitest.Tree(t, d.Base)
	r := c.ok("contents", nil)
	if r.structured["ok"] != true || len(r.structured["nodes"].([]any)) != 2 || strings.Contains(r.text, "sk-secret") || strings.Contains(r.text, srv.URL) {
		t.Fatalf("contents: %s", r.text)
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint: %+v", n, srv.Requests())
	}
	if after := apitest.Tree(t, d.Base); fmt.Sprint(after) != fmt.Sprint(before) {
		t.Fatalf("the call changed something:\n%v\n%v", before, after)
	}
}

// contents-api-mcp 2.1: a name in the index cannot write to a terminal or
// break a message. The line the server writes holds no raw control
// character, and a client reads the exact path back from both forms.
func TestContentsToolNamesAreClean(t *testing.T) {
	d := apitest.New(t)
	evil := "evil\x1b]0;title\x07\x1b[2J\nna\"me\u202e\\.md"
	if err := os.WriteFile(filepath.Join(d.Notes, evil), []byte("# Evil \x1b[31mheading \u2028 \"quoted\"\n\nA note whose name and heading carry escape sequences, long enough to index.\n"), 0o644); err != nil {
		t.Skip(err)
	}
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	c := connect(t, svc)
	r := c.ok("contents", nil)
	c.mu.Lock()
	lines := append([]string(nil), c.lines...)
	c.mu.Unlock()
	if len(lines) != 1 || strings.ContainsAny(lines[0], "\x1b\x07\u202e\u2028\n\r") {
		t.Fatalf("the server wrote %d lines, or a raw control character: %q", len(lines), lines)
	}
	file := nodeOf(t, r.structured["nodes"].([]any), evil)
	if file["name"] != evil || file["children"].([]any)[0].(map[string]any)["file"] != evil {
		t.Fatalf("the file: %q", file)
	}
	var fromText map[string]any
	if err := json.Unmarshal([]byte(r.text), &fromText); err != nil || !reflect.DeepEqual(fromText, r.structured) {
		t.Fatalf("the text does not decode to the structured content: %v", err)
	}
}
