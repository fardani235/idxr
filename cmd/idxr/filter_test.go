package main

import (
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/config"
	"idxr/internal/llm/llmtest"
)

const alphaNote = "# Alpha\n\n## Pricing\n\nAlpha pricing has a floor of ten dollars a month.\n"

// filterDesk is the desk with one more note, in projects/alpha.
func filterDesk(t *testing.T) *desk {
	t.Helper()
	d := newDesk(t)
	d.write(filepath.Join(d.notes, "projects", "alpha"), "plan.md", alphaNote)
	return d
}

// query-filters 5.1: the document carries the filters as applied, the
// question as typed, and the line on standard error names them.
func TestAskFilters(t *testing.T) {
	d := filterDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(localChat(srv))

	q := "folder:projects/alpha/ kind:md heading:pricing section:\"Alpha / Pricing\" after:2000-01-01 before:2999-01-01 pricing floor"
	r := d.run("ask", "--json", q)
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	want := map[string]any{
		"folder": []any{"projects/alpha"}, "file": []any{}, "kind": []any{"markdown"}, "heading": []any{"pricing"},
		"section": []any{"Alpha / Pricing"}, "after": "2000-01-01", "before": "2999-01-01",
	}
	if !reflect.DeepEqual(doc["filters"], want) {
		t.Fatalf("filters %v\nwant %v", doc["filters"], want)
	}
	if doc["question"] != q {
		t.Fatalf("question %q", doc["question"])
	}
	for _, c := range doc["citations"].([]any) {
		if p := c.(map[string]any)["path"]; p != "projects/alpha/plan.md" {
			t.Fatalf("a citation outside the filter: %v", p)
		}
	}
	line := "idxr: Filters: folder:projects/alpha kind:markdown heading:pricing section:\"Alpha / Pricing\" after:2000-01-01 before:2999-01-01.\n"
	if strings.Count(r.stderr, line) != 1 {
		t.Fatalf("standard error with --json:\n%s", r.stderr)
	}
	// The model saw the question without its filters.
	reqs := chatRequests(srv)
	body := reqs[len(reqs)-1].Body
	if !strings.Contains(body, "pricing floor") {
		t.Fatalf("prompt: %s", body)
	}
	for _, f := range []string{"folder:", "kind:", "heading:", "after:", "before:", "2999-01-01"} {
		if strings.Contains(body, f) {
			t.Fatalf("the prompt holds %q: %s", f, body)
		}
	}

	// The text form, and --quiet, write the line too.
	for _, args := range [][]string{{"ask", "kind:md pricing floor"}, {"ask", "--quiet", "kind:md pricing floor"}} {
		r = d.run(args...)
		wantStatus(t, r, exitOK)
		if !strings.Contains(r.stderr, "idxr: Filters: kind:markdown.\n") {
			t.Fatalf("%v: standard error:\n%s", args, r.stderr)
		}
	}
	// --quiet hides everything else.
	if strings.TrimSpace(r.stderr) != "idxr: Filters: kind:markdown." {
		t.Fatalf("--quiet standard error:\n%s", r.stderr)
	}
	// No filter, no line, and every filters value is empty.
	r = d.run("ask", "--json", "pricing floor")
	wantStatus(t, r, exitOK)
	if strings.Contains(r.stderr, "Filters:") {
		t.Fatalf("a line with no filter:\n%s", r.stderr)
	}
	doc, _ = document(t, r.stdout)
	if !reflect.DeepEqual(doc["filters"], map[string]any{"folder": []any{}, "file": []any{}, "kind": []any{}, "heading": []any{}, "section": []any{}, "after": "", "before": ""}) {
		t.Fatalf("filters %v", doc["filters"])
	}
}

