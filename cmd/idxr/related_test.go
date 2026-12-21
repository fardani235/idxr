package main

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/extract"
	"idxr/internal/extract/doctest"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// The notes about prices of a related desk. Each is related to the pricing
// note: by meaning, because the fake embedding puts the words about prices
// on one dimension, and by keyword, because each shares a word with it.
const (
	relatedPricing = pricingNote + "\n## Billing\n\nBilling is charged monthly and the cost is priced in dollars, with a minimum charge for money owed.\n"
	invoicesNote   = "# Invoices\n\nWhat we charge each customer is the money owed for the month, as billed by finance.\n"
	costsNote      = "# Costs\n\nThe expensive plan costs more: prices and charges are billed with the cost of every tier.\n\n" +
		"## Detail\n\nA price is what a customer pays, and one cost here sits beside a long note on the weather of the hills.\n"
)

// writeRelated adds the notes about prices to a folder, and a book whose
// one chapter holds several passages.
func (d *desk) writeRelated(dir string) {
	d.t.Helper()
	d.write(dir, "pricing.md", relatedPricing)
	d.write(dir, "invoices.md", invoicesNote)
	d.write(dir, "costs.md", costsNote)
	d.write(dir, "book.epub", string(doctest.EPUB(doctest.Chapter{Name: "c1.xhtml",
		Body: "<p>" + strings.Join(doctest.Prose(7, 8, 70), "</p><p>") + "</p>"})))
}

// relatedDesk is the desk with the notes about prices, indexed: by keyword,
// or with embeddings of the fake local service when srv is given.
func relatedDesk(t *testing.T, srv *llmtest.Server) *desk {
	t.Helper()
	d := newDesk(t)
	d.writeRelated(d.notes)
	if srv != nil {
		d.configure(hybridLocal(srv))
	} else {
		d.configure(nil)
	}
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	return d
}

func embedServer(t *testing.T) *llmtest.Server {
	t.Helper()
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	t.Cleanup(srv.Close)
	return srv
}

// pricingArgs name the first passage of the pricing note.
var pricingArgs = []string{"--path", "pricing.md", "--heading", "Pricing"}

func (d *desk) related(args ...string) result {
	d.t.Helper()
	return d.run(append([]string{"related"}, args...)...)
}

// relatedPaths are the paths of the related entries of a document.
func relatedPaths(t *testing.T, doc map[string]any) []string {
	t.Helper()
	out := []string{}
	for _, raw := range doc["related"].([]any) {
		out = append(out, raw.(map[string]any)["path"].(string))
	}
	return out
}

func samePaths(got []string, want ...string) bool {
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

const keywordNotice = "Related notes were matched by keyword: the index holds no embeddings."

// related-notes 3.1: the text rows, the notice, and the JSON document, by
// meaning and by keyword, with nothing written anywhere.
func TestRelatedOutput(t *testing.T) {
	srv := embedServer(t)
	d := relatedDesk(t, srv)
	requests := len(srv.Requests())
	before := tree(t, d.base)

	// By meaning: one row for each related file, best first, and nothing on
	// standard error.
	r := d.related(pricingArgs...)
	wantStatus(t, r, exitOK)
	if r.stderr != "" {
		t.Fatalf("standard error: %q", r.stderr)
	}
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "[1] ") || !strings.HasPrefix(lines[1], "[2] ") {
		t.Fatalf("rows:\n%s", r.stdout)
	}
	rows := map[string]bool{}
	for _, l := range lines {
		rows[l[4:]] = true
	}
	// The path, the locator, and the section; the passage of costs.md is
	// its best one.
	if !rows["costs.md lines 1-4 Costs"] || !rows["invoices.md lines 1-3 Invoices"] {
		t.Fatalf("rows:\n%s", r.stdout)
	}

	r = d.related(append([]string{"--json"}, pricingArgs...)...)
	wantStatus(t, r, exitOK)
	if r.stderr != "" {
		t.Fatalf("standard error with --json: %q", r.stderr)
	}
	doc, keys := document(t, r.stdout)
	if want := []string{"command", "error", "mode", "notice", "ok", "related", "source", "version", "workspace"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("keys %q", keys)
	}
	if doc["version"] != 1.0 || doc["command"] != "related" || doc["ok"] != true || doc["workspace"] != config.DefaultWorkspace ||
		doc["mode"] != "meaning" || doc["notice"] != "" || doc["error"] != "" {
		t.Fatalf("%v", doc)
	}
	const passage = "char_end char_start first_line heading kind last_line locator page path text"
	source := doc["source"].(map[string]any)
	if mapKeys(source) != passage || source["path"] != "pricing.md" || source["heading"] != "Pricing" || source["locator"] != "lines 1-4" ||
		!strings.Contains(source["text"].(string), "twenty dollars") {
		t.Fatalf("source %v", source)
	}
	entries := doc["related"].([]any)
	if len(entries) != 2 {
		t.Fatalf("related %v", entries)
	}
	for i, raw := range entries {
		e := raw.(map[string]any)
		if mapKeys(e) != "char_end char_start first_line heading kind last_line locator number page path text" || e["number"] != float64(i+1) ||
			e["text"] == "" || lines[i] != "["+itoa(i+1)+"] "+e["path"].(string)+" "+e["locator"].(string)+" "+e["heading"].(string) {
			t.Fatalf("entry %d: %v\nrow %q", i, e, lines[i])
		}
	}
	// Every locator flag a citation carries, together, names the passage.
	e := entries[0].(map[string]any)
	num := func(key string) string { return itoa(int(e[key].(float64))) }
	r = d.related("--json", "--path", e["path"].(string), "--kind", e["kind"].(string), "--heading", e["heading"].(string),
		"--first-line", num("first_line"), "--last-line", num("last_line"), "--page", num("page"),
		"--char-start", num("char_start"), "--char-end", num("char_end"))
	wantStatus(t, r, exitOK)
	if back, _ := document(t, r.stdout); !reflect.DeepEqual(back["source"], any(e)) && back["source"].(map[string]any)["text"] != e["text"] {
		t.Fatalf("an entry as a source: %v", back["source"])
	}
	// Flags may be written with = and in any order, and md is markdown.
	r = d.related("--heading=Pricing", "--kind=md", "--json", "--path=pricing.md")
	wantStatus(t, r, exitOK)
	if again, _ := document(t, r.stdout); !reflect.DeepEqual(again, doc) {
		t.Fatalf("the same passage named another way: %v", again)
	}
	// No model was asked, and nothing was written: not the folder, the
	// index, the configuration, or the state.
	if n := len(srv.Requests()); n != requests {
		t.Fatalf("%d requests reached the model service", n-requests)
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("the command changed a file:\n%s\n---\n%s", before, after)
	}
}

