package main

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// contentsDesk is the desk with a note in a nested folder, indexed.
func contentsDesk(t *testing.T) *desk {
	t.Helper()
	d := newDesk(t)
	d.write(filepath.Join(d.notes, "projects", "alpha"), "plan.md", alphaNote)
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	return d
}

// nodeAt finds the node with a path in the nodes of a contents document.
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

// corpus-contents 3.1: the text tree, its depth, and the JSON document.
func TestContentsOutput(t *testing.T) {
	d := contentsDesk(t)
	before := tree(t, d.base)

	r := d.run("contents")
	wantStatus(t, r, exitOK)
	if r.stderr != "" {
		t.Fatalf("standard error: %q", r.stderr)
	}
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	// Folders first, then files by name; sections under their file.
	for i, want := range []string{
		"projects/  (1 file, 2 sections)",
		"  alpha/  (1 file, 2 sections)",
		"    plan.md  (2 sections)",
		"      Alpha  (lines 1-2)",
		"      Alpha / Pricing  (lines 3-5)",
		"garden.md  (",
	} {
		if i >= len(lines) || !strings.HasPrefix(lines[i], want) {
			t.Fatalf("line %d is not %q:\n%s", i+1, want, r.stdout)
		}
	}
	for _, want := range []string{"\npricing.md  (", "\nscan.pdf  ("} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("the tree lacks %q:\n%s", want, r.stdout)
		}
	}

	// --depth bounds the text tree.
	r = d.run("contents", "--depth", "1")
	wantStatus(t, r, exitOK)
	if got := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n"); len(got) != 4 || got[0] != "projects/  (1 file, 2 sections)" ||
		strings.Contains(r.stdout, "\n ") {
		t.Fatalf("depth 1:\n%s", r.stdout)
	}
	r = d.run("contents", "--depth=2")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "\n  alpha/  (1 file, 2 sections)\n") || strings.Contains(r.stdout, "plan.md") {
		t.Fatalf("depth 2:\n%s", r.stdout)
	}
	full := d.run("contents").stdout
	if r = d.run("contents", "--depth", "40"); r.stdout != full {
		t.Fatalf("a depth past the tree:\n%s", r.stdout)
	}

	// The document.
	r = d.run("contents", "--json")
	wantStatus(t, r, exitOK)
	if r.stderr != "" {
		t.Fatalf("standard error: %q", r.stderr)
	}
	doc, keys := document(t, r.stdout)
	if want := []string{"command", "error", "folder", "nodes", "ok", "version", "workspace"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys %q", keys)
	}
	root, _ := index.ResolveRoot(d.notes)
	if doc["version"] != 1.0 || doc["command"] != "contents" || doc["ok"] != true || doc["workspace"] != config.DefaultWorkspace ||
		doc["folder"] != root || doc["error"] != "" {
		t.Fatalf("%v", doc)
	}
	nodes := doc["nodes"].([]any)
	projects := nodeAt(t, nodes, "projects")
	if projects["type"] != "folder" || projects["name"] != "projects" || projects["files"] != 1.0 || projects["sections"] != 2.0 {
		t.Fatalf("projects %v", projects)
	}
	plan := nodeAt(t, nodes, "projects/alpha/plan.md")
	if plan["type"] != "file" || plan["name"] != "plan.md" || plan["kind"] != "markdown" || plan["status"] != "ok" || plan["pages"] != 0.0 {
		t.Fatalf("plan %v", plan)
	}
	sections := plan["children"].([]any)
	if want := map[string]any{"type": "section", "name": "Alpha / Pricing", "file": "projects/alpha/plan.md",
		"heading": "Alpha / Pricing", "first_line": 3.0, "last_line": 5.0, "page": 0.0}; len(sections) != 2 || !reflect.DeepEqual(sections[1], want) {
		t.Fatalf("sections %v", sections)
	}
	scan := nodeAt(t, nodes, "scan.pdf")
	if scan["kind"] != "pdf" || len(scan["children"].([]any)) != 0 {
		t.Fatalf("scan %v", scan)
	}

	// Nothing was written anywhere: not the folder, the index, the
	// configuration, or the state.
	if after := tree(t, d.base); after != before {
		t.Fatalf("the command changed a file:\n%s\n---\n%s", before, after)
	}
}

