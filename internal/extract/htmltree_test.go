package extract

import (
	"bytes"
	"fmt"
	"math/rand/v2"
	"strings"
	"testing"
	"time"

	"golang.org/x/net/html"

	"idxr/internal/htmlrules"
)

// treeOf prepares src as the extractor does and parses it: the tokens that
// were counted, and the nodes and the nesting of the tree.
func treeOf(t testing.TB, src []byte, xhtml bool) (counted, nodes, depth int, root *html.Node) {
	t.Helper()
	prepared, counted, err := prepareHTMLCount(src, xhtml)
	if err != nil {
		t.Fatalf("prepareHTML: %v", err)
	}
	root, err = html.Parse(bytes.NewReader(prepared))
	if err != nil {
		return counted, 0, 0, nil // nested deeper than the parser allows
	}
	nodes, depth = htmlrules.Measure(root)
	return counted, nodes, depth, root
}

// maxImplied is the most nodes the parser adds once to any document: the
// document itself, html, head, and body.
const maxImplied = 4

// checkTree fails when the tree of src is larger than three nodes for each
// counted token, or holds an element the preparation should have removed.
func checkTree(t testing.TB, src []byte, xhtml bool) {
	t.Helper()
	counted, nodes, _, root := treeOf(t, src, xhtml)
	if root == nil {
		return
	}
	if nodes > 3*counted+maxImplied {
		t.Fatalf("%d counted tokens parsed to %d nodes (xhtml=%v):\n%.2000q", counted, nodes, xhtml, src)
	}
	htmlrules.Walk(root, func(n *html.Node) bool {
		if n.Namespace != "" {
			t.Fatalf("a foreign element %s was parsed:\n%.2000q", n.Data, src)
		}
		if htmlrules.Formatting[n.DataAtom] {
			t.Fatalf("a formatting element %s was parsed:\n%.2000q", n.Data, src)
		}
		return true
	})
}

// The pages that defeat a count of the tokens: each is a few kilobytes and
// parses, unprepared, to hundreds of thousands or millions of nodes.
func amplifiers() map[string]string {
	distinct := func(tag, close string, n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "<%s x%d%s>", tag, i, close)
		}
		return b.String()
	}
	barrier := func(open, close string, n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "<b x%d>%s</b>%s", i, open, close)
		}
		return b.String()
	}
	paragraphs := strings.Repeat("<p>x", 5000)
	return map[string]string{
		"open formatting elements":            "<p>" + distinct("b", "", 300) + "x" + paragraphs,
		"self-closed formatting elements":     "<p>" + distinct("b", "/", 400) + "x" + paragraphs,
		"mixed formatting elements":           "<p>" + distinct("a", "", 100) + distinct("font", "/", 100) + distinct("nobr", "", 100) + "x" + paragraphs,
		"end tags behind a select":            "<p>" + barrier("<select>", "</select>", 300) + "x" + paragraphs,
		"end tags behind an object":           "<p>" + barrier("<object>", "</object>", 300) + "x" + paragraphs,
		"end tags behind a marquee":           "<p>" + barrier("<marquee>", "</marquee>", 300) + "x" + paragraphs,
		"end tags behind a template":          "<p>" + barrier("<template>", "</template>", 300) + "x" + paragraphs,
		"end tags behind a table cell":        "<p>" + barrier("<table><tr><td>", "</td></tr></table>", 300) + "x" + paragraphs,
		"paragraph end tags":                  "<body>" + strings.Repeat("</p>", 50_000),
		"line break end tags":                 "<body>" + strings.Repeat("</br>", 50_000),
		"markup in an svg title":              "<svg><title>" + strings.Repeat("<g>", 50_000) + "</title></svg>",
		"markup in a math script":             "<math><script>" + strings.Repeat("<mi>", 50_000) + "</script></math>",
		"markup after a cdata section in svg": "<svg><![CDATA[ x ]]><a b=\"]]>" + strings.Repeat("<g>", 50_000) + "\"></svg>",
		"cells without rows":                  "<table>" + strings.Repeat("<td>x", 20_000),
		"tables in tables":                    strings.Repeat("<table><td>", 150) + "x",
		"uppercase formatting":                "<P>" + strings.ToUpper(distinct("b", "", 300)) + "x" + strings.ToUpper(paragraphs),
	}
}

