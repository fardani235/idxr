package web

import (
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// The writer turns the main element into Markdown. Page text is data: it is
// cleaned of control characters and every character Markdown would act on
// is escaped, so text cannot become a link, an image, raw HTML, or a
// character reference by itself. Only an anchor or an image whose target is
// http or https is written as one.

// blockTags are the elements that start a new block.
var blockTags = map[atom.Atom]bool{
	atom.P: true, atom.Div: true, atom.Section: true, atom.Article: true, atom.Main: true,
	atom.Header: true, atom.Footer: true, atom.Aside: true, atom.Address: true,
	atom.H1: true, atom.H2: true, atom.H3: true, atom.H4: true, atom.H5: true, atom.H6: true,
	atom.Ul: true, atom.Ol: true, atom.Li: true, atom.Dl: true, atom.Dt: true, atom.Dd: true,
	atom.Blockquote: true, atom.Pre: true, atom.Table: true, atom.Hr: true,
	atom.Figure: true, atom.Figcaption: true, atom.Details: true, atom.Summary: true,
	atom.Body: true, atom.Html: true, atom.Center: true, atom.Fieldset: true,
	atom.Thead: true, atom.Tbody: true, atom.Tfoot: true, atom.Tr: true, atom.Td: true, atom.Th: true,
	atom.Caption: true, atom.Hgroup: true,
}

// The nesting the writer keeps. Past it, a quote or a list is written as
// plain blocks and a link or an emphasis as its text, so the work on a page
// built to nest stays in proportion to its size.
const (
	maxQuoteDepth  = 16
	maxInlineDepth = 8
	maxTableCols   = 64
)

// hardBreak stands for a line break inside a paragraph until the paragraph
// is put together. Cleaned text never holds it.
const hardBreak = '\n'

type block struct {
	text string
	list bool
}

type mdWriter struct {
	base *url.URL
	// page is the final URL, which is not a link to follow.
	page  string
	seen  map[string]bool
	links []string

	quoteDepth  int
	inlineDepth int
	inLink      bool
}

// blocksInto writes the children of n as blocks. A run of text and inline
// elements between two block elements is one paragraph.
func (w *mdWriter) blocksInto(out *[]block, n *html.Node) {
	var run strings.Builder
	flush := func() {
		if run.Len() == 0 {
			return
		}
		if text := paragraph(run.String()); text != "" {
			*out = append(*out, block{text: text})
		}
		run.Reset()
	}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode && blockTags[c.DataAtom] {
			flush()
			w.blockInto(out, c)
			continue
		}
		w.inlineInto(&run, c)
	}
	flush()
}

// blockInto writes one block element.
func (w *mdWriter) blockInto(out *[]block, n *html.Node) {
	switch n.DataAtom {
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		var b strings.Builder
		w.inlineChildren(&b, n)
		if text := flat(b.String()); text != "" {
			level := int(n.Data[1] - '0')
			*out = append(*out, block{text: strings.Repeat("#", level) + " " + text})
		}
	case atom.Ul, atom.Ol:
		if w.quoteDepth >= maxQuoteDepth {
			w.blocksInto(out, n)
			return
		}
		w.quoteDepth++
		text := w.list(n)
		w.quoteDepth--
		if text != "" {
			*out = append(*out, block{text: text, list: true})
		}
	case atom.Blockquote:
		if w.quoteDepth >= maxQuoteDepth {
			w.blocksInto(out, n)
			return
		}
		w.quoteDepth++
		var inner []block
		w.blocksInto(&inner, n)
		w.quoteDepth--
		if len(inner) == 0 {
			return
		}
		lines := strings.Split(joinBlocks(inner), "\n")
		for i, line := range lines {
			if line == "" {
				lines[i] = ">"
			} else {
				lines[i] = "> " + line
			}
		}
		*out = append(*out, block{text: strings.Join(lines, "\n")})
	case atom.Pre:
		if text := codeBlock(n); text != "" {
			*out = append(*out, block{text: text})
		}
	case atom.Table:
		w.table(out, n)
	case atom.Hr:
		*out = append(*out, block{text: "---"})
	default:
		w.blocksInto(out, n)
	}
}

