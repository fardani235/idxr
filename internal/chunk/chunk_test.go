package chunk

import (
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"idxr/internal/extract"
	"idxr/internal/settings"
)

func small() settings.Settings {
	s := settings.Default()
	s.ChunkMaxChars, s.ChunkOverlap = 300, 50
	return s
}

func longMarkdown() string {
	var b strings.Builder
	b.WriteString("Preamble before any heading.\n\n# Alpha\n\n")
	for i := 0; i < 60; i++ {
		fmt.Fprintf(&b, "Alpha line %d — naïve café text with ünïcode.\n", i)
	}
	b.WriteString("\n## Beta\n\nshort\n\n# Gamma\n\n")
	for i := 0; i < 40; i++ {
		fmt.Fprintf(&b, "Gamma line %d 日本語のテキスト.\n", i)
	}
	return b.String()
}

// Task 2.6: ordered coverage of every source character, the exact overlap
// between neighbours, and no chunk crossing a section.
func TestMarkdownCoverageAndOverlap(t *testing.T) {
	src := longMarkdown()
	s := small()
	secs := extract.ParseMarkdown(src)
	chunks := Markdown(src, secs, s)
	runes := []rune(src)

	covered := make([]bool, len(runes))
	for i, c := range chunks {
		if c.Ordinal != i {
			t.Fatalf("chunk %d has ordinal %d", i, c.Ordinal)
		}
		if n := c.CharEnd - c.CharStart; n > s.ChunkMaxChars || n <= 0 {
			t.Fatalf("chunk %d has %d characters, max %d", i, n, s.ChunkMaxChars)
		}
		if got := string(runes[c.CharStart:c.CharEnd]); got != c.Text {
			t.Fatalf("chunk %d text does not match its character range", i)
		}
		for j := c.CharStart; j < c.CharEnd; j++ {
			covered[j] = true
		}
		if i > 0 && c.CharStart < chunks[i-1].CharStart {
			t.Fatalf("chunk %d starts before chunk %d", i, i-1)
		}
	}
	for i, ok := range covered {
		if !ok {
			t.Fatalf("character %d (%q) is in no chunk", i, runes[i])
		}
	}

	// Chunks from the same section overlap by exactly the setting; chunks
	// from different sections do not overlap at all.
	splitPairs := 0
	for i := 1; i < len(chunks); i++ {
		prev, cur := chunks[i-1], chunks[i]
		shared := prev.CharEnd - cur.CharStart
		if prev.HeadingPath == cur.HeadingPath {
			splitPairs++
			if shared != s.ChunkOverlap {
				t.Fatalf("chunks %d and %d share %d characters, want %d", i-1, i, shared, s.ChunkOverlap)
			}
			tail := string([]rune(prev.Text)[utf8.RuneCountInString(prev.Text)-s.ChunkOverlap:])
			head := string([]rune(cur.Text)[:s.ChunkOverlap])
			if tail != head {
				t.Fatalf("overlap text differs between chunks %d and %d", i-1, i)
			}
		} else if shared != 0 {
			t.Fatalf("chunks %d and %d from different sections share %d characters", i-1, i, shared)
		}
	}
	if splitPairs < 4 {
		t.Fatalf("expected the long sections to be split, got %d split pairs", splitPairs)
	}

	// Every chunk stays inside one section.
	for i, c := range chunks {
		inside := false
		for _, sec := range secs {
			a := utf8.RuneCountInString(src[:sec.Start])
			b := utf8.RuneCountInString(src[:sec.End])
			if c.CharStart >= a && c.CharEnd <= b {
				inside = true
				if c.HeadingPath != sec.Path() {
					t.Fatalf("chunk %d heading path %q, section %q", i, c.HeadingPath, sec.Path())
				}
			}
		}
		if !inside {
			t.Fatalf("chunk %d crosses a section boundary", i)
		}
	}
}

