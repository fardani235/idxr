package index

import (
	"fmt"
	"strings"
	"testing"

	"idxr/internal/extract"
	"idxr/internal/extract/doctest"
)

// Spec document-formats "The memory budget covers document extraction" and
// "A crafted archive": what reading a document holds stays within what the
// file is charged, for files built to hold the most a format allows: text
// at the size limit, a tree at the node and attribute limits, pages built
// to make the parser multiply its tree, a character set that triples the
// bytes, XML of nothing but namespace declarations, an archive
// directory at its limits, parts that expand to the archive budget, and as
// many paragraphs and chapters as the limits allow.
func TestDocumentReadsStayWithinTheirCharge(t *testing.T) {
	if testing.Short() {
		t.Skip("reads files at the size limits")
	}
	if raceDetector {
		t.Skip("measures memory, which the race detector multiplies; nothing here runs concurrently")
	}
	const most = extract.MaxDocumentBytes - 64
	words := "some words about harbours and lighthouse keepers "
	attrs := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, " a%d", i)
		}
		return b.String()
	}
	runs := func(size int) string {
		// Runs of half a mebibyte: each is one token of the XML reader.
		run := "<w:r><w:t>" + fill(words, 500_000) + "</w:t></w:r>"
		return strings.Repeat(run, size/len(run))
	}
	// Formatting elements that differ, opened inside a paragraph: the
	// parser makes each of them again in every paragraph that follows.
	formatting := func(n int) string {
		var b strings.Builder
		b.WriteString("<p>")
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, `<b id="%d">`, i)
		}
		return b.String()
	}
	selfClosed := func(n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, `<b x%d/>`, i)
		}
		return b.String()
	}
	behind := func(open, close string, n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "<b x%d>%s</b>%s", i, open, close)
		}
		return b.String()
	}
	var manyParagraphs, manyHeadings strings.Builder
	for i := 0; i < extract.MaxDOCXParagraphs/2; i++ {
		fmt.Fprintf(&manyParagraphs, "<w:p><w:r><w:t>paragraph %d about harbours</w:t></w:r></w:p><w:p/>", i)
	}
	for i := 0; i < MaxChunksPerFile-10; i++ {
		fmt.Fprintf(&manyHeadings, "<h2>Heading %d</h2><p>text %d</p>", i, i)
	}
	entries := func(n, nameLen int, more ...doctest.Entry) []byte {
		list := make([]doctest.Entry, 0, n+len(more))
		for i := 0; i < n; i++ {
			list = append(list, doctest.Entry{Name: fmt.Sprintf("%06d-%s", i, strings.Repeat("n", nameLen)), Stored: true})
		}
		return doctest.Zip(append(list, more...)...)
	}
	chapterOf := func(body string) doctest.Chapter { return doctest.Chapter{Name: "c.xhtml", Body: body} }
	repeated := func(n int, body string) []byte {
		es := doctest.EPUBEntries(chapterOf(body))
		es[2].Data = `<package><manifest><item id="a" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine>` +
			strings.Repeat(`<itemref idref="a"/>`, n) + `</spine></package>`
		return doctest.Zip(es...)
	}
	var manyChapters []doctest.Chapter
	for i := 0; i < extract.MaxEPUBChapters; i++ {
		manyChapters = append(manyChapters, doctest.Chapter{Name: fmt.Sprintf("c%d.xhtml", i), Body: fmt.Sprintf("<h1>Chapter %d</h1><p>%s</p>", i, fill(words, 2000))})
	}
	var bigManifest strings.Builder
	bigManifest.WriteString(`<package><manifest><item id="a" href="c.xhtml" media-type="application/xhtml+xml"/>`)
	for i := 0; i < extract.MaxArchiveEntries-1; i++ {
		fmt.Fprintf(&bigManifest, `<item id="i%d-%s" href="%s%d.xhtml" media-type="application/xhtml+xml"/>`, i, strings.Repeat("i", 1400), strings.Repeat("h", 1400), i)
	}
	bigManifest.WriteString(`</manifest><spine><itemref idref="a"/></spine></package>`)
	manifestBook := doctest.EPUBEntries(chapterOf("<p>" + fill(words, 4000) + "</p>"))
	manifestBook[2].Data = bigManifest.String()

	cases := []struct {
		name    string
		content string
		status  string
		chunks  int // at least
		reason  string
	}{
		// Plain text at the limit.
		{"one-line.txt", fill(words, most), StatusOK, 10_000, ""},
		{"only-lines.txt", fill("a\n", most), StatusOK, 10_000, ""},

		// HTML.
		{"one-paragraph.html", "<p>" + fill(words, most-8), StatusOK, 10_000, ""},
		{"nodes.html", strings.Repeat("<p>harbour</p>", extract.MaxHTMLNodes/2-1000), StatusOK, 1, ""},
		{"headings.html", manyHeadings.String(), StatusOK, MaxChunksPerFile - 10, ""},
		// Pages built to make the parser multiply its tree: formatting
		// elements left open, by a tag that closes itself or behind an
		// element their end tag cannot reach, and end tags that make nodes.
		// Each parsed to millions of nodes before the tags were rewritten.
		{"formatting.html", formatting(70) + strings.Repeat("<p>x", 3900), StatusOK, 1, ""},
		{"self-closed.html", "<p>" + selfClosed(400) + "x" + strings.Repeat("<p>x", 10_000), StatusOK, 1, ""},
		{"behind-a-select.html", "<p>" + behind("<select>", "</select>", 300) + "x" + strings.Repeat("<p>x", 5000), StatusOK, 1, ""},
		{"end-tags.html", "<body>" + fill("</p>", most-8), StatusTooLarge, 0, "nodes"},
		{"breaks.html", "<body>" + fill("</br>", most-8), StatusTooLarge, 0, "nodes"},
		// Markup in the title of a drawing is text of the title, as the
		// tokens were counted, and not millions of elements.
		{"svg-title.html", "<svg><title>" + fill("<g>", most-64) + "</title></svg>", StatusNoText, 0, "too little text"},
		// The largest tree a page within the token count can parse to: a
		// table, its body, its row, its cell, and the text, from three
		// tokens. It is refused once it is measured.
		{"tables.html", strings.Repeat("<table><td>x</table>", extract.MaxHTMLNodes/3-100), StatusTooLarge, 0, "nodes"},
		// As many attributes as the limits allow.
		{"attributes.html", strings.Repeat("<p"+attrs(extract.MaxHTMLTagAttrs)+">harbour ", extract.MaxHTMLAttrs/extract.MaxHTMLTagAttrs-1), StatusOK, 1, ""},
		// Undeclared bytes that double when they are decoded.
		{"latin1.html", "<p>" + fill("caf\xe9 \xe0 la cr\xe8me ", most-8), StatusOK, 10_000, ""},
		// A declared set whose letters triple: the text passes its limit.
		{"thai.html", `<meta charset="windows-874"><p>` + fill("\xa1\xa2\xa3 ", most-64), StatusTooLarge, 0, "MiB of text"},
		{"drawings.html", strings.Repeat("<svg/>", extract.MaxHTMLNodes-10) + "<p>" + fill(words, 4000), StatusOK, 1, ""},

		// DOCX.
		{"paragraphs.docx", string(doctest.DOCX(manyParagraphs.String())), StatusOK, extract.MaxDOCXParagraphs / 2, ""},
		{"blank.docx", string(doctest.DOCX(strings.Repeat("<w:p/>", extract.MaxDOCXParagraphs-1) + doctest.P(fill(words, 4000)))), StatusOK, 1, ""},
		{"one-paragraph.docx", string(doctest.DOCX("<w:p>" + runs(30<<20) + "</w:p>")), StatusOK, 20_000, ""},
		{"directory.docx", string(entries(extract.MaxArchiveEntries-1, 780, doctest.Entry{Name: "word/document.xml", Data: doctest.DocumentXML(doctest.P(fill(words, 4000)))})), StatusOK, 1, ""},
		{"too-many-entries.docx", string(entries(60_000, 4)), StatusTooLarge, 0, "entries"},
		{"bomb.docx", string(doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: strings.Repeat(" ", extract.MaxArchiveXMLBytes+1)})), StatusTooLarge, 0, "uncompressed"},
		// Nested tags of nothing but namespace declarations, 30 MiB of them.
		{"namespaces.docx", string(doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: `<w:document ` + doctest.WordNS + `><w:body>` +
			strings.Repeat("<e"+strings.Repeat(` xmlns:a=""`, (extract.MaxXMLTokenBytes-16)/11)+">", 29)})), StatusUnreadable, 0, "namespaces"},
		{"attributes.docx", string(doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: `<w:document ` + doctest.WordNS + strings.Repeat(` a=""`, extract.MaxXMLTokenBytes/5-100) + `><w:body>` + doctest.P(fill(words, 4000)) + `</w:body></w:document>`})), StatusOK, 1, ""},

		// EPUB.
		{"chapters.epub", string(doctest.EPUB(manyChapters...)), StatusOK, extract.MaxEPUBChapters, ""},
		{"one-chapter.epub", string(doctest.EPUB(chapterOf("<p>" + fill(words, 30<<20) + "</p>"))), StatusOK, 20_000, ""},
		{"nodes.epub", string(repeated(20, strings.Repeat("<p>harbour</p>", extract.MaxHTMLNodes/2-1000))), StatusOK, 20, ""},
		{"repeated.epub", string(repeated(40, "<p>"+fill(words, 1<<20)+"</p>")), StatusTooLarge, 0, "uncompressed"},
		{"formatting.epub", string(doctest.EPUB(doctest.Chapter{Name: "c.xhtml", Raw: formatting(70) + strings.Repeat("<p>x", 3900)})), StatusOK, 1, ""},
		{"tables.epub", string(doctest.EPUB(doctest.Chapter{Name: "c.xhtml", Raw: strings.Repeat("<table><td>x</table>", extract.MaxHTMLNodes/3-100)})), StatusTooLarge, 0, "nodes"},
		{"manifest.epub", string(doctest.Zip(manifestBook...)), StatusOK, 1, ""},
		{"self-closed.epub", string(doctest.EPUB(doctest.Chapter{Name: "c.xhtml", Raw: "<html><body>" + strings.Repeat("<span/>", extract.MaxHTMLNodes-1000) + "<p>" + fill(words, 4000) + "</p></body></html>"})), StatusOK, 1, ""},
	}
	dir := t.TempDir()
	for _, c := range cases {
		write(t, dir, c.name, c.content)
	}
	ix := newIndexer(t, dir)
	for _, c := range cases {
		res, peak, cost := readPeak(t, ix, c.name)
		t.Logf("%-22s %9d bytes, %5d chunks, %-9s held %9d of %9d charged (%.0f%%)", c.name, len(c.content), len(res.chunks), res.rec.Status, peak, cost, 100*float64(peak)/float64(cost))
		if res.rec.Status != c.status || len(res.chunks) < c.chunks || !strings.Contains(res.rec.Reason, c.reason) {
			t.Errorf("%s: %+v, %d chunks", c.name, res.rec, len(res.chunks))
		}
		if peak > cost {
			t.Errorf("%s held %d bytes, more than its charge of %d", c.name, peak, cost)
		}
	}
}
