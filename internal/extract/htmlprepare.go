package extract

import (
	"bytes"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"

	"idxr/internal/htmlrules"
)

// MaxHTMLTagAttrs bounds the attributes of one element. The tokenizer keeps
// a record and a name for every attribute of the tag it is reading, so one
// tag of very many would cost many times its size before it is returned.
const MaxHTMLTagAttrs = 10_000

// The elements that tags are rewritten to before the parse. Neither is an
// element of HTML, so the parser gives them no meaning of their own.
const (
	// foreignTag stands for an svg or a math element. It holds no text of
	// the page, like the element it stands for.
	foreignTag = "x-idxr-f"
	// inlineTag and the name of a formatting element, such as b, i, or a,
	// is what that element is rewritten to: x-idxr-b. Its attributes are
	// kept.
	inlineTag = "x-idxr-"
)

// maxHiddenDepth is how deep the elements inside a hidden formatting
// element are followed. Past it the rest of the page is hidden.
const maxHiddenDepth = 512

// maxSelfClosedName is the longest element name that is rewritten when it
// closes itself. No element of XHTML is longer, and the rewrite writes the
// name a second time.
const maxSelfClosedName = 64

// voidElements are the elements that never have an end tag.
var voidElements = map[atom.Atom]bool{
	atom.Area: true, atom.Base: true, atom.Br: true, atom.Col: true, atom.Embed: true, atom.Hr: true,
	atom.Img: true, atom.Input: true, atom.Link: true, atom.Meta: true, atom.Param: true,
	atom.Source: true, atom.Track: true, atom.Wbr: true,
}

// rawTextElements are the elements whose content the tokenizer reads as one
// run of text, whatever it holds.
var rawTextElements = map[atom.Atom]bool{
	atom.Iframe: true, atom.Noembed: true, atom.Noframes: true, atom.Noscript: true, atom.Plaintext: true,
	atom.Script: true, atom.Style: true, atom.Textarea: true, atom.Title: true, atom.Xmp: true,
}

// prepareHTML reads decoded HTML once, token by token, before any tree is
// built, and returns the bytes to parse. What it returns parses to a tree
// of at most three nodes for each token it counted, and it counts no more
// than MaxHTMLNodes: the size of the tree is decided here, from the bytes,
// and not found out after the tree exists.
//
// The parser makes more nodes than the page has tokens in three ways, and
// each is closed here.
//
//   - A formatting element (a, b, i, font, and ten more) that is open when a
//     block ends is made again in every block that follows, so a page of a
//     few hundred of them and a few thousand paragraphs parses to millions
//     of nodes. No count of the tokens holds this: whether an element is
//     still open is decided by the whole tree construction, and a tag that
//     closes itself or an end tag the parser ignores leaves one open that
//     looks closed. So every formatting tag is rewritten as an element of
//     no meaning, inlineTag and its name, which the parser does not make
//     again. The text keeps its place: these elements never start a block.
//     Two things the parser did for them are done here instead. A new a or
//     nobr closes the one that is open, as it does in a browser, so a page
//     of anchors that are never closed does not nest without end. And a
//     formatting element that is hidden hides what follows it until it is
//     closed, in a browser also past the end of its block; see hidden
//     below.
//   - Inside an svg or a math element the parser reads the text of a title
//     or a script as markup, and a CDATA section as text, which a tokenizer
//     run beforehand does not see. Every svg and math tag is rewritten as
//     foreignTag, so the parser never enters such content and reads exactly
//     the tokens read here. Their content is not text of the page either
//     way.
//   - An end tag makes a node in two cases: </br> is a line break, and </p>
//     with no paragraph open is an empty paragraph. Both are counted.
//
// With those closed, a start tag makes at most three nodes (a table cell
// with the row and the body it implies), and a run of text, a comment, a
// doctype, and a counted end tag one each. The end tags that make no node
// are held to MaxHTMLNodes as well: the parser looks through its open
// elements for each.
//
// It also counts the attributes of every start tag before the tokenizer
// reads the tag, and refuses a tag with more than MaxHTMLTagAttrs and a
// document with more than MaxHTMLAttrs.
//
// For XHTML it rewrites <name/> as <name></name> for every element that has
// an end tag in HTML. XHTML lets any element close itself; the HTML parser
// ignores the slash, so <title/> would take the rest of a chapter as its
// title and <div/> would hold everything after it.
//
// The rewriting adds a few bytes for each of at most MaxHTMLNodes tags. The
// result is data itself when nothing is rewritten.
func prepareHTML(data []byte, xhtml bool) ([]byte, error) {
	out, _, err := prepareHTMLCount(data, xhtml)
	return out, err
}

