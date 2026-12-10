package web

import (
	"bytes"
	"fmt"
	"io"
	"net/url"
	"path"
	"strings"
	"unicode"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
	"golang.org/x/net/html/charset"
)

// extracted is a page as it is written.
type extracted struct {
	// Title is one clean line of at most MaxTitleRunes.
	Title string
	// Body is the main text as Markdown, without the header.
	Body string
	// Links are the same-host links of the main text, in document order,
	// each once, without the page itself. They are not capped here.
	Links []string
}

// dropTags are elements that never hold the text of a page.
var dropTags = map[atom.Atom]bool{
	atom.Script: true, atom.Style: true, atom.Noscript: true, atom.Template: true,
	atom.Form: true, atom.Iframe: true, atom.Frame: true, atom.Frameset: true,
	atom.Object: true, atom.Embed: true, atom.Applet: true, atom.Svg: true, atom.Math: true,
	atom.Canvas: true, atom.Nav: true, atom.Dialog: true, atom.Input: true, atom.Button: true,
	atom.Select: true, atom.Textarea: true, atom.Link: true, atom.Meta: true,
	atom.Audio: true, atom.Video: true, atom.Map: true, atom.Head: true,
}

// containers are the elements the search for the main text descends
// through. A table, a row, and a cell are not containers: descending into
// one would return a row or a cell as the main text and drop the rest of
// the table, its text, and its links. The walk stops at the element that
// holds the table, and the writer renders the table whole.
var containers = map[atom.Atom]bool{
	atom.Body: true, atom.Div: true, atom.Section: true, atom.Article: true, atom.Main: true,
	atom.Center: true,
}

// skipExt are the endings of links that are not pages. A link to one is
// still written in the text; it is not fetched.
var skipExt = map[string]bool{
	".pdf": true, ".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".svg": true, ".ico": true,
	".bmp": true, ".tif": true, ".tiff": true, ".avif": true,
	".zip": true, ".gz": true, ".tgz": true, ".bz2": true, ".xz": true, ".7z": true, ".rar": true, ".tar": true,
	".mp3": true, ".mp4": true, ".m4a": true, ".mov": true, ".avi": true, ".webm": true, ".ogg": true, ".wav": true,
	".css": true, ".js": true, ".mjs": true, ".json": true, ".xml": true, ".rss": true, ".atom": true, ".txt": true, ".csv": true,
	".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true, ".epub": true,
	".exe": true, ".dmg": true, ".pkg": true, ".deb": true, ".rpm": true, ".iso": true, ".bin": true, ".woff": true, ".woff2": true,
}

// extractPage decodes a fetched body, finds its main text, and writes it as
// Markdown. reason is set, and the page is not to be written, when a limit
// is passed or the page has no text without JavaScript.
func extractPage(body []byte, contentType string, final *url.URL, maxNodes int) (out extracted, reason string) {
	if maxNodes <= 0 {
		maxNodes = MaxNodes
	}
	data := decode(body, contentType)

	// The tokens are counted before the parse, so a page of very many
	// elements is refused before a tree is built for it.
	if tooManyTokens(data, maxNodes) {
		return out, nodeLimit(maxNodes)
	}
	doc, err := html.Parse(bytes.NewReader(data))
	if err != nil {
		return out, "it cannot be read as HTML: " + oneLine(err.Error(), 120)
	}
	nodes, depth := measure(doc)
	switch {
	case nodes > maxNodes:
		return out, nodeLimit(maxNodes)
	case depth > MaxDepth:
		return out, fmt.Sprintf("its elements are nested more than %d deep", MaxDepth)
	}

	title := ""
	if t := first(doc, func(n *html.Node) bool { return n.DataAtom == atom.Title && n.Namespace == "" }); t != nil {
		title = oneLine(textOf(t), MaxTitleRunes)
	}
	base := final
	if b := first(doc, func(n *html.Node) bool { return n.DataAtom == atom.Base && attr(n, "href") != "" }); b != nil {
		if ref, err := url.Parse(strings.TrimSpace(attr(b, "href"))); err == nil {
			if u, err := normalize(final.ResolveReference(ref)); err == nil {
				base = u
			}
		}
	}

	prune(doc)
	bodyNode := first(doc, func(n *html.Node) bool { return n.DataAtom == atom.Body })
	if bodyNode == nil {
		bodyNode = doc
	}
	if title == "" {
		if h := first(bodyNode, isHeading); h != nil {
			title = oneLine(textOf(h), MaxTitleRunes)
		}
	}
	if title == "" {
		title = oneLine(final.String(), MaxTitleRunes)
	}

	w := &mdWriter{base: base, page: final.String(), seen: map[string]bool{}}
	var blocks []block
	w.blocksInto(&blocks, pickMain(bodyNode))
	parts := make([]string, 0, len(blocks))
	for _, b := range blocks {
		parts = append(parts, b.text)
	}
	md := strings.Join(parts, "\n\n")
	if strings.TrimSpace(md) == "" {
		return out, "it has no text without JavaScript"
	}
	return extracted{Title: title, Body: md, Links: w.links}, ""
}