// The line is written for a filtered question that found nothing, had no
// room, or had no model: the filter is part of the request.
func TestAskFilterLineOnEveryOutcome(t *testing.T) {
	d := filterDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(localChat(srv))

	for _, quiet := range []bool{false, true} {
		args := []string{"ask"}
		if quiet {
			args = append(args, "--quiet")
		}
		// Nothing matches the filter, though the words are in the folder.
		r := d.run(append(args, "folder:projects/beta pricing floor")...)
		wantStatus(t, r, exitNoPassage)
		if !strings.Contains(r.stderr, "idxr: Filters: folder:projects/beta.") {
			t.Fatalf("no passages: %s", r.stderr)
		}
		r = d.run(append(args, "--json", "folder:projects/beta pricing floor")...)
		doc, _ := document(t, r.stdout)
		if doc["outcome"] != outcomeNoPassages || !strings.Contains(r.stderr, "Filters: folder:projects/beta.") {
			t.Fatalf("no passages: %v\n%s", doc, r.stderr)
		}
	}
	if srv.Count("/api/chat") != 0 {
		t.Fatal("the model was called with no passage")
	}

	d.configure(func(c *config.Config) { localChat(srv)(c); c.Chat.ContextTokens = 600 })
	r := d.run("ask", "--quiet", "kind:pdf kind:md pricing floor")
	wantStatus(t, r, exitNoPassage)
	if !strings.Contains(r.stderr, "idxr: Filters: kind:pdf kind:markdown.") || !strings.Contains(r.stderr, "too small") {
		t.Fatalf("no room: %s", r.stderr)
	}

	d.configure(nil)
	r = d.run("ask", "--json", "--quiet", "kind:md pricing floor")
	wantStatus(t, r, exitFailure)
	doc, _ := document(t, r.stdout)
	if doc["outcome"] != outcomeNoModel || !strings.Contains(r.stderr, "idxr: Filters: kind:markdown.") {
		t.Fatalf("no model: %v\n%s", doc, r.stderr)
	}
}

// query-filters 5.1: an invalid filter and filters alone are usage errors,
// before the index run, the search, or any model call.
func TestAskRefusesAFilter(t *testing.T) {
	d := filterDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(localChat(srv))

	for _, c := range []struct{ q, says string }{
		{"kind:doc pricing", `kind:"doc"`},
		{"after:2026-13-01 pricing", `after:"2026-13-01"`},
		{"after:2026-02-01 before:2026-01-01 pricing", "after:2026-02-01 before:2026-01-01"},
		{`folder:"My Notes pricing`, "no closing quote"},
		{"folder:notes kind:md", "Add a question"},
		{"kind:\x1b]0;title\x07 pricing", `kind:"`},
	} {
		for _, json := range []bool{false, true} {
			args := []string{"ask"}
			if json {
				args = append(args, "--json")
			}
			r := d.run(append(args, c.q)...)
			wantStatus(t, r, exitUsage)
			if !strings.Contains(r.stderr, c.says) || !strings.Contains(r.stderr, "idxr ask --help") {
				t.Fatalf("%q: standard error:\n%s", c.q, r.stderr)
			}
			if strings.Contains(r.stderr, "indexing") || strings.ContainsAny(r.stderr, "\x1b\x07") {
				t.Fatalf("%q: standard error:\n%s", c.q, r.stderr)
			}
			if !json {
				if r.stdout != "" {
					t.Fatalf("%q: standard output %q", c.q, r.stdout)
				}
				continue
			}
			doc, _ := document(t, r.stdout)
			if doc["outcome"] != outcomeError || !strings.Contains(doc["error"].(string), c.says) {
				t.Fatalf("%q: %v", c.q, doc)
			}
			if !reflect.DeepEqual(doc["filters"], map[string]any{"folder": []any{}, "file": []any{}, "kind": []any{}, "heading": []any{}, "section": []any{}, "after": "", "before": ""}) {
				t.Fatalf("%q: filters %v", c.q, doc["filters"])
			}
		}
	}
	if n := len(srv.Requests()); n != 0 {
		t.Fatalf("%d requests to the model service", n)
	}
	if exists(d.cache) {
		t.Fatalf("an index was made:\n%s", tree(t, d.cache))
	}
}
