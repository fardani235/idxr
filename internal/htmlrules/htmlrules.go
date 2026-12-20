// Package htmlrules holds the rules for reading HTML that idxr does not
// control: which elements never hold the text of a page, which a browser
// would not show, and how large a tree may be before it is built. The web
// source and the document extractors both read through these, so a page
// fetched from a site and a page saved in the folder are read alike.
package htmlrules

import (
	"bytes"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// DropTags are elements that never hold the text of a page.
var DropTags = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true,
	atom.Form: true, atom.Iframe: true, atom.Frame: true, atom.Frameset: true,
	atom.Object: true, atom.Embed: true, atom.Applet: true, atom.Svg: true, atom.Math: true,
	atom.Canvas: true, atom.Nav: true, atom.Dialog: true, atom.Input: true, atom.Button: true,
	atom.Select: true, atom.Textarea: true, atom.Link: true, atom.Meta: true,
	atom.Audio: true, atom.Video: true, atom.Map: true, atom.Head: true,
}

// BlockTags are the elements that start a new block.
var BlockTags = map[atom.Atom]bool{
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

// Formatting are the elements the parser opens again in every block that
// follows them while they are open.
var Formatting = map[atom.Atom]bool{
	atom.A: true, atom.B: true, atom.Big: true, atom.Code: true, atom.Em: true, atom.Font: true, atom.I: true,
	atom.Nobr: true, atom.S: true, atom.Small: true, atom.Strike: true, atom.Strong: true, atom.Tt: true, atom.U: true,
}

// TooManyTokens reports a page whose tree would be past max nodes. It
// counts the tokens, and it counts what the parser adds by itself: an
// inline formatting element that is open is made again for each block after
// it, so a small page of many open ones and many paragraphs parses to a
// tree many times its size. Each token is charged the formatting elements
// open at it, and that charge is held to three times max.
func TooManyTokens(data []byte, max int) bool {
	z := html.NewTokenizer(bytes.NewReader(data))
	n, cost, open := 0, 0, 0
	byName := map[atom.Atom]int{}
	for {
		tt := z.Next()
		switch tt {
		case html.ErrorToken:
			return false
		case html.EndTagToken:
			name, _ := z.TagName()
			if a := atom.Lookup(name); Formatting[a] && byName[a] > 0 {
				byName[a]--
				open--
			}
			continue
		}
		n++
		cost += 1 + open
		if n > max || cost > 3*max {
			return true
		}
		if tt == html.StartTagToken {
			name, _ := z.TagName()
			if a := atom.Lookup(name); Formatting[a] {
				byName[a]++
				open++
			}
		}
	}
}

// Measure counts the nodes under root and the deepest nesting, without
// recursion.
func Measure(root *html.Node) (nodes, depth int) {
	d := 0
	for n := root; n != nil; {
		nodes++
		if d > depth {
			depth = d
		}
		if n.FirstChild != nil {
			n, d = n.FirstChild, d+1
			continue
		}
		for n != root && n.NextSibling == nil {
			n, d = n.Parent, d-1
		}
		if n == root {
			break
		}
		n = n.NextSibling
	}
	return nodes, depth
}

// Walk visits the elements under root in document order, without recursion.
// visit returns false to skip an element's children.
func Walk(root *html.Node, visit func(*html.Node) bool) {
	for n := root; n != nil; {
		down := true
		if n.Type == html.ElementNode {
			down = visit(n)
		}
		if down && n.FirstChild != nil {
			n = n.FirstChild
			continue
		}
		for n != root && n.NextSibling == nil {
			n = n.Parent
		}
		if n == root {
			break
		}
		n = n.NextSibling
	}
}

// Attr is the value of the attribute name of n, or "".
func Attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return a.Val
		}
	}
	return ""
}

// HasAttr reports whether n has the attribute name.
func HasAttr(n *html.Node, name string) bool {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return true
		}
	}
	return false
}

// Hidden reports an element a browser would not show. Text a reader cannot
// see is not part of the page, and it is where a page would put text meant
// only for a program.
func Hidden(n *html.Node) bool {
	return hiddenBy(func(name string) (string, bool) { return Attr(n, name), HasAttr(n, name) })
}

func hiddenBy(attr func(name string) (value string, ok bool)) bool {
	if _, ok := attr("hidden"); ok {
		return true
	}
	if v, _ := attr("aria-hidden"); strings.EqualFold(strings.TrimSpace(v), "true") {
		return true
	}
	style, _ := attr("style")
	if style == "" {
		return false
	}
	style = strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return -1
		}
		return unicode.ToLower(r)
	}, style)
	return strings.Contains(style, "display:none") || strings.Contains(style, "visibility:hidden")
}

// DroppedByAttrs reports whether the attributes of an element, whatever
// the element is, say that it is not text a reader sees: it is hidden, or
// it is navigation or a search. attr returns the value of an attribute and
// whether the element has it. It is Dropped for a reader that has the tag
// and not yet the tree.
func DroppedByAttrs(attr func(name string) (value string, ok bool)) bool {
	role, _ := attr("role")
	role = strings.ToLower(strings.TrimSpace(role))
	return role == "navigation" || role == "search" || hiddenBy(attr)
}

// Dropped reports an element that is not text a reader sees: a script, a
// style, navigation, a form, a frame, foreign content, or a hidden node.
func Dropped(n *html.Node) bool {
	return DropTags[n.DataAtom] || n.Namespace != "" ||
		DroppedByAttrs(func(name string) (string, bool) { return Attr(n, name), HasAttr(n, name) })
}

// Prune removes the elements that are not text a reader sees: scripts,
// styles, navigation, forms, frames, and hidden nodes.
func Prune(root *html.Node) {
	var drop []*html.Node
	Walk(root, func(n *html.Node) bool {
		if Dropped(n) {
			drop = append(drop, n)
			return false
		}
		return true
	})
	for _, n := range drop {
		if n.Parent != nil {
			n.Parent.RemoveChild(n)
		}
	}
}