// The usage errors: status 2, no tree, the text on standard error, and one
// failure document with --json.
func TestContentsUsage(t *testing.T) {
	d := contentsDesk(t)
	d.twoWorkspacesKeepingIndex()
	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"--folder", d.notes}, "--folder is not used with contents"},
		{[]string{"--folder", ""}, "--folder is not used with contents"},
		{[]string{"--workspace", "work", "--folder", d.notes}, "--folder is not used with contents"},
		{[]string{"notes"}, "takes no argument"},
		{[]string{d.notes}, "takes no argument"},
		{[]string{"--", "--json"}, "takes no argument"},
		{[]string{"--workspace", ""}, "--workspace is empty"},
		{[]string{"--depth", "0"}, "--depth takes a positive number"},
		{[]string{"--depth", "-1"}, "--depth takes a positive number"},
		{[]string{"--depth", "two"}, "--depth takes a positive number"},
		{[]string{"--depth", ""}, "--depth takes a positive number"},
		{[]string{"--depth", "+2"}, "--depth takes a positive number"},
		{[]string{"--depth", " 2"}, "--depth takes a positive number"},
		{[]string{"--depth", "1.5"}, "--depth takes a positive number"},
		{[]string{"--depth", "99999999999999999999"}, "--depth takes a positive number"},
		{[]string{"--depth"}, "Flag needs an argument"},
		{[]string{"--nope"}, "not defined"},
	} {
		for _, json := range []bool{false, true} {
			args := append([]string{"contents"}, c.args...)
			if json {
				// Before the other flags, and after the one that fails, a
				// document is still asked for.
				args = append([]string{"contents", "--json"}, c.args...)
				if c.args[0] == "--" {
					continue
				}
			}
			r := d.run(args...)
			wantStatus(t, r, exitUsage)
			if !strings.Contains(r.stderr, c.says) || !strings.Contains(r.stderr, "idxr contents --help") {
				t.Fatalf("%q: standard error:\n%s", args, r.stderr)
			}
			if !json {
				if r.stdout != "" {
					t.Fatalf("%q: standard output %q", args, r.stdout)
				}
				continue
			}
			doc, _ := document(t, r.stdout)
			if doc["ok"] != false || doc["command"] != "contents" || !strings.Contains(doc["error"].(string), c.says) ||
				len(doc["nodes"].([]any)) != 0 {
				t.Fatalf("%q: %v", args, doc)
			}
		}
	}
	// --json after a flag that was refused still gives a document.
	r := d.run("contents", "--nope", "--json")
	wantStatus(t, r, exitUsage)
	if doc, _ := document(t, r.stdout); doc["ok"] != false {
		t.Fatalf("%v", doc)
	}
	// --depth with --json is refused, whatever the order, and is fine alone.
	for _, args := range [][]string{{"contents", "--json", "--depth", "2"}, {"contents", "--depth", "2", "--json"}} {
		r := d.run(args...)
		wantStatus(t, r, exitUsage)
		doc, _ := document(t, r.stdout)
		if doc["ok"] != false || !strings.Contains(doc["error"].(string), "--depth is not used with --json") {
			t.Fatalf("%q: %v", args, doc)
		}
	}
	// Help goes to standard error and names the flags and the rules.
	for _, flag := range []string{"--help", "-h"} {
		r := d.run("contents", flag)
		wantStatus(t, r, exitOK)
		for _, want := range []string{"--workspace", "--depth N", "--json", "IDXR_FOLDER", "opens no model", "writes\nnothing", "Exit status:", "file:"} {
			if !strings.Contains(r.stderr, want) {
				t.Errorf("%s: the help lacks %q", flag, want)
			}
		}
		if r.stdout != "" {
			t.Fatalf("%s: standard output %q", flag, r.stdout)
		}
	}
}

