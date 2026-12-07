package chunk

import (
	"math/rand/v2"
	"reflect"
	"runtime"
	"slices"
	"sort"
	"strings"
	"testing"

	"idxr/internal/extract"
	"idxr/internal/settings"
)

// windowsTable is the earlier windows, kept as the reference: it builds a
// table of the byte offset of every character.
func windowsTable(text string, max, overlap, limit int) []window {
	if len(text) <= max {
		return []window{{0, len(text), 0, len([]rune(text))}}
	}
	offsets := make([]int, 0, len(text)+1)
	for i := range text {
		offsets = append(offsets, i)
	}
	n := len(offsets)
	offsets = append(offsets, len(text))
	if n <= max {
		return []window{{0, len(text), 0, n}}
	}
	step := max - overlap
	if step < 1 {
		step = 1
	}
	var ws []window
	for start := 0; limit < 0 || len(ws) < limit; start += step {
		end := start + max
		if end >= n {
			ws = append(ws, window{offsets[start], offsets[n], start, n})
			break
		}
		ws = append(ws, window{offsets[start], offsets[end], start, end})
	}
	return ws
}

// lineTable is the earlier line lookup, kept as the reference.
func lineTable(src string) func(off int) int {
	starts := []int{0}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return func(off int) int {
		return sort.Search(len(starts), func(i int) bool { return starts[i] > off })
	}
}

// randomText is text of n pieces drawn from ASCII, multi-byte characters,
// newlines, and invalid bytes.
func randomText(r *rand.Rand, n int) string {
	pieces := []string{"a", "b ", "\n", "\n\n", "é", "日本", "\U0001F600", "\xff", "\xe6\x97", "word ", "\r\n", "\t"}
	var b strings.Builder
	for range n {
		b.WriteString(pieces[r.IntN(len(pieces))])
	}
	return b.String()
}

// The streaming windows are the windows the table gave, for any text, size,
// overlap, and limit, including invalid UTF-8.
func TestWindowsMatchTheTable(t *testing.T) {
	r := rand.New(rand.NewPCG(1, 2))
	for i := range 4000 {
		text := randomText(r, r.IntN(400))
		max := 1 + r.IntN(60)
		overlap := r.IntN(max + 2) // also at and past max: the step is then 1
		limit := r.IntN(12) - 2    // -2..9, so negative, zero, and small
		want := windowsTable(text, max, overlap, limit)
		got := slices.Collect(windows(text, max, overlap, limit))
		if len(want) == 0 && len(got) == 0 {
			continue
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("case %d: text %q max %d overlap %d limit %d:\n got  %v\n want %v", i, text, max, overlap, limit, got, want)
		}
	}
	// Stopping early stops the walk.
	n := 0
	for range windows(strings.Repeat("x", 1000), 10, 0, -1) {
		if n++; n == 3 {
			break
		}
	}
	if n != 3 {
		t.Fatalf("broke after %d windows", n)
	}
}

// The line cursor gives the line the table gave, in rising order and out of
// it.
func TestLineCursorMatchesTheTable(t *testing.T) {
	r := rand.New(rand.NewPCG(3, 4))
	for range 500 {
		src := randomText(r, 1+r.IntN(300))
		want := lineTable(src)
		var rising, any lineCursor
		off := 0
		for off < len(src) {
			if got := rising.at(src, off); got != want(off) {
				t.Fatalf("rising: line of %d in %q is %d, want %d", off, src, got, want(off))
			}
			off += r.IntN(9)
		}
		for range 50 {
			off := r.IntN(len(src))
			if got := any.at(src, off); got != want(off) {
				t.Fatalf("any order: line of %d in %q is %d, want %d", off, src, got, want(off))
			}
		}
	}
}