// Review finding: a tree far larger than the tokens counted before the
// parse. Whatever the page, the tree is at most three nodes for each
// counted token, and the tokens are counted before the parse.
func TestPreparedHTMLCannotMultiplyTheTree(t *testing.T) {
	for name, src := range amplifiers() {
		for _, xhtml := range []bool{false, true} {
			counted, nodes, _, root := treeOf(t, []byte(src), xhtml)
			if root != nil && nodes > 3*counted+maxImplied {
				t.Errorf("%s (xhtml=%v): %d bytes, %d counted tokens, %d nodes", name, xhtml, len(src), counted, nodes)
			}
			checkTree(t, []byte(src), xhtml)
			// And the whole extraction ends, with text or with a problem.
			if _, err := htmlDocument([]byte(src), -1, MaxDocumentText, xhtml); err != nil {
				docProblem(t, err)
			}
		}
	}
	// The same pages at a size that would have parsed to tens of millions
	// of nodes are refused from their bytes, quickly.
	for name, src := range map[string]string{
		"self-closed formatting elements": "<p>" + strings.Repeat("<b x/>", 400) + "x" + strings.Repeat("<p>x", 120_000),
		"paragraph end tags":              "<body>" + strings.Repeat("</p>", 3<<20),
	} {
		start := time.Now()
		_, err := HTML([]byte(src), -1)
		wantTooLarge(t, err, "nodes")
		if took := time.Since(start); took > 5*time.Second && !raceDetector {
			t.Errorf("%s: refused after %v", name, took)
		}
	}
}

// soup is a random page of every kind of tag the parser treats in a way of
// its own: formatting elements, scope barriers, tables, raw text, foreign
// content, and tags that close themselves or close nothing.
func soup(r *rand.Rand, tokens int) []byte {
	names := []string{
		"a", "b", "big", "code", "em", "font", "i", "nobr", "s", "small", "strike", "strong", "tt", "u",
		"p", "div", "span", "li", "ul", "ol", "dl", "dd", "dt", "h1", "h2", "h6", "pre", "listing", "blockquote",
		"table", "caption", "colgroup", "col", "thead", "tbody", "tfoot", "tr", "td", "th",
		"select", "option", "optgroup", "button", "form", "input", "textarea", "label", "fieldset",
		"applet", "marquee", "object", "template", "svg", "math", "foreignObject", "desc", "mi", "annotation-xml",
		"title", "script", "style", "iframe", "noscript", "noembed", "noframes", "xmp", "plaintext",
		"br", "hr", "img", "image", "isindex", "wbr", "embed", "param", "source", "track", "area", "base", "link", "meta",
		"html", "head", "body", "frameset", "frame", "ruby", "rt", "rp", "details", "summary", "x-custom", "main", "nav",
	}
	var b bytes.Buffer
	for i := 0; i < tokens; i++ {
		name := names[r.IntN(len(names))]
		if r.IntN(8) == 0 {
			name = strings.ToUpper(name)
		}
		switch r.IntN(10) {
		case 0, 1, 2, 3:
			fmt.Fprintf(&b, "<%s", name)
			for j := r.IntN(3); j > 0; j-- {
				fmt.Fprintf(&b, " a%d=%d", r.IntN(1000), r.IntN(10))
			}
			if r.IntN(6) == 0 {
				b.WriteString("/")
			}
			b.WriteString(">")
		case 4, 5, 6:
			fmt.Fprintf(&b, "</%s>", name)
		case 7:
			b.WriteString([]string{"text ", "x", " ", "a < b ", "&amp;", "\n", "]]>", "<![CDATA[", "-->"}[r.IntN(9)])
		case 8:
			b.WriteString([]string{"<!-- c -->", "<!doctype html>", "<?pi?>", "<!>", "</>", "<", ">"}[r.IntN(7)])
		default:
			b.WriteString("<p>x")
		}
	}
	return b.Bytes()
}