// rawIndex changes the index file with SQL, as a run of another build or a
// damaged disk would have left it, and leaves no write-ahead log behind.
func (d *desk) rawIndex(statements ...string) {
	d.t.Helper()
	db, err := sql.Open("sqlite", d.indexFile())
	if err != nil {
		d.t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	for _, q := range append(statements, `PRAGMA wal_checkpoint(TRUNCATE)`) {
		if _, err := db.Exec(q); err != nil {
			d.t.Fatalf("%s: %v", q, err)
		}
	}
	if err := db.Close(); err != nil {
		d.t.Fatal(err)
	}
	if info, err := os.Lstat(d.indexFile() + "-wal"); err == nil && info.Size() > 0 {
		d.t.Fatal("a write-ahead log was left behind")
	}
}

// twoWorkspacesKeepingIndex adds the work workspace without touching the
// index of the notes.
func (d *desk) twoWorkspacesKeepingIndex() string {
	d.t.Helper()
	return d.twoWorkspaces()
}

// The workspace: the active one, the one --workspace or IDXR_WORKSPACE
// names, and never the folder of IDXR_FOLDER.
func TestContentsWorkspace(t *testing.T) {
	d := contentsDesk(t)
	work := d.twoWorkspaces()
	wantStatus(t, d.run("index", "--quiet", "--workspace", "work"), exitOK)
	config := d.configBytes()

	r := d.run("contents")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "pricing.md") || strings.Contains(r.stdout, "\nplan.md") {
		t.Fatalf("the active workspace:\n%s", r.stdout)
	}
	r = d.run("contents", "--workspace", "work")
	wantStatus(t, r, exitOK)
	if !strings.HasPrefix(r.stdout, "plan.md  (1 section)\n  Plan  (") || strings.Contains(r.stdout, "pricing.md") {
		t.Fatalf("--workspace work:\n%s", r.stdout)
	}
	r = d.run("contents", "--json", "--workspace", "work")
	wantStatus(t, r, exitOK)
	workRoot, _ := index.ResolveRoot(work)
	if doc, _ := document(t, r.stdout); doc["workspace"] != "work" || doc["folder"] != workRoot {
		t.Fatalf("%v", doc)
	}

	d.environ["IDXR_WORKSPACE"] = "work"
	r = d.run("contents")
	wantStatus(t, r, exitOK)
	if !strings.HasPrefix(r.stdout, "plan.md") {
		t.Fatalf("IDXR_WORKSPACE:\n%s", r.stdout)
	}
	// The flag wins over the variable.
	r = d.run("contents", "--workspace", "default")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "pricing.md") {
		t.Fatalf("the flag over the variable:\n%s", r.stdout)
	}
	delete(d.environ, "IDXR_WORKSPACE")

	// IDXR_FOLDER is ignored: the outline is the workspace's, also when the
	// variable names another indexed folder or nothing that exists.
	for _, folder := range []string{work, filepath.Join(d.base, "nowhere"), ""} {
		d.environ["IDXR_FOLDER"] = folder
		r = d.run("contents", "--json")
		wantStatus(t, r, exitOK)
		root, _ := index.ResolveRoot(d.notes)
		if doc, _ := document(t, r.stdout); doc["folder"] != root || doc["workspace"] != "default" {
			t.Fatalf("IDXR_FOLDER=%q: %v", folder, doc)
		}
		r = d.run("contents", "--workspace", "work")
		wantStatus(t, r, exitOK)
		if !strings.HasPrefix(r.stdout, "plan.md") {
			t.Fatalf("IDXR_FOLDER=%q with --workspace:\n%s", folder, r.stdout)
		}
	}
	delete(d.environ, "IDXR_FOLDER")

	// An unknown workspace, by flag or by variable.
	r = d.run("contents", "--workspace", "nope")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "idxr workspace list") || r.stdout != "" {
		t.Fatalf("%q\n%s", r.stdout, r.stderr)
	}
	d.environ["IDXR_WORKSPACE"] = "nope\x1b[2J"
	r = d.run("contents", "--json")
	wantStatus(t, r, exitFailure)
	if doc, _ := document(t, r.stdout); doc["ok"] != false || !strings.Contains(doc["error"].(string), "idxr workspace list") ||
		strings.Contains(r.stderr, "\x1b") {
		t.Fatalf("%v\n%q", doc, r.stderr)
	}
	delete(d.environ, "IDXR_WORKSPACE")

	// The active workspace and the file are as they were.
	d.unchanged(config)
}

// No configuration, and a configuration with no workspace: status 1, and the
// message names the setup screen.
func TestContentsWithoutAWorkspace(t *testing.T) {
	d := newDesk(t)
	for _, json := range []bool{false, true} {
		args := []string{"contents"}
		if json {
			args = append(args, "--json")
		}
		r := d.run(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "idxr --setup") {
			t.Fatalf("no configuration:\n%s", r.stderr)
		}
		if json {
			if doc, _ := document(t, r.stdout); doc["ok"] != false || doc["error"] == "" || doc["workspace"] != "" {
				t.Fatalf("%v", doc)
			}
		} else if r.stdout != "" {
			t.Fatalf("standard output %q", r.stdout)
		}
	}
	if exists(d.cfgPath) || exists(d.cache) {
		t.Fatal("the command created a file")
	}
	d.configure(func(c *config.Config) { c.Workspaces, c.Active, c.Folder = nil, "", "" })
	// A folder for one run does not stand in for a workspace.
	d.environ["IDXR_FOLDER"] = d.notes
	r := d.run("contents")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "holds no workspace") || !strings.Contains(r.stderr, "idxr --setup") {
		t.Fatalf("no workspace:\n%s", r.stderr)
	}
	if exists(d.cache) {
		t.Fatal("an index was made")
	}
}

