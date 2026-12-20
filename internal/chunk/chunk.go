// Package chunk splits extracted text into citable chunks. Structure decides
// the boundaries first (a Markdown or HTML heading, a PDF page, a DOCX
// paragraph, an EPUB chapter) and size second.
package chunk

import (
	"iter"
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
//
// The other kinds use the same fields. A text file and an HTML file are cut
// like Markdown, from their canonical text: one section for a text file, one
// for each heading of an HTML file. A DOCX file is too, with one section for
// each paragraph that has text; its canonical text holds one line for each
// paragraph, so FirstLine and LastLine are the paragraph number. An EPUB is
// cut like a PDF: Page is the chapter number and the character range is
// relative to the chapter's text.
//
// Section names the section the passage was cut from, counted from 1 within
// the file. A Markdown section is one heading's text, and the sections that
// produce a passage are counted in file order; a PDF section is one page, and
// its number is the page number. Passages with the same Section are adjacent
// and in order.
type Chunk struct {
	Ordinal     int
	Section     int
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
	// Chunks come in file order, so two cursors that only move forward find
	// the first and the last line of each without a table of line starts.
	var first, last lineCursor
	runePos, bytePos := 0, 0
	section := 0 // sections that produced a passage so far
	for _, sec := range sections {
		runePos += utf8.RuneCountInString(src[bytePos:sec.Start])
		bytePos = sec.Start
		text := src[sec.Start:sec.End]
		if strings.TrimSpace(text) == "" {
			continue
		}
		// One heading path string serves every chunk of the section.
		path := sec.Path()
		section++
		// Windows and blocks are both in order: firstBlock only moves forward.
		firstBlock := 0
		for w := range windows(text, s.ChunkMaxChars, s.ChunkOverlap, room(chunks, maxChunks)) {
			bs, be := sec.Start+w.byteStart, sec.Start+w.byteEnd
			c := Chunk{
				Ordinal:     len(chunks),
				Section:     section,
				Text:        src[bs:be],
				HeadingPath: path,
				FirstLine:   first.at(src, bs),
				LastLine:    last.at(src, be-1),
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

// DocumentLimit chunks the canonical text of a text, HTML, or DOCX file at
// its sections, in the same way and with the same bound as MarkdownLimit: a
// passage never holds text of two sections, a section larger than a passage
// is cut into overlapping ones, and a section of white space produces
// nothing. The line numbers and character offsets are those of the
// canonical text.
func DocumentLimit(doc extract.Document, s settings.Settings, maxChunks int) (chunks []Chunk, more bool) {
	return MarkdownLimit(doc.Text, doc.Sections, s, maxChunks)
}

// UnitsLimit chunks the texts of the units of a file that is numbered by
// unit, the chapters of an EPUB, with the same bound as MarkdownLimit. Page
// is the 1-based number of the unit and the character range is relative to
// its text. A unit of white space produces nothing and keeps its number;
// any other unit is cut, however short it is.
func UnitsLimit(units []string, s settings.Settings, maxChunks int) (chunks []Chunk, more bool) {
	for i, unit := range units {
		if strings.TrimSpace(unit) == "" {
			continue
		}
		for w := range windows(unit, s.ChunkMaxChars, s.ChunkOverlap, room(chunks, maxChunks)) {
			chunks = append(chunks, Chunk{
				Ordinal:   len(chunks),
				Section:   i + 1,
				Text:      unit[w.byteStart:w.byteEnd],
				Page:      i + 1,
				CharStart: w.runeStart,
				CharEnd:   w.runeEnd,
			})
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
		for w := range windows(page, s.ChunkMaxChars, s.ChunkOverlap, room(chunks, maxChunks)) {
			chunks = append(chunks, Chunk{
				Ordinal:   len(chunks),
				Section:   i + 1,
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
// At most limit parts are produced when limit is not negative; the caller
// passes the room left under its chunk limit, so a section cut into tiny
// windows stops as soon as the limit is passed.
//
// The parts are produced one at a time and nothing is kept per character:
// two positions walk the text, one for the start of a part and one for its
// end. A table of the byte offset of every character would cost eight bytes
// per byte of text, several hundred megabytes for one large section or page.
func windows(text string, max, overlap, limit int) iter.Seq[window] {
	return func(yield func(window) bool) {
		if len(text) <= max { // bytes >= characters, so this fits without counting
			yield(window{0, len(text), 0, utf8.RuneCountInString(text)})
			return
		}
		step := max - overlap
		if step < 1 {
			step = 1
		}
		var startByte, startRune, endByte, endRune int
		for n := 0; ; n++ {
			endByte, endRune = advance(text, endByte, endRune, startRune+max)
			if endByte == len(text) {
				// The text ends here: this is the last part, or the only one.
				if n == 0 || limit < 0 || n < limit {
					yield(window{startByte, endByte, startRune, endRune})
				}
				return
			}
			if limit >= 0 && n >= limit {
				return
			}
			if !yield(window{startByte, endByte, startRune, endRune}) {
				return
			}
			startByte, startRune = advance(text, startByte, startRune, startRune+step)
		}
	}
}

// advance moves a position in text, given as a byte offset and the number of
// characters before it, forward to the character numbered target or to the
// end of the text. It counts characters as a range over the string does: an
// invalid byte is one character.
func advance(text string, byteOff, runeOff, target int) (int, int) {
	for runeOff < target && byteOff < len(text) {
		if text[byteOff] < utf8.RuneSelf {
			byteOff++
		} else {
			_, size := utf8.DecodeRuneInString(text[byteOff:])
			byteOff += size
		}
		runeOff++
	}
	return byteOff, runeOff
}

// lineCursor finds the 1-based line of a byte offset, for offsets asked in
// rising order. It remembers the last offset and the newlines before it, so
// a file is scanned once however many offsets are asked.
type lineCursor struct {
	pos      int // the last offset asked
	newlines int // newlines before pos
}

// at returns the number of the line containing byte offset off of src.
func (c *lineCursor) at(src string, off int) int {
	if off < c.pos {
		// Not in rising order: count again from the start.
		c.pos, c.newlines = 0, 0
	}
	c.newlines += strings.Count(src[c.pos:off], "\n")
	c.pos = off
	return c.newlines + 1
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
