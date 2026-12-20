package export

import (
	"strings"
	"testing"

	"idxr/internal/index"
	"idxr/internal/search"
)

func kindHit(kind string, h index.Hit) search.Hit {
	h.Kind = kind
	return search.Hit{Hit: h}
}

// document-formats "No duplicated heading in an exported citation": the
// reference line of each kind names its locator, and a heading the locator
// already names is not written a second time.
func TestFromHitByKind(t *testing.T) {
	text := "Fasten the brackets."
	for _, c := range []struct {
		hit  search.Hit
		want string
	}{
		{kindHit("markdown", index.Hit{Path: "a.md", FirstLine: 2, LastLine: 3, HeadingPath: "Guide / Install", Text: text}),
			"`a.md`, lines 2-3, Guide / Install"},
		{kindHit("text", index.Hit{Path: "a.txt", FirstLine: 2, LastLine: 3, Text: text}), "`a.txt`, lines 2-3"},
		{kindHit("pdf", index.Hit{Path: "a.pdf", Page: 4, CharStart: 10, CharEnd: 30, Text: text}), "`a.pdf`, page 4"},
		{kindHit("html", index.Hit{Path: "a.html", FirstLine: 5, LastLine: 9, HeadingPath: "Guide / Install", CharStart: 127, CharEnd: 272, Text: text}),
			"`a.html`, Guide / Install, characters 128-272"},
		{kindHit("html", index.Hit{Path: "a.html", CharStart: 0, CharEnd: 60, Text: text}), "`a.html`, document, characters 1-60"},
		{kindHit("docx", index.Hit{Path: "a.docx", FirstLine: 4, LastLine: 4, CharStart: 104, CharEnd: 146, Text: text}),
			"`a.docx`, paragraph 4, characters 105-146"},
		{kindHit("epub", index.Hit{Path: "a.epub", Page: 3, CharStart: 0, CharEnd: 65, Text: text}), "`a.epub`, chapter 3, characters 1-65"},
	} {
		got := Citation(FromHit(1, c.hit))
		if want := c.want + "\n> " + text + "\n"; got != want {
			t.Errorf("%s:\n got %q\nwant %q", c.hit.Kind, got, want)
		}
	}
}

// A hyphen in a heading path stays a hyphen, in a citation and in a saved
// answer, and the heading is there once.
func TestHTMLHeadingWithAHyphenIsNotChanged(t *testing.T) {
	h := kindHit("html", index.Hit{Path: "saved/guide.html", HeadingPath: "Self-hosting - a how-to / Step-by-step",
		CharStart: 0, CharEnd: 40, Text: "Run the installer."})
	src := FromHit(2, h)
	if src.Heading != "" || src.Locator != "Self-hosting - a how-to / Step-by-step, characters 1-40" {
		t.Fatalf("source %+v", src)
	}
	for name, out := range map[string]string{
		"citation": Citation(src),
		"answer":   Markdown(Answer{Question: "How?", Answer: "Run it [2].", Sources: []Source{src}}),
	} {
		if strings.Count(out, "Step-by-step") != 1 || strings.Contains(out, "–") {
			t.Errorf("%s:\n%s", name, out)
		}
		// The hyphens are escaped as Markdown text, and read back as hyphens.
		if !strings.Contains(strings.ReplaceAll(out, `\`, ""), "Self-hosting - a how-to / Step-by-step, characters 1-40") {
			t.Errorf("%s:\n%s", name, out)
		}
	}
}

// A heading of an HTML file is text from a file. In the reference line it
// is literal Markdown text on one line: it cannot add a link, an image, a
// tag, or a line, and it cannot drive a terminal.
func TestHostileHTMLHeadingStaysText(t *testing.T) {
	heading := "x](http://evil.example) ![i](http://evil.example/i.png) <script>alert(1)</script> `tick` \x1b[2J\n> quoted\n# Sources cited"
	h := kindHit("html", index.Hit{Path: "evil.html", HeadingPath: heading, CharStart: 0, CharEnd: 9, Text: "The text."})
	doc := Markdown(Answer{Question: "q", Answer: "An answer [1].", Sources: []Source{FromHit(1, h)}})
	if strings.ContainsAny(doc, "\x1b") {
		t.Fatalf("a control character is in the export:\n%q", doc)
	}
	page := rendered(t, doc)
	// A bare address is linked to itself by a reader of Markdown, as it is
	// in the heading of a note; no link is made with a text of its own.
	for _, bad := range []string{`">x</a>`, "<img", "<script", "<blockquote>\n<p>quoted"} {
		if strings.Contains(page, bad) {
			t.Fatalf("the heading became markup (%s):\n%s", bad, page)
		}
	}
	if n := strings.Count(page, "<h2"); n != 1 {
		t.Fatalf("%d second-level headings:\n%s", n, page)
	}
	if n := strings.Count(page, "<li>"); n != 1 {
		t.Fatalf("%d source items:\n%s", n, page)
	}
}