// related-notes 3.1: a keyword index falls back. The notice goes to
// standard error in the text form, and into the document with --json.
func TestRelatedKeywordFallbackOutput(t *testing.T) {
	d := relatedDesk(t, nil)
	r := d.related(pricingArgs...)
	wantStatus(t, r, exitOK)
	if r.stderr != "idxr: "+keywordNotice+"\n" {
		t.Fatalf("standard error: %q", r.stderr)
	}
	lines := strings.Split(strings.TrimSuffix(r.stdout, "\n"), "\n")
	if len(lines) != 2 || !strings.HasPrefix(lines[0], "[1] ") || !strings.HasPrefix(lines[1], "[2] ") ||
		!strings.Contains(r.stdout, "] costs.md lines ") || !strings.Contains(r.stdout, "] invoices.md lines 1-3 Invoices\n") {
		t.Fatalf("rows:\n%s", r.stdout)
	}
	r = d.related(append([]string{"--json"}, pricingArgs...)...)
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if r.stderr != "" || doc["mode"] != "keyword" || doc["notice"] != keywordNotice || !samePaths(relatedPaths(t, doc), "costs.md", "invoices.md") {
		t.Fatalf("%q\n%v", r.stderr, doc)
	}
}

// related-notes 3.1: a passage with nothing related is status 0: no row and
// a sentence on standard error, or an empty list with --json.
func TestRelatedNothingFound(t *testing.T) {
	srv := embedServer(t)
	d := relatedDesk(t, srv)
	r := d.related("--path", "garden.md", "--first-line", "1")
	wantStatus(t, r, exitOK)
	if r.stdout != "" || r.stderr != "idxr: No related notes were found.\n" {
		t.Fatalf("%q\n%q", r.stdout, r.stderr)
	}
	r = d.related("--json", "--path", "garden.md", "--first-line", "1")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if r.stderr != "" || doc["ok"] != true || doc["error"] != "" || doc["source"] == nil || !strings.Contains(r.stdout, `"related":[]`) {
		t.Fatalf("%q\n%s", r.stderr, r.stdout)
	}
}

