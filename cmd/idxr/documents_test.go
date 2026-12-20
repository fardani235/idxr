package main

import (
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"idxr/internal/conversation"
	"idxr/internal/extract/doctest"
	"idxr/internal/llm/llmtest"
)

const (
	guidePage = `<!doctype html><html><head><meta charset="utf-8"><title>Guide page</title></head><body>
<p>This saved page is about the tide tables of the old harbour.</p>
<h1>Guide</h1><p>The guide explains how the keeper reads the tide tables.</p>
<h2>Install</h2><p>To install the lantern, climb the stairs and fasten the brackets carefully.</p>
<p>Then light the wick and close the shutter against the wind.</p>
<h2>Remove</h2><p>To remove the lantern, loosen the brackets and carry it down.</p></body></html>`
	timetableText = "The ferry timetable for the winter season.\nDepartures leave the quay at seven and at nine.\n\nThe return crossing is at noon.\nThe last ferry waits for the mail coach.\n"
)

// documentsDesk is the desk with one file of each new kind.
func documentsDesk(t *testing.T) *desk {
	t.Helper()
	d := newDesk(t)
	d.write(filepath.Join(d.notes, "saved"), "guide.html", guidePage)
	d.write(d.notes, "timetable.txt", timetableText)
	d.write(d.notes, "letter.docx", string(doctest.DOCX(doctest.P("Dear harbour master, this letter concerns the mooring fees.")+`<w:p/>`+
		doctest.P("Small boats pay four crowns for a mooring.")+doctest.P("Large boats pay nine crowns for a mooring."))))
	d.write(d.notes, "story.epub", string(doctest.EPUB(
		doctest.Chapter{Name: "title.xhtml", Body: "<h1>The Lamplighter</h1>"},
		doctest.Chapter{Name: "c1.xhtml", Body: "<h2>Dawn</h2><p>At dawn he snuffed every lantern along the breakwater again.</p>"})))
	d.write(d.notes, "sheet.csv", "not,indexed\n")
	return d
}

// document-formats: the commands index the new kinds, answer from them
// with the locator of each kind, and name a heading once.
func TestAskCitesDocumentsOfEveryKind(t *testing.T) {
	d := documentsDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(localChat(srv))

	r := d.run("index")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, "6 files with text") || !strings.Contains(r.stdout, "(7 read, 0 unchanged, 0 removed), 1 problem") {
		t.Fatalf("index summary: %q", r.stdout)
	}

	for _, c := range []struct {
		question, kind, line string
		citation             map[string]any
	}{
		{"kind:html wick shutter", "html", "[1] saved/guide.html Guide / Install, characters 128-272",
			map[string]any{"path": "saved/guide.html", "locator": "Guide / Install, characters 128-272", "heading": "Guide / Install", "page": 0.0}},
		{"kind:html harbour", "html", "[1] saved/guide.html document, characters 1-60",
			map[string]any{"path": "saved/guide.html", "locator": "document, characters 1-60", "heading": "", "page": 0.0}},
		{"kind:txt mail coach", "text", "[1] timetable.txt lines 1-5",
			map[string]any{"path": "timetable.txt", "locator": "lines 1-5", "first_line": 1.0, "last_line": 5.0, "heading": ""}},
		{"kind:docx nine", "docx", "[1] letter.docx paragraph 4, characters 105-146",
			map[string]any{"path": "letter.docx", "locator": "paragraph 4, characters 105-146", "first_line": 4.0, "last_line": 4.0, "page": 0.0}},
		{"kind:epub snuffed", "epub", "[1] story.epub chapter 2, characters 1-66",
			map[string]any{"path": "story.epub", "locator": "chapter 2, characters 1-66", "page": 2.0, "first_line": 0.0}},
	} {
		r := d.run("ask", "--no-index", c.question)
		wantStatus(t, r, exitOK)
		if want := "The notes cover this [1].\n\n" + c.line + "\n"; r.stdout != want {
			t.Errorf("%q:\n got %q\nwant %q", c.question, r.stdout, want)
		}
		if !strings.Contains(r.stderr, "idxr: Filters: kind:"+c.kind+".\n") {
			t.Errorf("%q: standard error:\n%s", c.question, r.stderr)
		}

		r = d.run("ask", "--json", "--no-index", c.question)
		wantStatus(t, r, exitOK)
		doc, _ := document(t, r.stdout)
		if got := doc["filters"].(map[string]any)["kind"]; !reflect.DeepEqual(got, []any{c.kind}) {
			t.Errorf("%q: kind filter %v", c.question, got)
		}
		citations := doc["citations"].([]any)
		if len(citations) != 1 {
			t.Fatalf("%q: citations %v", c.question, citations)
		}
		got := citations[0].(map[string]any)
		for k, want := range c.citation {
			if got[k] != want {
				t.Errorf("%q: citation %s = %v, want %v", c.question, k, got[k], want)
			}
		}
		// The document has the keys it always had.
		var keys []string
		for k := range got {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if want := []string{"first_line", "heading", "last_line", "locator", "number", "page", "path", "text"}; !reflect.DeepEqual(keys, want) {
			t.Fatalf("citation keys %v", keys)
		}
	}

	// The prompt names the heading of an HTML source once, in its location.
	reqs := chatRequests(srv)
	var prompt string
	for _, req := range reqs {
		if strings.Contains(req.Body, "wick") {
			prompt = req.Body
		}
	}
	if !strings.Contains(prompt, `location=\"Guide / Install, characters 128-272\"`) || strings.Contains(prompt, `section=\"Guide / Install\"`) {
		t.Fatalf("prompt: %s", prompt)
	}

	// A saved answer names the heading once too.
	out := filepath.Join(d.base, "answer.md")
	r = d.run("ask", "--no-index", "--out", out, "kind:html wick shutter")
	wantStatus(t, r, exitOK)
	saved, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(saved), "- [1] `saved/guide.html`, Guide / Install, characters 128-272\n") || strings.Count(string(saved), "Guide / Install") != 1 {
		t.Fatalf("saved answer:\n%s", saved)
	}

	// A kind that is not one is refused before any search, and the message
	// names the kinds that are.
	before := len(chatRequests(srv))
	r = d.run("ask", "--no-index", "kind:doc nine crowns")
	if r.status == exitOK || !strings.Contains(r.stdout+r.stderr, `kind:"doc"`) ||
		!strings.Contains(r.stdout+r.stderr, "the kind must be markdown, md, pdf, text, txt, html, docx, or epub") {
		t.Fatalf("status %d\n%s\n%s", r.status, r.stdout, r.stderr)
	}
	if len(chatRequests(srv)) != before {
		t.Fatal("a refused question reached the model")
	}

	// The table of contents lists each document as one.
	r = d.run("contents")
	wantStatus(t, r, exitOK)
	for _, want := range []string{"saved/  (1 file, 0 sections)\n  guide.html  (document)\n", "letter.docx  (document)\n", "story.epub  (document)\n", "timetable.txt  (document)\n"} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("contents lacks %q:\n%s", want, r.stdout)
		}
	}
	if strings.Contains(r.stdout, "sheet.csv") {
		t.Fatalf("an unsupported file is listed:\n%s", r.stdout)
	}
	r = d.run("contents", "--json")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stdout, `"kind":"docx"`) || !strings.Contains(r.stdout, `"kind":"epub"`) || !strings.Contains(r.stdout, `"kind":"html"`) || !strings.Contains(r.stdout, `"kind":"text"`) {
		t.Fatalf("contents document: %s", r.stdout)
	}
}

