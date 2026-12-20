package conversation

import (
	"strings"
	"testing"

	"idxr/internal/ask"
	"idxr/internal/llm"
	"idxr/internal/search"
)

func kindHit(kind, path string, first, last, page, charStart, charEnd int, heading string) search.Hit {
	var h search.Hit
	h.Path, h.Kind, h.FirstLine, h.LastLine, h.Page, h.HeadingPath = path, kind, first, last, page, heading
	h.CharStart, h.CharEnd, h.Text = charStart, charEnd, "PASSAGE-TEXT of the source"
	return h
}

// document-formats "A stored or exported citation keeps the locator": a
// stored citation names the kind and the place, and its locator is the one
// of its kind. No character range and no passage is stored, so the locator
// of an HTML, DOCX, or EPUB source names its heading, paragraph, or chapter.
func TestStoredCitationsOfDocumentKinds(t *testing.T) {
	hits := []search.Hit{
		kindHit("text", "timetable.txt", 1, 5, 0, 0, 180, ""),
		kindHit("html", "saved/guide.html", 5, 9, 0, 127, 272, "Guide / Install"),
		kindHit("html", "saved/guide.html", 1, 1, 0, 0, 60, ""),
		kindHit("docx", "letter.docx", 4, 4, 0, 104, 146, ""),
		kindHit("epub", "story.epub", 0, 0, 3, 0, 65, ""),
	}
	out := ask.Outcome{Kind: ask.Answered, Citations: llm.Citations{Text: "All of them [1][2][3][4][5].", Cited: []int{1, 2, 3, 4, 5}}}
	e := build(out, hits, "", "qwen-test")
	noPassageText(t, e)
	want := []struct{ kind, locator string }{
		{"text", "lines 1-5"}, {"html", "Guide / Install"}, {"html", "document"}, {"docx", "paragraph 4"}, {"epub", "chapter 3"},
	}
	if len(e.Citations) != len(want) {
		t.Fatalf("%d citations", len(e.Citations))
	}
	for i, c := range e.Citations {
		if c.Kind != want[i].kind || c.Locator() != want[i].locator || c.Path != hits[i].Path {
			t.Errorf("citation %d: %+v at %q; want %s at %q", i+1, c, c.Locator(), want[i].kind, want[i].locator)
		}
		// The hit a source view opens from holds the place and the kind.
		h := c.Hit()
		if h.Kind != c.Kind || h.Path != c.Path || h.FirstLine != c.FirstLine || h.LastLine != c.LastLine || h.Page != c.Page ||
			h.HeadingPath != c.Heading || h.Text != "" || h.CharEnd != 0 {
			t.Errorf("citation %d as a hit: %+v", i+1, h.Hit)
		}
	}
	if got := e.Citations[0].DisplayLocator(); got != "lines 1–5" {
		t.Fatalf("on screen %q", got)
	}
	if got := e.Citations[1].DisplayLocator(); got != "Guide / Install" {
		t.Fatalf("on screen %q", got)
	}

	// The export names each locator, and an HTML heading once.
	s, _ := talk()
	doc := Markdown(s, []Exchange{e}, zone)
	for _, line := range []string{
		"- [1] `timetable.txt`, lines 1-5\n", "- [2] `saved/guide.html`, Guide / Install\n", "- [3] `saved/guide.html`, document\n",
		"- [4] `letter.docx`, paragraph 4\n", "- [5] `story.epub`, chapter 3\n",
	} {
		if !strings.Contains(doc, line) {
			t.Errorf("the export lacks %q:\n%s", line, doc)
		}
	}
	if strings.Count(doc, "Guide / Install") != 1 {
		t.Fatalf("the heading is repeated:\n%s", doc)
	}
}

// A citation stored before kinds were told apart has no kind: it is a page
// when it has one, and lines otherwise, as it always was.
func TestStoredCitationWithoutAKindKeepsItsLocator(t *testing.T) {
	for _, c := range []struct {
		citation Citation
		want     string
	}{
		{Citation{Path: "a.md", FirstLine: 14, LastLine: 38}, "lines 14-38"},
		{Citation{Path: "a.md", FirstLine: 3, LastLine: 3}, "line 3"},
		{Citation{Path: "a.pdf", Page: 3}, "page 3"},
		{Citation{Path: "a.pdf", Page: 3, FirstLine: 1, LastLine: 9}, "page 3"},
		{Citation{Path: "a.md", Kind: "markdown", FirstLine: 14, LastLine: 38, Heading: "H"}, "lines 14-38"},
		{Citation{Path: "a.pdf", Kind: "pdf", Page: 3}, "page 3"},
	} {
		if got := c.citation.Locator(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.citation, got, c.want)
		}
	}
}