// related-notes 3.1: the usage errors: status 2, no row, the text on
// standard error, and one failure document with --json.
func TestRelatedUsage(t *testing.T) {
	d := relatedDesk(t, nil)
	d.twoWorkspaces()
	before := tree(t, d.base)
	for _, c := range []struct {
		args []string
		says string
	}{
		{[]string{"--folder", d.notes, "--path", "pricing.md", "--heading", "Pricing"}, "--folder is not used with related"},
		{[]string{"--folder", "", "--path", "pricing.md", "--heading", "Pricing"}, "--folder is not used with related"},
		{[]string{"--workspace", "work", "--folder", d.notes, "--path", "pricing.md", "--page", "0"}, "--folder is not used with related"},
		{[]string{"pricing.md"}, "takes no argument"},
		{[]string{"--path", "pricing.md", "--heading", "Pricing", "extra"}, "takes no argument"},
		{[]string{"--", "--json"}, "takes no argument"},
		{[]string{"--workspace", "", "--path", "pricing.md", "--heading", "Pricing"}, "--workspace is empty"},
		{[]string{"--heading", "Pricing"}, "Give the file the passage is in with --path"},
		{[]string{"--path", "", "--heading", "Pricing"}, "Give the file the passage is in with --path"},
		{[]string{"--path", "pricing.md"}, "Give at least one locator flag with --path"},
		{[]string{"--path", "pricing.md", "--kind", "spreadsheet"}, "--kind must be markdown"},
		{[]string{"--path", "pricing.md", "--kind", ""}, "--kind must be markdown"},
		{[]string{"--path", strings.Repeat("a", 5000), "--page", "1"}, "not one the index can hold"},
		{[]string{"--path", "pricing\x00.md", "--page", "1"}, "not one the index can hold"},
		{[]string{"--path", "pricing.md", "--heading", strings.Repeat("h", 20000)}, "longer than any the index holds"},
		{[]string{"--path", "pricing.md", "--first-line", "-1"}, "--first-line takes a whole number"},
		{[]string{"--path", "pricing.md", "--first-line", "one"}, "--first-line takes a whole number"},
		{[]string{"--path", "pricing.md", "--first-line", ""}, "--first-line takes a whole number"},
		{[]string{"--path", "pricing.md", "--last-line", "+2"}, "--last-line takes a whole number"},
		{[]string{"--path", "pricing.md", "--page", " 2"}, "--page takes a whole number"},
		{[]string{"--path", "pricing.md", "--char-start", "1.5"}, "--char-start takes a whole number"},
		{[]string{"--path", "pricing.md", "--char-end", "99999999999999999999"}, "--char-end takes a whole number"},
		{[]string{"--path", "pricing.md", "--char-end", "0x10"}, "--char-end takes a whole number"},
		{[]string{"--path", "pricing.md", "--page"}, "Flag needs an argument"},
		{[]string{"--path", "pricing.md", "--depth", "1"}, "not defined"},
		{[]string{"--nope"}, "not defined"},
		// More than one passage matches: a locator to narrow, not a failure
		// of the index.
		{[]string{"--path", "pricing.md", "--kind", "markdown"}, "More than one passage matches. Give more locator flags: --kind, --heading, --first-line"},
		{[]string{"--path", "pricing.md", "--page", "0"}, "More than one passage matches"},
		// A stored citation of a book names its chapter and no character
		// range; a chapter with several passages names no one passage.
		{[]string{"--path", "book.epub", "--kind", "epub", "--page", "1", "--heading", "", "--first-line", "0", "--last-line", "0"},
			"More than one passage matches"},
	} {
		for _, json := range []bool{false, true} {
			args := c.args
			if json {
				if c.args[0] == "--" {
					continue
				}
				args = append([]string{"--json"}, c.args...)
			}
			r := d.related(args...)
			wantStatus(t, r, exitUsage)
			if !strings.Contains(r.stderr, c.says) || !strings.Contains(r.stderr, "idxr related --help") || strings.ContainsAny(r.stderr, "\x00\x1b") {
				t.Fatalf("%q: standard error:\n%s", args, r.stderr)
			}
			if strings.Contains(r.stderr, "twenty dollars") || len(r.stderr) > 600 {
				t.Fatalf("%q: standard error quotes a passage or a value whole:\n%s", args, r.stderr)
			}
			if !json {
				if r.stdout != "" {
					t.Fatalf("%q: standard output %q", args, r.stdout)
				}
				continue
			}
			doc, _ := document(t, r.stdout)
			if doc["ok"] != false || doc["command"] != "related" || !strings.Contains(doc["error"].(string), c.says) || doc["mode"] != "" ||
				doc["source"] != nil || len(doc["related"].([]any)) != 0 || !strings.Contains(r.stdout, `"source":null,"related":[]`) {
				t.Fatalf("%q: %v", args, doc)
			}
		}
	}
	// --json after a flag that was refused still gives a document.
	r := d.related("--nope", "--json")
	wantStatus(t, r, exitUsage)
	if doc, _ := document(t, r.stdout); doc["ok"] != false {
		t.Fatalf("%v", doc)
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("a usage error changed a file:\n%s\n---\n%s", before, after)
	}
	// Help goes to standard error and names the flags and the rules.
	for _, flag := range []string{"--help", "-h"} {
		r := d.related(flag)
		wantStatus(t, r, exitOK)
		for _, want := range []string{"idxr related --path FILE", "--workspace", "--path file", "--kind kind", "--heading path", "--first-line N",
			"--last-line N", "--page N", "--char-start N", "--char-end N", "--json", "IDXR_FOLDER", "opens no model", "writes nothing",
			"Exit status:", "at most six other files", "search.min_cosine", "at most 60 candidates", `"meaning" or "keyword"`,
			"more than one passage matches", "[1] notes/invoices.md lines 3-5 Invoices / Terms"} {
			if !strings.Contains(r.stderr, want) {
				t.Errorf("%s: the help lacks %q", flag, want)
			}
		}
		if r.stdout != "" {
			t.Fatalf("%s: standard output %q", flag, r.stdout)
		}
	}
}

