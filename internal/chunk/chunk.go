// Package chunk splits extracted text into citable chunks. Structure decides
// the boundaries first (a Markdown heading, a PDF page) and size second.
package chunk

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"idxr/internal/extract"
	"idxr/internal/settings"
)

// MaxCodeLangs bounds the language labels recorded for one chunk.
const MaxCodeLangs = 8

// Chunk is one citable passage and its locator.
//
// For Markdown, CharStart and CharEnd are character offsets into the file and
// FirstLine and LastLine are 1-based line numbers. For PDF, Page is the
// 1-based page number and the character range is relative to that page's
// extracted text. Offsets count Unicode characters; CharEnd is exclusive.
type Chunk struct {
	Ordinal     int
	Text        string
	HeadingPath string
	CodeLangs   []string
	FirstLine   int
	LastLine    int
	Page        int
	CharStart   int
	CharEnd     int
}

// Markdown chunks a Markdown source using the sections from
// extract.ParseMarkdown. A section with only white space produces nothing.
func Markdown(src string, sections []extract.Section, s settings.Settings) []Chunk {
	chunks, _ := MarkdownLimit(src, sections, s, -1)
	return chunks
}

// MarkdownLimit is Markdown with a bound on the number of chunks. It stops one
// chunk past maxChunks and reports that it stopped early with more set; the
// chunks are then incomplete and must not be indexed. A negative maxChunks
// means no limit.
func MarkdownLimit(src string, sections []extract.Section, s settings.Settings, maxChunks int) (chunks []Chunk, more bool) {
	lines := lineStarts(src)
	runePos, bytePos := 0, 0
	for _, sec := range sections {
		runePos += utf8.RuneCountInString(src[bytePos:sec.Start])
		bytePos = sec.Start
		text := src[sec.Start:sec.End]
		if strings.TrimSpace(text) == "" {
			continue
		}
		// Windows and blocks are both in order: firstBlock only moves forward.
		firstBlock := 0
		for _, w := range windows(text, s.ChunkMaxChars, s.ChunkOverlap, room(chunks, maxChunks)) {
			bs, be := sec.Start+w.byteStart, sec.Start+w.byteEnd
			c := Chunk{
				Ordinal:     len(chunks),
				Text:        src[bs:be],
				HeadingPath: sec.Path(),
				FirstLine:   lineAt(lines, bs),
				LastLine:    lineAt(lines, be-1),
				CharStart:   runePos + w.runeStart,
				CharEnd:     runePos + w.runeEnd,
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
		if overLimit(chunks, maxChunks) {
			return nil, true
		}
	}
	return chunks, false
}

// PDF chunks page texts. A page with fewer than MinPageChars non-space
// characters has no usable text and produces no chunk; its 1-based number is
// returned in emptyPages.
func PDF(pages []string, s settings.Settings) (chunks []Chunk, emptyPages []int) {
	chunks, emptyPages, _ = PDFLimit(pages, s, -1)
	return chunks, emptyPages
}

// PDFLimit is PDF with a bound on the number of chunks, in the same way as
// MarkdownLimit: it stops one chunk past maxChunks and reports more.
func PDFLimit(pages []string, s settings.Settings, maxChunks int) (chunks []Chunk, emptyPages []int, more bool) {
	for i, page := range pages {
		if NonSpace(page) < s.MinPageChars {
			emptyPages = append(emptyPages, i+1)
			continue
		}
		for _, w := range windows(page, s.ChunkMaxChars, s.ChunkOverlap, room(chunks, maxChunks)) {
			chunks = append(chunks, Chunk{
				Ordinal:   len(chunks),
				Text:      page[w.byteStart:w.byteEnd],
				Page:      i + 1,
				CharStart: w.runeStart,
				CharEnd:   w.runeEnd,
			})
		}
		if overLimit(chunks, maxChunks) {
			return nil, nil, true
		}
	}
	return chunks, emptyPages, false
}

// room is how many more windows may be cut before chunks is one past max:
// the cutting stops there, and overLimit then reports it. A negative max
// means no limit and gives a negative room.
func room(chunks []Chunk, max int) int {
	if max < 0 {
		return -1
	}
	return max + 1 - len(chunks)
}

func overLimit(chunks []Chunk, max int) bool {
	return max >= 0 && len(chunks) > max
}

// Letters counts the letters in s. A whole file with fewer than
// MinFileLetters has no usable text.
func Letters(s string) int {
	n := 0
	for _, r := range s {
		if unicode.IsLetter(r) {
			n++
		}
	}
	return n
}

// NonSpace counts the characters in s that are not white space.
func NonSpace(s string) int {
	n := 0
	for _, r := range s {
		if !unicode.IsSpace(r) {
			n++
		}
	}
	return n
}

// SliceChars returns the characters [start, end) of s. It is the inverse of
// the stored locator: applied to the source text it reproduces a chunk. The
// second result is false when the range does not fit in s.
func SliceChars(s string, start, end int) (string, bool) {
	if start < 0 || end < start {
		return "", false
	}
	bs, be, n := -1, -1, 0
	for i := range s {
		if n == start {
			bs = i
		}
		if n == end {
			be = i
			break
		}
		n++
	}
	if n == start && bs < 0 {
		bs = len(s)
	}
	if be < 0 {
		if n != end {
			return "", false
		}
		be = len(s)
	}
	if bs < 0 {
		return "", false
	}
	return s[bs:be], true
}

type window struct {
	byteStart, byteEnd int
	runeStart, runeEnd int
}

// windows divides text into parts of at most max characters where adjacent
// parts share exactly overlap characters. Text that fits is one part. The
// parts together cover the text in order, and the last part is always longer
// than the overlap, so it adds text the previous part did not have.
//
// At most limit parts are returned when limit is not negative; the caller
// passes the room left under its chunk limit, so a section cut into tiny
// windows stops as soon as the limit is passed.
func windows(text string, max, overlap, limit int) []window {
	if len(text) <= max { // bytes >= characters, so this fits without counting
		return []window{{0, len(text), 0, utf8.RuneCountInString(text)}}
	}
	// Byte offset of every character, plus the end.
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

func lineStarts(src string) []int {
	starts := []int{0}
	for i := 0; i < len(src); i++ {
		if src[i] == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

// lineAt returns the 1-based number of the line containing byte offset off.
func lineAt(starts []int, off int) int {
	return sort.Search(len(starts), func(i int) bool { return starts[i] > off })
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
