package api_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/contents"
	"idxr/internal/conversation"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// contentsDesk is a desk whose notes have nested folders and a file of every
// kind, configured and indexed.
func contentsDesk(t *testing.T, fn func(*config.Config)) (*apitest.Desk, *api.Service) {
	t.Helper()
	d := apitest.New(t)
	d.WriteContents()
	scan, err := os.ReadFile("../../testdata/notes/scan.pdf")
	if err != nil {
		t.Fatal(err)
	}
	d.Write(d.Notes, "scan.pdf", string(scan))
	d.Configure(fn)
	svc := d.Service()
	d.Index(svc, "")
	return d, svc
}

// decoded is a document as a client reads it.
func decoded(t *testing.T, v any) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(text(t, v)), &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// nodeAt finds the folder or file with a path in the nodes of a decoded
// contents document.
func nodeAt(t *testing.T, nodes []any, path string) map[string]any {
	t.Helper()
	for _, raw := range nodes {
		n := raw.(map[string]any)
		if n["path"] == path {
			return n
		}
		if n["type"] == "folder" && strings.HasPrefix(path, n["path"].(string)+"/") {
			return nodeAt(t, n["children"].([]any), path)
		}
	}
	t.Fatalf("no node %q", path)
	return nil
}

// checkNodes walks a decoded tree and fails the test unless every node has
// exactly the keys of its type and every children is a list.
func checkNodes(t *testing.T, nodes any, where string) (files, sections int) {
	t.Helper()
	list, ok := nodes.([]any)
	if !ok {
		t.Fatalf("%s: the nodes are %T, not a list", where, nodes)
	}
	want := map[string]string{
		"folder":  "children files name path sections type",
		"file":    "children kind name pages path status type",
		"section": "file first_line heading last_line name page type",
	}
	for _, raw := range list {
		n, ok := raw.(map[string]any)
		if !ok {
			t.Fatalf("%s: a node is %T", where, raw)
		}
		kind, _ := n["type"].(string)
		if got := keys(t, n); got != want[kind] || want[kind] == "" {
			t.Fatalf("%s: a %q node has the keys %q", where, kind, got)
		}
		name, _ := n["name"].(string)
		switch kind {
		case "folder":
			f, s := checkNodes(t, n["children"], where+"/"+name)
			if n["files"] != float64(f) || n["sections"] != float64(s) || f == 0 {
				t.Fatalf("%s/%s counts %v files and %v sections; it holds %d and %d", where, name, n["files"], n["sections"], f, s)
			}
			for _, c := range n["children"].([]any) {
				if c.(map[string]any)["type"] == "section" {
					t.Fatalf("%s/%s: a folder holds a section", where, name)
				}
			}
			files, sections = files+f, sections+s
		case "file":
			children, ok := n["children"].([]any)
			if !ok {
				t.Fatalf("%s/%s: children is %T, not a list", where, name, n["children"])
			}
			for _, c := range children {
				sec := c.(map[string]any)
				if sec["type"] != "section" || sec["file"] != n["path"] || n["kind"] != "markdown" {
					t.Fatalf("%s/%s: a %v file holds %v", where, name, n["kind"], sec)
				}
			}
			checkNodes(t, n["children"], where+"/"+name)
			files, sections = files+1, sections+len(children)
		}
	}
	return files, sections
}