// Task 2.7: the stored range reproduces the stored text, and for a chunk that
// is a whole section the stored lines reproduce it too.
func TestMarkdownLocatorsRoundTrip(t *testing.T) {
	src := longMarkdown()
	chunks := Markdown(src, extract.ParseMarkdown(src), small())
	lines := strings.SplitAfter(src, "\n")
	for i, c := range chunks {
		got, ok := SliceChars(src, c.CharStart, c.CharEnd)
		if !ok || got != c.Text {
			t.Fatalf("chunk %d: character range does not reproduce the text", i)
		}
		if c.FirstLine < 1 || c.LastLine < c.FirstLine || c.LastLine > len(lines) {
			t.Fatalf("chunk %d: bad lines %d-%d", i, c.FirstLine, c.LastLine)
		}
		byLines := strings.Join(lines[c.FirstLine-1:c.LastLine], "")
		if !strings.Contains(byLines, c.Text) {
			t.Fatalf("chunk %d: lines %d-%d do not contain the text", i, c.FirstLine, c.LastLine)
		}
		if strings.HasPrefix(c.Text, "#") && strings.HasSuffix(c.Text, "\n") && byLines != c.Text {
			if utf8.RuneCountInString(c.Text) < 300 {
				t.Fatalf("chunk %d: whole-section chunk differs from its lines", i)
			}
		}
	}
	// The short Beta section is one chunk made of whole lines.
	for _, c := range chunks {
		if c.HeadingPath == "Alpha / Beta" {
			if got := strings.Join(lines[c.FirstLine-1:c.LastLine], ""); got != c.Text {
				t.Fatalf("Beta lines %d-%d = %q, text %q", c.FirstLine, c.LastLine, got, c.Text)
			}
			return
		}
	}
	t.Fatal("no chunk for Alpha / Beta")
}

func TestMarkdownRecordsCodeLanguage(t *testing.T) {
	src := "# Pricing\n\n## Floor\n\n```go\nfunc a() {}\nvar b = 1\nreturn\n```\n\n## Other\n\n```\nplain\n```\n"
	chunks := Markdown(src, extract.ParseMarkdown(src), settings.Default())
	if len(chunks) != 3 {
		t.Fatalf("got %d chunks", len(chunks))
	}
	floor := chunks[1]
	if floor.HeadingPath != "Pricing / Floor" {
		t.Fatalf("heading path %q", floor.HeadingPath)
	}
	if !strings.Contains(floor.Text, "func a() {}\nvar b = 1\nreturn\n") {
		t.Fatalf("code lines changed: %q", floor.Text)
	}
	if len(floor.CodeLangs) != 1 || floor.CodeLangs[0] != "go" {
		t.Fatalf("langs %v", floor.CodeLangs)
	}
	if len(chunks[2].CodeLangs) != 0 {
		t.Fatalf("unlabelled block recorded langs %v", chunks[2].CodeLangs)
	}
}

func TestPDFChunksStayOnOnePage(t *testing.T) {
	s := small()
	long := strings.Repeat("Page two has a long paragraph of text. ", 30)
	pages := []string{"Page one has enough text to pass the minimum threshold.", long, "  \n ", "tiny"}
	chunks, empty := PDF(pages, s)
	if fmt.Sprint(empty) != "[3 4]" {
		t.Fatalf("empty pages %v", empty)
	}
	if chunks[0].Page != 1 || chunks[0].Text != pages[0] {
		t.Fatalf("first chunk %+v", chunks[0])
	}
	for i, c := range chunks {
		got, ok := SliceChars(pages[c.Page-1], c.CharStart, c.CharEnd)
		if !ok || got != c.Text {
			t.Fatalf("chunk %d does not round-trip on page %d", i, c.Page)
		}
		if i > 1 && c.Page == chunks[i-1].Page && chunks[i-1].CharEnd-c.CharStart != s.ChunkOverlap {
			t.Fatalf("pdf overlap %d", chunks[i-1].CharEnd-c.CharStart)
		}
	}
	if chunks[len(chunks)-1].Page != 2 {
		t.Fatalf("last chunk on page %d", chunks[len(chunks)-1].Page)
	}
}