// corpus-contents 3.1: the index that cannot be read. Each is reported with
// the next step and status 1, and nothing is written.
func TestContentsIndexProblems(t *testing.T) {
	failure := func(t *testing.T, d *desk, says ...string) {
		t.Helper()
		before := tree(t, d.base)
		for _, json := range []bool{false, true} {
			args := []string{"contents"}
			if json {
				args = append(args, "--json")
			}
			r := d.run(args...)
			wantStatus(t, r, exitFailure)
			for _, want := range says {
				if !strings.Contains(r.stderr, want) {
					t.Fatalf("standard error lacks %q:\n%s", want, r.stderr)
				}
			}
			if json {
				doc, _ := document(t, r.stdout)
				if doc["ok"] != false || !strings.Contains(doc["error"].(string), says[0]) || len(doc["nodes"].([]any)) != 0 {
					t.Fatalf("%v", doc)
				}
			} else if r.stdout != "" {
				t.Fatalf("standard output %q", r.stdout)
			}
		}
		if after := tree(t, d.base); after != before {
			t.Fatalf("the command changed a file:\n%s\n---\n%s", before, after)
		}
	}

	t.Run("no index", func(t *testing.T) {
		d := newDesk(t)
		d.configure(nil)
		failure(t, d, "There is no index of", "idxr index")
		if exists(d.cache) {
			t.Fatal("the cache directory was made")
		}
	})
	t.Run("an index file that was never filled", func(t *testing.T) {
		d := newDesk(t)
		d.configure(nil)
		if err := os.MkdirAll(filepath.Dir(d.indexFile()), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(d.indexFile(), nil, 0o600); err != nil {
			t.Fatal(err)
		}
		failure(t, d, "There is no index of", "idxr index")
	})
	t.Run("an older schema", func(t *testing.T) {
		d := contentsDesk(t)
		d.rawIndex(`UPDATE meta SET value = '3' WHERE key = 'schema_version'`)
		failure(t, d, "another version of idxr (schema 3, this build uses "+index.SchemaVersion+")", "idxr index", "upgrades it")
	})
	t.Run("a schema that cannot be upgraded", func(t *testing.T) {
		d := contentsDesk(t)
		d.rawIndex(`UPDATE meta SET value = '1' WHERE key = 'schema_version'`)
		failure(t, d, "another version of idxr (schema 1,", "idxr index")
	})
	t.Run("a newer schema", func(t *testing.T) {
		d := contentsDesk(t)
		d.rawIndex(`UPDATE meta SET value = '999' WHERE key = 'schema_version'`)
		failure(t, d, "newer build of idxr (schema 999", "idxr index")
	})
	t.Run("a pending write-ahead log", func(t *testing.T) {
		d := contentsDesk(t)
		if err := os.WriteFile(d.indexFile()+"-wal", []byte("not empty"), 0o600); err != nil {
			t.Fatal(err)
		}
		failure(t, d, "write-ahead log pending", "idxr index")
	})
	t.Run("a damaged index", func(t *testing.T) {
		d := contentsDesk(t)
		if err := os.WriteFile(d.indexFile(), []byte(strings.Repeat("this is not a database ", 400)), 0o600); err != nil {
			t.Fatal(err)
		}
		failure(t, d, "is damaged", "idxr cache remove", "idxr index")
	})
	t.Run("a damaged table", func(t *testing.T) {
		d := contentsDesk(t)
		d.rawIndex(`PRAGMA foreign_keys = OFF`, `DROP TABLE chunk_sections`)
		failure(t, d, "cannot be read", "idxr doctor")
	})
	t.Run("an index that is a symbolic link", func(t *testing.T) {
		d := contentsDesk(t)
		real := d.indexFile() + ".real"
		if err := os.Rename(d.indexFile(), real); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, d.indexFile()); err != nil {
			t.Skip(err)
		}
		failure(t, d, "not a regular file")
	})
	t.Run("a folder that is gone", func(t *testing.T) {
		d := contentsDesk(t)
		if err := os.RemoveAll(d.notes); err != nil {
			t.Fatal(err)
		}
		failure(t, d, "does not exist")
	})
}

// An index with no file prints no row, says so on standard error, and is not
// a failure; the document holds an empty list.
func TestContentsOfAnEmptyIndex(t *testing.T) {
	d := newDesk(t)
	for _, name := range []string{"pricing.md", "garden.md", "scan.pdf"} {
		if err := os.Remove(filepath.Join(d.notes, name)); err != nil {
			t.Fatal(err)
		}
	}
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	r := d.run("contents")
	wantStatus(t, r, exitOK)
	if r.stdout != "" || !strings.Contains(r.stderr, "holds no file") || !strings.Contains(r.stderr, "idxr index") {
		t.Fatalf("%q\n%s", r.stdout, r.stderr)
	}
	r = d.run("contents", "--json")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["ok"] != true || len(doc["nodes"].([]any)) != 0 || r.stderr != "" {
		t.Fatalf("%v\n%s", doc, r.stderr)
	}
}