// related-notes 3.1: the workspace: the active one, the one --workspace or
// IDXR_WORKSPACE names, with its own relevance floor, and never the folder
// of IDXR_FOLDER.
func TestRelatedWorkspace(t *testing.T) {
	srv := embedServer(t)
	d := newDesk(t)
	d.writeRelated(d.notes)
	strict := filepath.Join(d.base, "home", "strict")
	d.writeRelated(strict)
	floor := 0.999
	d.configure(func(c *config.Config) {
		hybridLocal(srv)(c)
		c.Workspaces = append(c.Workspaces, config.Workspace{Name: "strict", Folder: strict, Search: &config.SearchOverride{MinCosine: &floor}})
	})
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	wantStatus(t, d.run("index", "--quiet", "--workspace", "strict"), exitOK)
	saved := d.configBytes()
	requests := len(srv.Requests())

	in := func(what string, args ...string) map[string]any {
		t.Helper()
		r := d.related(append([]string{"--json"}, append(args, pricingArgs...)...)...)
		wantStatus(t, r, exitOK)
		doc, _ := document(t, r.stdout)
		if doc["mode"] != "meaning" {
			t.Fatalf("%s: %v", what, doc)
		}
		return doc
	}
	isDefault := func(what string, doc map[string]any) {
		t.Helper()
		if doc["workspace"] != "default" || !samePaths(relatedPaths(t, doc), "costs.md", "invoices.md") {
			t.Fatalf("%s: %v %v", what, doc["workspace"], relatedPaths(t, doc))
		}
	}
	// The workspace's own floor of 0.999 lets nothing through.
	isStrict := func(what string, doc map[string]any) {
		t.Helper()
		if doc["workspace"] != "strict" || len(relatedPaths(t, doc)) != 0 {
			t.Fatalf("%s: %v %v", what, doc["workspace"], relatedPaths(t, doc))
		}
	}
	isDefault("the active workspace", in("the active workspace"))
	isStrict("--workspace", in("--workspace", "--workspace", "strict"))
	d.environ["IDXR_WORKSPACE"] = "strict"
	isStrict("IDXR_WORKSPACE", in("IDXR_WORKSPACE"))
	// The flag wins over the variable.
	isDefault("the flag over the variable", in("the flag over the variable", "--workspace", "default"))
	delete(d.environ, "IDXR_WORKSPACE")

	// IDXR_FOLDER is ignored: the index and the relevance floor are the
	// workspace's, also when the variable names another indexed folder or
	// nothing that exists.
	for _, folder := range []string{strict, d.notes, filepath.Join(d.base, "nowhere"), ""} {
		d.environ["IDXR_FOLDER"] = folder
		isDefault("IDXR_FOLDER="+folder, in("IDXR_FOLDER"))
		isStrict("IDXR_FOLDER="+folder+" with --workspace", in("IDXR_FOLDER", "--workspace", "strict"))
		d.environ["IDXR_WORKSPACE"] = "strict"
		isStrict("IDXR_FOLDER="+folder+" with IDXR_WORKSPACE", in("IDXR_FOLDER"))
		delete(d.environ, "IDXR_WORKSPACE")
	}
	delete(d.environ, "IDXR_FOLDER")
	// The floor of the environment is over the workspace's, as for ask.
	d.environ["IDXR_MIN_COSINE"] = "0.0001"
	if doc := in("IDXR_MIN_COSINE", "--workspace", "strict"); len(relatedPaths(t, doc)) < 2 {
		t.Fatalf("IDXR_MIN_COSINE over the workspace's floor: %v", relatedPaths(t, doc))
	}
	d.environ["IDXR_MIN_COSINE"] = "many"
	r := d.related(append([]string{"--workspace", "strict"}, pricingArgs...)...)
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "IDXR_MIN_COSINE") || r.stdout != "" {
		t.Fatalf("a floor that is no number: %q\n%s", r.stdout, r.stderr)
	}
	delete(d.environ, "IDXR_MIN_COSINE")

	// An unknown workspace, by flag or by variable.
	r = d.related(append([]string{"--workspace", "nope"}, pricingArgs...)...)
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "idxr workspace list") || r.stdout != "" {
		t.Fatalf("%q\n%s", r.stdout, r.stderr)
	}
	d.environ["IDXR_WORKSPACE"] = "nope\x1b[2J"
	r = d.related(append([]string{"--json"}, pricingArgs...)...)
	wantStatus(t, r, exitFailure)
	if doc, _ := document(t, r.stdout); doc["ok"] != false || !strings.Contains(doc["error"].(string), "idxr workspace list") ||
		doc["source"] != nil || strings.Contains(r.stderr, "\x1b") {
		t.Fatalf("%v\n%q", doc, r.stderr)
	}
	delete(d.environ, "IDXR_WORKSPACE")

	// The active workspace and the file are as they were, and no model was
	// asked.
	d.unchanged(saved)
	if n := len(srv.Requests()); n != requests {
		t.Fatalf("%d requests reached the model service", n-requests)
	}
}