// contents-api-mcp 1.1: the document of a workspace, with the keys and the
// tree of idxr contents --json, read without writing anything.
func TestContentsDocument(t *testing.T) {
	d, svc := contentsDesk(t, nil)
	var (
		doc  api.ContentsDocument
		name string
		fail *api.Error
	)
	unchanged(t, "a contents read", func() { doc, name, fail = svc.Contents(bg, api.WorkspaceRequest{}) }, d.Base)
	if fail != nil || name != "default" {
		t.Fatalf("contents: %v (%s)", fail, name)
	}
	if doc.Version != 1 || doc.Command != "contents" || !doc.OK || doc.Workspace != "default" || doc.Folder != d.Notes || doc.Error != "" {
		t.Fatalf("document: %s", text(t, doc))
	}
	if got := keys(t, doc); got != "command error folder nodes ok version workspace" {
		t.Fatalf("keys: %s", got)
	}
	// The keys are written in the order the command writes them.
	if got := text(t, doc); !strings.HasPrefix(got, `{"version":1,"command":"contents","ok":true,"workspace":"default","folder":"`) ||
		!strings.HasSuffix(got, `],"error":""}`) {
		t.Fatalf("document: %s", got)
	}

	// The nodes are what the command builds from the same outline.
	store, err := index.OpenReadOnly(d.IndexFile(d.Notes))
	if err != nil {
		t.Fatal(err)
	}
	outline, err := store.Outline(bg)
	store.Close()
	if err != nil {
		t.Fatal(err)
	}
	if want := contents.Build(outline).Document(); !reflect.DeepEqual(doc.Nodes, want) {
		t.Fatalf("nodes:\n got %s\nwant %s", text(t, doc.Nodes), text(t, want))
	}

	got := decoded(t, doc)
	nodes := got["nodes"].([]any)
	if files, sections := checkNodes(t, nodes, ""); files != 9 || sections != 6 {
		t.Fatalf("the tree holds %d files and %d sections", files, sections)
	}
	// Folders first, then files, each by name without case.
	var order []string
	for _, n := range nodes {
		order = append(order, n.(map[string]any)["name"].(string))
	}
	if strings.Join(order, " ") != "Archive projects book.epub garden.md page.html pricing.md report.docx scan.pdf" {
		t.Fatalf("order: %v", order)
	}
	projects := nodeAt(t, nodes, "projects")
	if !reflect.DeepEqual(projects, map[string]any{"type": "folder", "name": "projects", "path": "projects", "files": 2.0, "sections": 4.0,
		"children": projects["children"]}) || len(projects["children"].([]any)) != 2 {
		t.Fatalf("projects: %v", projects)
	}
	if alpha := nodeAt(t, nodes, "projects/alpha"); alpha["name"] != "alpha" || alpha["files"] != 1.0 || alpha["sections"] != 3.0 {
		t.Fatalf("alpha: %v", alpha)
	}
	// A Markdown file lists its sections in file order, by heading path, with
	// their lines; the text before the first heading has no heading.
	plan := nodeAt(t, nodes, "projects/alpha/plan.md")
	wantPlan := map[string]any{"type": "file", "name": "plan.md", "path": "projects/alpha/plan.md", "kind": "markdown", "status": "ok", "pages": 0.0,
		"children": []any{
			map[string]any{"type": "section", "name": "(no heading)", "file": "projects/alpha/plan.md", "heading": "", "first_line": 1.0, "last_line": 2.0, "page": 0.0},
			map[string]any{"type": "section", "name": "Alpha", "file": "projects/alpha/plan.md", "heading": "Alpha", "first_line": 3.0, "last_line": 6.0, "page": 0.0},
			map[string]any{"type": "section", "name": "Alpha / Pricing", "file": "projects/alpha/plan.md", "heading": "Alpha / Pricing", "first_line": 7.0, "last_line": 9.0, "page": 0.0},
		}}
	if !reflect.DeepEqual(plan, wantPlan) {
		t.Fatalf("plan:\n got %v\nwant %v", plan, wantPlan)
	}
	// Every other kind is a file node with no section, and its children are
	// a list all the same.
	for path, kind := range map[string]string{"Archive/old.txt": "text", "page.html": "html", "report.docx": "docx", "book.epub": "epub", "scan.pdf": "pdf"} {
		n := nodeAt(t, nodes, path)
		if n["type"] != "file" || n["kind"] != kind || n["status"] == "" || len(n["children"].([]any)) != 0 {
			t.Fatalf("%s: %v", path, n)
		}
		if _, isNumber := n["pages"].(float64); !isNumber {
			t.Fatalf("%s: pages %v", path, n["pages"])
		}
	}
	if raw := text(t, doc); strings.Contains(raw, "null") || !strings.Contains(raw, `"path":"scan.pdf","kind":"pdf"`) ||
		!strings.Contains(raw, `"name":"old.txt","path":"Archive/old.txt","kind":"text","status":"ok","pages":0,"children":[]`) {
		t.Fatalf("document: %s", raw)
	}
	// The tree holds names and locators, and no text of a passage.
	for _, passage := range []string{"twenty dollars", "ten dollars", "lighthouse", "sourdough", "harvest"} {
		if strings.Contains(text(t, doc), passage) {
			t.Fatalf("the document holds the passage text %q", passage)
		}
	}
	// A read is the same document every time.
	again, _, fail := svc.Contents(bg, api.WorkspaceRequest{})
	if fail != nil || text(t, again) != text(t, doc) {
		t.Fatalf("a second read differs: %v", fail)
	}
}

