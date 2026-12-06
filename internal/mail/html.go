package mail

import (
	"bytes"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// maxLinkBytes is the longest link target kept after its text.
const maxLinkBytes = 2048

// htmlText converts an HTML body to plain text. Scripts, styles, and the
// elements that carry no text are dropped; block elements become line breaks; list items
// keep a marker; table cells are separated by " | "; quoted blocks keep a
// "> " marker so a trailing quoted reply can be trimmed; links become their
// text with an http, https, or mailto target in parentheses; entities are
// decoded; and white space is normalized. The tokenizer reads malformed
// input without failing, and the output stops after limit bytes.
func htmlText(src []byte, limit int) string {
	z := html.NewTokenizer(bytes.NewReader(src))
	c := &converter{limit: limit}
	skip := 0 // depth inside elements whose content is dropped
	for !c.full() {
		tt := z.Next()
		if tt == html.ErrorToken {
			break // io.EOF, or input the tokenizer gives up on
		}
		name, hasAttr := z.TagName()
		a := atom.Lookup(name)
		switch tt {
		case html.StartTagToken, html.SelfClosingTagToken:
			if dropped := droppedElement(a); dropped {
				if tt == html.StartTagToken {
					skip++
				}
				continue
			}
			if skip > 0 {
				continue
			}
			var href string
			if a == atom.A && hasAttr {
				href = attr(z, "href")
			}
			c.start(a, href, tt == html.SelfClosingTagToken)
		case html.EndTagToken:
			if droppedElement(a) {
				if skip > 0 {
					skip--
				}
				continue
			}
			if skip > 0 {
				continue
			}
			c.end(a)
		case html.TextToken:
			if skip > 0 {
				continue
			}
			c.text(string(z.Text()))
		}
	}
	return c.result()
}

func droppedElement(a atom.Atom) bool {
	switch a {
	case atom.Script, atom.Style, atom.Title, atom.Noscript, atom.Template, atom.Svg, atom.Math, atom.Iframe, atom.Object:
		return true
	}
	return false
}

func attr(z *html.Tokenizer, want string) string {
	for {
		key, val, more := z.TagAttr()
		if string(key) == want {
			return string(val)
		}
		if !more {
			return ""
		}
	}
}

// converter builds the text of an HTML body.
type converter struct {
	b     strings.Builder
	limit int
	// line is the text of the current line, before it is written.
	line strings.Builder
	// pendingBreaks is the number of line breaks owed before more text.
	pendingBreaks int
	quote         int // depth of blockquote
	pre           int // depth of pre
	lists         []int
	cell          int // cells started in the current row
	links         []string
	linkText      []int // length of the output when each link started
}

func (c *converter) full() bool { return c.b.Len() >= c.limit }

func (c *converter) breakLine(n int) {
	c.flush()
	if n > c.pendingBreaks {
		c.pendingBreaks = n
	}
}

func (c *converter) flush() {
	line := c.line.String()
	if c.pre == 0 {
		line = strings.TrimRight(line, " ")
	}
	c.line.Reset()
	if strings.TrimSpace(line) == "" {
		return
	}
	if c.b.Len() > 0 {
		for i := 0; i < max(c.pendingBreaks, 1); i++ {
			c.b.WriteByte('\n')
		}
	}
	c.pendingBreaks = 0
	c.b.WriteString(strings.Repeat("> ", c.quote))
	if c.pre == 0 {
		line = strings.TrimLeft(line, " ")
	}
	c.b.WriteString(line)
}

func (c *converter) write(s string) {
	c.line.WriteString(s)
}

func (c *converter) start(a atom.Atom, href string, selfClosing bool) {
	switch a {
	case atom.Br:
		c.breakLine(1)
	case atom.P, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Table, atom.Ul, atom.Ol, atom.Hr:
		c.breakLine(2)
		switch a {
		case atom.Ul:
			c.lists = append(c.lists, 0)
		case atom.Ol:
			c.lists = append(c.lists, 1)
		}
	case atom.Blockquote:
		c.breakLine(2)
		c.quote++
	case atom.Pre:
		c.breakLine(2)
		c.pre++
	case atom.Div, atom.Section, atom.Article, atom.Header, atom.Footer, atom.Main, atom.Nav, atom.Aside,
		atom.Center, atom.Address, atom.Dl, atom.Dt, atom.Dd, atom.Figure, atom.Form, atom.Fieldset:
		c.breakLine(1)
	case atom.Tr:
		c.breakLine(1)
		c.cell = 0
	case atom.Td, atom.Th:
		if c.cell > 0 {
			c.write(" | ")
		}
		c.cell++
	case atom.Li:
		c.breakLine(1)
		marker := "- "
		if n := len(c.lists); n > 0 && c.lists[n-1] > 0 {
			marker = strconv.Itoa(c.lists[n-1]) + ". "
			c.lists[n-1]++
		}
		c.write(marker)
	case atom.A:
		if selfClosing {
			return
		}
		c.links = append(c.links, safeLink(href))
		c.linkText = append(c.linkText, c.line.Len())
	}
}

func (c *converter) end(a atom.Atom) {
	switch a {
	case atom.P, atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Table, atom.Hr:
		c.breakLine(2)
	case atom.Ul, atom.Ol:
		if n := len(c.lists); n > 0 {
			c.lists = c.lists[:n-1]
		}
		c.breakLine(2)
	case atom.Blockquote:
		c.breakLine(2)
		if c.quote > 0 {
			c.quote--
		}
	case atom.Pre:
		c.breakLine(2)
		if c.pre > 0 {
			c.pre--
		}
	case atom.Div, atom.Section, atom.Article, atom.Header, atom.Footer, atom.Main, atom.Nav, atom.Aside,
		atom.Center, atom.Address, atom.Dl, atom.Dt, atom.Dd, atom.Figure, atom.Form, atom.Fieldset, atom.Li, atom.Tr:
		c.breakLine(1)
	case atom.A:
		n := len(c.links)
		if n == 0 {
			return
		}
		link, start := c.links[n-1], c.linkText[n-1]
		c.links, c.linkText = c.links[:n-1], c.linkText[:n-1]
		text := ""
		if start <= c.line.Len() {
			text = strings.TrimSpace(c.line.String()[start:])
		}
		bare := strings.TrimPrefix(link, "mailto:")
		if link != "" && text != link && text != bare {
			c.write(" (" + link + ")")
		}
	}
}

func (c *converter) text(s string) {
	if c.pre > 0 {
		lines := strings.Split(strings.ReplaceAll(s, "\r\n", "\n"), "\n")
		for i, l := range lines {
			if i > 0 {
				c.breakLine(1)
			}
			c.write(strings.TrimRight(l, " \t"))
		}
		return
	}
	// Runs of white space, line breaks included, are one space.
	fields := strings.Fields(s)
	if len(fields) == 0 {
		if s != "" && c.line.Len() > 0 {
			c.write(" ")
		}
		return
	}
	cur := c.line.String()
	if startsWithSpace(s) && cur != "" && !strings.HasSuffix(cur, " ") {
		c.write(" ")
	}
	c.write(strings.Join(fields, " "))
	if endsWithSpace(s) {
		c.write(" ")
	}
}

func startsWithSpace(s string) bool {
	return s != "" && strings.ContainsRune(" \t\n\r\f", rune(s[0]))
}

func endsWithSpace(s string) bool {
	return s != "" && strings.ContainsRune(" \t\n\r\f", rune(s[len(s)-1]))
}

func (c *converter) result() string {
	c.flush()
	out := c.b.String()
	if len(out) > c.limit {
		out = cutUTF8(out, c.limit)
	}
	return out
}

// safeLink keeps a link target only when it is http, https, or mailto, and
// not too long. Other schemes, javascript: among them, are dropped.
func safeLink(href string) string {
	href = strings.TrimSpace(href)
	if href == "" || len(href) > maxLinkBytes {
		return ""
	}
	u, err := url.Parse(href)
	if err != nil {
		return ""
	}
	switch strings.ToLower(u.Scheme) {
	case "http", "https", "mailto":
		return cleanLine(href)
	}
	return ""
}

// cutUTF8 cuts s to at most n bytes without splitting a character.
func cutUTF8(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && n < len(s) && !isRuneStart(s[n]) {
		n--
	}
	return s[:n]
}

func isRuneStart(b byte) bool { return b&0xC0 != 0x80 }
