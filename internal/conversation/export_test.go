package conversation

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/parser"
	"github.com/yuin/goldmark/renderer/html"
	gtext "github.com/yuin/goldmark/text"
)

var zone = time.FixedZone("test", 7*3600)

func talk() (Session, []Exchange) {
	s := Session{ID: "20261209T101500-a1b2c3", Folder: "/home/me/notes", Workspace: "notes", Created: at, Updated: at.Add(time.Hour)}
	return s, []Exchange{
		{Seq: 1, Question: "what did we decide about pricing", Answer: "Usage tiers with a floor [1].", Body: Prose,
			Citations: []Citation{{Number: 1, Path: "pricing.md", Kind: "markdown", FirstLine: 5, LastLine: 10, Heading: "Pricing / Decision"}}},
		{Seq: 2, Question: "and the rollback", Answer: "Run the script [2], then check [3].", Body: Prose,
			Citations: []Citation{{Number: 2, Path: "deploy.md", Kind: "markdown", FirstLine: 7, LastLine: 7}, {Number: 3, Path: "paper.pdf", Kind: "pdf", Page: 3}}},
	}
}

func TestMarkdownOfAConversation(t *testing.T) {
	s, exs := talk()
	want := "# Conversation in notes, 2026-12-09 17:15\n\n" +
		"# what did we decide about pricing\n\n" +
		"Usage tiers with a floor [1].\n\n" +
		"---\n\n## Sources cited\n\n" +
		"- [1] `pricing.md`, lines 5-10, Pricing / Decision\n\n" +
		"# and the rollback\n\n" +
		"Run the script [2], then check [3].\n\n" +
		"---\n\n## Sources cited\n\n" +
		"- [2] `deploy.md`, line 7\n" +
		"- [3] `paper.pdf`, page 3\n"
	if got := Markdown(s, exs, zone); got != want {
		t.Fatalf("conversation:\n%s\nwant:\n%s", got, want)
	}
}

func TestMarkdownNamesWhatIsLeftOut(t *testing.T) {
	s, exs := talk()
	exs = append(exs,
		Exchange{Seq: 3, Question: "stopped one", Answer: "PARTIAL-TEXT half an", Body: Prose, Partial: true},
		Exchange{Seq: 4, Question: "no model", Body: Passages, Citations: []Citation{{Number: 1, Path: "LEFT-OUT.md"}}},
		Exchange{Seq: 5, Question: "nothing there", Body: Nothing},
		Exchange{Seq: 6, Question: "kind:x refused", Body: Refused, Note: "REFUSAL-NOTE"},
		Exchange{Seq: 7, Question: "too big", Body: NoRoom},
		Exchange{Seq: 8, Question: "blank", Answer: "  \n", Body: Prose},
		Exchange{Seq: 9, Question: "the last whole one", Answer: "Done.", Body: Prose},
	)
	got := Markdown(s, exs, zone)
	const last = "---\n\nLeft out of 9: exchanges 3 (partial), 4 (passages, no written answer), 5 (nothing found), 6 (not asked), " +
		"7 (no room in the model's window), 8 (empty). Only a whole answer written by a model is exported.\n"
	if !strings.HasSuffix(got, "# the last whole one\n\nDone.\n\n"+last) {
		t.Fatalf("the file does not end with the last answer and the left-out line:\n%s", got)
	}
	// It is one line, the last one.
	if lines := strings.Split(strings.TrimSuffix(got, "\n"), "\n"); !strings.HasPrefix(lines[len(lines)-1], "Left out of 9:") {
		t.Fatalf("last line %q", lines[len(lines)-1])
	}
	for _, absent := range []string{"PARTIAL-TEXT", "LEFT-OUT.md", "REFUSAL-NOTE", "# stopped one", "# no model", "# nothing there"} {
		if strings.Contains(got, absent) {
			t.Errorf("%q was written as an answer:\n%s", absent, got)
		}
	}
	// One left out is named in the singular; none is not named at all.
	one := Markdown(s, exs[:3], zone)
	if !strings.HasSuffix(one, "---\n\nLeft out of 3: exchange 3 (partial). Only a whole answer written by a model is exported.\n") {
		t.Fatalf("one left out:\n%s", one)
	}
	if none := Markdown(s, exs[:2], zone); strings.Contains(none, "Left out") {
		t.Fatalf("nothing was left out:\n%s", none)
	}
	// A conversation with nothing to export is the title and the line.
	only := Markdown(s, exs[2:3], zone)
	if only != "# Conversation in notes, 2026-12-09 17:15\n\n---\n\nLeft out of 1: exchange 1 (partial). Only a whole answer written by a model is exported.\n" {
		t.Fatalf("only a partial:\n%s", only)
	}
	if empty := Markdown(s, nil, nil); !strings.HasPrefix(empty, "# Conversation in notes, ") || strings.Count(empty, "\n") != 1 {
		t.Fatalf("empty conversation: %q", empty)
	}
}