// corpus-contents: no model is opened and the egress rule is not applied. A
// workspace whose remote model was never confirmed here is still listed, and
// no request is made.
func TestContentsOpensNoModel(t *testing.T) {
	d := contentsDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10))
	defer srv.Close()
	d.configure(func(c *config.Config) {
		c.Chat.Backend = config.ChatRemote
		c.Chat.RemoteModel = "gpt-test"
		c.Remote.URL = srv.URL + "/v1"
	})
	// ask is refused: the choice to send was not confirmed on this machine.
	r := d.run("ask", "--no-index", "pricing floor")
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "idxr --setup") {
		t.Fatalf("ask was not refused:\n%s", r.stderr)
	}
	before := tree(t, d.base)
	r = d.run("contents")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "pricing.md") || r.stderr != "" {
		t.Fatalf("%s\n%s", r.stdout, r.stderr)
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests left the machine", n)
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("the command changed a file:\n%s\n---\n%s", before, after)
	}
}

// A name in the index cannot write to the terminal or break the document: a
// path with an escape sequence and a line break is one clean row, and the
// document carries the exact path, escaped.
func TestContentsNamesAreClean(t *testing.T) {
	d := newDesk(t)
	evil := "evil\x1b]0;title\x07\x1b[2J\nname.md"
	if err := os.WriteFile(filepath.Join(d.notes, evil), []byte("# Evil \x1b[31mheading\n\nA note whose name and heading carry escape sequences, long enough to index.\n"), 0o644); err != nil {
		t.Skip(err)
	}
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	r := d.run("contents")
	wantStatus(t, r, exitOK)
	if strings.ContainsAny(r.stdout, "\x1b\x07\r") {
		t.Fatalf("%q", r.stdout)
	}
	rows := 0
	for _, line := range strings.Split(r.stdout, "\n") {
		if strings.Contains(line, "name.md") {
			rows++
			if !strings.HasPrefix(line, "evil") {
				t.Fatalf("the name was split over two rows: %q", r.stdout)
			}
		}
	}
	if rows != 1 {
		t.Fatalf("%d rows hold the name:\n%q", rows, r.stdout)
	}
	r = d.run("contents", "--json")
	wantStatus(t, r, exitOK)
	if strings.ContainsAny(r.stdout, "\x1b\x07") {
		t.Fatalf("%q", r.stdout)
	}
	// The document carries the path as it is stored, written with escapes.
	doc, _ := document(t, r.stdout)
	if file := nodeAt(t, doc["nodes"].([]any), evil); file["name"] != evil {
		t.Fatalf("%q", file["name"])
	}
}

