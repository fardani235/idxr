package chunk

import (
	"fmt"
	"strings"
	"testing"
	"unicode/utf8"

	"idxr/internal/extract"
	"idxr/internal/extract/doctest"
)

// checkDocument verifies what every chunk of a canonical text must hold:
// its character range and its lines reproduce its text, it lies inside one
// section, the chunks of a section are adjacent and overlap by exactly the
// configured amount, and every character of every section is in a chunk.
func checkDocument(t *testing.T, doc extract.Document, chunks []Chunk) {
	t.Helper()
	s := small()
	runes := []rune(doc.Text)
	lines := strings.Split(doc.Text, "\n")
	// The section of each character, by byte offset.
	sectionAt := func(byteOff int) int {
		for i, sec := range doc.Sections {
			if byteOff >= sec.Start && byteOff < sec.End {
				return i
			}
		}
		return -1
	}
	covered := make([]bool, len(runes))
	for i, c := range chunks {
		if c.Ordinal != i {
			t.Fatalf("chunk %d has ordinal %d", i, c.Ordinal)
		}
		if n := c.CharEnd - c.CharStart; n <= 0 || n > s.ChunkMaxChars {
			t.Fatalf("chunk %d has %d characters", i, n)
		}
		if got := string(runes[c.CharStart:c.CharEnd]); got != c.Text {
			t.Fatalf("chunk %d: the character range gives %q, the text is %q", i, got, c.Text)
		}
		if got, ok := SliceChars(doc.Text, c.CharStart, c.CharEnd); !ok || got != c.Text {
			t.Fatalf("chunk %d does not round-trip through SliceChars", i)
		}
		if c.FirstLine < 1 || c.LastLine < c.FirstLine || c.LastLine > len(lines) {
			t.Fatalf("chunk %d has lines %d-%d of %d", i, c.FirstLine, c.LastLine, len(lines))
		}
		if whole := strings.Join(lines[c.FirstLine-1:c.LastLine], "\n") + "\n"; !strings.Contains(whole, c.Text) {
			t.Fatalf("chunk %d is not within its lines %d-%d", i, c.FirstLine, c.LastLine)
		}
		if c.Page != 0 {
			t.Fatalf("chunk %d names page %d", i, c.Page)
		}
		startByte := len(string(runes[:c.CharStart]))
		endByte := startByte + len(c.Text)
		first, last := sectionAt(startByte), sectionAt(endByte-1)
		if first < 0 || first != last {
			t.Fatalf("chunk %d runs from section %d to section %d", i, first, last)
		}
		if got, want := c.HeadingPath, doc.Sections[first].Path(); got != want {
			t.Fatalf("chunk %d is under %q, its section under %q", i, got, want)
		}
		for j := c.CharStart; j < c.CharEnd; j++ {
			covered[j] = true
		}
		if i > 0 && chunks[i-1].Section == c.Section {
			if overlap := chunks[i-1].CharEnd - c.CharStart; overlap != s.ChunkOverlap {
				t.Fatalf("chunks %d and %d overlap by %d, want %d", i-1, i, overlap, s.ChunkOverlap)
			}
		} else if i > 0 && c.Section != chunks[i-1].Section+1 {
			t.Fatalf("chunk %d is in section %d after section %d", i, c.Section, chunks[i-1].Section)
		}
	}
	pos := 0
	for byteOff, r := range doc.Text {
		if sectionAt(byteOff) >= 0 && !covered[pos] {
			t.Fatalf("character %d (%q) of a section is in no chunk", pos, r)
		}
		pos++
	}
}

func TestTextIsOneSectionWithLines(t *testing.T) {
	var b strings.Builder
	for i := 1; i <= 80; i++ {
		fmt.Fprintf(&b, "Line %d of a plain text file — with ünïcode.\n", i)
	}
	b.WriteString("# not a heading\n```\nnot code\n```\n")
	doc, err := extract.Text([]byte(b.String()))
	if err != nil {
		t.Fatal(err)
	}
	chunks, more := DocumentLimit(doc, small(), -1)
	if more || len(chunks) < 5 {
		t.Fatalf("%d chunks, more=%v", len(chunks), more)
	}
	checkDocument(t, doc, chunks)
	for _, c := range chunks {
		if c.Section != 1 || c.HeadingPath != "" || len(c.CodeLangs) != 0 {
			t.Fatalf("chunk %d: section %d, heading %q, code %v", c.Ordinal, c.Section, c.HeadingPath, c.CodeLangs)
		}
	}
	if chunks[0].FirstLine != 1 || chunks[len(chunks)-1].LastLine != 84 {
		t.Fatalf("lines %d to %d", chunks[0].FirstLine, chunks[len(chunks)-1].LastLine)
	}
}

func TestHTMLChunksStayInTheirHeading(t *testing.T) {
	var b strings.Builder
	b.WriteString("<p>Before the first heading.</p><h1>Guide</h1><p>Short.</p><h2>Install</h2>")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "<p>Install step %d: run the installer and wait — naïve café.</p>", i)
	}
	b.WriteString("<h2>Remove</h2><p>Delete it.</p><p>Again.</p>")
	doc, err := extract.HTML([]byte(b.String()), -1)
	if err != nil {
		t.Fatal(err)
	}
	chunks, more := DocumentLimit(doc, small(), -1)
	if more {
		t.Fatal("more")
	}
	checkDocument(t, doc, chunks)
	var paths []string
	seen := map[[2]int]bool{}
	install := 0
	for _, c := range chunks {
		if len(paths) == 0 || paths[len(paths)-1] != c.HeadingPath {
			paths = append(paths, c.HeadingPath)
		}
		// The chunks of one split section differ in their character range.
		key := [2]int{c.CharStart, c.CharEnd}
		if seen[key] {
			t.Fatalf("two chunks have the character range %v", key)
		}
		seen[key] = true
		if c.HeadingPath == "Guide / Install" {
			install++
		}
	}
	if want := []string{"", "Guide", "Guide / Install", "Guide / Remove"}; strings.Join(paths, "|") != strings.Join(want, "|") {
		t.Fatalf("heading paths %q", paths)
	}
	if install < 5 {
		t.Fatalf("the long section made %d chunks", install)
	}
	// Short sections next to each other are not joined.
	if last := chunks[len(chunks)-1]; last.Text != "Remove\n\nDelete it.\n\nAgain." {
		t.Fatalf("last chunk %q", last.Text)
	}
}

