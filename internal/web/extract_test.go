package web

import (
	"fmt"
	"net/url"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

var pageURL = func() *url.URL {
	u, _ := url.Parse("https://example.com/docs/page")
	return u
}()

func read(t *testing.T, html string) extracted {
	t.Helper()
	ex, reason := extractPage([]byte(html), "text/html; charset=utf-8", pageURL, 0)
	if reason != "" {
		t.Fatalf("the page was refused: %s", reason)
	}
	return ex
}

// body is the Markdown of an article that holds html.
func body(t *testing.T, html string) string {
	t.Helper()
	return read(t, "<html><head><title>T</title></head><body><article>"+html+"</article></body></html>").Body
}

// --- 3.1 the reader ---

func TestReaderDecodesTheDeclaredCharacterSet(t *testing.T) {
	// "Café – naïve" in Windows-1252: é is E9, the dash 96, ï EF.
	raw := []byte("<html><head><title>Caf\xe9</title></head><body><article><p>Caf\xe9 \x96 na\xefve</p></article></body></html>")
	for name, ct := range map[string]string{"header": "text/html; charset=windows-1252", "label": "text/html; charset=CP1252"} {
		ex, reason := extractPage(raw, ct, pageURL, 0)
		if reason != "" || ex.Title != "Café" || ex.Body != "Café – naïve" {
			t.Errorf("%s: %q %q %q", name, reason, ex.Title, ex.Body)
		}
	}
	// The page declares it itself.
	meta := []byte("<html><head><meta charset=\"windows-1252\"><title>Caf\xe9</title></head><body><article><p>na\xefve</p></article></body></html>")
	ex, reason := extractPage(meta, "text/html", pageURL, 0)
	if reason != "" || ex.Title != "Café" || ex.Body != "naïve" {
		t.Fatalf("meta: %q %q %q", reason, ex.Title, ex.Body)
	}
	// UTF-16 with a byte order mark.
	utf16 := []byte{0xff, 0xfe}
	for _, r := range "<html><body><article><p>héllo</p></article></body></html>" {
		utf16 = append(utf16, byte(r), byte(r>>8))
	}
	if ex, reason := extractPage(utf16, "text/html", pageURL, 0); reason != "" || ex.Body != "héllo" {
		t.Fatalf("utf-16: %q %q", reason, ex.Body)
	}
	// Bytes that are not text in any declared set still give valid UTF-8.
	bad := []byte("<html><body><article><p>ok \xff\xfe\xc3 end</p></article></body></html>")
	ex, reason = extractPage(bad, "text/html; charset=utf-8", pageURL, 0)
	if reason != "" || !utf8.ValidString(ex.Body) || !strings.Contains(ex.Body, "ok") {
		t.Fatalf("invalid bytes: %q %q", reason, ex.Body)
	}
	// An unknown label does not stop the read.
	if ex, reason := extractPage([]byte("<article><p>plain</p></article>"), "text/html; charset=klingon", pageURL, 0); reason != "" || ex.Body != "plain" {
		t.Fatalf("unknown charset: %q %q", reason, ex.Body)
	}
}

func TestReaderDropsNavigation(t *testing.T) {
	ex := read(t, `<html><head><title>Guide</title><style>p{}</style><script>var menu = "SCRIPT"</script></head><body>
<header><nav><ul><li><a href="/">MENU-HOME</a></li><li><a href="/about">MENU-ABOUT</a></li></ul></nav></header>
<div role="navigation">ROLE-NAV</div><div role="search">SEARCHBOX</div>
<article><h1>Guide</h1><p>The article text.</p>
<form><input value="FORMVALUE"><button>SUBMIT</button><textarea>TEXTAREA</textarea></form>
<iframe src="/frame">FRAME</iframe><noscript>NOSCRIPT</noscript><svg><text>SVGTEXT</text></svg>
<template>TEMPLATE</template><object>OBJECT</object><select><option>OPTION</option></select>
<script>document.write("INLINE")</script><style>.x{content:"STYLE"}</style></article>
<footer>FOOTER &copy; <a href="/legal">LEGAL</a></footer></body></html>`)
	if ex.Body != "# Guide\n\nThe article text." {
		t.Fatalf("%q", ex.Body)
	}
	if len(ex.Links) != 0 {
		t.Fatalf("links outside the main text were taken: %v", ex.Links)
	}
}

// Text a browser would not show is not part of the page.
func TestReaderDropsHiddenText(t *testing.T) {
	got := body(t, `<p>Seen.</p><p hidden>HID1</p><div aria-hidden="true">HID2</div><span style="display:none">HID3</span>
<span style="DISPLAY : NONE;">HID4</span><div style="color:red; visibility: hidden">HID5</div><p aria-hidden="TRUE">HID6</p>
<div hidden="until-found">HID7</div><p aria-hidden="false">Also seen.</p><p style="display:block">Shown.</p>
<!-- COMMENT --><p>End.</p>`)
	if got != "Seen.\n\nAlso seen.\n\nShown.\n\nEnd." {
		t.Fatalf("%q", got)
	}
}

func TestReaderScriptOnlyPageIsEmpty(t *testing.T) {
	for _, html := range []string{
		`<html><head><title>App</title></head><body><div id="root"></div><script>render()</script></body></html>`,
		`<html><body><noscript>Enable JavaScript.</noscript><div id="app">  </div></body></html>`,
		`<html><body></body></html>`,
		``,
		`<html><body><article><img src="/x.png"><p hidden>x</p></article></body></html>`,
	} {
		ex, reason := extractPage([]byte(html), "text/html", pageURL, 0)
		if reason != "it has no text without JavaScript" || ex.Body != "" {
			t.Errorf("%q: %q %q", html, reason, ex.Body)
		}
	}
}

func TestReaderWithNoArticle(t *testing.T) {
	// A menu of links, a content column, a sidebar, and a short footer.
	content := strings.Repeat("The content column holds the text a person came for. ", 12)
	html := `<html><body><div id="wrap"><div id="menu"><a href="/a">Alpha section</a> <a href="/b">Beta section</a>
<a href="/c">Gamma section</a> <a href="/d">Delta section</a></div>
<div id="content"><h1>Title here</h1><p>` + content + `</p><p>See <a href="/more">more</a>.</p></div>
<div id="side"><p>SIDEBAR</p></div><div id="foot">FOOTERTEXT</div></div></body></html>`
	ex := read(t, html)
	if !strings.HasPrefix(ex.Body, "# Title here\n\nThe content column") {
		t.Fatalf("%q", ex.Body)
	}
	for _, not := range []string{"Alpha", "SIDEBAR", "FOOTERTEXT"} {
		if strings.Contains(ex.Body, not) {
			t.Errorf("the body holds %q", not)
		}
	}
	if len(ex.Links) != 1 || ex.Links[0] != "https://example.com/more" {
		t.Fatalf("links %v", ex.Links)
	}
	if ex.Title != "Title here" {
		t.Fatalf("title %q", ex.Title)
	}

	// main and role=main are taken before the search.
	for _, html := range []string{
		`<body><div>OUTSIDE ` + content + `</div><main><p>Inside.</p></main></body>`,
		`<body><div>OUTSIDE ` + content + `</div><div role="main"><p>Inside.</p></div></body>`,
		`<body><div>OUTSIDE ` + content + `</div><article><p>Inside.</p></article></body>`,
	} {
		if ex := read(t, html); ex.Body != "Inside." {
			t.Errorf("%q", ex.Body)
		}
	}
	// A page of several articles is not cut to the first.
	ex = read(t, `<body><main><article><p>First.</p></article><article><p>Second.</p></article></main></body>`)
	if ex.Body != "First.\n\nSecond." {
		t.Fatalf("%q", ex.Body)
	}
	// Two articles and no main: neither one is taken as the page.
	ex = read(t, `<body><article><p>First.</p></article><article><p>Second.</p></article></body>`)
	if ex.Body != "First.\n\nSecond." {
		t.Fatalf("%q", ex.Body)
	}
	// Text straight in the body.
	if ex := read(t, `<body>Just text.</body>`); ex.Body != "Just text." {
		t.Fatalf("%q", ex.Body)
	}
}

// TestReaderKeepsATableWhole covers a page whose main text is a table or a
// table cell. The search must stop above the table, or the rest of the table,
// its text, and its links are lost with no problem reported.
func TestReaderKeepsATableWhole(t *testing.T) {
	// No article, main, or role=main, and the first row holds most of the
	// words.
	html := `<html><body><table>` +
		`<tr><td>This first row holds most of the words in the whole table</td></tr>` +
		`<tr><td>second row x</td></tr></table></body></html>`
	ex := read(t, html)
	for _, want := range []string{"This first row holds most of the words", "second row x"} {
		if !strings.Contains(ex.Body, want) {
			t.Errorf("the body lost %q: %q", want, ex.Body)
		}
	}
	if !strings.Contains(ex.Body, "| --- |") {
		t.Errorf("the rows are not one Markdown table: %q", ex.Body)
	}

	// One cell holds most of the words and another cell holds a link: the
	// link must be written and followed.
	html = `<html><body><table>` +
		`<tr><td>one two three four five six seven eight nine</td><td><a href="/gone">x</a></td></tr>` +
		`<tr><td>y</td><td>z</td></tr></table></body></html>`
	ex = read(t, html)
	for _, want := range []string{"one two three four five six seven eight nine", "y", "z"} {
		if !strings.Contains(ex.Body, want) {
			t.Errorf("the body lost %q: %q", want, ex.Body)
		}
	}
	if len(ex.Links) != 1 || ex.Links[0] != "https://example.com/gone" {
		t.Fatalf("links %v", ex.Links)
	}
}

func TestReaderNodeAndDepthLimits(t *testing.T) {
	small := "<html><body><article>" + strings.Repeat("<p>x</p>", 40) + "</article></body></html>"
	if _, reason := extractPage([]byte(small), "text/html", pageURL, 60); reason != "it parses to more than 60 nodes" {
		t.Fatalf("%q", reason)
	}
	if _, reason := extractPage([]byte(small), "text/html", pageURL, 500); reason != "" {
		t.Fatalf("%q", reason)
	}
	// The real limit, on a page that stays under the size limit.
	big := "<html><body><article>" + strings.Repeat("<b>x</b>", 110_000) + "</article></body></html>"
	if len(big) > MaxBodyBytes {
		t.Fatal("the test page is past the size limit")
	}
	start := time.Now()
	if _, reason := extractPage([]byte(big), "text/html", pageURL, 0); reason != "it parses to more than 200,000 nodes" {
		t.Fatalf("%q", reason)
	}
	if d := time.Since(start); d > 5*time.Second {
		t.Fatalf("the refusal took %v", d)
	}
	// Elements nested as deep as a page can make them are read or refused,
	// never a crash.
	deep := "<html><body><article>" + strings.Repeat("<div>", 50_000) + "bottom" + strings.Repeat("</div>", 50_000) + "</article></body></html>"
	start = time.Now()
	ex, reason := extractPage([]byte(deep), "text/html", pageURL, 0)
	if reason == "" && !strings.Contains(ex.Body, "bottom") {
		t.Fatalf("a deep page lost its text: %q", ex.Body)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Fatalf("a deep page took %v", d)
	}
	// Open inline elements are made again by the parser in every block
	// after them: a small page of many of each is refused before a tree is
	// built for it, quickly and without the memory.
	var grow strings.Builder
	grow.WriteString("<article><p>")
	for i := 0; i < 500; i++ {
		fmt.Fprintf(&grow, "<b a=%d>", i)
	}
	grow.WriteString(strings.Repeat("</p><p>x", 20_000))
	start = time.Now()
	if _, reason := extractPage([]byte(grow.String()), "text/html", pageURL, 0); reason != "it parses to more than 200,000 nodes" {
		t.Fatalf("a page of open inline elements: %q", reason)
	}
	if d := time.Since(start); d > time.Second {
		t.Fatalf("the refusal took %v", d)
	}
	// The same with end tags of another name, which close nothing.
	wrong := strings.Replace(grow.String(), "</p><p>x", "</i></p><p>x", -1)
	if _, reason := extractPage([]byte(wrong), "text/html", pageURL, 0); reason == "" {
		t.Fatal("end tags of another name hid the open elements")
	}
	// A page with a few inline elements open is read.
	plain := "<article>" + strings.Repeat("<p><b><i>word</i></b> text <a href=/x>link</a></p>", 5000) + "</article>"
	if _, reason := extractPage([]byte(plain), "text/html", pageURL, 0); reason != "" {
		t.Fatalf("an ordinary page: %q", reason)
	}
	for _, tag := range []string{"blockquote", "ul><li", "em", "a href=/x", "table><tr><td", "span"} {
		name := strings.Fields(strings.NewReplacer("<", " ", ">", " ").Replace(tag))
		closing := ""
		for i := len(name) - 1; i >= 0; i-- {
			if !strings.Contains(name[i], "=") {
				closing += "</" + name[i] + ">"
			}
		}
		html := "<article>" + strings.Repeat("<"+tag+">", 400) + strings.Repeat("word ", 2000) + strings.Repeat(closing, 400) + "</article>"
		start := time.Now()
		ex, reason := extractPage([]byte(html), "text/html", pageURL, 0)
		if reason == "" && !strings.Contains(ex.Body, "word") {
			t.Errorf("%s: the text was lost", tag)
		}
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("%s nested 400 deep took %v", tag, d)
		}
		if len(ex.Body) > 40*len(html) {
			t.Errorf("%s: the body grew to %d bytes from %d", tag, len(ex.Body), len(html))
		}
	}
}

