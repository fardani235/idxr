package extract

import "strings"

// Limits on what one file can put into every chunk it produces. A heading
// and a code block's language label are copied into each chunk of their
// section, so without a limit a single very long heading line would be
// stored once per chunk and multiply the size of the index.
const (
	// MaxHeadingChars bounds one heading title.
	MaxHeadingChars = 200
	// MaxHeadingPathChars bounds the joined heading path.
	MaxHeadingPathChars = 500
	// MaxLangChars bounds a code block's language label.
	MaxLangChars = 40
)

// clip cuts s to at most max characters.
func clip(s string, max int) string {
	if len(s) <= max {
		return s // bytes >= characters
	}
	n := 0
	for i := range s {
		if n == max {
			return s[:i]
		}
		n++
	}
	return s
}

// CodeBlock is one fenced code block. Start and End are byte offsets of the
// whole block including its fence lines; the content between the fences is
// stored verbatim as part of the surrounding section.
type CodeBlock struct {
	Lang  string
	Start int
	End   int
}

// Section is the text from one heading up to the next heading of any level.
// Text before the first heading forms a section with an empty heading path.
// Start and End are byte offsets into the source.
type Section struct {
	// HeadingPath lists the titles from the top-level heading down to this
	// section's own heading.
	HeadingPath []string
	Level       int
	Start       int
	End         int
	Blocks      []CodeBlock
}

// Path joins the heading path the way it is stored and shown.
//
// The result holds no more than it shows: a clipped path is a copy, not a
// part of the longer joined string, which would stay in memory behind it.
func (s Section) Path() string {
	joined := strings.Join(s.HeadingPath, " / ")
	path := clip(joined, MaxHeadingPathChars)
	if len(path) < len(joined) {
		path = strings.Clone(path)
	}
	return path
}

type heading struct {
	offset int
	level  int
	title  string
}

// ParseMarkdown splits src into sections at heading boundaries. The sections
// are contiguous and cover src exactly. Headings inside fenced code blocks and
// inside a leading front matter block are text, not headings.
func ParseMarkdown(src string) []Section {
	sections, _ := ParseMarkdownLimit(src, -1)
	return sections
}

// ParseMarkdownLimit is ParseMarkdown with a bound on the number of headings.
// It stops reading at the first heading past maxHeadings and reports that it
// stopped early with more set; the sections are then incomplete and must not
// be indexed. Every heading starts a section that holds at least the heading
// line, so more headings than a chunk limit means more chunks than that limit
// too. A negative maxHeadings means no limit.
func ParseMarkdownLimit(src string, maxHeadings int) (sections []Section, more bool) {
	sections, more, _ = ParseMarkdownLimits(src, maxHeadings, -1)
	return sections, more
}

// ParseMarkdownLimits is ParseMarkdownLimit with a second bound, on the
// number of fenced code blocks. The parser keeps one record per block, and a
// file of nothing but minimal blocks would hold several times its size in
// records. It stops at the first block past maxBlocks and reports that with
// moreBlocks set; the sections are then incomplete and must not be indexed. A
// negative bound means no limit.
//
// What the parser holds is bounded by the two limits and not by the size of
// src: the sections are allocated once, at their final number, and each
// section's blocks are a part of one shared list, not a copy.
func ParseMarkdownLimits(src string, maxHeadings, maxBlocks int) (sections []Section, moreHeadings, moreBlocks bool) {
	var (
		heads      []heading
		blocks     []CodeBlock
		inFence    bool
		fenceChar  byte
		fenceLen   int
		blockStart int
		blockLang  string
		prevStart  = -1 // start of the previous line when it can be a setext title
		prevText   string
	)

	pos := 0
	// Front matter: a first line of exactly --- up to the next line of ---.
	if first, next := cutLine(src, 0); strings.TrimRight(first, " \t\r") == "---" {
		p := next
		for p < len(src) {
			line, n := cutLine(src, p)
			p = n
			if t := strings.TrimRight(line, " \t\r"); t == "---" || t == "..." {
				pos = p
				break
			}
		}
	}

	for pos < len(src) {
		line, next := cutLine(src, pos)
		text := strings.TrimRight(line, "\r")
		indent, rest := leadingSpaces(text)

		if inFence {
			if indent <= 3 && isFenceClose(rest, fenceChar, fenceLen) {
				blocks = append(blocks, CodeBlock{Lang: blockLang, Start: blockStart, End: next})
				if maxBlocks >= 0 && len(blocks) > maxBlocks {
					return nil, false, true
				}
				inFence = false
			}
			prevStart = -1
			pos = next
			continue
		}

		if indent <= 3 {
			if c, n, info, ok := fenceOpen(rest); ok {
				inFence, fenceChar, fenceLen = true, c, n
				blockStart, blockLang = pos, info
				prevStart = -1
				pos = next
				continue
			}
			if level, title, ok := atxHeading(rest); ok {
				heads = append(heads, heading{offset: pos, level: level, title: title})
				if overLimit(heads, maxHeadings) {
					return nil, true, false
				}
				prevStart = -1
				pos = next
				continue
			}
			if prevStart >= 0 {
				if level, ok := setextUnderline(rest); ok {
					heads = append(heads, heading{offset: prevStart, level: level, title: clip(strings.TrimSpace(prevText), MaxHeadingChars)})
					if overLimit(heads, maxHeadings) {
						return nil, true, false
					}
					prevStart = -1
					pos = next
					continue
				}
			}
		}

		if canBeSetextTitle(indent, rest) {
			prevStart, prevText = pos, text
		} else {
			prevStart = -1
		}
		pos = next
	}
	if inFence {
		blocks = append(blocks, CodeBlock{Lang: blockLang, Start: blockStart, End: len(src)})
		if maxBlocks >= 0 && len(blocks) > maxBlocks {
			return nil, false, true
		}
	}
	sections = make([]Section, 0, len(heads)+1)

	var stack []heading
	// Sections and blocks are both in file order, and a block never spans a
	// heading, so one cursor hands each block to its section in a single pass.
	nextBlock := 0
	add := func(start, end int, h *heading) {
		if start >= end {
			return
		}
		s := Section{Start: start, End: end}
		if h != nil {
			for len(stack) > 0 && stack[len(stack)-1].level >= h.level {
				stack = stack[:len(stack)-1]
			}
			stack = append(stack, *h)
			s.Level = h.level
			s.HeadingPath = make([]string, len(stack))
			for i, e := range stack {
				s.HeadingPath[i] = e.title
			}
		}
		firstBlock := nextBlock
		for nextBlock < len(blocks) && blocks[nextBlock].Start < end {
			nextBlock++
		}
		if nextBlock > firstBlock {
			s.Blocks = blocks[firstBlock:nextBlock:nextBlock]
		}
		sections = append(sections, s)
	}
	if len(heads) == 0 {
		add(0, len(src), nil)
		return noSections(sections), false, false
	}
	add(0, heads[0].offset, nil)
	for i := range heads {
		end := len(src)
		if i+1 < len(heads) {
			end = heads[i+1].offset
		}
		add(heads[i].offset, end, &heads[i])
	}
	return sections, false, false
}