// prepareHTMLCount is prepareHTML, and the tokens it counted.
func prepareHTMLCount(data []byte, xhtml bool) (prepared []byte, counted int, err error) {
	var (
		z       = html.NewTokenizer(bytes.NewReader(data))
		out     []byte // the rewritten bytes, once there is something to rewrite
		pos     int    // the bytes the tokenizer has returned
		attrs   int
		openP   int  // paragraphs opened and not yet closed by an end tag
		ends    int  // end tags that make no node
		scanned int  // the bytes read ahead to count attributes
		rawNext bool // the next token is the raw text of an element
		// The a and the nobr that are open: a new one closes the old one.
		openA, openNobr bool
		// hidden is what is open inside a hidden formatting element, the
		// element first, while one is open. Nothing is written while it is.
		// A hidden b that its block leaves open hides the blocks after it
		// in a browser, which no rewritten element does, so what such an
		// element hides is decided here, from the tags: everything up to
		// the end tag that closes it, when the tags between are closed in
		// order, and the rest of the page when they are not, or when the
		// end tag never comes. That hides at least what a browser hides.
		hidden    []string
		hideToEnd bool
	)
	// rewrite copies what was read unchanged so far, the first time a token
	// is rewritten.
	rewrite := func(start int) {
		if out == nil {
			out = make([]byte, 0, len(data)+len(data)/16+64)
			out = append(out, data[:start]...)
		}
	}
	for {
		// A start tag begins with < and a letter. Its attributes are counted
		// before the tokenizer reads it. The raw text of an element is not a
		// tag whatever it begins with, and is not read ahead: a tag is read
		// ahead once, over its own bytes, so the work is in proportion to
		// the page. That is held to here as well, should a tag ever be read
		// further than the tokenizer reads it.
		if !rawNext && pos+1 < len(data) && data[pos] == '<' && isASCIILetter(data[pos+1]) {
			n, end := tagAttrs(data[pos:], MaxHTMLTagAttrs)
			if attrs += n; n > MaxHTMLTagAttrs || attrs > MaxHTMLAttrs {
				return nil, 0, tooLarge("its elements hold more attributes than the limit of %d", MaxHTMLAttrs)
			}
			if scanned += end; scanned > 2*len(data)+1024 {
				return nil, 0, tooLarge("its tags are longer than the page")
			}
		}
		rawNext = false
		tt := z.Next()
		raw := z.Raw()
		start := pos
		pos += len(raw)
		if tt == html.ErrorToken {
			// What the tokenizer could not finish is kept as it is.
			if out != nil {
				out = append(out, raw...)
			}
			break
		}
		hiding := hideToEnd || len(hidden) > 0
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken && tt != html.EndTagToken {
			// Text, a comment, or a doctype: one node.
			if counted++; counted > MaxHTMLNodes {
				return nil, 0, errTooManyNodes
			}
			if out != nil && !hiding {
				out = append(out, raw...)
			}
			continue
		}
		name, _ := z.TagName()
		a := atom.Lookup(name)
		switch {
		case tt != html.EndTagToken:
			counted++
			if a == atom.P {
				openP++
			}
		case a == atom.Br:
			counted++
		case a == atom.P && openP > 0:
			// It closes a paragraph that was counted when it was opened.
			openP--
		case a == atom.P:
			counted++
		default:
			ends++
		}
		if counted > MaxHTMLNodes || ends > MaxHTMLNodes {
			return nil, 0, errTooManyNodes
		}

		// The name the tag is written with, and whether it is closed here.
		tag := ""
		switch {
		case a == atom.Svg || a == atom.Math:
			tag = foreignTag
		case htmlrules.Formatting[a]:
			tag = inlineTag
		}
		// The name as the tag writes it. The tokenizer's own name is not
		// always as long: it writes a NUL as a replacement character.
		nameEnd := min(2, len(raw))
		if tt != html.EndTagToken {
			nameEnd = 1
		}
		for nameEnd < len(raw) && !isTagSpace(raw[nameEnd]) && raw[nameEnd] != '/' && raw[nameEnd] != '>' {
			nameEnd++
		}
		closeSelf := xhtml && tt == html.SelfClosingTagToken && !voidElements[a] && nameEnd-1 <= maxSelfClosedName &&
			bytes.HasSuffix(raw, []byte("/>")) && nameEnd <= len(raw)-2
		if tt != html.EndTagToken && rawTextElements[a] && !closeSelf {
			rawNext = true
		}

		// Inside a hidden formatting element nothing is written; the tags
		// are only followed to find where it ends.
		if hiding {
			switch {
			case closeSelf:
				z.NextIsNotRawText() // closed where it stands: nothing is open
			case hideToEnd || voidElements[a]:
			case tt != html.EndTagToken:
				if len(hidden) >= maxHiddenDepth {
					hidden, hideToEnd = nil, true
				} else {
					hidden = append(hidden, string(name))
				}
			case hidden[len(hidden)-1] == string(name):
				hidden = hidden[:len(hidden)-1]
			default:
				// An end tag out of order: where the element ends is for the
				// whole tree construction to say, so the rest is hidden.
				hidden, hideToEnd = nil, true
			}
			continue
		}
		if tag == inlineTag {
			tag += string(name)
			if tt != html.EndTagToken {
				// Its attributes are read from the tag: the tree is not there
				// yet, and would not say what a browser hides.
				attrs := map[string]string{}
				for more := true; more; {
					var key, val []byte
					if key, val, more = z.TagAttr(); len(key) > 0 {
						switch k := string(key); k {
						case "hidden", "aria-hidden", "style", "role":
							if _, dup := attrs[k]; !dup {
								attrs[k] = string(val)
							}
						}
					}
				}
				if htmlrules.DroppedByAttrs(func(k string) (string, bool) { v, ok := attrs[k]; return v, ok }) {
					rewrite(start)
					if !closeSelf {
						hidden = append(hidden, string(name))
					}
					continue
				}
			}
			// A new a or nobr closes the one that is open.
			var open *bool
			switch a {
			case atom.A:
				open = &openA
			case atom.Nobr:
				open = &openNobr
			}
			if open != nil {
				if tt != html.EndTagToken && *open {
					rewrite(start)
					out = append(out, "</"+tag+">"...)
				}
				*open = tt != html.EndTagToken && !closeSelf
			}
		}
		if tag == "" && !closeSelf {
			if out != nil {
				out = append(out, raw...)
			}
			continue
		}
		rewrite(start)
		if tag == "" {
			// Closed here under its own name, as it is written.
			tag = string(raw[1:nameEnd])
		}
		switch {
		case tt == html.EndTagToken:
			out = append(out, "</"+tag+">"...)
		case tag == foreignTag:
			// Its attributes are of no use to anything.
			out = append(out, "<"+tag+">"...)
			if tt == html.SelfClosingTagToken {
				out = append(out, "</"+tag+">"...)
			}
		default:
			// The attributes and the end of the tag, as they are.
			rest := raw[nameEnd:]
			out = append(out, '<')
			out = append(out, tag...)
			if !closeSelf {
				out = append(out, rest...)
				break
			}
			out = append(out, rest[:len(rest)-2]...)
			out = append(out, "></"+tag+">"...)
			// The element is closed: what follows is not its raw text.
			z.NextIsNotRawText()
		}
	}
	if out == nil {
		return data, counted, nil
	}
	return out, counted, nil
}