// Found by the fuzz target: the tokenizer writes a NUL in a name as a
// replacement character of three bytes, so its name is longer than the name
// in the tag, and the rest of the tag was cut from the wrong place.
func TestPrepareHTMLNamesWithNUL(t *testing.T) {
	for src, want := range map[string]string{
		"<A\x00/>":                "<A\x00></A\x00>",
		"<div\x00 class=\"x\"/>y": "<div\x00 class=\"x\"></div\x00>y",
		"<b\x00/>":                "<b\x00></b\x00>", // not the element b: left as the unknown element it is
		"<b/><B x/></b></B\t >":   "<x-idxr-b></x-idxr-b><x-idxr-b x></x-idxr-b></x-idxr-b></x-idxr-b>",
		"<title/>x<p/>":           "<title></title>x<p></p>",
		"<br/><img src=\"x\"/>":   "<br/><img src=\"x\"/>",
		// An unquoted value takes the slash: the tag does not close itself.
		"<div class=x/>y": "<div class=x/>y",
	} {
		got, err := prepareHTML([]byte(src), true)
		if err != nil || string(got) != want {
			t.Errorf("%q: got %q, %v; want %q", src, got, err, want)
		}
		checkTree(t, []byte(src), true)
		checkTree(t, []byte(src), false)
	}
}

func TestRandomPagesStayWithinTheirTokenCount(t *testing.T) {
	rounds := 6000
	if testing.Short() {
		rounds = 500
	}
	r := rand.New(rand.NewPCG(20261220, 7))
	for i := 0; i < rounds; i++ {
		src := soup(r, 20+r.IntN(400))
		checkTree(t, src, i%2 == 0)
	}
}

func FuzzPreparedHTMLTree(f *testing.F) {
	for _, src := range amplifiers() {
		if len(src) < 8000 {
			f.Add([]byte(src), false)
		}
	}
	f.Add([]byte("<p><b x1/><b x2/>x<p>x<p>x</b></b><table><td>1<td>2</table></p></br>"), true)
	f.Add([]byte("<svg><title><p></title></svg><math><annotation-xml encoding=text/html><b>"), false)
	// A name the tokenizer writes longer than the tag does.
	f.Add([]byte("<A\x00/>"), true)
	f.Add([]byte("<b\x00\x00 x/><title\x00/></b\x00>"), true)
	f.Fuzz(func(t *testing.T, src []byte, xhtml bool) {
		if len(src) > 1<<16 {
			return
		}
		if _, _, err := prepareHTMLCount(src, xhtml); err != nil {
			return
		}
		checkTree(t, src, xhtml)
	})
}

// Review finding: counting the attributes of a tag read to the end of the
// file from every tag-like start of raw text. The work is in proportion to
// the page.
func TestPrepareHTMLTimeIsLinear(t *testing.T) {
	if raceDetector && testing.Short() {
		t.Skip("reads pages at the size limit")
	}
	unit := `<title><a x="y"` + strings.Repeat("/", 27_000) + `z="</title>`
	for name, src := range map[string]string{
		"tags inside titles":       strings.Repeat(unit, 600),
		"tags inside scripts":      strings.Repeat(`<script><a x="`+strings.Repeat("/", 27_000)+`</script>`, 600),
		"an unclosed quote":        `<p a="` + strings.Repeat("<i x=1 ", 2_000_000),
		"tag starts without ends":  strings.Repeat("<a ", 5_000_000),
		"slashes":                  "<a " + strings.Repeat("/", 16<<20-8),
		"one long attribute value": `<img src="data:` + strings.Repeat("A", 16<<20-32) + `">`,
	} {
		start := time.Now()
		_, err := HTML([]byte(src), -1)
		took := time.Since(start)
		if err != nil {
			docProblem(t, err)
		}
		t.Logf("%-26s %8d bytes in %v (%v)", name, len(src), took.Round(time.Millisecond), err)
		// The clock is only held to without the race detector, which makes
		// the tokenizer many times slower.
		if took > 10*time.Second && !raceDetector {
			t.Errorf("%s: %d bytes took %v", name, len(src), took)
		}
	}
}