func nodeLimit(max int) string {
	if max == MaxNodes {
		return "it parses to more than 200,000 nodes"
	}
	return fmt.Sprintf("it parses to more than %d nodes", max)
}

// decode turns the body into UTF-8 with the character set the response or
// the page declares.
func decode(body []byte, contentType string) []byte {
	r, err := charset.NewReader(bytes.NewReader(body), contentType)
	if err != nil {
		return bytes.ToValidUTF8(body, []byte("�"))
	}
	// A decoded page is at most a few times its encoded size.
	data, _ := io.ReadAll(io.LimitReader(r, int64(len(body))*4+1024))
	return bytes.ToValidUTF8(data, []byte("�"))
}

// formatting are the elements the parser opens again in every block that
// follows them while they are open.
var formatting = map[atom.Atom]bool{
	atom.A: true, atom.B: true, atom.Big: true, atom.Code: true, atom.Em: true, atom.Font: true, atom.I: true,
	atom.Nobr: true, atom.S: true, atom.Small: true, atom.Strike: true, atom.Strong: true, atom.Tt: true, atom.U: true,
}

// tooManyTokens reports a page whose tree would be past max nodes. It
// counts the tokens, and it counts what the parser adds by itself: an
// inline formatting element that is open is made again for each block after
// it, so a small page of many open ones and many paragraphs parses to a
// tree many times its size. Each token is charged the formatting elements
// open at it, and that charge is held to three times max.
func tooManyTokens(data []byte, max int) bool {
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
			if a := atom.Lookup(name); formatting[a] && byName[a] > 0 {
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
			if a := atom.Lookup(name); formatting[a] {
				byName[a]++
				open++
			}
		}
	}
}

// measure counts the nodes under root and the deepest nesting, without
// recursion.
func measure(root *html.Node) (nodes, depth int) {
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

// walk visits the elements under root in document order, without recursion.
// visit returns false to skip an element's children.
func walk(root *html.Node, visit func(*html.Node) bool) {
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

// first is the first element under root, in document order, that match
// accepts.
func first(root *html.Node, match func(*html.Node) bool) *html.Node {
	var found *html.Node
	walk(root, func(n *html.Node) bool {
		if found == nil && match(n) {
			found = n
		}
		return found == nil
	})
	return found
}

func attr(n *html.Node, name string) string {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return a.Val
		}
	}
	return ""
}

func hasAttr(n *html.Node, name string) bool {
	for _, a := range n.Attr {
		if a.Namespace == "" && a.Key == name {
			return true
		}
	}
	return false
}

func isHeading(n *html.Node) bool {
	switch n.DataAtom {
	case atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6:
		return true
	}
	return false
}