func joinBlocks(blocks []block) string {
	var b strings.Builder
	for i, bl := range blocks {
		if i > 0 {
			// A list that follows the text of its item stays with it.
			if bl.list && !blocks[i-1].list {
				b.WriteString("\n")
			} else {
				b.WriteString("\n\n")
			}
		}
		b.WriteString(bl.text)
	}
	return b.String()
}

// list writes a ul or ol. Each child is an item.
func (w *mdWriter) list(n *html.Node) string {
	ordered := n.DataAtom == atom.Ol
	num := 1
	if ordered {
		if v, err := strconv.Atoi(strings.TrimSpace(attr(n, "start"))); err == nil && v >= 0 && v < 1_000_000_000 {
			num = v
		}
	}
	var lines []string
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}
		var item []block
		if c.DataAtom == atom.Li {
			w.blocksInto(&item, c)
		} else if blockTags[c.DataAtom] {
			w.blockInto(&item, c)
		} else {
			var b strings.Builder
			w.inlineInto(&b, c)
			if text := paragraph(b.String()); text != "" {
				item = append(item, block{text: text})
			}
		}
		if len(item) == 0 {
			continue
		}
		marker := "- "
		if ordered {
			marker = strconv.Itoa(num) + ". "
			num++
		}
		indent := strings.Repeat(" ", len(marker))
		for i, line := range strings.Split(joinBlocks(item), "\n") {
			switch {
			case i == 0:
				lines = append(lines, marker+line)
			case line == "":
				lines = append(lines, "")
			default:
				lines = append(lines, indent+line)
			}
		}
	}
	return strings.Join(lines, "\n")
}

var codeLanguage = regexp.MustCompile(`(?:^|\s)(?:language|lang)-([A-Za-z0-9+#-]{1,20})(?:\s|$)`)

// codeBlock writes a pre element as a fenced block. Its text is not
// escaped: nothing inside a fence is Markdown, and the fence is longer than
// any run of backticks in the text.
func codeBlock(n *html.Node) string {
	text := cleanCode(textOf(n))
	text = strings.Trim(text, "\n")
	if strings.TrimSpace(text) == "" {
		return ""
	}
	lang := ""
	classes := attr(n, "class")
	if c := first(n, func(e *html.Node) bool { return e.DataAtom == atom.Code }); c != nil {
		classes += " " + attr(c, "class")
	}
	if m := codeLanguage.FindStringSubmatch(classes); m != nil {
		lang = strings.ToLower(m[1])
	}
	fence := strings.Repeat("`", max(3, longestRun(text, '`')+1))
	return fence + lang + "\n" + text + "\n" + fence
}

func longestRun(s string, c byte) int {
	best, cur := 0, 0
	for i := 0; i < len(s); i++ {
		if s[i] == c {
			if cur++; cur > best {
				best = cur
			}
		} else {
			cur = 0
		}
	}
	return best
}

// cleanCode keeps the line structure of code and drops what a terminal or
// an editor would act on.
func cleanCode(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n' || r == '\t':
			return r
		case r == '\r' || r == 0x2028 || r == 0x2029:
			return '\n'
		case r == 0xa0:
			return ' '
		case droppedRune(r), invisible(r):
			return -1
		}
		return r
	}, s)
}

// invisible reports the zero-width space and the word joiner, which show
// nothing and split a word for a search. The zero-width joiners stay: some
// scripts and emoji are written with them.
func invisible(r rune) bool { return r == 0x200b || r == 0x2060 }