// A path in the document is the value a file filter takes, also when it
// holds a space, a quote, and a backslash.
func TestContentsPathIsAFileFilter(t *testing.T) {
	d := newDesk(t)
	odd := `my "odd" back\slash name.md`
	if err := os.WriteFile(filepath.Join(d.notes, odd), []byte("# Odd\n\nA note about the sourdough starter, long enough to be indexed.\n"), 0o644); err != nil {
		t.Skip(err)
	}
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	r := d.run("contents", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	file := nodeAt(t, doc["nodes"].([]any), odd)
	q := `file:"` + strings.NewReplacer(`\`, `\\`, `"`, `\"`).Replace(file["path"].(string)) + `" sourdough starter`
	r = d.run("ask", "--json", "--no-index", q)
	doc, _ = document(t, r.stdout)
	if got := doc["filters"].(map[string]any)["file"]; !reflect.DeepEqual(got, []any{odd}) {
		t.Fatalf("filters.file %q (status %d)\n%s", got, r.status, r.stderr)
	}
	cites := doc["citations"].([]any)
	if len(cites) != 1 || cites[0].(map[string]any)["path"] != odd {
		t.Fatalf("citations %v", cites)
	}
}

// An interrupted run exits with the signal's status and prints no tree.
func TestContentsInterrupted(t *testing.T) {
	d := contentsDesk(t)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	r := d.runWith(invocation{ctx: ctx, signal: 15}, "contents", "--json")
	wantStatus(t, r, 143)
	if doc, _ := document(t, r.stdout); doc["ok"] != false || len(doc["nodes"].([]any)) != 0 {
		t.Fatalf("%v", doc)
	}
}

// corpus-contents 1.2, 3.2: ask applies a file filter, reports it in the
// document and on the filter line, and the help names it.
func TestAskFileFilter(t *testing.T) {
	d := filterDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(localChat(srv))

	r := d.run("ask", "--json", `file:"projects/alpha/plan.md" pricing floor`)
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	want := map[string]any{"folder": []any{}, "file": []any{"projects/alpha/plan.md"}, "kind": []any{}, "heading": []any{}, "section": []any{}, "after": "", "before": ""}
	if !reflect.DeepEqual(doc["filters"], want) {
		t.Fatalf("filters %v", doc["filters"])
	}
	cites := doc["citations"].([]any)
	if len(cites) == 0 {
		t.Fatal("no citation")
	}
	for _, c := range cites {
		if p := c.(map[string]any)["path"]; p != "projects/alpha/plan.md" {
			t.Fatalf("a citation outside the file: %v", p)
		}
	}
	if !strings.Contains(r.stderr, `idxr: Filters: file:"projects/alpha/plan.md".`+"\n") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	// The model saw the question without the filter.
	reqs := chatRequests(srv)
	if body := reqs[len(reqs)-1].Body; strings.Contains(body, "file:") || !strings.Contains(body, "pricing floor") {
		t.Fatalf("prompt: %s", body)
	}

	// The exact path only: a prefix, another case, and a folder match nothing.
	for _, q := range []string{`file:projects/alpha/plan pricing floor`, `file:"Projects/Alpha/Plan.md" pricing floor`,
		`file:projects/alpha pricing floor`} {
		r = d.run("ask", "--json", q)
		wantStatus(t, r, exitNoPassage)
		if doc, _ := document(t, r.stdout); doc["outcome"] != outcomeNoPassages {
			t.Fatalf("%s: %v", q, doc["outcome"])
		}
	}
	// Two files are alternatives, and a file combines with a heading.
	r = d.run("ask", "--json", `file:"projects/alpha/plan.md" file:"pricing.md" heading:pricing pricing floor`)
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if got := doc["filters"].(map[string]any)["file"]; !reflect.DeepEqual(got, []any{"projects/alpha/plan.md", "pricing.md"}) {
		t.Fatalf("filters.file %v", got)
	}
	// An escape that is not finished is a usage error that names the filter.
	r = d.run("ask", `file:"plan.md\`)
	wantStatus(t, r, exitUsage)
	if !strings.Contains(r.stderr, "file:") || !strings.Contains(r.stderr, "ends inside an escape") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}

	r = d.run("ask", "--help")
	wantStatus(t, r, exitOK)
	for _, want := range []string{`file:"notes/plan.md"`, "exact path", `\" is a quote and \\ a backslash`} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("the ask help lacks %q", want)
		}
	}
}

// contents is a command only as the first argument, and a folder of that
// name is given as ./contents.
func TestContentsDispatch(t *testing.T) {
	for _, c := range []struct {
		args    []string
		command string
	}{
		{[]string{"contents"}, "contents"},
		{[]string{"contents", "--json"}, "contents"},
		{[]string{"./contents"}, ""},
		{[]string{"Contents"}, ""},
		{[]string{"notes", "contents"}, ""},
		{[]string{"--setup", "contents"}, ""},
	} {
		if command, _ := dispatch(c.args); command != c.command {
			t.Errorf("dispatch(%q) = %q", c.args, command)
		}
	}
}

