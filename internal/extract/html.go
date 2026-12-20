package extract

import (
	"bytes"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"
	"golang.org/x/text/encoding/charmap"
	"golang.org/x/text/transform"

	"idxr/internal/htmlrules"
)

// HTML reads an HTML file into its canonical text: the text a reader sees,
// one block after another, with a section for each heading element.
//
// The bytes are decoded by their byte order mark, or by the character set
// the file declares; a declared set that is not known makes the file
// unreadable. Without a declaration, valid UTF-8 is UTF-8 and anything else
// is windows-1252. Scripts, styles, navigation, forms, and hidden elements
// hold no text of the page and are left out, by the rules the web source
// uses.
//
// Sections come from the heading elements themselves, never from the text:
// a paragraph that begins with #, ---, a fence, or a list marker is body
// text of its heading's section. maxSections bounds the headings; past it
// the result is ErrTooManySections. A negative bound means no limit.
//
// Every other error is a *DocError.
func HTML(data []byte, maxSections int) (Document, error) {
	if len(data) > MaxDocumentBytes {
		return Document{}, tooLarge("larger than the %d MiB limit", MaxDocumentBytes>>20)
	}
	decoded, err := decodeHTML(data, MaxHTMLDecoded)
	if err != nil {
		return Document{}, err
	}
	return htmlDocument(decoded, maxSections, MaxDocumentText, false)
}

// decodeHTML turns the bytes of an HTML or XHTML document into UTF-8 of at
// most limit bytes.
func decodeHTML(data []byte, limit int64) ([]byte, error) {
	// A byte order mark decides, as it does in a browser.
	switch {
	case bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}):
		return validUTF8(data[3:]), nil
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}):
		return decodeWith(data[2:], "utf-16le", limit)
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		return decodeWith(data[2:], "utf-16be", limit)
	}
	label, declared := xmlEncoding(data)
	if !declared {
		label, declared = metaCharset(data)
	}
	if !declared {
		if utf8.Valid(data) {
			return data, nil
		}
		return decodeWith(data, "windows-1252", limit)
	}
	enc, name := charset.Lookup(label)
	if enc == nil {
		return nil, unreadable("declares the character set %s, which is not known", quoted(label))
	}
	switch name {
	case "utf-8", "utf-16le", "utf-16be":
		// The declaration was read as ASCII, so the file is not UTF-16
		// whatever it says: a browser reads it as UTF-8.
		return validUTF8(data), nil
	}
	return decodeWith(data, name, limit)
}

func validUTF8(data []byte) []byte {
	if utf8.Valid(data) {
		return data
	}
	return bytes.ToValidUTF8(data, []byte("�"))
}

// decodeWith decodes data from the character set named, which is one the
// charset package knows.
func decodeWith(data []byte, name string, limit int64) ([]byte, error) {
	enc, _ := charset.Lookup(name)
	if enc == nil {
		enc = charmap.Windows1252
	}
	// The text is decoded twice: once to learn its size, and once into a
	// buffer of exactly that size. A buffer that grew while it was filled
	// would hold the text several times over for a moment.
	size, err := io.Copy(io.Discard, io.LimitReader(transform.NewReader(bytes.NewReader(data), enc.NewDecoder()), limit+1))
	if err != nil {
		return nil, unreadable("cannot be decoded as %s", name)
	}
	if size > limit {
		return nil, tooLarge("decodes to more than %d MiB of text", limit>>20)
	}
	out := make([]byte, size)
	if _, err := io.ReadFull(transform.NewReader(bytes.NewReader(data), enc.NewDecoder()), out); err != nil {
		return nil, unreadable("cannot be decoded as %s", name)
	}
	return validUTF8(out), nil
}

// prescanBytes is how far into a file a character set declaration is looked
// for. A browser looks at the first 1024 bytes and reads the page again when
// it meets a declaration later in the head; this reads far enough to find
// that one too.
const prescanBytes = 64 << 10