// table writes a table of plain cells as a pipe table. A table whose cells
// hold blocks is one that lays a page out, and its cells are written one
// after another.
func (w *mdWriter) table(out *[]block, n *html.Node) {
	var rows [][]*html.Node
	layout := false
	walk(n, func(e *html.Node) bool {
		switch e.DataAtom {
		case atom.Table:
			if e != n {
				layout = true
				return false
			}
		case atom.Tr:
			var cells []*html.Node
			for c := e.FirstChild; c != nil; c = c.NextSibling {
				if c.Type == html.ElementNode && (c.DataAtom == atom.Td || c.DataAtom == atom.Th) {
					cells = append(cells, c)
					if first(c, func(x *html.Node) bool { return x != c && blockTags[x.DataAtom] }) != nil {
						layout = true
					}
				}
			}
			if len(cells) > 0 {
				rows = append(rows, cells)
			}
			return false
		}
		return true
	})
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	if layout || cols > maxTableCols || len(rows) == 0 {
		w.blocksInto(out, n)
		return
	}
	var lines []string
	for i, r := range rows {
		cells := make([]string, cols)
		filled := false
		for j, c := range r {
			var b strings.Builder
			w.inlineChildren(&b, c)
			cells[j] = cellPipes(flat(b.String()))
			filled = filled || cells[j] != ""
		}
		if !filled && i > 0 {
			continue
		}
		lines = append(lines, "| "+strings.Join(cells, " | ")+" |")
		if i == 0 {
			lines = append(lines, "|"+strings.Repeat(" --- |", cols))
		}
	}
	*out = append(*out, block{text: strings.Join(lines, "\n")})
}

func (w *mdWriter) inlineChildren(b *strings.Builder, n *html.Node) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		w.inlineInto(b, c)
	}
}

// inlineInto writes n as part of a line of text.
func (w *mdWriter) inlineInto(b *strings.Builder, n *html.Node) {
	switch n.Type {
	case html.TextNode:
		b.WriteString(escape(cleanInline(n.Data)))
		return
	case html.ElementNode:
	default:
		return
	}
	switch n.DataAtom {
	case atom.Br:
		b.WriteRune(hardBreak)
	case atom.A:
		shown, crawl, ok := w.link(attr(n, "href"))
		if !ok || w.inLink || w.inlineDepth >= maxInlineDepth {
			w.inlineChildren(b, n)
			return
		}
		w.follow(crawl)
		var inner strings.Builder
		w.inLink = true
		w.inlineDepth++
		w.inlineChildren(&inner, n)
		w.inlineDepth--
		w.inLink = false
		text := strings.ReplaceAll(inner.String(), string(hardBreak), " ")
		core := flat(text)
		if core == "" {
			b.WriteString(text)
			return
		}
		// The brackets sit against the text, and the spaces stay outside.
		lead := text[:len(text)-len(strings.TrimLeft(text, " "))]
		trail := text[len(strings.TrimRight(text, " ")):]
		b.WriteString(lead + "[" + core + "](" + shown + ")" + trail)
	case atom.Img:
		alt := escape(cleanInline(attr(n, "alt")))
		alt = strings.TrimSpace(alt)
		if alt == "" {
			// An image with no description is decoration, or a tracker.
			return
		}
		if shown, _, ok := w.link(attr(n, "src")); ok {
			b.WriteString("![" + alt + "](" + shown + ")")
		} else {
			b.WriteString(alt)
		}
	case atom.Em, atom.I, atom.Strong, atom.B:
		if w.inlineDepth >= maxInlineDepth {
			w.inlineChildren(b, n)
			return
		}
		mark := "*"
		if n.DataAtom == atom.Strong || n.DataAtom == atom.B {
			mark = "**"
		}
		var inner strings.Builder
		w.inlineDepth++
		w.inlineChildren(&inner, n)
		w.inlineDepth--
		text := inner.String()
		core := strings.TrimSpace(text)
		if core == "" || strings.ContainsRune(core, hardBreak) {
			b.WriteString(text)
			return
		}
		// The marks sit against the text, and the spaces stay outside.
		lead := text[:len(text)-len(strings.TrimLeft(text, " "))]
		trail := text[len(strings.TrimRight(text, " ")):]
		b.WriteString(lead + mark + core + mark + trail)
	case atom.Code, atom.Kbd, atom.Samp, atom.Tt:
		text := strings.TrimSpace(cleanInline(textOf(n)))
		if text == "" {
			return
		}
		fence := strings.Repeat("`", longestRun(text, '`')+1)
		if strings.HasPrefix(text, "`") || strings.HasSuffix(text, "`") {
			text = " " + text + " "
		}
		b.WriteString(fence + text + fence)
	default:
		block := blockTags[n.DataAtom]
		if block {
			b.WriteByte(' ')
		}
		w.inlineChildren(b, n)
		if block {
			b.WriteByte(' ')
		}
	}
}