// --- 3.2 the Markdown writer ---

func TestWriterElements(t *testing.T) {
	cases := []struct{ name, html, want string }{
		{"headings", `<h1>One</h1><h2>Two</h2><h3>Three</h3><h4>Four</h4><h5>Five</h5><h6>Six</h6>`,
			"# One\n\n## Two\n\n### Three\n\n#### Four\n\n##### Five\n\n###### Six"},
		{"paragraphs", `<p>First.</p><p>Second   with
		  spaces.</p>`, "First.\n\nSecond with spaces."},
		{"list", `<ul><li>one</li><li>two</li></ul>`, "- one\n- two"},
		{"ordered list", `<ol><li>one</li><li>two</li></ol>`, "1. one\n2. two"},
		{"ordered list from", `<ol start="9"><li>nine</li><li>ten</li></ol>`, "9. nine\n10. ten"},
		{"nested list", `<ul><li>a<ul><li>b<ol><li>c</li></ol></li></ul></li><li>d</li></ul>`, "- a\n  - b\n    1. c\n- d"},
		{"list of paragraphs", `<ul><li><p>one</p><p>more</p></li></ul>`, "- one\n\n  more"},
		{"quote", `<blockquote><p>said</p><p>twice</p></blockquote>`, "> said\n>\n> twice"},
		{"nested quote", `<blockquote>a<blockquote>b</blockquote></blockquote>`, "> a\n>\n> > b"},
		{"pre", "<pre>line 1\n  line 2\n</pre>", "```\nline 1\n  line 2\n```"},
		{"pre with a language", `<pre><code class="hljs language-go">x := 1</code></pre>`, "```go\nx := 1\n```"},
		{"pre is not escaped", "<pre>a * b _c_ [d](e) &lt;f&gt; # g</pre>", "```\na * b _c_ [d](e) <f> # g\n```"},
		{"pre with a fence", "<pre>```\nx\n```</pre>", "````\n```\nx\n```\n````"},
		{"code", "<p>call <code>f(x)</code> and <kbd>ctrl</kbd></p>", "call `f(x)` and `ctrl`"},
		{"code with a backtick", "<p><code>a`b</code> <code>`c`</code></p>", "``a`b`` `` `c` ``"},
		{"table", `<table><thead><tr><th>Name</th><th>Price</th></tr></thead><tbody><tr><td>Basic</td><td>$20</td></tr>
<tr><td>Pro | Team</td><td><b>$50</b></td></tr></tbody></table>`,
			"| Name | Price |\n| --- | --- |\n| Basic | $20 |\n| Pro \\| Team | **$50** |"},
		{"ragged table", `<table><tr><td>a</td><td>b</td><td>c</td></tr><tr><td>d</td></tr></table>`, "| a | b | c |\n| --- | --- | --- |\n| d |  |  |"},
		{"layout table", `<table><tr><td><p>Left text.</p></td><td><h2>Right</h2><p>Text.</p></td></tr></table>`, "Left text.\n\n## Right\n\nText."},
		{"link", `<p>See <a href="https://other.example/a?b=c">the page</a>.</p>`, "See [the page](https://other.example/a?b=c)."},
		{"emphasis", `<p><em>one</em> <i>two</i> <strong>three</strong> <b>four</b> <b><i>five</i></b></p>`, "*one* *two* **three** **four** ***five***"},
		{"emphasis with spaces", `<p>a<b> b </b>c<em></em><strong>  </strong>d</p>`, "a **b** c d"},
		{"line break", `<p>one<br>two<br/>three</p>`, "one\\\ntwo\\\nthree"},
		{"image", `<p><img src="/img/a.png" alt="A chart"></p>`, "![A chart](https://example.com/img/a.png)"},
		{"image without a source", `<p><img alt="Only words"> <img src="data:image/png;base64,AAAA" alt="Inline data"></p>`, "Only words Inline data"},
		{"image without words", `<p>before <img src="/pixel.gif"> <img src="/spacer.gif" alt=""> after</p>`, "before after"},
		{"linked image", `<a href="/big"><img src="/small.png" alt="Small"></a>`, "[![Small](https://example.com/small.png)](https://example.com/big)"},
		{"rule", `<p>a</p><hr><p>b</p>`, "a\n\n---\n\nb"},
		{"unknown elements", `<section><custom-box>inside <mark>marked</mark> <abbr title="x">abbr</abbr></custom-box></section><details><summary>Sum</summary>Body</details>`,
			"inside marked abbr\n\nSum\n\nBody"},
		{"definition list", `<dl><dt>Term</dt><dd>Meaning</dd></dl>`, "Term\n\nMeaning"},
		{"entities", `<p>fish &amp; chips &lt;3 &copy; &#8212; &nbsp;x</p>`, "fish \\& chips \\<3 © — x"},
		{"code in a cell", "<table><tr><td><code>a|b</code></td><td>c</td></tr></table>", "| `a\\|b` | c |\n| --- | --- |"},
	}
	for _, c := range cases {
		if got := body(t, c.html); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestWriterLinks(t *testing.T) {
	cases := []struct{ name, href, want string }{
		{"relative", "other", "[x](https://example.com/docs/other)"},
		{"parent", "../up/page.html", "[x](https://example.com/up/page.html)"},
		{"root", "/root", "[x](https://example.com/root)"},
		{"query", "?page=2", "[x](https://example.com/docs/page?page=2)"},
		{"protocol relative", "//cdn.example.net/a", "[x](https://cdn.example.net/a)"},
		{"absolute", "http://Other.Example:80/A", "[x](http://other.example/A)"},
		// A fragment stays in the text's link, and a link that only names a
		// place in this page is not a link.
		{"fragment", "/guide#install", "[x](https://example.com/guide#install)"},
		{"only a fragment", "#top", "x"},
		{"empty", "", "x"},
		{"javascript", "javascript:alert(document.cookie)", "x"},
		{"javascript in disguise", " JaVaScRiPt:alert(1)", "x"},
		{"javascript with a tab", "java\tscript:alert(1)", "x"},
		{"data", "data:text/html;base64,PHNjcmlwdD4=", "x"},
		{"vbscript", "vbscript:msgbox(1)", "x"},
		{"file", "file:///etc/passwd", "x"},
		{"mailto", "mailto:someone@example.com", "x"},
		{"tel", "tel:+15555550100", "x"},
		{"ftp", "ftp://example.com/file", "x"},
		{"credentials", "https://user:secret@example.com/", "x"},
		{"no host", "https:///nohost", "x"},
		{"control character", "https://example.com/a\x1b[31m", "x"},
		// Characters that would end the link or start something else.
		{"parentheses", "/wiki/Go_(language)", "[x](https://example.com/wiki/Go_%28language%29)"},
		{"space", "/a b?c=d e", "[x](https://example.com/a%20b?c=d%20e)"},
		{"quote and angle", `/a?q="<b>"`, "[x](https://example.com/a?q=%22%3Cb%3E%22)"},
		{"bracket and backslash", `/a?q=[1]\x`, "[x](https://example.com/a?q=[1]%5Cx)"},
		{"closing the link", "/a) [evil](javascript:1", "[x](https://example.com/a%29%20%5Bevil%5D%28javascript:1)"},
	}
	for _, c := range cases {
		html := `<p><a href="` + strings.ReplaceAll(c.href, `"`, "&quot;") + `">x</a></p>`
		if got := body(t, html); got != c.want {
			t.Errorf("%s (%q):\n got %q\nwant %q", c.name, c.href, got, c.want)
		}
	}
	// A base element moves the relative links, when it is http or https.
	ex := read(t, `<html><head><base href="https://base.example/dir/"></head><body><article><p><a href="x">x</a></p></article></body></html>`)
	if ex.Body != "[x](https://base.example/dir/x)" {
		t.Fatalf("base: %q", ex.Body)
	}
	ex = read(t, `<html><head><base href="javascript:void(0)"></head><body><article><p><a href="x">x</a></p></article></body></html>`)
	if ex.Body != "[x](https://example.com/docs/x)" {
		t.Fatalf("a base that is not http: %q", ex.Body)
	}
	// A link with no text is nothing; a link inside a link is its text.
	if got := body(t, `<p>a <a href="/x"></a> <a href="/y"> </a>b</p>`); got != "a b" {
		t.Fatalf("empty links: %q", got)
	}
}

func TestWriterLinksToFollow(t *testing.T) {
	ex := read(t, `<html><body><nav><a href="/nav">nav</a></nav><article>
<a href="/b">b</a> <a href="/a#x">a</a> <a href="/b#again">b again</a> <a href="a/rel">rel</a>
<a href="https://EXAMPLE.com/upper">upper</a> <a href="http://example.com/plain">plain http</a>
<a href="https://example.com:8443/port">port</a> <a href="https://sub.example.com/sub">sub</a>
<a href="https://other.example/x">other</a> <a href="/docs/page">self</a> <a href="/docs/page#part">self part</a>
<a href="/file.pdf">pdf</a> <a href="/img.PNG">png</a> <a href="/archive.tar.gz">gz</a> <a href="/data.json?x=1">json</a>
<a href="javascript:void(0)">js</a> <a href="mailto:a@example.com">mail</a> <a href="/page.html">html</a> <a href="/v1.2/">dotted</a>
</article><footer><a href="/foot">foot</a></footer></body></html>`)
	want := []string{
		"https://example.com/b", "https://example.com/a", "https://example.com/docs/a/rel", "https://example.com/upper",
		"http://example.com/plain", "https://example.com/page.html", "https://example.com/v1.2/",
	}
	if strings.Join(ex.Links, " ") != strings.Join(want, " ") {
		t.Fatalf("links\n got %v\nwant %v", ex.Links, want)
	}
}

func TestWriterTitle(t *testing.T) {
	for name, c := range map[string][2]string{
		"title":           {`<html><head><title>The Title</title></head><body><article><h1>Heading</h1><p>x</p></article></body></html>`, "The Title"},
		"first heading":   {`<html><head></head><body><article><p>x</p><h2>Second <em>level</em></h2><h1>Later</h1></article></body></html>`, "Second level"},
		"empty title":     {`<html><head><title>   </title></head><body><article><h3>Fallback</h3><p>x</p></article></body></html>`, "Fallback"},
		"the URL":         {`<html><body><article><p>x</p></article></body></html>`, "https://example.com/docs/page"},
		"one line":        {"<html><head><title>Line one\n\tline\r\ntwo</title></head><body><p>x</p></body></html>", "Line one line two"},
		"controls":        {"<html><head><title>A\x1b]0;evil\x07B\u202eC\x00D\u200eE</title></head><body><p>x</p></body></html>", "A]0;evilBCDE"},
		"svg title":       {`<html><body><svg><title>Icon</title></svg><article><h1>Real</h1><p>x</p></article></body></html>`, "Real"},
		"hidden heading":  {`<html><body><article><h1 hidden>Hidden</h1><h2>Shown</h2><p>x</p></article></body></html>`, "Shown"},
		"markup in title": {`<html><head><title>a &lt;b&gt; &amp; c</title></head><body><p>x</p></body></html>`, "a <b> & c"},
	} {
		if ex := read(t, c[0]); ex.Title != c[1] {
			t.Errorf("%s: %q, want %q", name, ex.Title, c[1])
		}
	}
	long := "<html><head><title>Start\n" + strings.Repeat("long title ", 1000) + "</title></head><body><p>x</p></body></html>"
	ex := read(t, long)
	if n := utf8.RuneCountInString(ex.Title); n > MaxTitleRunes || n < MaxTitleRunes-12 || strings.ContainsAny(ex.Title, "\n\r\t") || !strings.HasPrefix(ex.Title, "Start long title") {
		t.Fatalf("a long title: %d runes, %q", n, ex.Title)
	}
	multi := "<html><head><title>" + strings.Repeat("é", 500) + "</title></head><body><p>x</p></body></html>"
	if ex := read(t, multi); utf8.RuneCountInString(ex.Title) != MaxTitleRunes || !utf8.ValidString(ex.Title) {
		t.Fatalf("a long accented title: %d runes", utf8.RuneCountInString(ex.Title))
	}
}

// Page text is data. Nothing in it becomes Markdown that a page did not
// write as an element.
func TestWriterEscapesText(t *testing.T) {
	cases := []struct{ name, html, want string }{
		{"a link in text", `<p>[click](javascript:alert(1))</p>`, `\[click\](javascript:alert(1))`},
		{"an image in text", `<p>![x](https://tracker.example/p.gif)</p>`, `!\[x\](https://tracker.example/p.gif)`},
		{"a reference link", `<p>[a][b]</p><p>[b]: javascript:1</p>`, "\\[a\\]\\[b\\]\n\n\\[b\\]: javascript:1"},
		{"raw HTML", `<p>&lt;script&gt;alert(1)&lt;/script&gt; &lt;img src=x onerror=1&gt;</p>`, `\<script>alert(1)\</script> \<img src=x onerror=1>`},
		{"an autolink", `<p>&lt;javascript:alert(1)&gt;</p>`, `\<javascript:alert(1)>`},
		{"a character reference", `<p>&amp;#27;[2J &amp;#x1b; &amp;lt;b&amp;gt; &amp;amp; AT&amp;T a &amp; b</p>`, `\&#27;\[2J \&#x1b; \&lt;b\&gt; \&amp; AT\&T a \& b`},
		// A reference put together from two nodes, around an element or a
		// comment, is still text.
		{"a split reference", `<p>one &amp;<span>#27;</span>c two &amp;<!-- x -->#x202e;evil &amp;<b>lt;</b></p>`, `one \&#27;c two \&#x202e;evil \&**lt;**`},
		{"a reference in a link target", `<p><a href="/q?x=1&amp;#27;c&amp;y=2&amp;copy;=3">link</a></p>`,
			`[link](https://example.com/q?x=1&amp;#27;c&y=2&amp;copy;=3)`},
		{"a reference in an image target", `<p><img alt="i" src="/i.png?a=1&amp;#x1b;"></p>`, `![i](https://example.com/i.png?a=1&amp;#x1b;)`},
		{"emphasis", `<p>*not em* **not strong** _not em_ snake_case_name __init__</p>`, `\*not em\* \*\*not strong\*\* \_not em\_ snake_case_name \_\_init\_\_`},
		{"code", "<p>`not code` ```not a fence```</p>", "\\`not code\\` \\`\\`\\`not a fence\\`\\`\\`"},
		{"a backslash", `<p>C:\dir\file \* \\</p>`, `C:\\dir\\file \\\* \\\\`},
		{"a heading", `<p># not a heading</p><p>#hashtag</p>`, "\\# not a heading\n\n\\#hashtag"},
		{"a list", `<p>- not an item</p><p>+ nor this</p><p>1. nor this</p><p>2) nor this</p><p>12345678901. a number</p>`,
			"\\- not an item\n\n\\+ nor this\n\n1\\. nor this\n\n2\\) nor this\n\n12345678901. a number"},
		{"a quote", `<p>&gt; not a quote</p>`, `\> not a quote`},
		{"a rule and a setext line", `<p>title<br>===</p><p>---</p><p>~~~</p>`, "title\\\n\\===\n\n\\---\n\n\\~~~"},
		{"a table", `<p>| a | b |</p>`, `\| a \| b \|`},
		{"after a break", `<p>text<br># heading?<br>- item?</p>`, "text\\\n\\# heading?\\\n\\- item?"},
		{"in a heading", `<h2>*x* [y](z)</h2>`, `## \*x\* \[y\](z)`},
		{"in a link", `<p><a href="/a">a](javascript:1) [b</a></p>`, `[a\](javascript:1) \[b](https://example.com/a)`},
		{"in alt text", `<p><img src="/a.png" alt="x](javascript:1) ![y"></p>`, `![x\](javascript:1) !\[y](https://example.com/a.png)`},
		{"in a cell", `<table><tr><td>a | b</td><td>c<br>d</td></tr></table>`, "| a \\| b | c d |\n| --- | --- |"},
		{"in a list", `<ul><li>- nested?</li><li># heading?</li></ul>`, "- \\- nested?\n- \\# heading?"},
	}
	for _, c := range cases {
		if got := body(t, c.html); got != c.want {
			t.Errorf("%s:\n got %q\nwant %q", c.name, got, c.want)
		}
	}
}

func TestWriterDropsControlCharacters(t *testing.T) {
	// Escape sequences, bidirectional overrides, invisible marks, and
	// zero-width characters, in text, in code, and in a code block.
	evil := "a\x1b[2J\x1b]0;title\x07b\x00c\u202edcba\u2066x\u2069\u200by\ufeffz\u0085\x7f" + "\U000e0041"
	got := body(t, "<p>"+evil+"</p><p><code>"+evil+"</code></p><pre>"+evil+"\nline\ttab\r\nnext</pre>")
	for _, r := range got {
		if r != '\n' && r != '\t' && (droppedRune(r) || r == 0x200b) {
			t.Fatalf("the body holds %U: %q", r, got)
		}
	}
	if !strings.Contains(got, "line\ttab\nnext") {
		t.Fatalf("the code block lost its lines: %q", got)
	}
	if !utf8.ValidString(got) {
		t.Fatal("the body is not valid UTF-8")
	}
}

func TestEscapeRoundTrip(t *testing.T) {
	for _, s := range []string{"plain", `a\b`, "*x*", "_x_", "a_b", "[x](y)", "<b>", "a|b", "&amp;", "&#27;", "AT&T", "`c`", `\\\*`, "é_é", "_", "__", "&;", "&", "x&y;z"} {
		if got := unescape(escape(s)); got != s {
			t.Errorf("%q escapes to %q and back to %q", s, escape(s), got)
		}
	}
}