// hidden reports an element a browser would not show. Text a reader cannot
// see is not part of the page, and it is where a page would put text meant
// only for a program.
func hidden(n *html.Node) bool {
	if hasAttr(n, "hidden") || strings.EqualFold(strings.TrimSpace(attr(n, "aria-hidden")), "true") {
		return true
	}
	style := attr(n, "style")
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

// prune removes the elements that are not text a reader sees: scripts,
// styles, navigation, forms, frames, and hidden nodes.
func prune(root *html.Node) {
	var drop []*html.Node
	walk(root, func(n *html.Node) bool {
		role := strings.ToLower(strings.TrimSpace(attr(n, "role")))
		if dropTags[n.DataAtom] || n.Namespace != "" || role == "navigation" || role == "search" || hidden(n) {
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

// textOf is the text under n, as it is.
func textOf(root *html.Node) string {
	var b strings.Builder
	for n := root; n != nil; {
		if n.Type == html.TextNode {
			b.WriteString(n.Data)
		} else if n.Type == html.ElementNode && n.DataAtom == atom.Br {
			b.WriteByte('\n')
		}
		if n.FirstChild != nil {
			n = n.FirstChild
			continue
		}
		for n != root && n.NextSibling == nil {
			n = n.Parent
			if n != root && blockTags[n.DataAtom] {
				b.WriteByte(' ')
			}
		}
		if n == root {
			break
		}
		n = n.NextSibling
	}
	return b.String()
}

// pickMain chooses the element that holds the main text: the page's one
// article, else its main element, else an element with role=main, else the
// deepest container that still holds most of the text that is not link text.
func pickMain(body *html.Node) *html.Node {
	var articles []*html.Node
	walk(body, func(n *html.Node) bool {
		if n.DataAtom == atom.Article {
			articles = append(articles, n)
			return false
		}
		return true
	})
	if len(articles) == 1 {
		return articles[0]
	}
	if m := first(body, func(n *html.Node) bool { return n.DataAtom == atom.Main }); m != nil {
		return m
	}
	if m := first(body, func(n *html.Node) bool {
		return strings.EqualFold(strings.TrimSpace(attr(n, "role")), "main")
	}); m != nil {
		return m
	}

	// The score of an element is its text length minus its link text
	// length. It only grows toward the root, so the candidate is found by
	// walking down from the body for as long as one container child holds
	// at least two thirds of the score.
	score := map[*html.Node]int{}
	var weigh func(n *html.Node, inLink bool) int
	weigh = func(n *html.Node, inLink bool) int {
		switch n.Type {
		case html.TextNode:
			if inLink {
				return 0
			}
			count := 0
			for _, r := range n.Data {
				if !unicode.IsSpace(r) {
					count++
				}
			}
			return count
		case html.ElementNode, html.DocumentNode:
			inLink = inLink || n.DataAtom == atom.A
			total := 0
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				total += weigh(c, inLink)
			}
			if n.Type == html.ElementNode {
				score[n] = total
			}
			return total
		}
		return 0
	}
	weigh(body, false)
	cur := body
	for {
		var best *html.Node
		for c := cur.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && containers[c.DataAtom] && (best == nil || score[c] > score[best]) {
				best = c
			}
		}
		if best == nil || score[best] == 0 || score[best]*3 < score[cur]*2 {
			return cur
		}
		cur = best
	}
}

// link resolves an href against the page. shown is the absolute URL to
// write, with its fragment; crawl is the same without one. ok is false for
// a link that is not http or https, or that only names a place in this
// page.
func (w *mdWriter) link(href string) (shown, crawl string, ok bool) {
	href = strings.TrimSpace(href)
	if href == "" || strings.HasPrefix(href, "#") || len(href) > MaxURLBytes {
		return "", "", false
	}
	ref, err := url.Parse(href)
	if err != nil {
		return "", "", false
	}
	resolved := w.base.ResolveReference(ref)
	u, err := normalize(resolved)
	if err != nil {
		return "", "", false
	}
	crawl = u.String()
	if resolved.Fragment != "" {
		u.Fragment, u.RawFragment = resolved.Fragment, resolved.RawFragment
	}
	shown = destination(u.String())
	if len(shown) > MaxURLBytes {
		return "", "", false
	}
	return shown, crawl, true
}

// follow records a link of the main text as one to fetch, when it stays on
// the page's host and is not the page or a file that is not a page.
func (w *mdWriter) follow(crawl string) {
	if w.seen[crawl] || crawl == w.page {
		return
	}
	w.seen[crawl] = true
	u, err := url.Parse(crawl)
	if err != nil {
		return
	}
	pageURL, err := url.Parse(w.page)
	if err != nil || !sameHost(pageURL, u) {
		return
	}
	if skipExt[strings.ToLower(path.Ext(u.Path))] {
		return
	}
	w.links = append(w.links, crawl)
}