// contents-api-mcp 1.1: an index that holds no file is a document with an
// empty list, not a failure.
func TestContentsOfAnEmptyIndex(t *testing.T) {
	d := apitest.New(t)
	for _, name := range []string{"pricing.md", "garden.md"} {
		if err := os.Remove(filepath.Join(d.Notes, name)); err != nil {
			t.Fatal(err)
		}
	}
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	doc, name, fail := svc.Contents(bg, api.WorkspaceRequest{})
	if fail != nil || name != "default" || doc.Nodes == nil {
		t.Fatalf("contents: %+v %v", doc, fail)
	}
	folder, _ := json.Marshal(d.Notes)
	if got, want := text(t, doc), `{"version":1,"command":"contents","ok":true,"workspace":"default","folder":`+string(folder)+`,"nodes":[],"error":""}`; got != want {
		t.Fatalf("document:\n got %s\nwant %s", got, want)
	}
}

// contents-api-mcp 1.1: the workspace is the one named, else the one the
// server was started with, else the active one; nothing is saved.
func TestContentsWorkspaceSelection(t *testing.T) {
	d := apitest.New(t)
	work, addWork := d.AddWorkspace("work", "# Budget\n\nThe quarterly budget review is on the first Monday of the month.\n")
	d.Configure(addWork)
	svc := d.Service()
	d.Index(svc, "")
	d.Index(svc, "work")
	before, err := os.ReadFile(d.ConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	top := func(doc api.ContentsDocument) string {
		var names []string
		for _, n := range decoded(t, doc)["nodes"].([]any) {
			names = append(names, n.(map[string]any)["name"].(string))
		}
		return strings.Join(names, " ")
	}
	read := func(svc *api.Service, workspace string) (api.ContentsDocument, string) {
		t.Helper()
		doc, name, fail := svc.Contents(bg, api.WorkspaceRequest{Workspace: workspace})
		if fail != nil {
			t.Fatalf("contents of %q: %v", workspace, fail)
		}
		return doc, name
	}
	if doc, name := read(svc, ""); name != "default" || doc.Workspace != "default" || doc.Folder != d.Notes || top(doc) != "garden.md pricing.md" {
		t.Fatalf("the active workspace: %s %s", name, text(t, doc))
	}
	if doc, name := read(svc, "work"); name != "work" || doc.Workspace != "work" || doc.Folder != work || top(doc) != "note.md" {
		t.Fatalf("a named workspace: %s %s", name, text(t, doc))
	}
	// The name is found whatever its case, and reported as it is stored.
	if doc, name := read(svc, " WORK "); name != "work" || doc.Workspace != "work" {
		t.Fatalf("a name in another case: %s %s", name, doc.Workspace)
	}
	// A server started with a workspace uses it; a request may name another.
	opts := d.Options()
	opts.Workspace = "work"
	started := api.New(opts)
	defer started.Close()
	if doc, name := read(started, ""); name != "work" || doc.Workspace != "work" || doc.Folder != work || top(doc) != "note.md" {
		t.Fatalf("the server's workspace: %s %s", name, text(t, doc))
	}
	if doc, _ := read(started, "default"); doc.Workspace != "default" || top(doc) != "garden.md pricing.md" {
		t.Fatalf("another workspace: %s", text(t, doc))
	}
	// The two variables that choose what a run is about are not read.
	d.Environ["IDXR_FOLDER"] = work
	d.Environ["IDXR_WORKSPACE"] = "work"
	if doc, _ := read(svc, ""); doc.Workspace != "default" || doc.Folder != d.Notes {
		t.Fatalf("with IDXR_FOLDER and IDXR_WORKSPACE set: %s", text(t, doc))
	}
	delete(d.Environ, "IDXR_FOLDER")
	delete(d.Environ, "IDXR_WORKSPACE")

	// A workspace that is not configured is not found, and the name, which
	// is the caller's text, is cleaned and cut before it is shown.
	_, name, fail := svc.Contents(bg, api.WorkspaceRequest{Workspace: "nowhere"})
	wantCode(t, "an unknown workspace", fail, api.CodeNotFound)
	if fail.Status() != 404 || fail.Details["workspace"] != "nowhere" || name != "" {
		t.Fatalf("an unknown workspace: %d %v %q", fail.Status(), fail.Details, name)
	}
	_, _, fail = svc.Contents(bg, api.WorkspaceRequest{Workspace: strings.Repeat("x", 500) + "\x1b[2J\n"})
	wantCode(t, "a hostile workspace name", fail, api.CodeNotFound)
	if strings.ContainsAny(fail.Message+text(t, fail.Document()), "\x1b\n") || len(fail.Message) > 300 {
		t.Fatalf("message: %q", fail.Message)
	}
	// A path is not a workspace: no folder is read because a request names it.
	for _, path := range []string{work, d.Notes, "../work", "/"} {
		_, _, fail = svc.Contents(bg, api.WorkspaceRequest{Workspace: path})
		wantCode(t, "the folder "+path+" as a workspace", fail, api.CodeNotFound)
	}
	if after, err := os.ReadFile(d.ConfigPath); err != nil || string(after) != string(before) {
		t.Fatalf("the configuration was changed: %v", err)
	}
}

// noLeak fails the test when an error names a passage, a key, or a character
// a terminal acts on.
func noLeak(t *testing.T, what string, fail *api.Error) {
	t.Helper()
	said := fail.Message + text(t, fail.Document())
	for _, secret := range []string{"twenty dollars", "Tomatoes", "sk-secret", "\x1b"} {
		if strings.Contains(said, secret) {
			t.Fatalf("%s: the error holds %q: %s", what, secret, said)
		}
	}
	if len(fail.Message) > 700 {
		t.Fatalf("%s: a message of %d bytes", what, len(fail.Message))
	}
}

// contents-api-mcp 1.1: an index that cannot be read is an error with the
// code of its cause, and no failure creates or changes anything.
func TestContentsIndexFailures(t *testing.T) {
	refused := func(t *testing.T, d *apitest.Desk, svc *api.Service, code string, status int, says string) {
		t.Helper()
		unchanged(t, "a refused contents read", func() {
			doc, name, fail := svc.Contents(bg, api.WorkspaceRequest{})
			wantCode(t, "contents", fail, code)
			if fail.Status() != status || !strings.Contains(fail.Message, says) || fail.Details["workspace"] != "default" || name != "default" {
				t.Fatalf("%d %s %v (%s), want %d and %q", fail.Status(), fail.Message, fail.Details, name, status, says)
			}
			// A failure carries no part of a document.
			if doc.OK || doc.Nodes != nil || doc.Workspace != "" || doc.Folder != "" {
				t.Fatalf("a failure returned the document %s", text(t, doc))
			}
			noLeak(t, "contents", fail)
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
		// An index that was opened once has its tables and no recorded folder:
		// no run has filled it.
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
		d, svc := indexed(t, nil)
		d.RawIndex(d.Notes, `UPDATE meta SET value = '3' WHERE key = 'schema_version'`)
		refused(t, d, svc, api.CodeNoIndex, 404, "another version of idxr")
		d.RawIndex(d.Notes, `UPDATE meta SET value = '1' WHERE key = 'schema_version'`)
		refused(t, d, svc, api.CodeNoIndex, 404, "another version of idxr")
		// A version that is no number is the caller's to rebuild as well, and
		// is not quoted.
		d.RawIndex(d.Notes, `UPDATE meta SET value = char(27) || '[2J twenty dollars' WHERE key = 'schema_version'`)
		refused(t, d, svc, api.CodeNoIndex, 404, "another version of idxr")
	})
	t.Run("a newer schema", func(t *testing.T) {
		d, svc := indexed(t, nil)
		d.RawIndex(d.Notes, `UPDATE meta SET value = '999' WHERE key = 'schema_version'`)
		refused(t, d, svc, api.CodeConflict, 409, "newer build")
	})
	t.Run("a pending write-ahead log", func(t *testing.T) {
		d, svc := indexed(t, nil)
		if err := os.WriteFile(d.IndexFile(d.Notes)+"-wal", []byte("pending"), 0o600); err != nil {
			t.Fatal(err)
		}
		refused(t, d, svc, api.CodeConflict, 409, "write-ahead log pending")
	})
	t.Run("a damaged table", func(t *testing.T) {
		d, svc := indexed(t, nil)
		d.RawIndex(d.Notes, `PRAGMA foreign_keys = OFF`, `DROP TABLE chunk_sections`)
		refused(t, d, svc, api.CodeInternal, 500, "cannot be read")
	})
	t.Run("a file that is not a database", func(t *testing.T) {
		d, svc := indexed(t, nil)
		if err := os.WriteFile(d.IndexFile(d.Notes), []byte(strings.Repeat("twenty dollars is not a database ", 400)), 0o600); err != nil {
			t.Fatal(err)
		}
		refused(t, d, svc, api.CodeInternal, 500, "cannot be read")
	})
	t.Run("an index that is a symbolic link", func(t *testing.T) {
		d, svc := indexed(t, nil)
		file := d.IndexFile(d.Notes)
		if err := os.Rename(file, file+".real"); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(file+".real", file); err != nil {
			t.Skip(err)
		}
		// The link is not followed: what it names is not this folder's index.
		refused(t, d, svc, api.CodeNoIndex, 404, "has no index")
	})
}

// contents-api-mcp 1.1: the read takes no lock, so a run can write the index
// while it is read. Whether the read then fails or not, it is a conflict to
// try again after, and never a tree that may be torn.
func TestContentsOfAnIndexWrittenMeanwhile(t *testing.T) {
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
		"the file was cut short": func(t *testing.T, file string) {
			if err := os.Truncate(file, 512); err != nil {
				t.Fatal(err)
			}
		},
		"the file was replaced": func(t *testing.T, file string) {
			if err := os.WriteFile(file, []byte(strings.Repeat("not a database ", 600)), 0o600); err != nil {
				t.Fatal(err)
			}
		},
		"the file was removed": func(t *testing.T, file string) {
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
		},
	} {
		t.Run(name, func(t *testing.T) {
			d, svc := indexed(t, nil)
			file := d.IndexFile(d.Notes)
			calls := 0
			svc.SetReadingForTest(func() {
				calls++
				write(t, file)
			})
			doc, workspace, fail := svc.Contents(bg, api.WorkspaceRequest{})
			wantCode(t, "contents", fail, api.CodeConflict)
			if fail.Status() != 409 || !strings.Contains(fail.Message, "while it was read") || !strings.Contains(fail.Message, "Try again") ||
				fail.Details["workspace"] != "default" || workspace != "default" || calls != 1 {
				t.Fatalf("%d %s %v (%s, %d calls)", fail.Status(), fail.Message, fail.Details, workspace, calls)
			}
			if doc.OK || doc.Nodes != nil {
				t.Fatalf("a conflict returned the document %s", text(t, doc))
			}
			noLeak(t, "contents", fail)
		})
	}

	// An index nothing wrote is read, with the seam in place.
	_, svc := indexed(t, nil)
	svc.SetReadingForTest(func() {})
	if doc, _, fail := svc.Contents(bg, api.WorkspaceRequest{}); fail != nil || len(doc.Nodes) != 2 {
		t.Fatalf("an index nothing wrote: %v", fail)
	}
}

// contents-api-mcp 1.1: a read whose context ended is the timeout, the
// cancellation, or the stopping error of every other request.
func TestContentsEndedContext(t *testing.T) {
	d, svc := indexed(t, nil)
	cancelled, cancel := context.WithCancel(bg)
	cancel()
	unchanged(t, "an ended contents read", func() {
		doc, name, fail := svc.Contents(cancelled, api.WorkspaceRequest{})
		wantCode(t, "a cancelled read", fail, api.CodeCancelled)
		if name != "default" || doc.Nodes != nil {
			t.Fatalf("a cancelled read: %s %s", name, text(t, doc))
		}
		late, stop := context.WithDeadline(bg, time.Now().Add(-time.Second))
		defer stop()
		_, _, fail = svc.Contents(late, api.WorkspaceRequest{})
		wantCode(t, "a read past its deadline", fail, api.CodeTimeout)
		if fail.Status() != 504 {
			t.Fatalf("a read past its deadline: %d", fail.Status())
		}
	}, d.Base)
	// A read the server ended because it is stopping is told so.
	svc.BeginShutdown()
	_, _, fail := svc.Contents(cancelled, api.WorkspaceRequest{})
	wantCode(t, "a read of a stopping server", fail, api.CodeInternal)
	if fail.Status() != 500 || !strings.Contains(fail.Message, "stopping") {
		t.Fatalf("a read of a stopping server: %d %s", fail.Status(), fail.Message)
	}
}

// contents-api-mcp 1.1: a workspace that is not there is not found, and a
// folder that holds idxr's own directories is a conflict; no index is read.
func TestContentsWorkspaceFailures(t *testing.T) {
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
			doc, _, fail := svc.Contents(bg, api.WorkspaceRequest{})
			wantCode(t, what, fail, api.CodeNotFound)
			if fail.Status() != 404 || !strings.Contains(fail.Message, says) || doc.Nodes != nil {
				t.Fatalf("%s: %d %s", what, fail.Status(), fail.Message)
			}
		}, d.Base)
	}
	notFound("no configuration", "no configuration")
	_, _, fail := svc.Contents(bg, api.WorkspaceRequest{Workspace: "default"})
	wantCode(t, "a named workspace with no configuration", fail, api.CodeNotFound)

	d.Configure(func(c *config.Config) { c.Workspaces, c.Active = nil, "" })
	notFound("no workspace", "holds no workspace")

	// A folder that is gone, and a folder that is a file.
	d.Configure(func(c *config.Config) { c.Workspaces[0].Folder = filepath.Join(d.Base, "home", "gone") })
	notFound("a folder that is gone", "cannot be used")
	d.Configure(func(c *config.Config) { c.Workspaces[0].Folder = filepath.Join(d.Notes, "pricing.md") })
	notFound("a folder that is a file", "cannot be used")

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
			doc, name, fail := svc.Contents(bg, api.WorkspaceRequest{})
			wantCode(t, "a folder that holds "+what, fail, api.CodeConflict)
			if fail.Status() != 409 || fail.Details["workspace"] != "default" || name != "" || doc.Nodes != nil {
				t.Fatalf("a folder that holds %s: %d %s %v", what, fail.Status(), fail.Message, fail.Details)
			}
		}, d.Base)
	}
}