// xmlEncoding is the encoding an XML declaration at the very start of data
// names, as an XHTML file may carry one.
func xmlEncoding(data []byte) (label string, ok bool) {
	if !bytes.HasPrefix(data, []byte("<?xml")) {
		return "", false
	}
	end := bytes.Index(data[:min(len(data), 1024)], []byte("?>"))
	if end < 0 {
		return "", false
	}
	decl := string(data[len("<?xml"):end])
	i := strings.Index(decl, "encoding")
	if i < 0 {
		return "", false
	}
	rest := strings.TrimLeft(decl[i+len("encoding"):], " \t\r\n")
	if !strings.HasPrefix(rest, "=") {
		return "", false
	}
	rest = strings.TrimLeft(rest[1:], " \t\r\n")
	if rest == "" || (rest[0] != '"' && rest[0] != '\'') {
		return "", false
	}
	closing := strings.IndexByte(rest[1:], rest[0])
	if closing < 0 {
		return "", false
	}
	return strings.TrimSpace(rest[1 : 1+closing]), true
}

// metaCharset is the character set the first meta element of the head
// declares: <meta charset="x">, or <meta http-equiv="Content-Type"
// content="text/html; charset=x">. Only the head is read, up to
// prescanBytes; a declaration inside a script or a comment is text there
// and is not found.
func metaCharset(data []byte) (label string, ok bool) {
	z := html.NewTokenizer(bytes.NewReader(data[:min(len(data), prescanBytes)]))
	for tokens := 0; tokens < 4096; tokens++ {
		switch z.Next() {
		case html.ErrorToken:
			return "", false
		case html.EndTagToken:
			if name, _ := z.TagName(); atom.Lookup(name) == atom.Head {
				return "", false
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, more := z.TagName()
			switch atom.Lookup(name) {
			case atom.Body:
				return "", false
			case atom.Meta:
			default:
				continue
			}
			var cs, equiv, content string
			var hasCS bool
			for more {
				var key, val []byte
				key, val, more = z.TagAttr()
				switch string(key) {
				case "charset":
					if !hasCS {
						cs, hasCS = string(val), true
					}
				case "http-equiv":
					equiv = string(val)
				case "content":
					content = string(val)
				}
			}
			if hasCS {
				return strings.TrimSpace(cs), true
			}
			if strings.EqualFold(strings.TrimSpace(equiv), "content-type") {
				if v, found := contentCharset(content); found {
					return v, true
				}
			}
		}
	}
	return "", false
}

// contentCharset is the charset parameter of a content type value.
func contentCharset(content string) (string, bool) {
	for from := 0; ; {
		i := indexASCIIFold(content[from:], "charset")
		if i < 0 {
			return "", false
		}
		rest := strings.TrimLeft(content[from+i+len("charset"):], " \t\r\n")
		from += i + len("charset")
		if !strings.HasPrefix(rest, "=") {
			continue
		}
		rest = strings.TrimLeft(rest[1:], " \t\r\n")
		if rest == "" {
			return "", false
		}
		if rest[0] == '"' || rest[0] == '\'' {
			if end := strings.IndexByte(rest[1:], rest[0]); end >= 0 {
				return strings.TrimSpace(rest[1 : 1+end]), true
			}
			return "", false
		}
		if end := strings.IndexAny(rest, "; \t\r\n"); end >= 0 {
			rest = rest[:end]
		}
		return rest, rest != ""
	}
}

// indexASCIIFold finds word in s, ignoring ASCII case, and returns its byte
// offset or -1. Unlike a search in strings.ToLower(s), the offsets are those
// of s even when s holds non-ASCII letters whose case changes its length.
func indexASCIIFold(s, word string) int {
	for i := 0; i+len(word) <= len(s); i++ {
		match := true
		for j := 0; j < len(word); j++ {
			c := s[i+j]
			if 'A' <= c && c <= 'Z' {
				c += 'a' - 'A'
			}
			if c != word[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// errTooMuchText is a document whose canonical text passes MaxDocumentText.
var errTooMuchText = tooLarge("holds more than %d MiB of text", MaxDocumentText>>20)

// errTooManyNodes is a document whose tree passes MaxHTMLNodes.
var errTooManyNodes = tooLarge("parses to more than %d nodes", MaxHTMLNodes)

// htmlDocument parses decoded HTML and writes its canonical text, of at
// most maxText bytes; past that the error is errTooMuchText. xhtml says the
// bytes are XHTML, where an element may close itself; see prepareHTML.
func htmlDocument(decoded []byte, maxSections int, maxText int, xhtml bool) (Document, error) {
	// The tags are checked, counted, and rewritten before the parse, so a
	// page that would parse to a very large tree is refused before a tree
	// is built for it; see prepareHTML. The count there is stricter than the
	// token check of the web source, which it replaces: that one misses a
	// formatting element that closes itself or that an end tag fails to
	// close, and an end tag that makes a node.
	decoded, err := prepareHTML(decoded, xhtml)
	if err != nil {
		return Document{}, err
	}
	root, err := html.Parse(bytes.NewReader(decoded))
	if err != nil {
		return Document{}, unreadable("cannot be read as HTML: %s", err.Error())
	}
	nodes, depth := htmlrules.Measure(root)
	switch {
	case nodes > MaxHTMLNodes:
		return Document{}, errTooManyNodes
	case depth > MaxHTMLDepth:
		return Document{}, tooLarge("its elements are nested more than %d deep", MaxHTMLDepth)
	}
	// The text is written twice: once to learn its size, and once into a
	// buffer of exactly that size. A buffer that grew while it was filled
	// would hold the text several times over for a moment, and would keep
	// what it grew past the text for as long as the text is held.
	size := htmlWriter{maxText: maxText, maxHeads: maxSections, dry: true}
	size.walk(root)
	switch {
	case size.overText:
		return Document{}, errTooMuchText
	case size.overHeads:
		return Document{}, ErrTooManySections
	}
	w := htmlWriter{maxText: maxText, maxHeads: maxSections}
	w.b.Grow(size.n)
	w.walk(root)
	text := strings.TrimRight(w.b.String(), " \n")
	return Document{Text: text, Sections: headSections(text, w.heads)}, nil
}

// The separators the writer owes before the next text. A larger one
// replaces a smaller one.
const (
	sepNone  = iota
	sepSpace // white space inside a block
	sepCell  // the next cell of a table row
	sepLine  // a line break, a list item, or a table row
	sepBlock // a paragraph or any other block
)

// lineTags are the blocks that follow each other on consecutive lines, with
// no empty line between them.
var lineTags = map[atom.Atom]bool{
	atom.Li: true, atom.Dt: true, atom.Dd: true, atom.Tr: true,
}

type htmlHead struct {
	offset int
	level  int
	title  string
}

// htmlWriter writes the canonical text of a tree: the visible text in
// document order, white space collapsed, blocks separated by an empty line,
// list items and table rows by a line break, and the text of a pre element
// as it is.
type htmlWriter struct {
	b strings.Builder
	// n is the length of the text so far. dry says the text is only
	// measured: nothing is kept of it but n and the headings.
	n       int
	dry     bool
	pending int
	pre     int        // open pre elements
	skipped *html.Node // the element whose children are not read
	flat    bool       // inside a heading: every separator is a space

	heads     []htmlHead
	maxHeads  int
	maxText   int
	overText  bool
	overHeads bool
}

func (w *htmlWriter) over() bool { return w.overText || w.overHeads }

func (w *htmlWriter) want(sep int) {
	if w.flat && sep > sepSpace {
		sep = sepSpace
	}
	w.pending = max(w.pending, sep)
}

// flush writes the separator owed. Nothing is owed before the first text.
func (w *htmlWriter) flush() {
	if w.n > 0 {
		switch w.pending {
		case sepSpace:
			w.write(" ")
		case sepCell:
			w.write(" | ")
		case sepLine:
			w.write("\n")
		case sepBlock:
			w.write("\n\n")
		}
	}
	w.pending = sepNone
}

// walk writes the text under root, without recursion.
func (w *htmlWriter) walk(root *html.Node) {
	for n := root; n != nil && !w.over(); {
		if w.enter(n) && n.FirstChild != nil {
			n = n.FirstChild
			continue
		}
		for {
			w.leave(n)
			if n == root {
				return
			}
			if n.NextSibling != nil {
				n = n.NextSibling
				break
			}
			n = n.Parent
		}
	}
}

// enter handles a node on the way down and reports whether its children are
// read.
func (w *htmlWriter) enter(n *html.Node) bool {
	switch n.Type {
	case html.TextNode:
		w.text(n.Data)
		return false
	case html.ElementNode:
	case html.DocumentNode:
		return true
	default:
		return false
	}
	if htmlrules.Dropped(n) || n.Data == foreignTag {
		w.skipped = n
		return false
	}
	switch a := n.DataAtom; {
	case a == atom.Br:
		w.want(sepLine)
	case a == atom.Td || a == atom.Th:
		w.want(sepCell)
	case isHeadingAtom(a) && !w.flat:
		w.heading(n)
		w.skipped = n
		return false
	case lineTags[a]:
		w.want(sepLine)
	case htmlrules.BlockTags[a]:
		w.want(sepBlock)
		if a == atom.Pre {
			w.pre++
		}
	}
	return true
}

// leave handles a node on the way up.
func (w *htmlWriter) leave(n *html.Node) {
	if n.Type != html.ElementNode {
		return
	}
	if n == w.skipped {
		w.skipped = nil
		if isHeadingAtom(n.DataAtom) {
			w.want(sepBlock)
		}
		return
	}
	switch a := n.DataAtom; {
	case a == atom.Td || a == atom.Th:
	case lineTags[a]:
		w.want(sepLine)
	case htmlrules.BlockTags[a]:
		w.want(sepBlock)
		if a == atom.Pre && w.pre > 0 {
			w.pre--
		}
	}
}

func isHeadingAtom(a atom.Atom) bool {
	switch a {
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		return true
	}
	return false
}

// heading writes a heading element as a block of one line and records where
// it starts. A heading without text is not one.
func (w *htmlWriter) heading(n *html.Node) {
	inner := htmlWriter{flat: true, maxText: w.maxText}
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		inner.walk(c)
	}
	if inner.overText {
		w.overText = true
		return
	}
	title := strings.TrimSpace(inner.b.String())
	if title == "" {
		return
	}
	if w.n+len(title) > w.maxText {
		w.overText = true
		return
	}
	w.pending = sepBlock
	w.flush()
	if w.maxHeads >= 0 && len(w.heads) >= w.maxHeads {
		w.overHeads = true
		return
	}
	w.heads = append(w.heads, htmlHead{offset: w.n, level: int(n.Data[1] - '0'), title: strings.Clone(clip(title, MaxHeadingChars))})
	w.write(title)
}

func (w *htmlWriter) write(s string) {
	if w.n+len(s) > w.maxText {
		w.overText = true
		return
	}
	w.n += len(s)
	if !w.dry {
		w.b.WriteString(s)
	}
}

// text writes a text node. Outside a pre element every run of white space
// is one space; inside one the text is kept, with its line breaks as \n.
// A NUL and a carriage return are never written.
func (w *htmlWriter) text(s string) {
	if w.pre > 0 && !w.flat {
		s = strings.ReplaceAll(strings.ReplaceAll(s, "\r\n", "\n"), "\r", "\n")
		s = strings.ReplaceAll(s, "\x00", "")
		if s == "" {
			return
		}
		w.flush()
		w.write(s)
		return
	}
	start := -1 // start of the word being read
	for i, r := range s {
		if unicode.IsSpace(r) || r == 0 {
			if start >= 0 {
				w.flush()
				w.write(s[start:i])
				start = -1
			}
			w.want(sepSpace)
			continue
		}
		if start < 0 {
			start = i
		}
	}
	if start >= 0 {
		w.flush()
		w.write(s[start:])
	}
}

// headSections cuts text at the headings: the text before the first one is
// a section with no heading path, and each heading's section runs to the
// next heading. A section ends where its text ends, so the white space
// between two sections belongs to neither, and a section of white space is
// left out.
func headSections(text string, heads []htmlHead) []Section {
	if strings.TrimSpace(text) == "" {
		return nil
	}
	sections := make([]Section, 0, len(heads)+1)
	var stack []htmlHead
	add := func(start, end int, h *htmlHead) {
		end = start + len(strings.TrimRight(text[start:end], " \n"))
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
		sections = append(sections, s)
	}
	if len(heads) == 0 {
		add(0, len(text), nil)
		return sections
	}
	add(0, min(heads[0].offset, len(text)), nil)
	for i := range heads {
		if heads[i].offset >= len(text) {
			break
		}
		end := len(text)
		if i+1 < len(heads) {
			end = min(heads[i+1].offset, len(text))
		}
		add(heads[i].offset, end, &heads[i])
	}
	return sections
}