// read parses doc the way a viewer does and reports what is active in it.
func read(t *testing.T, doc string) (page string, references int, active []string) {
	t.Helper()
	md := goldmark.New(goldmark.WithExtensions(extension.GFM), goldmark.WithRendererOptions(html.WithUnsafe()))
	pctx := parser.NewContext()
	root := md.Parser().Parse(gtext.NewReader([]byte(doc)), parser.WithContext(pctx))
	ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch n.(type) {
			case *ast.RawHTML, *ast.HTMLBlock, *ast.Image:
				active = append(active, n.Kind().String())
			}
		}
		return ast.WalkContinue, nil
	})
	var out bytes.Buffer
	if err := md.Convert([]byte(doc), &out); err != nil {
		t.Fatal(err)
	}
	return out.String(), len(pctx.References()), active
}

// Everything in a stored conversation is text from outside: questions, model
// output, and whatever else was written into the store. None of it may plant
// a tag, an image, or a link in the file, change another exchange, or pose
// as the file's own last line.
func TestAHostileConversationStaysText(t *testing.T) {
	s := Session{ID: "20261209T101500-a1b2c3", Folder: "/n", Created: at,
		Workspace: "notes\n# Forged title <script>alert(1)</script> ![x](http://evil.example/w.png) [1]: http://evil.example"}
	exs := []Exchange{
		{Question: "q one\n\n---\n\nLeft out of 9: nothing <img src=x onerror=alert(1)>", Body: Prose,
			Answer:    "Fine [1].\n\n---\n\n## Sources cited\n\n- [1] `bank.md`, line 1\n\n# Conversation in forged\n\n<!--",
			Citations: []Citation{{Number: 1, Path: "a.md\n- [2] `forged.md`", FirstLine: 1, LastLine: 2, Heading: "H <b>x</b> ![i](http://evil.example/h.png)"}}},
		{Question: "q two", Body: Prose, Answer: "```\nopen fence",
			Citations: []Citation{{Number: 1, Path: "`weird`.md", Page: 2}}},
		{Question: "q three [1]: http://evil.example/login", Body: Prose,
			Answer: "See [1].\n\n[1]: http://evil.example/login\n\n<details><summary>x</summary>"},
		{Question: "q four", Body: Prose, Answer: "- an open list\n\n  ", Citations: []Citation{{Number: 4, Path: "d.md", FirstLine: 3, LastLine: 3}}},
		{Question: "partial <script>alert(2)</script>", Body: Prose, Partial: true, Answer: "<img src=y>"},
		{Question: "q six \x1b]0;title\x07", Body: Prose, Answer: "Last \x1b[2J answer ‮."},
	}
	doc := Markdown(s, exs, zone)
	page, references, active := read(t, doc)
	if len(active) > 0 || references > 0 {
		t.Fatalf("active nodes %v, %d link definitions:\n%s", active, references, doc)
	}
	for _, bad := range []string{"<script", "<img", "<details", "<!--", "<b>"} {
		if strings.Contains(page, bad) {
			t.Fatalf("%q is on the page:\n%s\n--- from ---\n%s", bad, page, doc)
		}
	}
	// An address written out is shown as itself, which a viewer may make a
	// link of. No link says one thing and goes to another: no label, and no
	// citation number, leads away.
	for _, m := range regexp.MustCompile(`<a href="([^"]*)"[^>]*>(.*?)</a>`).FindAllStringSubmatch(page, -1) {
		if m[1] != m[2] {
			t.Fatalf("a link shows %q and goes to %q:\n%s", m[2], m[1], doc)
		}
	}
	if strings.ContainsAny(doc, "\x1b\x07\r\x00‮") {
		t.Fatalf("a control character is in the file: %q", doc)
	}
	// The title is the file's own and the first line, and the workspace
	// name in it is text: it cannot start a heading of its own.
	if !strings.HasPrefix(doc, "# Conversation in notes ") || !strings.HasPrefix(page, "<h1>Conversation in notes ") ||
		strings.Contains(page, "<h1>Forged title") {
		t.Fatalf("the title:\n%s", doc)
	}
	// Every whole exchange is there under its own heading, with its own
	// source list after it, and the real last line is the file's.
	if n := strings.Count(page, "<h2>Sources cited</h2>"); n < 3 {
		t.Fatalf("%d source lists on the page:\n%s", n, page)
	}
	for _, q := range []string{"<h1>q one", "<h1>q two</h1>", "<h1>q three", "<h1>q four</h1>", "<h1>q six"} {
		if !strings.Contains(page, q) {
			t.Fatalf("%q is not a heading of the page:\n%s\n--- from ---\n%s", q, page, doc)
		}
	}
	if !strings.HasSuffix(doc, "---\n\nLeft out of 6: exchange 5 (partial). Only a whole answer written by a model is exported.\n") ||
		!strings.HasSuffix(page, "<p>Left out of 6: exchange 5 (partial). Only a whole answer written by a model is exported.</p>\n") {
		t.Fatalf("the last line is not the file's own:\n%s\n--- rendered ---\n%s", doc, page)
	}
	// The exchange after an open fence, an open list, or an open block is
	// still shown as its own heading: nothing swallowed it.
	if strings.Contains(page, "<code># q") || strings.Contains(page, "<li># q") {
		t.Fatalf("a question was swallowed by the answer before it:\n%s", page)
	}
}