func TestDOCXChunksAreParagraphs(t *testing.T) {
	long := strings.Repeat("A long paragraph of several sentences — naïve café. ", 30)
	doc, err := extract.DOCX(doctest.DOCX(doctest.P("First.") + `<w:p/>` + doctest.P("Third.") + doctest.P(long) + `<w:p/><w:p/>` + doctest.P("Seventh.")))
	if err != nil {
		t.Fatal(err)
	}
	chunks, more := DocumentLimit(doc, small(), -1)
	if more {
		t.Fatal("more")
	}
	checkDocument(t, doc, chunks)
	var paragraphs []int
	longParts := 0
	for _, c := range chunks {
		if c.FirstLine != c.LastLine {
			t.Fatalf("chunk %d runs over paragraphs %d-%d", c.Ordinal, c.FirstLine, c.LastLine)
		}
		if strings.Contains(c.Text, "\n") {
			t.Fatalf("chunk %d holds a line break", c.Ordinal)
		}
		if c.FirstLine == 4 {
			longParts++
			continue
		}
		paragraphs = append(paragraphs, c.FirstLine)
	}
	if fmt.Sprint(paragraphs) != "[1 3 7]" {
		t.Fatalf("paragraph numbers %v, want 1, 3, and 7: an empty paragraph keeps its number and makes no chunk", paragraphs)
	}
	if want := (utf8.RuneCountInString(long)-50)/250 + 1; longParts < want-1 || longParts > want+1 {
		t.Fatalf("the long paragraph made %d chunks, about %d expected", longParts, want)
	}
	// The section number counts the paragraphs with text, in order.
	if chunks[0].Section != 1 || chunks[1].Section != 2 || chunks[len(chunks)-1].Section != 4 {
		t.Fatalf("sections %d, %d, …, %d", chunks[0].Section, chunks[1].Section, chunks[len(chunks)-1].Section)
	}
}

func TestUnitsAreChaptersWithoutAMinimum(t *testing.T) {
	long := strings.Repeat("Chapter text that goes on for a while, with ünïcode. ", 40)
	units := []string{"", "The Title", "   \n ", long, "x", "The end."}
	s := small()
	s.MinPageChars = 40 // a short chapter is still a chapter
	chunks, more := UnitsLimit(units, s, -1)
	if more {
		t.Fatal("more")
	}
	byUnit := map[int][]Chunk{}
	for i, c := range chunks {
		if c.Ordinal != i || c.Page != c.Section || c.FirstLine != 0 || c.LastLine != 0 || c.HeadingPath != "" {
			t.Fatalf("chunk %d: %+v", i, c)
		}
		if got, ok := SliceChars(units[c.Page-1], c.CharStart, c.CharEnd); !ok || got != c.Text {
			t.Fatalf("chunk %d does not round-trip in chapter %d", i, c.Page)
		}
		byUnit[c.Page] = append(byUnit[c.Page], c)
	}
	if len(byUnit[1]) != 0 || len(byUnit[3]) != 0 {
		t.Fatal("an empty chapter made a chunk")
	}
	for _, short := range []int{2, 5, 6} {
		if len(byUnit[short]) != 1 || byUnit[short][0].Text != units[short-1] {
			t.Fatalf("chapter %d: %d chunks", short, len(byUnit[short]))
		}
	}
	parts := byUnit[4]
	if len(parts) < 5 {
		t.Fatalf("the long chapter made %d chunks", len(parts))
	}
	for i := 1; i < len(parts); i++ {
		if overlap := parts[i-1].CharEnd - parts[i].CharStart; overlap != s.ChunkOverlap {
			t.Fatalf("overlap %d", overlap)
		}
	}
	if parts[0].CharStart != 0 || parts[len(parts)-1].CharEnd != utf8.RuneCountInString(long) {
		t.Fatal("the long chapter is not covered")
	}
}

func TestDocumentAndUnitLimits(t *testing.T) {
	doc, _ := extract.Text([]byte(strings.Repeat("word ", 2000)))
	if chunks, more := DocumentLimit(doc, small(), 5); !more || chunks != nil {
		t.Fatalf("%d chunks, more=%v", len(chunks), more)
	}
	if chunks, more := DocumentLimit(doc, small(), 1000); more || len(chunks) == 0 {
		t.Fatalf("%d chunks, more=%v", len(chunks), more)
	}
	units := []string{strings.Repeat("word ", 400), strings.Repeat("word ", 400)}
	if chunks, more := UnitsLimit(units, small(), 5); !more || chunks != nil {
		t.Fatalf("%d chunks, more=%v", len(chunks), more)
	}
	if chunks, more := UnitsLimit(nil, small(), 5); more || chunks != nil {
		t.Fatalf("no units: %d chunks, more=%v", len(chunks), more)
	}
}