// contents-api-mcp 1.1: contents is a local read. A remote configuration
// that was not confirmed does not stop it; it opens no model, sends nothing,
// records no confirmation, and creates no store.
func TestContentsOpensNoModelAndAppliesNoEgressRule(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	d, svc := indexed(t, nil)
	d.Configure(func(c *config.Config) {
		apitest.RemoteChat(srv)(c)
		apitest.HybridRemote(srv)(c)
	})
	d.Secrets.Value = "sk-secret-0123456789abcdef"
	// The same workspace is refused to a request that could send.
	_, _, fail := svc.Search(bg, api.SearchRequest{Question: "pricing"})
	wantCode(t, "search", fail, api.CodeForbiddenEgress)

	before := confirmation(t, d)
	unchanged(t, "a contents read of an unconfirmed remote workspace", func() {
		doc, _, fail := svc.Contents(bg, api.WorkspaceRequest{})
		if fail != nil || !doc.OK || len(doc.Nodes) != 2 {
			t.Fatalf("contents: %s %v", text(t, doc), fail)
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
		t.Fatalf("a contents read created the session store: %v", err)
	}
	// A failure of the read names no key either.
	d.RawIndex(d.Notes, `PRAGMA foreign_keys = OFF`, `DROP TABLE chunk_sections`)
	_, _, fail = svc.Contents(bg, api.WorkspaceRequest{})
	wantCode(t, "an unreadable index", fail, api.CodeInternal)
	noLeak(t, "an unreadable index", fail)
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint", n)
	}
}

// contents-api-mcp 1.1: a name in the index is data. A path and a heading
// with escape sequences, quotes, and a line break are in the document as the
// index stores them, so they are the values a filter takes, and its JSON is
// one document.
func TestContentsNamesAreData(t *testing.T) {
	d := apitest.New(t)
	evil := "evil\x1b]0;title\x07\x1b[2J\nna\"me\\.md"
	if err := os.WriteFile(filepath.Join(d.Notes, evil), []byte("# Evil \x1b[31mheading \"quoted\"\n\nA note whose name and heading carry escape sequences, long enough to index.\n"), 0o644); err != nil {
		t.Skip(err)
	}
	d.Configure(nil)
	svc := d.Service()
	d.Index(svc, "")
	doc, _, fail := svc.Contents(bg, api.WorkspaceRequest{})
	if fail != nil {
		t.Fatal(fail)
	}
	file := nodeAt(t, decoded(t, doc)["nodes"].([]any), evil)
	if file["name"] != evil || len(file["children"].([]any)) != 1 {
		t.Fatalf("the file: %q", file)
	}
	section := file["children"].([]any)[0].(map[string]any)
	if section["file"] != evil || !strings.Contains(section["heading"].(string), `heading "quoted"`) {
		t.Fatalf("the section: %q", section)
	}
	// The encoder writes the controls as escapes.
	if raw := text(t, doc); strings.ContainsAny(raw, "\x1b\x07\n") {
		t.Fatalf("the document holds a raw control character: %q", raw)
	}
}