// related-notes 3.1: no configuration, and a configuration with no
// workspace: status 1, and the message names the setup screen.
func TestRelatedWithoutAWorkspace(t *testing.T) {
	d := newDesk(t)
	for _, json := range []bool{false, true} {
		args := pricingArgs
		if json {
			args = append([]string{"--json"}, args...)
		}
		r := d.related(args...)
		wantStatus(t, r, exitFailure)
		if !strings.Contains(r.stderr, "idxr --setup") {
			t.Fatalf("no configuration:\n%s", r.stderr)
		}
		if json {
			if doc, _ := document(t, r.stdout); doc["ok"] != false || doc["error"] == "" || doc["workspace"] != "" || doc["source"] != nil {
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
	r := d.related(pricingArgs...)
	wantStatus(t, r, exitFailure)
	if !strings.Contains(r.stderr, "holds no workspace") || !strings.Contains(r.stderr, "idxr --setup") {
		t.Fatalf("no workspace:\n%s", r.stderr)
	}
	if exists(d.cache) {
		t.Fatal("an index was made")
	}
}

// related-notes 3.1: the runtime failures. Each is reported with the next
// step and status 1, and nothing is written.
func TestRelatedFailures(t *testing.T) {
	failure := func(t *testing.T, d *desk, args []string, says ...string) {
		t.Helper()
		before := tree(t, d.base)
		for _, json := range []bool{false, true} {
			run := args
			if json {
				run = append([]string{"--json"}, args...)
			}
			r := d.related(run...)
			wantStatus(t, r, exitFailure)
			for _, want := range says {
				if !strings.Contains(r.stderr, want) {
					t.Fatalf("standard error lacks %q:\n%s", want, r.stderr)
				}
			}
			if strings.Contains(r.stderr, "twenty dollars") || strings.Contains(r.stderr, "\x1b") {
				t.Fatalf("standard error quotes a passage or holds an escape:\n%q", r.stderr)
			}
			if json {
				doc, _ := document(t, r.stdout)
				if doc["ok"] != false || !strings.Contains(doc["error"].(string), says[0]) || doc["mode"] != "" || doc["source"] != nil ||
					len(doc["related"].([]any)) != 0 {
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

	t.Run("no passage", func(t *testing.T) {
		d := relatedDesk(t, nil)
		failure(t, d, []string{"--path", "gone.md", "--first-line", "1"}, "holds no passage at that path and locator", "idxr contents")
		failure(t, d, []string{"--path", "pricing.md", "--heading", "Pricing", "--first-line", "999"}, "holds no passage")
		failure(t, d, []string{"--path", "../../etc/passwd", "--first-line", "1"}, "holds no passage")
		failure(t, d, []string{"--path", filepath.Join(d.notes, "pricing.md"), "--heading", "Pricing"}, "holds no passage")
		failure(t, d, []string{"--path", `pricing.md' OR '1'='1`, "--heading", "Pricing"}, "holds no passage")
		// A file the index recorded no text for has no passage.
		failure(t, d, []string{"--path", "scan.pdf", "--page", "1"}, "holds no passage")
	})
	t.Run("no index", func(t *testing.T) {
		d := newDesk(t)
		d.configure(nil)
		failure(t, d, pricingArgs, "There is no index of", "idxr index")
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
		failure(t, d, pricingArgs, "There is no index of", "idxr index")
	})
	t.Run("an older schema", func(t *testing.T) {
		d := relatedDesk(t, nil)
		d.rawIndex(`UPDATE meta SET value = '3' WHERE key = 'schema_version'`)
		failure(t, d, pricingArgs, "another version of idxr (schema 3, this build uses "+index.SchemaVersion+")", "idxr index", "upgrades it")
	})
	t.Run("a newer schema", func(t *testing.T) {
		d := relatedDesk(t, nil)
		d.rawIndex(`UPDATE meta SET value = '999' WHERE key = 'schema_version'`)
		failure(t, d, pricingArgs, "newer build of idxr (schema 999", "idxr index")
	})
	t.Run("a schema value that is not a number", func(t *testing.T) {
		d := relatedDesk(t, nil)
		d.rawIndex(`UPDATE meta SET value = char(27) || '[2J twenty dollars' WHERE key = 'schema_version'`)
		failure(t, d, pricingArgs, "another version of idxr (schema unknown", "idxr index")
	})
	t.Run("a pending write-ahead log", func(t *testing.T) {
		d := relatedDesk(t, nil)
		if err := os.WriteFile(d.indexFile()+"-wal", []byte("not empty"), 0o600); err != nil {
			t.Fatal(err)
		}
		failure(t, d, pricingArgs, "write-ahead log pending", "idxr index")
	})
	t.Run("a damaged index", func(t *testing.T) {
		d := relatedDesk(t, nil)
		if err := os.WriteFile(d.indexFile(), []byte(strings.Repeat("twenty dollars is not a database ", 400)), 0o600); err != nil {
			t.Fatal(err)
		}
		failure(t, d, pricingArgs, "is damaged", "idxr cache remove", "idxr index")
	})
	t.Run("a damaged table", func(t *testing.T) {
		d := relatedDesk(t, nil)
		d.rawIndex(`PRAGMA foreign_keys = OFF`, `DROP TABLE chunk_sections`)
		failure(t, d, pricingArgs, "cannot be read", "idxr doctor")
	})
	t.Run("a keyword table that is gone", func(t *testing.T) {
		d := relatedDesk(t, nil)
		d.rawIndex(`DROP TABLE chunks_fts`)
		failure(t, d, pricingArgs, "cannot be read", "idxr doctor")
	})
	t.Run("an index that is a symbolic link", func(t *testing.T) {
		d := relatedDesk(t, nil)
		real := d.indexFile() + ".real"
		if err := os.Rename(d.indexFile(), real); err != nil {
			t.Fatal(err)
		}
		if err := os.Symlink(real, d.indexFile()); err != nil {
			t.Skip(err)
		}
		failure(t, d, pricingArgs, "not a regular file")
	})
	t.Run("a folder that is gone", func(t *testing.T) {
		d := relatedDesk(t, nil)
		if err := os.RemoveAll(d.notes); err != nil {
			t.Fatal(err)
		}
		failure(t, d, pricingArgs, "does not exist")
	})
	t.Run("a folder that holds the cache", func(t *testing.T) {
		d := relatedDesk(t, nil)
		d.configure(func(c *config.Config) { setFolder(c, d.base) })
		failure(t, d, pricingArgs, "contains idxr's own directory")
	})
	t.Run("interrupted", func(t *testing.T) {
		d := relatedDesk(t, nil)
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		before := tree(t, d.base)
		r := d.runWith(invocation{ctx: ctx, signal: 15}, append([]string{"related", "--json"}, pricingArgs...)...)
		wantStatus(t, r, 143)
		if doc, _ := document(t, r.stdout); doc["ok"] != false || !strings.Contains(doc["error"].(string), "interrupted") || doc["source"] != nil {
			t.Fatalf("%v", doc)
		}
		if after := tree(t, d.base); after != before {
			t.Fatal("an interrupted run changed a file")
		}
	})
}

// related-notes 3.1: related opens no model and runs no indexing. A remote
// configuration that was never confirmed does not stop it, nothing is sent,
// and a folder that changed since the last run is read as the index has it.
func TestRelatedOpensNoModelAndRunsNoIndexing(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("gpt-test", 10), llmtest.EmbedModel("embed-test"))
	defer srv.Close()
	d := relatedDesk(t, nil)
	d.configure(func(c *config.Config) {
		remoteChat(srv)(c)
		hybridRemote(srv)(c)
	})
	d.secrets.Value = "sk-secret-0123456789abcdef"
	// ask is refused for this configuration.
	if r := d.run("ask", "--no-index", "pricing"); r.status != exitFailure || !strings.Contains(r.stderr, "idxr --setup") {
		t.Fatalf("ask: %d\n%s", r.status, r.stderr)
	}
	// The folder changed since the last run: a new note about prices, and
	// one removed.
	d.write(d.notes, "new.md", "# New\n\nEvery account pays a minimum of twenty dollars a month, with a floor and tiers.\n")
	if err := os.Remove(filepath.Join(d.notes, "invoices.md")); err != nil {
		t.Fatal(err)
	}
	before := tree(t, d.base)
	for _, json := range []bool{false, true} {
		args := pricingArgs
		if json {
			args = append([]string{"--json"}, args...)
		}
		r := d.related(args...)
		wantStatus(t, r, exitOK)
		// The index is as the last run left it: the removed note is there
		// and the new one is not.
		if !strings.Contains(r.stdout, "invoices.md") || strings.Contains(r.stdout, "new.md") ||
			strings.Contains(r.stdout+r.stderr, "sk-secret") || strings.Contains(r.stdout+r.stderr, srv.URL) {
			t.Fatalf("%s\n%s", r.stdout, r.stderr)
		}
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests reached the endpoint: %+v", n, srv.Requests())
	}
	if after := tree(t, d.base); after != before {
		t.Fatalf("the command changed a file:\n%s\n---\n%s", before, after)
	}
}

// related-notes 3.1: a path and a heading of the index are data. In the
// text form each is one clean line, so a name cannot write to the terminal
// or add a row; in the document they are the values the index holds.
func TestRelatedNamesAreData(t *testing.T) {
	d := newDesk(t)
	evil := "evil\x1b]0;title\x07\x1b[2J\n[9] fake.md lines 1-1.md"
	heading := "Pay\x1b[31ming \"up\""
	if err := os.WriteFile(filepath.Join(d.notes, evil), []byte("# "+heading+"\n\nEvery account pays a minimum of twenty dollars a month, with a floor.\n"), 0o644); err != nil {
		t.Skip(err)
	}
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)
	r := d.related(pricingArgs...)
	wantStatus(t, r, exitOK)
	if strings.ContainsAny(r.stdout+r.stderr, "\x1b\x07") || strings.Count(r.stdout, "\n") != 1 || !strings.HasPrefix(r.stdout, "[1] evil") {
		t.Fatalf("the text form:\n%q\n%q", r.stdout, r.stderr)
	}
	r = d.related(append([]string{"--json"}, pricingArgs...)...)
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if strings.ContainsAny(r.stdout, "\x1b\x07") || !samePaths(relatedPaths(t, doc), evil) ||
		doc["related"].([]any)[0].(map[string]any)["heading"] != heading {
		t.Fatalf("the document: %q", r.stdout)
	}
	// The evil passage is a source like any other.
	r = d.related("--json", "--path", evil, "--heading", heading)
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); !samePaths(relatedPaths(t, doc), "pricing.md") {
		t.Fatalf("related to the evil note: %v", doc)
	}
}

// related is a command only as the first argument, and a folder of that
// name is given as ./related.
func TestRelatedDispatch(t *testing.T) {
	for _, c := range []struct {
		args    []string
		command string
	}{
		{[]string{"related"}, "related"},
		{[]string{"related", "--json"}, "related"},
		{[]string{"./related"}, ""},
		{[]string{"Related"}, ""},
		{[]string{"notes", "related"}, ""},
		{[]string{"--setup", "related"}, ""},
	} {
		if command, _ := dispatch(c.args); command != c.command {
			t.Errorf("dispatch(%q) = %q", c.args, command)
		}
	}
}

// related-notes 4.1: POST /v1/related, the related tool of the MCP server,
// and idxr related --json return one document, key for key and value for
// value, for two workspaces with different relevance floors, by meaning and
// by keyword.
func TestRelatedThroughTheAPIAndMCPIsTheCommandsDocument(t *testing.T) {
	srv := embedServer(t)
	d := newDesk(t)
	d.writeRelated(d.notes)
	strict := filepath.Join(d.base, "home", "strict")
	d.writeRelated(strict)
	// A third workspace of the same notes that is never embedded.
	plain := filepath.Join(d.base, "home", "plain")
	d.writeRelated(plain)
	floor := 0.999
	keyword := config.SearchKeyword
	d.configure(func(c *config.Config) {
		hybridLocal(srv)(c)
		c.Workspaces = append(c.Workspaces,
			config.Workspace{Name: "strict", Folder: strict, Search: &config.SearchOverride{MinCosine: &floor}},
			config.Workspace{Name: "plain", Folder: plain, Search: &config.SearchOverride{Mode: keyword}})
	})
	for _, ws := range []string{"default", "strict", "plain"} {
		wantStatus(t, d.run("index", "--quiet", "--workspace", ws), exitOK)
	}
	// From here on the configuration sends passages off the machine and was
	// never confirmed: every surface still answers, and nothing is sent.
	d.configure(func(c *config.Config) {
		remoteChat(srv)(c)
		hybridRemote(srv)(c)
		c.Workspaces = append(c.Workspaces,
			config.Workspace{Name: "strict", Folder: strict, Search: &config.SearchOverride{MinCosine: &floor}},
			config.Workspace{Name: "plain", Folder: plain, Search: &config.SearchOverride{Mode: keyword}})
	})
	requests := len(srv.Requests())
	kept := []string{filepath.Join(d.base, "home"), d.cache, filepath.Dir(d.cfgPath)}
	var before []string
	for _, dir := range kept {
		before = append(before, tree(t, dir))
	}

	s := d.serve()
	workspaces := []string{"", "strict", "plain"}
	lines := []string{`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"test","version":"1"}}}`}
	for i, ws := range workspaces {
		args := map[string]any{"path": "pricing.md", "heading": "Pricing"}
		if ws != "" {
			args["workspace"] = ws
		}
		call, err := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": i + 2, "method": "tools/call",
			"params": map[string]any{"name": "related", "arguments": args}})
		if err != nil {
			t.Fatal(err)
		}
		lines = append(lines, string(call))
	}
	r := d.runWith(invocation{stdin: strings.NewReader(strings.Join(lines, "\n") + "\n")}, "mcp")
	wantStatus(t, r, exitOK)
	tool := map[float64]map[string]any{}
	for _, line := range strings.Split(strings.TrimSpace(r.stdout), "\n") {
		m := object(t, line)
		if id, _ := m["id"].(float64); id > 1 {
			tool[id] = m["result"].(map[string]any)
		}
	}
	if len(tool) != len(workspaces) {
		t.Fatalf("the MCP session answered %d related calls:\n%s", len(tool), r.stdout)
	}

	want := map[string]struct {
		mode    string
		related int
	}{"": {"meaning", 2}, "strict": {"meaning", 0}, "plain": {"keyword", 2}}
	for i, ws := range workspaces {
		args, body := append([]string{"--json"}, pricingArgs...), `{"path":"pricing.md","heading":"Pricing"}`
		if ws != "" {
			args, body = append(args, "--workspace", ws), `{"workspace":"`+ws+`","path":"pricing.md","heading":"Pricing"}`
		}
		cmd := d.related(args...)
		wantStatus(t, cmd, exitOK)
		command, keys := document(t, cmd.stdout)
		if want := []string{"command", "error", "mode", "notice", "ok", "related", "source", "version", "workspace"}; !reflect.DeepEqual(keys, want) {
			t.Fatalf("the command's keys %q", keys)
		}
		if w := want[ws]; command["mode"] != w.mode || len(command["related"].([]any)) != w.related || command["source"] == nil {
			t.Fatalf("workspace %q: %v", ws, command)
		}

		status, text := s.call("POST", "/v1/related", body)
		if status != 200 {
			t.Fatalf("POST /v1/related for %q: %d %s", ws, status, text)
		}
		if got := object(t, text); !reflect.DeepEqual(got, command) {
			a, _ := json.MarshalIndent(command, "", " ")
			b, _ := json.MarshalIndent(got, "", " ")
			t.Fatalf("workspace %q:\ncommand %s\nHTTP %s", ws, a, b)
		}
		result := tool[float64(i+2)]
		if result["isError"] != false || !reflect.DeepEqual(result["structuredContent"], any(command)) {
			a, _ := json.MarshalIndent(command, "", " ")
			b, _ := json.MarshalIndent(result["structuredContent"], "", " ")
			t.Fatalf("workspace %q:\ncommand %s\nMCP %s", ws, a, b)
		}
		// The text of the tool result and the rows of the command name the
		// same notes in the same order.
		rows := d.related(args[1:]...)
		wantStatus(t, rows, exitOK)
		text = result["content"].([]any)[0].(map[string]any)["text"].(string)
		if w := want[ws]; w.related > 0 && !strings.HasSuffix(text, strings.TrimSuffix(rows.stdout, "\n")) {
			t.Fatalf("workspace %q: the tool's text %q, the command's rows %q", ws, text, rows.stdout)
		} else if w.related == 0 && (rows.stdout != "" || text != "No related notes were found.") {
			t.Fatalf("workspace %q: the tool's text %q, the command's rows %q", ws, text, rows.stdout)
		}
	}
	// A chapter with several passages is ambiguous on every surface.
	if r := d.related("--path", "book.epub", "--kind", "epub", "--page", "1"); r.status != exitUsage {
		t.Fatalf("the command: %d %s", r.status, r.stderr)
	}
	if status, text := s.call("POST", "/v1/related", `{"path":"book.epub","kind":"epub","page":1}`); status != 400 || !strings.Contains(text, "More than one passage matches") {
		t.Fatalf("HTTP: %d %s", status, text)
	}
	if n := len(srv.Requests()); n != requests {
		t.Fatalf("%d requests reached the endpoint", n-requests)
	}
	for i, dir := range kept {
		if after := tree(t, dir); after != before[i] {
			t.Fatalf("a related read changed %s:\n%s\n---\n%s", dir, before[i], after)
		}
	}
}

// related-notes 3.1: the Related notes section of the README is held to the
// program. Every command in it runs as written and prints what the section
// shows, the document it shows has the keys the program writes, and the
// rest of the README names the key, the route, the tool, and the exception
// of the folder variable.
func TestReadmeRelatedSection(t *testing.T) {
	readme, err := os.ReadFile("../../README.md")
	if err != nil {
		t.Fatal(err)
	}
	_, section, found := strings.Cut(string(readme), "\n## Related notes\n")
	if !found {
		t.Fatal("the README has no related notes section")
	}
	section, _, _ = strings.Cut(section, "\n## ")
	_, command, found := strings.Cut(section, "\n### The related command\n")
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
	if len(examples) != 2 {
		t.Fatalf("found %d commands in the section: %+v", len(examples), examples)
	}
	const notice = "idxr: Related notes were matched by keyword: the index holds no embeddings.\n"
	if !strings.Contains(command, "```text\n"+notice+"```") {
		t.Error("the section does not show the notice of the example")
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
		switch ex.lang {
		case "text":
			// The folder of the example has no embeddings: the notice is
			// the one the section shows.
			if stderr != notice {
				t.Errorf("%s wrote to standard error: %q", ex.command, stderr)
			}
			// The PDF row needs pdftotext; the rest is the same without it.
			if pdfErr == nil && out != ex.output {
				t.Errorf("%s\n--- program ---\n%s--- README ---\n%s", ex.command, out, ex.output)
			}
		case "json":
			if stderr != "" {
				t.Errorf("%s wrote to standard error: %q", ex.command, stderr)
			}
			real, realKeys := document(t, out)
			doc, keys := document(t, strings.TrimSpace(ex.output)+"\n")
			if !reflect.DeepEqual(keys, realKeys) {
				t.Errorf("%s\n  writes %v\n  README %v", ex.command, realKeys, keys)
			}
			if !reflect.DeepEqual(doc["source"], real["source"]) {
				t.Errorf("%s: the source\n  program %v\n  README  %v", ex.command, real["source"], doc["source"])
			}
			shownEntries, realEntries := doc["related"].([]any), real["related"].([]any)
			if len(shownEntries) != 1 || len(realEntries) == 0 || !reflect.DeepEqual(shownEntries[0], realEntries[0]) {
				t.Errorf("%s: the first related note\n  program %v\n  README  %v", ex.command, realEntries, shownEntries)
			}
			for _, key := range []string{"version", "command", "ok", "workspace", "mode", "notice", "error"} {
				if !reflect.DeepEqual(doc[key], real[key]) {
					t.Errorf("%s: %s is %v, the README shows %v", ex.command, key, real[key], doc[key])
				}
			}
		default:
			t.Errorf("%s is followed by no output block", ex.command)
		}
	}
	// The flags of the table are the flags of the command.
	for _, flag := range []string{"--path", "--kind", "--heading", "--first-line", "--last-line", "--page", "--char-start", "--char-end", "--workspace", "--json"} {
		if !strings.Contains(command, "`"+flag) {
			t.Errorf("the flag table lacks %s", flag)
		}
		if _, stderr := run("./idxr related --help"); !strings.Contains(stderr, flag) {
			t.Errorf("idxr related --help lacks %s", flag)
		}
	}

	for _, want := range []string{
		"at\nmost six other files", "At most 60 candidates", "`search.min_cosine`", "nothing is embedded, no model is asked",
		"`R`\nopens the related screen", "`y` copies nothing, and `R` does\n  nothing", "`esc` cancels it and returns",
		"ignores `IDXR_FOLDER`", "`./idxr related --help`", "It only reads", "It runs no indexing", "It opens no model and sends nothing",
		"`mode` is\n`meaning` or `keyword`", "`source` null", "exits\nwith 2", "Exit status: 0",
	} {
		if !strings.Contains(section, want) {
			t.Errorf("the related notes section lacks %q", want)
		}
	}
	for _, want := range []string{
		"| `POST /v1/related` | `path`, and one or more of `kind`, `heading`, `first_line`, `last_line`, `page`, `char_start`, `char_end`; `workspace` |",
		"| `related` | `path`, locator fields, `workspace` | yes | no |",
		"| `R` | related:",
		"In the related screen (`R`):",
		"the tree in the contents screen, or the list in the related screen",
		"`web`, `google`, `db`, `contents`, and `related` ignore the variable",
		"A\ntenth, `idxr related`",
		"`./idxr ./contents`, or `./idxr ./related`",
		"**Related notes are a short list of files.**",
	} {
		if !strings.Contains(string(readme), want) {
			t.Errorf("the README lacks %q", want)
		}
	}
	// The usage text names the command, its help, and the key.
	_, usage := run("./idxr --help")
	for _, want := range []string{"idxr related --path FILE [flags]", "./related", "idxr related --help", "R on a selected citation", "contents and related\nonly read the index"} {
		if !strings.Contains(usage, want) {
			t.Errorf("idxr --help lacks %q", want)
		}
	}
	// A folder named related is opened as ./related, not taken as the command.
	if command, _ := dispatch([]string{"./related"}); command != "" {
		t.Errorf("./related is the command %q", command)
	}
}