func TestWindowsBoundaries(t *testing.T) {
	for _, n := range []int{0, 1, 299, 300, 301, 349, 350, 351, 550, 551, 1000} {
		text := strings.Repeat("é", n)
		ws := slices.Collect(windows(text, 300, 50, -1))
		if n <= 300 {
			if len(ws) != 1 || ws[0].runeEnd != n {
				t.Fatalf("n=%d: %v", n, ws)
			}
			continue
		}
		if ws[len(ws)-1].runeEnd != n {
			t.Fatalf("n=%d: last window ends at %d", n, ws[len(ws)-1].runeEnd)
		}
		for i, w := range ws {
			if w.runeEnd-w.runeStart > 300 {
				t.Fatalf("n=%d: window %d too long", n, i)
			}
			if i > 0 && ws[i-1].runeEnd-w.runeStart != 50 {
				t.Fatalf("n=%d: overlap %d", n, ws[i-1].runeEnd-w.runeStart)
			}
			if i == len(ws)-1 && i > 0 && w.runeEnd-w.runeStart <= 50 {
				t.Fatalf("n=%d: last window adds nothing", n)
			}
			if !utf8.ValidString(text[w.byteStart:w.byteEnd]) {
				t.Fatalf("n=%d: window %d cuts a character", n, i)
			}
		}
	}
}

func TestSliceChars(t *testing.T) {
	s := "aé日b"
	for _, c := range []struct {
		a, b int
		want string
		ok   bool
	}{{0, 4, "aé日b", true}, {1, 3, "é日", true}, {4, 4, "", true}, {0, 0, "", true}, {2, 5, "", false}, {5, 6, "", false}, {-1, 2, "", false}, {3, 2, "", false}} {
		got, ok := SliceChars(s, c.a, c.b)
		if got != c.want || ok != c.ok {
			t.Errorf("SliceChars(%d,%d) = %q,%v want %q,%v", c.a, c.b, got, ok, c.want, c.ok)
		}
	}
}

// Task 2.8: the chunkers stop one chunk past the limit and say so, also in
// the middle of a section or page cut into windows; at the limit they return
// exactly what the unlimited functions return.
func TestChunkLimit(t *testing.T) {
	s := small()
	src := longMarkdown()
	secs := extract.ParseMarkdown(src)
	all := Markdown(src, secs, s)
	pages := []string{strings.Repeat("page one words ", 60), "tiny", strings.Repeat("page three ", 80)}
	allPDF, emptyPDF := PDF(pages, s)
	if len(all) < 4 || len(allPDF) < 4 {
		t.Fatalf("fixtures too small: %d and %d chunks", len(all), len(allPDF))
	}
	for _, max := range []int{-1, 0, 1, len(all) - 1, len(all), len(all) + 5} {
		got, more := MarkdownLimit(src, secs, s, max)
		if wantMore := max >= 0 && len(all) > max; more != wantMore {
			t.Fatalf("markdown max %d: more = %v", max, more)
		} else if more && got != nil {
			t.Fatalf("markdown max %d: stopped early but returned %d chunks", max, len(got))
		} else if !more && !reflect.DeepEqual(got, all) {
			t.Fatalf("markdown max %d: chunks differ from Markdown", max)
		}
	}
	for _, max := range []int{-1, 0, 1, len(allPDF) - 1, len(allPDF), len(allPDF) + 5} {
		got, empty, more := PDFLimit(pages, s, max)
		if wantMore := max >= 0 && len(allPDF) > max; more != wantMore {
			t.Fatalf("pdf max %d: more = %v", max, more)
		} else if more && (got != nil || empty != nil) {
			t.Fatalf("pdf max %d: stopped early but returned results", max)
		} else if !more && (!reflect.DeepEqual(got, allPDF) || !reflect.DeepEqual(empty, emptyPDF)) {
			t.Fatalf("pdf max %d: results differ from PDF", max)
		}
	}
	// One section cut into many windows stops cutting at the limit.
	if ws := slices.Collect(windows(strings.Repeat("x", 10000), 300, 50, 3)); len(ws) != 3 {
		t.Fatalf("%d windows, want 3", len(ws))
	}
}