// noSections is the result for a source without text, as it always was.
func noSections(sections []Section) []Section {
	if len(sections) == 0 {
		return nil
	}
	return sections
}

func overLimit(heads []heading, max int) bool {
	return max >= 0 && len(heads) > max
}

// cutLine returns the line starting at pos without its newline, and the
// offset just past the newline.
func cutLine(src string, pos int) (line string, next int) {
	if i := strings.IndexByte(src[pos:], '\n'); i >= 0 {
		return src[pos : pos+i], pos + i + 1
	}
	return src[pos:], len(src)
}

func leadingSpaces(s string) (int, string) {
	n := 0
	for n < len(s) && s[n] == ' ' {
		n++
	}
	if n < len(s) && s[n] == '\t' {
		return 4, s[n:]
	}
	return n, s[n:]
}

func fenceOpen(s string) (char byte, n int, lang string, ok bool) {
	if len(s) < 3 || (s[0] != '`' && s[0] != '~') {
		return 0, 0, "", false
	}
	char = s[0]
	for n < len(s) && s[n] == char {
		n++
	}
	if n < 3 {
		return 0, 0, "", false
	}
	info := strings.TrimSpace(s[n:])
	if char == '`' && strings.ContainsRune(info, '`') {
		return 0, 0, "", false
	}
	if f := strings.Fields(info); len(f) > 0 {
		lang = clip(f[0], MaxLangChars)
	}
	return char, n, lang, true
}

func isFenceClose(s string, char byte, minLen int) bool {
	n := 0
	for n < len(s) && s[n] == char {
		n++
	}
	return n >= minLen && strings.TrimSpace(s[n:]) == ""
}

func atxHeading(s string) (level int, title string, ok bool) {
	for level < len(s) && s[level] == '#' {
		level++
	}
	if level == 0 || level > 6 {
		return 0, "", false
	}
	rest := s[level:]
	if rest != "" && rest[0] != ' ' && rest[0] != '\t' {
		return 0, "", false
	}
	title = strings.TrimSpace(rest)
	// A closing run of # preceded by a space is decoration, not title text.
	if t := strings.TrimRight(title, "#"); t != title && (t == "" || t[len(t)-1] == ' ' || t[len(t)-1] == '\t') {
		title = strings.TrimSpace(t)
	}
	return level, clip(title, MaxHeadingChars), true
}

func setextUnderline(s string) (level int, ok bool) {
	t := strings.TrimRight(s, " \t")
	if t == "" {
		return 0, false
	}
	c := t[0]
	if c != '=' && c != '-' {
		return 0, false
	}
	for i := 0; i < len(t); i++ {
		if t[i] != c {
			return 0, false
		}
	}
	if c == '=' {
		return 1, true
	}
	return 2, true
}

// canBeSetextTitle reports whether a line is plain paragraph text that an
// underline on the next line would turn into a heading. List items, block
// quotes, table rows, indented code, and blank lines are excluded, so a rule
// under a list or a table delimiter row is not mistaken for a heading.
func canBeSetextTitle(indent int, rest string) bool {
	if indent > 3 || strings.TrimSpace(rest) == "" {
		return false
	}
	switch rest[0] {
	case '>', '|', '#':
		return false
	case '-', '*', '+':
		if len(rest) == 1 || rest[1] == ' ' || rest[1] == '\t' {
			return false
		}
		if _, ok := setextUnderline(rest); ok {
			return false
		}
	}
	i := 0
	for i < len(rest) && rest[i] >= '0' && rest[i] <= '9' {
		i++
	}
	if i > 0 && i < len(rest) && (rest[i] == '.' || rest[i] == ')') {
		return false
	}
	return true
}