// cleanInline makes text one run of a line: white space becomes single
// spaces and characters that are never written are dropped.
func cleanInline(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	space := false
	for _, r := range s {
		switch {
		case r == 0xa0 || r == 0x2028 || r == 0x2029 || unicode.IsSpace(r):
			space = true
			continue
		case droppedRune(r), invisible(r):
			continue
		}
		if space {
			b.WriteByte(' ')
			space = false
		}
		b.WriteRune(r)
	}
	if space {
		b.WriteByte(' ')
	}
	return b.String()
}

func alnum(r rune) bool { return unicode.IsLetter(r) || unicode.IsDigit(r) }

// escape writes text so that Markdown reads it as text. An underscore
// inside a word is left: it is not emphasis there.
func escape(s string) string {
	if !strings.ContainsAny(s, "\\`*[]<|_&") {
		return s
	}
	rs := []rune(s)
	var b strings.Builder
	b.Grow(len(s) + 8)
	for i, r := range rs {
		switch r {
		case '\\', '`', '*', '[', ']', '<', '|':
			b.WriteByte('\\')
		case '_':
			if !(i > 0 && alnum(rs[i-1]) && i+1 < len(rs) && alnum(rs[i+1])) {
				b.WriteByte('\\')
			}
		case '&':
			// Every one, not only one that starts a character reference
			// here: the rest of a reference can come from the next node.
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

// entityLike reports whether the text after an ampersand would make a
// character reference, which a renderer would decode into any character.
func entityLike(rest []rune) bool {
	for i, r := range rest {
		switch {
		case r == ';':
			return i > 0
		case i >= 40:
			return false
		case r == '#' && i == 0:
		case r < 0x80 && (unicode.IsLetter(r) || unicode.IsDigit(r)):
		default:
			return false
		}
	}
	return false
}

var orderedStart = regexp.MustCompile(`^[0-9]{1,9}[.)]`)

// lineStart escapes what would make a line of a paragraph a heading, a
// list item, a quote, a rule, a fence, or a table.
func lineStart(line string) string {
	if line == "" {
		return line
	}
	switch line[0] {
	case '#', '-', '+', '>', '=', '~', ':':
		return "\\" + line
	}
	if m := orderedStart.FindString(line); m != "" {
		return m[:len(m)-1] + "\\" + line[len(m)-1:]
	}
	return line
}

var spaces = regexp.MustCompile(` {2,}`)

// paragraph puts an inline run together: one line per hard break, each
// trimmed, with its start escaped.
func paragraph(run string) string {
	var lines []string
	for _, line := range strings.Split(run, string(hardBreak)) {
		line = strings.TrimSpace(spaces.ReplaceAllString(line, " "))
		if line == "" {
			continue
		}
		lines = append(lines, lineStart(line))
	}
	return strings.Join(lines, "\\\n")
}

// cellPipes escapes the bars of a cell that are not escaped yet: a bar ends
// a cell even inside inline code.
func cellPipes(s string) string {
	if !strings.Contains(s, "|") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '|' && (i == 0 || s[i-1] != '\\') {
			b.WriteByte('\\')
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// flat is an inline run on one line, for a heading, a link, or a cell.
func flat(run string) string {
	run = strings.ReplaceAll(run, string(hardBreak), " ")
	return strings.TrimSpace(spaces.ReplaceAllString(run, " "))
}

// destination makes a URL safe inside the parentheses of a link: every
// byte that could end the destination or start something else is
// percent-encoded. An ampersand that would start a character reference,
// which a renderer decodes inside a destination too, is written as the
// reference for an ampersand, so the link is to the URL as it is.
func destination(u string) string {
	const hex = "0123456789ABCDEF"
	var b strings.Builder
	for i := 0; i < len(u); i++ {
		c := u[i]
		switch {
		case c == '&' && entityLike([]rune(u[i+1:min(len(u), i+48)])):
			b.WriteString("&amp;")
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9',
			strings.IndexByte("-._~:/?#[]@!$&'+,;=%", c) >= 0:
			b.WriteByte(c)
		default:
			b.WriteByte('%')
			b.WriteByte(hex[c>>4])
			b.WriteByte(hex[c&15])
		}
	}
	return b.String()
}