// corpus-contents 6.1: the Contents section of the README is held to the
// program. Every command in it runs as written and prints what the section
// shows, the document it shows has the keys the program writes, and the
// rest of the README names the filter, the key, and the exception of the
// folder variable.
func TestReadmeContentsSection(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(readme), "\n## Contents\n")
	if !found {
		t.Fatal("the README has no contents section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	_, command, found := strings.Cut(section, "\n### The contents command\n")
	if !found {
		t.Fatal("the section has no part for the command")
	}
	// The commands, each with the block that follows it.
	type shown struct{ command, lang, output string }
	var examples []shown
	rest := command
	for {
		_, after, ok := strings.Cut(rest, "```sh\n")
		if !ok {
			break
		}
		body, tail, _ := strings.Cut(after, "```")
		ex := shown{command: strings.TrimSpace(body)}
		if next := strings.TrimLeft(tail, "\n"); strings.HasPrefix(next, "```") {
			lang, block, _ := strings.Cut(next[3:], "\n")
			out, after, _ := strings.Cut(block, "```")
			ex.lang, ex.output, tail = lang, out, after
		}
		examples = append(examples, ex)
		rest = tail
	}
	if len(examples) != 3 {
		t.Fatalf("found %d commands in the section: %+v", len(examples), examples)
	}

	m := newMachine(t, fixtureNotes(t), nil)
	if err := os.Symlink(m.bin, filepath.Join(m.base, "idxr")); err != nil {
		t.Fatal(err)
	}
	run := func(command string) (string, string) {
		t.Helper()
		cmd := exec.Command("sh", "-c", command)
		cmd.Env, cmd.Dir = m.env, m.base
		var stdout, stderr strings.Builder
		cmd.Stdout, cmd.Stderr = &stdout, &stderr
		if err := cmd.Run(); err != nil {
			t.Fatalf("%s\n  failed: %v\n%s", command, err, stderr.String())
		}
		return stdout.String(), stderr.String()
	}
	run("./idxr index --quiet")
	_, pdfErr := extract.FindPdftotext()
	for _, ex := range examples {
		out, stderr := run(ex.command)
		if stderr != "" {
			t.Errorf("%s wrote to standard error: %s", ex.command, stderr)
		}
		switch ex.lang {
		case "text":
			// The PDF rows need pdftotext; the rest is the same without it.
			if pdfErr == nil && out != ex.output {
				t.Errorf("%s\n--- program ---\n%s--- README ---\n%s", ex.command, out, ex.output)
			}
		case "json":
			real, realKeys := document(t, out)
			doc, keys := document(t, strings.TrimSpace(ex.output)+"\n")
			if !reflect.DeepEqual(keys, realKeys) {
				t.Errorf("%s\n  writes %v\n  README %v", ex.command, realKeys, keys)
			}
			// Each kind of node in the example has the keys the program
			// writes for that kind.
			kinds := map[string]string{}
			var walk func(nodes []any, into map[string]string)
			walk = func(nodes []any, into map[string]string) {
				for _, raw := range nodes {
					n := raw.(map[string]any)
					into[n["type"].(string)] = mapKeys(n)
					if kids, ok := n["children"].([]any); ok {
						walk(kids, into)
					}
				}
			}
			realKinds := map[string]string{}
			walk(doc["nodes"].([]any), kinds)
			walk(real["nodes"].([]any), realKinds)
			if len(kinds) != 3 || !reflect.DeepEqual(kinds, realKinds) {
				t.Errorf("node keys: README %v\nprogram %v", kinds, realKinds)
			}
			if doc["command"] != "contents" || doc["ok"] != true || doc["workspace"] != "default" {
				t.Errorf("the example document: %v", doc)
			}
		default:
			t.Errorf("%s is followed by no output block", ex.command)
		}
	}

	for _, want := range []string{
		"`ctrl+o` opens the contents screen", "`--depth N` prints N levels", "`--depth` with `--json` is a usage error",
		"ignores `IDXR_FOLDER`", "`./idxr contents --help`", "It only reads", "It runs no indexing", "It opens no model and sends nothing",
		"`folder:projects/alpha what is in this folder?`", "`file:\"notes/plan.md\" what does this say?`",
		"`file:\"notes/plan.md\" section:\"Pricing / Decision\" what does this say?`", "It is not\n  sent",
		"double click", "`idxr cache remove`", "write-ahead log pending", "Exit status: 0",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("the contents section lacks %q", want)
		}
	}
	for _, want := range []string{
		"| `file:` | an exact path, such as `file:\"projects/alpha/plan.md\"` | of that one file |",
		"`\\\"` is a quote and `\\\\` is a backslash",
		"| `ctrl+o` | contents:",
		"In the contents screen (`ctrl+o`)",
		"the tree in the contents screen, or the list in the related screen",
		"`web`, `google`, `db`, `contents`, and `related` ignore the variable",
		`"filters":{"folder":[],"file":[],"kind":[],"heading":[],"section":[],"after":"","before":""}`,
		"A seventh, `idxr contents`",
	} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("the README lacks %q", want)
		}
	}
	// The usage text and the help name the command and the filter.
	_, usage := run("./idxr --help")
	for _, want := range []string{"idxr contents [flags]", "./contents", "idxr contents --help", `file:"notes/plan.md"`, "ctrl+o opens the contents screen"} {
		if !strings.Contains(usage, want) {
			t.Errorf("idxr --help lacks %q", want)
		}
	}
}

