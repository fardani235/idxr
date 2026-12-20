package extract

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
	"unicode/utf8"

	"golang.org/x/net/html"
)

// docProblem is the *DocError of err, failing the test when err is nil or
// something else.
func docProblem(t *testing.T, err error) *DocError {
	t.Helper()
	var de *DocError
	if !errors.As(err, &de) {
		t.Fatalf("got error %v, want a *DocError", err)
	}
	if de.Reason == "" || len(de.Reason) > 4*maxReason+8 || strings.ContainsAny(de.Reason, "\n\r\x1b") {
		t.Fatalf("the reason is not one bounded line: %q", de.Reason)
	}
	return de
}

func wantUnreadable(t *testing.T, err error, parts ...string) {
	t.Helper()
	de := docProblem(t, err)
	if de.TooLarge {
		t.Fatalf("got too large (%s), want unreadable", de.Reason)
	}
	for _, p := range parts {
		if !strings.Contains(de.Reason, p) {
			t.Fatalf("the reason %q does not say %q", de.Reason, p)
		}
	}
}

func wantTooLarge(t *testing.T, err error, parts ...string) {
	t.Helper()
	de := docProblem(t, err)
	if !de.TooLarge {
		t.Fatalf("got unreadable (%s), want too large", de.Reason)
	}
	for _, p := range parts {
		if !strings.Contains(de.Reason, p) {
			t.Fatalf("the reason %q does not say %q", de.Reason, p)
		}
	}
}

// sectionTexts are the heading path and the text of every section.
func sectionTexts(d Document) [][2]string {
	var out [][2]string
	for _, s := range d.Sections {
		out = append(out, [2]string{s.Path(), d.Text[s.Start:s.End]})
	}
	return out
}

func mustHTML(t *testing.T, src string) Document {
	t.Helper()
	d, err := HTML([]byte(src), -1)
	if err != nil {
		t.Fatalf("HTML: %v", err)
	}
	return d
}

func TestMaxBytesByKind(t *testing.T) {
	for kind, want := range map[Kind]int64{
		KindMarkdown: 16 << 20, KindText: 16 << 20, KindHTML: 16 << 20,
		KindDOCX: 64 << 20, KindEPUB: 128 << 20, KindPDF: 256 << 20, Kind("other"): 16 << 20,
	} {
		if got := MaxBytes(kind); got != want {
			t.Errorf("MaxBytes(%q) = %d, want %d", kind, got, want)
		}
	}
	if MaxHTMLDecoded != 64<<20+1024 {
		t.Errorf("MaxHTMLDecoded = %d", MaxHTMLDecoded)
	}
}