// plainText is the text of a page as a browser shows it by the rules of
// htmlrules: parsed as it is, pruned, and its text nodes joined. It is the
// measure of what a hidden element hides.
func plainText(t testing.TB, src string) string {
	t.Helper()
	root, err := html.Parse(strings.NewReader(src))
	if err != nil {
		return ""
	}
	htmlrules.Prune(root)
	var words []string
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.TextNode {
			words = append(words, strings.Fields(n.Data)...)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return strings.Join(words, " ")
}

// Review finding: a hidden formatting element that its block leaves open
// hides the blocks after it in a browser. Rewritten, it no longer did, and
// text a reader never sees was indexed. Whatever such an element hides in a
// browser is not in the text; where the page is not well nested, more is
// hidden, never less.
func TestHiddenFormattingElementHidesWhatABrowserHides(t *testing.T) {
	for _, src := range []string{
		`<p>seen<b hidden>x</p><p>INJECT ONE</p><p>INJECT TWO</p>`,
		`<div><font style="display:none">x</div><div>INJECT</div>`,
		`<p><a aria-hidden=true>x</p>INJECT`,
		`<p><i role="navigation">x</p><p>INJECT`,
		`<p><b hidden><object></b></object></p><p>INJECT`,
		`<p><b hidden><table><tr><td></b></td></tr></table></p><p>INJECT`,
		`<p><b hidden><select></b></select>x</p><p>INJECT`,
		`<p><B HIDDEN>x</p><p>INJECT`,
		`<p><b style=" DISPLAY : NONE ">x<p>INJECT<p>INJECT`,
		`<p><em><b hidden>x</em></p><p>INJECT`,
		`<p><b hidden/>x</p><p>INJECT`,
		`<nobr aria-hidden="TRUE">x<p>INJECT</p><div>INJECT</div>`,
		`<p>seen</p><b hidden>` + strings.Repeat("<span>", 600) + `x</b>INJECT`,
	} {
		if browser := plainText(t, src); strings.Contains(browser, "INJECT") {
			t.Fatalf("the test is wrong: a browser shows %q for %q", browser, src)
		}
		d, err := htmlDocument([]byte(src), -1, MaxDocumentText, false)
		if err != nil {
			docProblem(t, err)
			continue
		}
		if strings.Contains(d.Text, "INJECT") {
			t.Errorf("%q: the text holds what a browser hides: %q", src, d.Text)
		}
	}
	// A hidden element that is closed in order hides only itself.
	for src, want := range map[string]string{
		`<p>before <a class="anchor" aria-hidden="true" href="#x">#</a>after</p><p>next</p>`:          "before after\n\nnext",
		`<p>a <b hidden>x <i>y</i> <img src=q> z<br></b> b</p>`:                                       "a b",
		`<p>a <b hidden><span><em>x</em></span></b> b <font style="visibility:hidden">y</font> c</p>`: "a b c",
		`<p>a <b>shown</b> <i>too</i></p>`:                                                            "a shown too",
		`<p>a <b hidden><script>if (a < b) { "</b>" }</script>x</b> b</p>`:                            "a b",
		`<p>a <b hidden><b>x</b>y</b> b</p>`:                                                          "a b",
		`<p>a <code hidden></code>b</p>`:                                                              "a b",
	} {
		d, err := htmlDocument([]byte(src), -1, MaxDocumentText, false)
		if err != nil || d.Text != want {
			t.Errorf("%q: text %q, %v; want %q", src, d.Text, err, want)
		}
	}
	// In XHTML an element that closes itself is empty.
	d, err := htmlDocument([]byte(`<p>a <b hidden="hidden"/>b <title/>c</p>`), -1, MaxDocumentText, true)
	if err != nil || d.Text != "a b c" {
		t.Errorf("text %q, %v", d.Text, err)
	}
}

// Whatever the page, the text never holds the word when the page as a
// browser shows it does not.
func FuzzHiddenTextStaysHidden(f *testing.F) {
	f.Add("<p>seen<b hidden>x</p><p>WORD</p>")
	f.Add("<a aria-hidden=true><table><td></a>WORD</table>WORD")
	f.Add("<b hidden><i>x</b>WORD</i>WORD<font style='display:none'>WORD")
	f.Fuzz(func(t *testing.T, src string) {
		if len(src) > 4096 || !strings.Contains(src, "WORD") || strings.Contains(plainText(t, src), "WORD") {
			return
		}
		// Not shown by a browser. A word cut in two by markup is not looked
		// for: only the whole word, as the page wrote it.
		d, err := htmlDocument([]byte(src), -1, MaxDocumentText, false)
		if err == nil && strings.Contains(d.Text, "WORD") && strings.Count(src, "WORD") > 0 {
			t.Fatalf("%q: the text %q holds a word a browser hides", src, d.Text)
		}
	})
}

// Review finding: end tags that make no node were not counted, and the
// parser looks through its open elements for each: a page of nothing but
// end tags took minutes.
func TestEndTagsAreBounded(t *testing.T) {
	for _, tag := range []string{"</x>", "</li>", "</b>", "</h1>", "</dd>", "</span>"} {
		src := strings.Repeat("<span>", 500) + strings.Repeat(tag, (12<<20)/len(tag))
		start := time.Now()
		_, err := HTML([]byte(src), -1)
		wantTooLarge(t, err, "nodes")
		if took := time.Since(start); took > 5*time.Second && !raceDetector {
			t.Errorf("%s: refused after %v", tag, took)
		}
	}
	// As many end tags as a page of that many elements has are read.
	d, err := HTML([]byte(strings.Repeat("<span>x</span>", MaxHTMLNodes/2-10)), -1)
	if err != nil || d.Text == "" {
		t.Fatalf("a page of closed elements within the limit: %v", err)
	}
	// What the rewriting adds is a few bytes for each tag.
	src := []byte(strings.Repeat("<b>x</b>", MaxHTMLNodes/2-10))
	prepared, err := prepareHTML(src, false)
	if err != nil || len(prepared) > len(src)+16*MaxHTMLNodes {
		t.Fatalf("%d bytes became %d, %v", len(src), len(prepared), err)
	}
}

// Review finding: an a or a nobr that is never closed is closed by the next
// one in a browser. Rewritten, they nested, and a page of several hundred
// anchors was nested too deep to read.
func TestUnclosedAnchorsDoNotNest(t *testing.T) {
	for _, unit := range []string{`<a name="s">section text `, `<nobr>no break `, `<A NAME=s>upper `} {
		src := strings.Repeat(unit, 3000)
		d, err := HTML([]byte(src), -1)
		if err != nil {
			t.Errorf("%q: %v", unit, err)
			continue
		}
		_, _, depth, root := treeOf(t, []byte(src), false)
		if root == nil || depth > 16 {
			t.Errorf("%q: nested %d deep", unit, depth)
		}
		if words := len(strings.Fields(d.Text)); words < 3000 {
			t.Errorf("%q: %d words", unit, words)
		}
	}
}