// markdownTable is MarkdownLimit as it was, with both tables, kept as the
// reference for whole documents.
func markdownTable(src string, sections []extract.Section, s settings.Settings) []Chunk {
	line := lineTable(src)
	var chunks []Chunk
	runePos, bytePos := 0, 0
	section := 0
	for _, sec := range sections {
		runePos += len([]rune(src[bytePos:sec.Start]))
		bytePos = sec.Start
		text := src[sec.Start:sec.End]
		if strings.TrimSpace(text) == "" {
			continue
		}
		section++
		firstBlock := 0
		for _, w := range windowsTable(text, s.ChunkMaxChars, s.ChunkOverlap, -1) {
			bs, be := sec.Start+w.byteStart, sec.Start+w.byteEnd
			c := Chunk{
				Ordinal: len(chunks), Section: section, Text: src[bs:be], HeadingPath: sec.Path(),
				FirstLine: line(bs), LastLine: line(be - 1),
				CharStart: runePos + w.runeStart, CharEnd: runePos + w.runeEnd,
			}
			for firstBlock < len(sec.Blocks) && sec.Blocks[firstBlock].End <= bs {
				firstBlock++
			}
			for i := firstBlock; i < len(sec.Blocks) && sec.Blocks[i].Start < be; i++ {
				lang := sec.Blocks[i].Lang
				if lang != "" && len(c.CodeLangs) < MaxCodeLangs && !contains(c.CodeLangs, lang) {
					c.CodeLangs = append(c.CodeLangs, lang)
				}
			}
			chunks = append(chunks, c)
		}
	}
	return chunks
}

// Whole documents chunk exactly as they did with the tables: text, lines,
// character ranges, heading paths, and code languages.
func TestMarkdownMatchesTheTables(t *testing.T) {
	r := rand.New(rand.NewPCG(5, 6))
	parts := []string{
		"# Title\n", "## Sub é\n", "### Deep\n", "Setext\n===\n", "plain words in a line\n", "\n",
		"```go\nx := 1\n```\n", "```\nno label\n```\n", "~~~py\ny\n~~~\n", "日本語のテキスト\n", "- item\n",
		strings.Repeat("long ", 80) + "\n", "```rust\nunclosed\n",
	}
	docs := []string{longMarkdown(), "", "\n\n", "one line, no newline"}
	for range 300 {
		var b strings.Builder
		for range 1 + r.IntN(60) {
			b.WriteString(parts[r.IntN(len(parts))])
		}
		docs = append(docs, b.String())
	}
	for i, src := range docs {
		for _, s := range []settings.Settings{small(), settings.Default()} {
			sections := extract.ParseMarkdown(src)
			want := markdownTable(src, sections, s)
			got := Markdown(src, sections, s)
			if !reflect.DeepEqual(got, want) {
				for j := range min(len(got), len(want)) {
					if !reflect.DeepEqual(got[j], want[j]) {
						t.Fatalf("doc %d chunk %d:\n got  %+v\n want %+v", i, j, got[j], want[j])
					}
				}
				t.Fatalf("doc %d: %d chunks, want %d", i, len(got), len(want))
			}
		}
	}
}

// allocated is the total bytes fn allocates.
func allocated(fn func()) uint64 {
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	fn()
	runtime.ReadMemStats(&after)
	return after.TotalAlloc - before.TotalAlloc
}

// Chunking allocates for its chunks, not for the characters or the lines of
// the text. One section of 8 MiB, or one page, used to take a table of eight
// bytes per byte, and a file of short lines as much again.
func TestChunkingDoesNotAllocateByTextSize(t *testing.T) {
	const size = 8 << 20
	s := settings.Default()
	texts := map[string]string{
		"one line":   strings.Repeat("word ", size/5),
		"multi-byte": strings.Repeat("日本語 ", size/10),
		"only lines": strings.Repeat("a\n", size/2),
	}
	for name, text := range texts {
		sections := extract.ParseMarkdown(text)
		if len(sections) != 1 {
			t.Fatalf("%s: %d sections", name, len(sections))
		}
		var chunks []Chunk
		got := allocated(func() { chunks, _ = MarkdownLimit(text, sections, s, 50_000) })
		// The chunk records, with the growth of their slice, and nothing else.
		t.Logf("markdown %s: %d bytes of text, %d chunks, allocated %d bytes", name, len(text), len(chunks), got)
		if len(chunks) < 1000 {
			t.Fatalf("%s: %d chunks", name, len(chunks))
		}
		if got > size/2 {
			t.Errorf("markdown %s: chunking %d bytes allocated %d", name, len(text), got)
		}

		got = allocated(func() { chunks, _, _ = PDFLimit([]string{text}, s, 50_000) })
		t.Logf("pdf %s: one page of %d bytes, %d chunks, allocated %d bytes", name, len(text), len(chunks), got)
		if len(chunks) < 1000 {
			t.Fatalf("%s: %d chunks", name, len(chunks))
		}
		if got > size/2 {
			t.Errorf("pdf %s: chunking a page of %d bytes allocated %d", name, len(text), got)
		}
	}
}