func TestTextKeepsItsLines(t *testing.T) {
	src := "first line\nsecond line\r\n\n# not a heading\n---\nlast"
	d, err := Text([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if d.Text != src {
		t.Fatalf("text changed: %q", d.Text)
	}
	if want := [][2]string{{"", src}}; !reflect.DeepEqual(sectionTexts(d), want) {
		t.Fatalf("sections %q, want one section of the whole text and no heading", sectionTexts(d))
	}
	if d, err := Text(nil); err != nil || d.Text != "" || d.Sections != nil {
		t.Fatalf("an empty file: %+v, %v", d, err)
	}
	for name, data := range map[string][]byte{
		"invalid UTF-8": []byte("caf\xe9 au lait"),
		"a NUL byte":    []byte("text\x00more"),
		"UTF-16":        {0xFF, 0xFE, 'a', 0, 'b', 0},
	} {
		if _, err := Text(data); err == nil {
			t.Errorf("%s was read as text", name)
		} else {
			wantUnreadable(t, err, "not UTF-8 text")
		}
	}
}

func TestHTMLHeadingsMakeSections(t *testing.T) {
	d := mustHTML(t, `<!doctype html><html><head><title>Page title</title></head><body>
<p>Before any heading.</p>
<h1>Guide</h1><p>About the guide.</p>
<h2>Install <em>now</em></h2><p>Run the installer.</p><p>Then restart.</p>
<h3>Linux</h3><p>Use the package.</p>
<h2>Remove</h2><p>Delete the folder.</p>
<h1>Appendix</h1><p>Last words.</p></body></html>`)
	want := [][2]string{
		{"", "Before any heading."},
		{"Guide", "Guide\n\nAbout the guide."},
		{"Guide / Install now", "Install now\n\nRun the installer.\n\nThen restart."},
		{"Guide / Install now / Linux", "Linux\n\nUse the package."},
		{"Guide / Remove", "Remove\n\nDelete the folder."},
		{"Appendix", "Appendix\n\nLast words."},
	}
	if got := sectionTexts(d); !reflect.DeepEqual(got, want) {
		t.Fatalf("sections\n got %q\nwant %q", got, want)
	}
	if strings.Contains(d.Text, "Page title") {
		t.Fatal("the title of the head is in the text")
	}
	if levels := []int{d.Sections[1].Level, d.Sections[2].Level, d.Sections[3].Level}; !reflect.DeepEqual(levels, []int{1, 2, 3}) {
		t.Fatalf("levels %v", levels)
	}
	// The sections are in order and do not overlap, and what lies between
	// two of them is white space.
	end := 0
	for _, s := range d.Sections {
		if s.Start < end || s.End <= s.Start || strings.TrimSpace(d.Text[end:s.Start]) != "" {
			t.Fatalf("section [%d,%d) after %d", s.Start, s.End, end)
		}
		end = s.End
	}
	if strings.TrimSpace(d.Text[end:]) != "" {
		t.Fatal("text after the last section")
	}
}

func TestHTMLBlocksAndLines(t *testing.T) {
	d := mustHTML(t, "<p>one   two\n three</p><ul><li>a</li><li>b</li></ul>"+
		"<table><tr><td>1</td><th>2</th></tr><tr><td>3</td><td>4</td></tr></table>"+
		"<p>x<br>y</p><pre>keep\n  this\tas is</pre><div>d1<div>d2</div></div>tail")
	want := "one two three\n\na\nb\n\n1 | 2\n3 | 4\n\nx\ny\n\nkeep\n  this\tas is\n\nd1\n\nd2\n\ntail"
	if d.Text != want {
		t.Fatalf("text\n got %q\nwant %q", d.Text, want)
	}
}

func TestHTMLCharacterSets(t *testing.T) {
	padding := strings.Repeat("<p>plain ascii padding</p>\n", 60) // past 1 KiB
	if len(padding) < 1500 {
		t.Fatal("the padding is too short for the test")
	}
	for _, c := range []struct {
		name string
		data []byte
		want string
	}{
		{"meta charset latin-1", []byte("<meta charset=\"iso-8859-1\"><p>caf\xe9</p>"), "café"},
		{"meta http-equiv", []byte("<meta http-equiv=\"Content-Type\" content=\"text/html; charset=windows-1251\"><p>\xcf\xf0\xe8\xe2\xe5\xf2</p>"), "Привет"},
		{"meta http-equiv with a non-ASCII letter before charset", []byte("<meta http-equiv=\"Content-Type\" content=\"Ⱥ charset\"><p>plain</p>"), "plain"},
		{"meta http-equiv with a shorter lowercase", []byte("<meta http-equiv=\"Content-Type\" content=\"İ charset=windows-1251\"><p>\xcf\xf0\xe8\xe2\xe5\xf2</p>"), "Привет"},
		{"meta charset shift_jis", []byte("<html><head><meta charset=Shift_JIS></head><p>\x93\xfa\x96\x7b</p>"), "日本"},
		{"utf-8 byte order mark", append([]byte{0xEF, 0xBB, 0xBF}, "<p>naïve</p>"...), "naïve"},
		{"utf-16 little endian", append([]byte{0xFF, 0xFE}, utf16le("<p>żółw</p>")...), "żółw"},
		{"utf-16 big endian", append([]byte{0xFE, 0xFF}, utf16be("<p>żółw</p>")...), "żółw"},
		{"undeclared utf-8 after the first kibibyte", []byte(padding + "<p>späte Umlaute: äöü</p>"), "späte Umlaute: äöü"},
		{"undeclared windows-1252", []byte("<p>\x93quoted\x94 caf\xe9</p>"), "“quoted” café"},
		{"undeclared windows-1252 after the first kibibyte", []byte(padding + "<p>caf\xe9</p>"), "café"},
		{"declared utf-8 with a bad byte", []byte("<meta charset=utf-8><p>a\xffb</p>"), "a�b"},
		{"xml declaration", []byte("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><html><body><p>caf\xe9</p></body></html>"), "café"},
		{"a declaration inside a script is not one", []byte("<script>var s = '<meta charset=\"nonsense\">';</script><p>fine</p>"), "fine"},
		{"a declaration in the body is not one", []byte("<body><p>fine</p><meta charset=\"nonsense\"></body>"), "fine"},
	} {
		d, err := HTML(c.data, -1)
		if err != nil {
			t.Errorf("%s: %v", c.name, err)
			continue
		}
		if !strings.Contains(d.Text, c.want) || !utf8.ValidString(d.Text) {
			t.Errorf("%s: text %q does not hold %q", c.name, d.Text, c.want)
		}
	}
}

func TestContentCharset(t *testing.T) {
	for _, c := range []struct {
		content string
		want    string
		ok      bool
	}{
		{"text/html; charset=windows-1251", "windows-1251", true},
		{"text/html; CHARSET=\"ISO-8859-1\"", "ISO-8859-1", true},
		{"Ⱥ charset", "", false},
		{"İ charset=windows-1251", "windows-1251", true},
		{"x charset nonsense; charset=utf-8", "utf-8", true},
	} {
		got, ok := contentCharset(c.content)
		if got != c.want || ok != c.ok {
			t.Errorf("contentCharset(%q) = %q, %v; want %q, %v", c.content, got, ok, c.want, c.ok)
		}
	}
}

func utf16le(s string) []byte {
	var out []byte
	for _, r := range s {
		out = append(out, byte(r), byte(r>>8))
	}
	return out
}

func utf16be(s string) []byte {
	var out []byte
	for _, r := range s {
		out = append(out, byte(r>>8), byte(r))
	}
	return out
}

func TestHTMLUnknownCharsetIsUnreadable(t *testing.T) {
	for _, src := range []string{
		`<meta charset="klingon-8"><p>text</p>`,
		`<meta http-equiv="content-type" content="text/html; charset=klingon-8"><p>text</p>`,
		`<?xml version="1.0" encoding="klingon-8"?><html><body><p>text</p></body></html>`,
	} {
		_, err := HTML([]byte(src), -1)
		if err == nil {
			t.Errorf("%q was read", src)
			continue
		}
		wantUnreadable(t, err, "character set", "klingon-8")
	}
	// The label comes from the file: it is shown short and on one line.
	_, err := HTML([]byte(`<meta charset="`+strings.Repeat("x\x1b[31m", 400)+`"><p>text</p>`), -1)
	wantUnreadable(t, err, "character set")
}

func TestHTMLDropsWhatAReaderDoesNotSee(t *testing.T) {
	d := mustHTML(t, `<html><head><title>T-HEAD</title><style>.x{color:red} S-STYLE</style><script>var S_SCRIPT</script></head>
<body><nav>N-NAV</nav><div role="navigation">N-ROLE</div><form>F-FORM<input value="V-INPUT"><button>B-BUTTON</button></form>
<p hidden>H-HIDDEN</p><span aria-hidden="TRUE">H-ARIA</span><div style="display : none">H-DISPLAY</div>
<div style="VISIBILITY:hidden">H-VISIBILITY</div><template>T-TEMPLATE</template><noscript>N-NOSCRIPT</noscript>
<svg><text>S-SVG</text><title>S-TITLE</title></svg><math><mi>M-MATH</mi></math><iframe>I-IFRAME</iframe>
<select><option>O-OPTION</option></select><textarea>T-AREA</textarea><object>O-OBJECT</object><canvas>C-CANVAS</canvas>
<dialog>D-DIALOG</dialog><!-- C-COMMENT --><p>Visible <b>text</b> stays.</p></body></html>`)
	if d.Text != "Visible text stays." {
		t.Fatalf("text %q", d.Text)
	}
}

func TestHTMLMalformedStillYieldsText(t *testing.T) {
	d := mustHTML(t, "<h1>Title<p>para one<b>bold<p>para two</i></div><table><tr><td>cell<h2>Sub</h2>text after")
	for _, want := range []string{"Title", "para one", "bold", "para two", "cell", "Sub", "text after"} {
		if !strings.Contains(d.Text, want) {
			t.Errorf("%q is not in %q", want, d.Text)
		}
	}
	// Not HTML at all is still text.
	if d := mustHTML(t, "just some words, no tags"); d.Text != "just some words, no tags" {
		t.Fatalf("text %q", d.Text)
	}
}

func TestHTMLMarkdownLookingTextIsBodyText(t *testing.T) {
	d := mustHTML(t, "<p>---</p><p>title: not front matter</p><p>---</p>"+
		"<h1>Guide</h1><p># Not a heading</p><p>## Nor this</p><p>Setext</p><p>======</p>"+
		"<p>```go</p><p>code := 1</p><p>```</p><p>- item one</p><p>1. item two</p><p>&gt; quote</p>")
	want := [][2]string{
		{"", "---\n\ntitle: not front matter\n\n---"},
		{"Guide", "Guide\n\n# Not a heading\n\n## Nor this\n\nSetext\n\n======\n\n```go\n\ncode := 1\n\n```\n\n- item one\n\n1. item two\n\n> quote"},
	}
	if got := sectionTexts(d); !reflect.DeepEqual(got, want) {
		t.Fatalf("sections\n got %q\nwant %q", got, want)
	}
	for _, s := range d.Sections {
		if len(s.Blocks) != 0 {
			t.Fatal("a code block was made from text")
		}
	}
}

func TestHTMLHeadingTitlesAreBounded(t *testing.T) {
	long := strings.Repeat("é", 3*MaxHeadingChars)
	d := mustHTML(t, "<h1>"+long+"</h1><h2> spaced \n out </h2><p>body text</p><h3></h3><h3> <b> </b></h3>")
	if len(d.Sections) != 2 {
		t.Fatalf("sections %q", sectionTexts(d))
	}
	if got := d.Sections[0].HeadingPath[0]; utf8.RuneCountInString(got) != MaxHeadingChars {
		t.Fatalf("a heading of %d characters", utf8.RuneCountInString(got))
	}
	if got := d.Sections[1].HeadingPath[1]; got != "spaced out" {
		t.Fatalf("heading %q", got)
	}
	if utf8.RuneCountInString(d.Sections[1].Path()) > MaxHeadingPathChars {
		t.Fatal("the heading path is not clipped")
	}
}

func TestHTMLLimits(t *testing.T) {
	t.Run("too many nodes", func(t *testing.T) {
		_, err := HTML([]byte(strings.Repeat("<p>x", MaxHTMLNodes)), -1)
		wantTooLarge(t, err, "nodes")
	})
	t.Run("node-making end tags are counted", func(t *testing.T) {
		for _, tag := range []string{"</p>", "</br>"} {
			_, err := HTML([]byte("<body>"+strings.Repeat(tag, MaxHTMLNodes+1)), -1)
			wantTooLarge(t, err, "nodes")
		}
		// An end tag that closes its paragraph makes no node and is not
		// counted: a page of paragraphs is read up to its nodes.
		d, err := HTML([]byte(strings.Repeat("<p>x</p>", MaxHTMLNodes/2-10)), -1)
		if err != nil || len(d.Text) == 0 {
			t.Fatalf("a page of paragraphs within the limit: %v", err)
		}
	})
	t.Run("too deep", func(t *testing.T) {
		_, err := HTML([]byte(strings.Repeat("<div>", 5000)+"deep"), -1)
		docProblem(t, err)
	})
	t.Run("too many attributes in one tag", func(t *testing.T) {
		var b strings.Builder
		b.WriteString("<p")
		for i := 0; i <= MaxHTMLTagAttrs; i++ {
			b.WriteString(" a")
			b.WriteString(itoa(i))
		}
		b.WriteString(">text</p>")
		_, err := HTML([]byte(b.String()), -1)
		wantTooLarge(t, err, "attributes")
	})
	t.Run("too many attributes in all", func(t *testing.T) {
		tag := "<i a b c d e f g h i j k l m n o p q r s t>"
		_, err := HTML([]byte(strings.Repeat(tag, MaxHTMLAttrs/20+1)), -1)
		docProblem(t, err) // by the attributes or by the nodes, whichever comes first
		var b strings.Builder
		for i := 0; i < 100; i++ {
			b.WriteString("<p")
			for j := 0; j < MaxHTMLTagAttrs; j++ {
				b.WriteString(" a")
				b.WriteString(itoa(j))
			}
			b.WriteString(">x")
		}
		_, err = HTML([]byte(b.String()), -1)
		wantTooLarge(t, err, "attributes")
	})
	t.Run("too many headings", func(t *testing.T) {
		src := []byte("<h1>a</h1><h2>b</h2><h3>c</h3><p>text</p>")
		if _, err := HTML(src, 2); !errors.Is(err, ErrTooManySections) {
			t.Fatalf("got %v, want ErrTooManySections", err)
		}
		if d, err := HTML(src, 3); err != nil || len(d.Sections) != 3 {
			t.Fatalf("three headings within a bound of three: %v", err)
		}
	})
	t.Run("too much text", func(t *testing.T) {
		_, err := htmlDocument([]byte("<p>"+strings.Repeat("word ", 100)+"</p>"), -1, 64, false)
		if err != errTooMuchText {
			t.Fatalf("got %v", err)
		}
		wantTooLarge(t, err, "MiB of text")
		_, err = htmlDocument([]byte("<h1>"+strings.Repeat("a", 65)+"</h1>"), -1, 64, false)
		if err != errTooMuchText {
			t.Fatalf("an oversized heading: got %v", err)
		}
		if d, err := htmlDocument([]byte("<h1>"+strings.Repeat("a", 64)+"</h1>"), -1, 64, false); err != nil || d.Text != strings.Repeat("a", 64) {
			t.Fatalf("a heading at the limit: text %q, %v", d.Text, err)
		}
	})
	t.Run("larger than the limit", func(t *testing.T) {
		_, err := HTML(make([]byte, MaxDocumentBytes+1), -1)
		wantTooLarge(t, err, "16 MiB")
	})
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	var b []byte
	for ; n > 0; n /= 10 {
		b = append([]byte{byte('0' + n%10)}, b...)
	}
	return string(b)
}

func TestHTMLWithoutText(t *testing.T) {
	for _, src := range []string{"", "   \n", "<html><body><script>only()</script></body></html>", "<p hidden>nothing shown</p>", "<h1> </h1>"} {
		d, err := HTML([]byte(src), -1)
		if err != nil || d.Text != "" || len(d.Sections) != 0 {
			t.Errorf("%q: text %q, %d sections, %v", src, d.Text, len(d.Sections), err)
		}
	}
}

// The parser must read exactly the tokens the checks before it counted. It
// does not inside an svg or a math element, where the text of a title is
// markup to it: those elements are rewritten first.
func TestHTMLForeignContentIsNotParsedAsForeign(t *testing.T) {
	inner := strings.Repeat("<g>", 50_000)
	d := mustHTML(t, "<p>before</p><svg><title>"+inner+"</title><text>drawn</text></svg><MATH><mtext>m</mtext></MATH><svg/><p>after</p>")
	if d.Text != "before\n\nafter" {
		t.Fatalf("text %q", d.Text)
	}
	prepared, err := prepareHTML([]byte("<svg viewBox='0 0 1 1'><title><g></title></svg><math/>"), false)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(prepared), "<x-idxr-f><title><g></title></x-idxr-f><x-idxr-f></x-idxr-f>"; got != want {
		t.Fatalf("prepared %q, want %q", got, want)
	}
	root, err := html.Parse(bytes.NewReader(prepared))
	if err != nil {
		t.Fatal(err)
	}
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if n.Namespace != "" {
			t.Fatalf("a foreign element was parsed: %s", n.Data)
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	// Nothing to rewrite: the bytes are returned as they are.
	plain := []byte("<p>no drawing</p>")
	if got, _ := prepareHTML(plain, false); &got[0] != &plain[0] {
		t.Fatal("a copy was made of a document with nothing to rewrite")
	}
}

func TestPrepareXHTMLClosesSelfClosedElements(t *testing.T) {
	src := `<html><head><title/><script src="a.js"/></head><body><div class="break"/><p>one<br/>two<img src="x"/></p><a id="p1"/><p>three</p></body></html>`
	prepared, err := prepareHTML([]byte(src), true)
	if err != nil {
		t.Fatal(err)
	}
	want := `<html><head><title></title><script src="a.js"></script></head><body><div class="break"></div><p>one<br/>two<img src="x"/></p><x-idxr-a id="p1"></x-idxr-a><p>three</p></body></html>`
	if string(prepared) != want {
		t.Fatalf("prepared\n got %s\nwant %s", prepared, want)
	}
	d, err := htmlDocument([]byte(src), -1, MaxDocumentText, true)
	if err != nil || d.Text != "one\ntwo\n\nthree" {
		t.Fatalf("text %q, %v", d.Text, err)
	}
	// Read as HTML, the self-closed title takes the rest of the file.
	if d, _ := htmlDocument([]byte(src), -1, MaxDocumentText, false); d.Text != "" {
		t.Fatalf("the test no longer shows the problem: %q", d.Text)
	}
}

// The count of a tag's attributes made before the tokenizer reads the tag
// is never below the tokenizer's own.
func TestTagAttrsMatchesTheTokenizer(t *testing.T) {
	for _, tag := range []string{
		`<p>`, `<p >`, `<p a>`, `<p a b c>`, `<p a=1 b='2' c="3">`, `<p a = 1 b= "x y" c ='z'>`, `<br/>`, `<br a/>`,
		`<p a=/>`, `<p a=/ b>`, `<p/a/b/c>`, `<p =a =b>`, `<p a==b>`, `<p a="unterminated`, `<p a='x>y' b>`, `<p a=x>y b>`,
		`<p a b`, `<p "a" 'b'>`, `<p a="1"b="2"c>`, `<p a=>`, `<p a= >`, `<p / >`, `<p a\tb\nc\fd\re>`, `<p A a>`,
		`<svg:g xlink:href=x a=b>`, `<p a=b=c d>`, `<p a/=b>`, `<p ==>`, `<p a= =b c>`, `<p <a <b>`, `<p a=""">`,
	} {
		tag = strings.NewReplacer(`\t`, "\t", `\n`, "\n", `\f`, "\f", `\r`, "\r").Replace(tag)
		z := html.NewTokenizer(strings.NewReader(tag))
		tt := z.Next()
		got := 0
		if tt == html.StartTagToken || tt == html.SelfClosingTagToken {
			_, more := z.TagName()
			for more {
				_, _, more = z.TagAttr()
				got++
			}
		}
		n, end := tagAttrs([]byte(tag), 1000)
		if n < got {
			t.Errorf("%q: counted %d attributes, the tokenizer has %d", tag, n, got)
		}
		if tt == html.StartTagToken || tt == html.SelfClosingTagToken {
			// It reads the tag as far as the tokenizer does, less its >.
			if raw := len(z.Raw()); end > raw || end < raw-1 {
				t.Errorf("%q: read %d bytes of a tag of %d", tag, end, raw)
			}
		}
	}
}

func FuzzTagAttrs(f *testing.F) {
	for _, s := range []string{`<p a b c>`, `<p a="1" b='2' c=3/>`, `<p =a/b = "c" d=>`, "<a\tb=c\nd>"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, tag string) {
		if len(tag) < 2 || tag[0] != '<' || !isASCIILetter(tag[1]) {
			return
		}
		z := html.NewTokenizer(strings.NewReader(tag))
		tt := z.Next()
		if tt != html.StartTagToken && tt != html.SelfClosingTagToken {
			return
		}
		got := 0
		_, more := z.TagName()
		for more {
			_, _, more = z.TagAttr()
			got++
		}
		n, end := tagAttrs([]byte(tag), 1<<30)
		if n < got {
			t.Fatalf("%q: counted %d attributes, the tokenizer has %d", tag, n, got)
		}
		if raw := len(z.Raw()); end > raw || end < raw-1 {
			t.Fatalf("%q: read %d bytes of a tag of %d", tag, end, raw)
		}
	})
}

func FuzzHTML(f *testing.F) {
	for _, s := range []string{
		"<h1>Guide</h1><p>text</p><h2>Install</h2><pre>a\n b</pre>",
		"<meta charset=iso-8859-1><p>caf\xe9</p>", "<svg><title><p></title></svg>", "\xff\xfe<\x00p\x00>\x00",
		"<table><tr><td>1<td>2<tr><td>3</table><ul><li>a<li>b</ul>", "<p hidden>x</p><div/><title/>",
	} {
		f.Add([]byte(s), false)
		f.Add([]byte(s), true)
	}
	f.Fuzz(func(t *testing.T, data []byte, xhtml bool) {
		decoded, err := decodeHTML(data, MaxHTMLDecoded)
		if err != nil {
			docProblem(t, err)
			return
		}
		d, err := htmlDocument(decoded, 100, MaxDocumentText, xhtml)
		if err != nil {
			if !errors.Is(err, ErrTooManySections) {
				docProblem(t, err)
			}
			return
		}
		if !utf8.ValidString(d.Text) || strings.ContainsAny(d.Text, "\x00\r") {
			t.Fatalf("the text is not clean UTF-8: %q", d.Text)
		}
		end := 0
		for _, s := range d.Sections {
			if s.Start < end || s.End <= s.Start || s.End > len(d.Text) {
				t.Fatalf("section [%d,%d) after %d in a text of %d", s.Start, s.End, end, len(d.Text))
			}
			if strings.TrimSpace(d.Text[end:s.Start]) != "" {
				t.Fatalf("text between two sections: %q", d.Text[end:s.Start])
			}
			if !utf8.ValidString(d.Text[s.Start:s.End]) {
				t.Fatal("a section is cut inside a character")
			}
			end = s.End
		}
		if strings.TrimSpace(d.Text[end:]) != "" {
			t.Fatalf("text after the last section: %q", d.Text[end:])
		}
		// Extraction is deterministic: the same bytes give the same text.
		if again, err := htmlDocument(decoded, 100, MaxDocumentText, xhtml); err != nil || again.Text != d.Text {
			t.Fatal("the same bytes gave another text")
		}
	})
}