func isASCIILetter(c byte) bool {
	return ('a' <= c && c <= 'z') || ('A' <= c && c <= 'Z')
}

func isTagSpace(c byte) bool {
	return c == ' ' || c == '\n' || c == '\r' || c == '\t' || c == '\f'
}

// tagAttrs counts the attributes of the start tag that b begins with, the
// way the tokenizer reads a tag, without keeping anything, and returns how
// far it read. It stops one past limit. An attribute named twice is counted
// twice, so the count is never below the tokenizer's.
func tagAttrs(b []byte, limit int) (n, end int) {
	skip := func(i int) int {
		for i < len(b) && isTagSpace(b[i]) {
			i++
		}
		return i
	}
	// The tag name ends at white space, a slash, or the end of the tag.
	i := 1
	for ; i < len(b); i++ {
		if c := b[i]; isTagSpace(c) || c == '/' || c == '>' {
			break
		}
	}
	for i = skip(i); i < len(b) && b[i] != '>'; i = skip(i) {
		// The name of the attribute. An equals sign that begins it is part
		// of it.
		start := i
		for ; i < len(b); i++ {
			c := b[i]
			if c == '=' && i == start {
				continue
			}
			if c == '=' || isTagSpace(c) || c == '/' || c == '>' {
				break
			}
		}
		named := i > start
		// The value: nothing, or what follows an equals sign.
		if i = skip(i); i < len(b) {
			switch {
			case b[i] == '/':
				i++
			case b[i] == '=':
				if i = skip(i + 1); i >= len(b) {
					break
				}
				switch q := b[i]; q {
				case '>':
				case '\'', '"':
					if end := bytes.IndexByte(b[i+1:], q); end >= 0 {
						i += end + 2
					} else {
						i = len(b)
					}
				default:
					for i++; i < len(b) && !isTagSpace(b[i]) && b[i] != '>'; i++ {
					}
				}
			}
		}
		if named {
			if n++; n > limit {
				return n, i
			}
		}
	}
	return n, i
}