// contents-api-mcp 3.1: GET /v1/contents and the contents tool of the MCP
// server return the document idxr contents --json writes, key for key and
// value for value: the same workspace, folder, folders, files, sections, and
// empty lists.
func TestContentsThroughTheAPIAndMCPIsTheCommandsDocument(t *testing.T) {
	d := newDesk(t)
	d.write(filepath.Join(d.notes, "projects", "alpha"), "plan.md", alphaNote)
	d.write(filepath.Join(d.notes, "projects"), "notes.txt", "A plain text note about the harvest of the year before last.\n")
	d.write(d.notes, "page.html", "<html><body><h1>Page</h1><p>A saved page about sourdough starters and their care.</p></body></html>\n")
	// A name a JSON encoder may write in more than one way is the same value
	// whichever wrote it.
	odd := `a <b> & "c" back\slash.md`
	if err := os.WriteFile(filepath.Join(d.notes, odd), []byte("# Odd <i> & co\n\nA note whose name and heading hold what HTML and JSON escape.\n"), 0o644); err != nil {
		t.Skip(err)
	}
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	d.twoWorkspaces()
	wantStatus(t, d.run("index", "--quiet", "--workspace", "work"), exitOK)
	kept := []string{filepath.Join(d.base, "home"), d.cache, filepath.Dir(d.cfgPath)}
	var before []string
	for _, dir := range kept {
		before = append(before, tree(t, dir))
	}

	s := d.serve()
	// One MCP session answers both calls; it ends with its input.
	requests := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"contents","arguments":{}}}` + "\n" +
		`{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"contents","arguments":{"workspace":"work"}}}` + "\n"
	r := d.runWith(invocation{stdin: strings.NewReader(requests)}, "mcp")
	wantStatus(t, r, exitOK)
	tool := map[float64]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(r.stdout), "\n") {
		m := object(t, line)
		if id, _ := m["id"].(float64); id > 1 {
			tool[id] = m["result"].(map[string]any)
		}
	}
	if len(tool) != 2 {
		t.Fatalf("the MCP session answered %d contents calls:\n%s", len(tool), r.stdout)
	}

	for id, workspace := range map[float64]string{2: "", 3: "work"} {
		args, query := []string{"contents", "--json"}, ""
		if workspace != "" {
			args, query = append(args, "--workspace", workspace), "?workspace="+workspace
		}
		cmd := d.run(args...)
		wantStatus(t, cmd, exitOK)
		command, keys := document(t, cmd.stdout)
		if want := []string{"command", "error", "folder", "nodes", "ok", "version", "workspace"}; !reflect.DeepEqual(keys, want) {
			t.Fatalf("the command's keys %q", keys)
		}

		status, body := s.call("GET", "/v1/contents"+query, "")
		if status != 200 {
			t.Fatalf("GET /v1/contents%s: %d %s", query, status, body)
		}
		if got := object(t, body); !reflect.DeepEqual(got, command) {
			a, _ := json.MarshalIndent(command, "", " ")
			b, _ := json.MarshalIndent(got, "", " ")
			t.Fatalf("workspace %q:\ncommand %s\nHTTP %s", workspace, a, b)
		}

		result := tool[id]
		if result["isError"] != false || !reflect.DeepEqual(result["structuredContent"], any(command)) {
			a, _ := json.MarshalIndent(command, "", " ")
			b, _ := json.MarshalIndent(result["structuredContent"], "", " ")
			t.Fatalf("workspace %q:\ncommand %s\nMCP %s", workspace, a, b)
		}
		// The text of the tool result is that document too.
		if got := object(t, result["content"].([]any)[0].(map[string]any)["text"].(string)); !reflect.DeepEqual(got, command) {
			t.Fatalf("workspace %q: the text of the tool result is not the command's document", workspace)
		}
	}

	// What was compared is a tree with every kind of node, not an empty one.
	command, _ := document(t, d.run("contents", "--json").stdout)
	root, _ := index.ResolveRoot(d.notes)
	if command["workspace"] != config.DefaultWorkspace || command["folder"] != root || command["ok"] != true || command["error"] != "" {
		t.Fatalf("%v", command)
	}
	nodes := command["nodes"].([]any)
	if projects := nodeAt(t, nodes, "projects"); projects["type"] != "folder" || projects["files"] != 2.0 || projects["sections"] != 2.0 {
		t.Fatalf("projects %v", projects)
	}
	if alpha := nodeAt(t, nodes, "projects/alpha"); alpha["type"] != "folder" || len(alpha["children"].([]any)) != 1 {
		t.Fatalf("alpha %v", alpha)
	}
	if plan := nodeAt(t, nodes, "projects/alpha/plan.md"); plan["type"] != "file" || len(plan["children"].([]any)) != 2 ||
		plan["children"].([]any)[1].(map[string]any)["type"] != "section" {
		t.Fatalf("plan %v", plan)
	}
	for _, path := range []string{"scan.pdf", "page.html", "projects/notes.txt"} {
		if n := nodeAt(t, nodes, path); n["type"] != "file" || n["children"] == nil || len(n["children"].([]any)) != 0 {
			t.Fatalf("%s %v", path, n)
		}
	}
	if file := nodeAt(t, nodes, odd); file["name"] != odd || file["children"].([]any)[0].(map[string]any)["heading"] != "Odd <i> & co" {
		t.Fatalf("the odd name %v", file)
	}

	// Neither server wrote to the folders, the indexes, or the configuration:
	// what they made is the token file, in the state directory.
	if status := s.stop(); status != 130 && status != 143 {
		t.Fatalf("serve exited with %d", status)
	}
	for i, dir := range kept {
		if after := tree(t, dir); after != before[i] {
			t.Fatalf("a server changed %s:\n%s\n---\n%s", dir, before[i], after)
		}
	}
}