// A Markdown section is one heading's text. The sections that produce a
// passage are counted from 1 in file order: a section of white space has no
// number, and a section split into several passages gives them all its
// number.
func TestMarkdownSectionOrdinals(t *testing.T) {
	src := "Preamble before any heading.\n\n# Alpha\n\n" + strings.Repeat("Alpha has a long body of text. ", 40) +
		"\n\n# Alpha\n\nA second heading with the same title.\n\n# Gamma\n\nGamma text.\n"
	secs := extract.ParseMarkdown(src)
	// An empty section between two others: only white space.
	blank := strings.Index(src, "\n\n# Alpha\n\nA second")
	secs = slices.Insert(secs, 2, extract.Section{HeadingPath: []string{"Blank"}, Start: blank, End: blank + 2})
	// Keep the sections in file order and not overlapping.
	secs[1].End = blank
	secs[3].Start = blank + 2
	chunks := Markdown(src, secs, small())

	perSection := map[int]int{}
	for i, c := range chunks {
		perSection[c.Section]++
		if c.Section < 1 {
			t.Fatalf("chunk %d has section %d", i, c.Section)
		}
		if i > 0 {
			prev := chunks[i-1]
			if c.Section != prev.Section && c.Section != prev.Section+1 {
				t.Fatalf("chunk %d: section %d after %d", i, c.Section, prev.Section)
			}
			if c.Section == prev.Section && c.HeadingPath != prev.HeadingPath {
				t.Fatalf("chunk %d: one section, two heading paths", i)
			}
		}
		if strings.Contains(c.HeadingPath, "Blank") {
			t.Fatalf("the empty section produced a passage: %+v", c)
		}
	}
	// Preamble, the long Alpha, the second Alpha, and Gamma: four sections,
	// and the empty one took no number.
	if len(perSection) != 4 || chunks[len(chunks)-1].Section != 4 {
		t.Fatalf("sections %v", perSection)
	}
	if perSection[1] != 1 || perSection[2] < 3 || perSection[3] != 1 || perSection[4] != 1 {
		t.Fatalf("passages per section %v", perSection)
	}
	// Two adjacent headings with the same path are two sections.
	var second Chunk
	for _, c := range chunks {
		if c.Section == 3 {
			second = c
		}
	}
	if second.HeadingPath != "Alpha" || !strings.Contains(second.Text, "second heading") {
		t.Fatalf("section 3 is %+v", second)
	}
}

// A PDF section is one page: the number is the page number, a page without
// text has no passage, and a long page gives all its passages its number.
func TestPDFSectionIsThePage(t *testing.T) {
	long := strings.Repeat("Page three has a long paragraph of text. ", 30)
	pages := []string{"Page one has enough text to pass the minimum threshold.", "  \n ", long}
	chunks, empty := PDF(pages, small())
	if fmt.Sprint(empty) != "[2]" {
		t.Fatalf("empty pages %v", empty)
	}
	onThree := 0
	for i, c := range chunks {
		if c.Section != c.Page {
			t.Fatalf("chunk %d: section %d on page %d", i, c.Section, c.Page)
		}
		if c.Section == 2 {
			t.Fatalf("the empty page produced a passage: %+v", c)
		}
		if c.Section == 3 {
			onThree++
		}
	}
	if chunks[0].Section != 1 || onThree < 3 {
		t.Fatalf("first section %d, %d passages on page 3", chunks[0].Section, onThree)
	}
}