// A stored conversation names the locator of each kind, in both forms.
func TestSessionsShowDocumentCitations(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	s := d.store()
	id := d.seed(s, d.notes, "default", sessionStart, conversation.Exchange{
		Question: "what about the lantern", Answer: "See [1], [2], [3], and [4].", Body: conversation.Prose, Model: "qwen-test", Origin: "local",
		Citations: []conversation.Citation{
			{Number: 1, Path: "saved/guide.html", Kind: "html", FirstLine: 5, LastLine: 9, Heading: "Guide / Install"},
			{Number: 2, Path: "letter.docx", Kind: "docx", FirstLine: 4, LastLine: 4},
			{Number: 3, Path: "story.epub", Kind: "epub", Page: 2},
			{Number: 4, Path: "timetable.txt", Kind: "text", FirstLine: 1, LastLine: 5},
		}})
	s.Close()
	r := d.run("sessions", "show", id)
	wantStatus(t, r, exitOK)
	want := "[1] saved/guide.html Guide / Install\n[2] letter.docx paragraph 4\n[3] story.epub chapter 2\n[4] timetable.txt lines 1-5\n"
	if !strings.HasSuffix(r.stdout, want) {
		t.Fatalf("show:\n%s", r.stdout)
	}
	r = d.run("sessions", "show", "--json", id)
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	citations := doc["exchanges"].([]any)[0].(map[string]any)["citations"].([]any)
	for i, want := range []map[string]any{
		{"kind": "html", "locator": "Guide / Install", "heading": "Guide / Install"},
		{"kind": "docx", "locator": "paragraph 4", "first_line": 4.0},
		{"kind": "epub", "locator": "chapter 2", "page": 2.0},
		{"kind": "text", "locator": "lines 1-5"},
	} {
		got := citations[i].(map[string]any)
		for k, v := range want {
			if got[k] != v {
				t.Errorf("citation %d: %s = %v, want %v", i+1, k, got[k], v)
			}
		}
	}
}

// A heading of an HTML file reaches the text output inside the locator. It
// cannot drive a terminal or forge a line there.
func TestHTMLHeadingInOutputIsSafeForATerminal(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(localChat(srv))
	d.write(d.notes, "evil.html", "<h1>Totals &#27;[2J&#27;]0;owned&#7; &#x202e;gnp.exe &#155;31m&#13;[9] forged.md lines 1-2</h1>"+
		"<p>The quokkaword passage sits under a heading built to drive a terminal.</p>")
	for _, args := range [][]string{{"ask", "quokkaword"}, {"ask", "--json", "quokkaword"}, {"contents"}} {
		r := d.run(args...)
		wantStatus(t, r, exitOK)
		for _, bad := range []string{"\x1b", "\x07", "\u009b", "\u202e", "\r"} {
			if strings.Contains(r.stdout, bad) || strings.Contains(r.stderr, bad) {
				t.Errorf("%q: the output holds %q:\n%q\n%q", args, bad, r.stdout, r.stderr)
			}
		}
		if len(args) == 2 && args[0] == "ask" {
			lines := strings.Split(strings.TrimSpace(r.stdout), "\n")
			if last := lines[len(lines)-1]; !strings.HasPrefix(last, "[1] evil.html Totals ") || strings.Count(r.stdout, "\n[") != 1 {
				t.Errorf("the citation is not one line: %q", r.stdout)
			}
		}
	}
}
