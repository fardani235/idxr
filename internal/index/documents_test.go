package index

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"idxr/internal/chunk"
	"idxr/internal/extract"
	"idxr/internal/extract/doctest"
)

// The documents of the new kinds, as a folder holds them next to its notes.
const (
	guideHTML = `<!doctype html><html><head><meta charset="utf-8"><title>Guide page</title><script>var harbour = 1</script></head><body>
<nav>menu lighthouse</nav>
<p>This saved page is about the tide tables of the old harbour.</p>
<h1>Guide</h1><p>The guide explains how the keeper reads the tide tables.</p>
<h2>Install</h2><p>To install the lantern, climb the stairs and fasten the brackets carefully.</p>
<p># This line begins with a hash sign and is body text.</p>
<h2>Remove</h2><p>To remove the lantern, loosen the brackets and carry it down.</p></body></html>`
	plainText = "The ferry timetable for the winter season.\nDepartures leave the quay at seven and at nine.\n\n# Not a heading: the return crossing is at noon.\nThe last ferry waits for the mail coach.\n"
)

func letterDOCX() []byte {
	return doctest.DOCX(doctest.P("Dear harbour master, this letter concerns the mooring fees.") +
		`<w:p/>` +
		`<w:tbl><w:tr><w:tc>` + doctest.P("Small boats pay four crowns for a mooring.") + `</w:tc><w:tc>` + doctest.P("Large boats pay nine crowns for a mooring.") + `</w:tc></w:tr></w:tbl>` +
		`<w:p><w:r><w:t>Kept sentence about the breakwater. </w:t></w:r><w:del><w:r><w:delText>DELETEDWORD</w:delText></w:r></w:del>` +
		`<w:r><w:drawing><w:txbxContent>` + doctest.P("TEXTBOXWORD") + `</w:txbxContent></w:drawing></w:r></w:p>` +
		doctest.P("Yours faithfully, the keeper of the northern light."))
}

func storyEPUB() []byte {
	return doctest.EPUB(
		doctest.Chapter{Name: "nav.xhtml", Body: "<p>NAVWORD table of contents</p>", Properties: "nav"},
		doctest.Chapter{Name: "cover.xhtml", Body: `<div><img src="cover.jpg" alt=""/></div>`},
		doctest.Chapter{Name: "title.xhtml", Body: "<h1>The Lamplighter</h1>"},
		doctest.Chapter{Name: "c1.xhtml", Body: "<h2>Dusk</h2><p>The lamplighter walked the quay at dusk with his long pole.</p>"},
		doctest.Chapter{Name: "aside.xhtml", Body: "<p>NONLINEARWORD an aside outside the reading order</p>", Linear: "no"},
		doctest.Chapter{Name: "c2.xhtml", Body: "<h2>Dawn</h2><p>At dawn he snuffed every lantern along the breakwater again.</p>"},
	)
}

func writeBytes(t *testing.T, dir, rel string, data []byte) {
	t.Helper()
	write(t, dir, rel, string(data))
}

func documentsFolder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "note.md", note(1))
	write(t, dir, "timetable.txt", plainText)
	write(t, dir, "saved/guide.html", guideHTML)
	writeBytes(t, dir, "letter.docx", letterDOCX())
	writeBytes(t, dir, "story.epub", storyEPUB())
	write(t, dir, "sheet.csv", "a,b,c\nnot indexed,not indexed,not indexed\n")
	write(t, dir, "old.doc", "an old word file is not indexed")
	write(t, dir, "page.htm", "<p>the short extension is not indexed</p>")
	write(t, dir, ".hidden.txt", "a hidden text file is not indexed at all")
	return dir
}

// allHits are every passage of the index, in file and passage order.
func allHits(t *testing.T, s *Store) []Hit {
	t.Helper()
	rows, err := s.db.Query(`SELECT id FROM chunks ORDER BY path, ordinal`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	hits, err := s.HitsByID(context.Background(), ids)
	if err != nil {
		t.Fatal(err)
	}
	// HitsByID returns the passages in no promised order.
	at := map[int64]int{}
	for i, id := range ids {
		at[id] = i
	}
	sort.Slice(hits, func(i, j int) bool { return at[hits[i].ChunkID] < at[hits[j].ChunkID] })
	return hits
}

// Spec corpus-indexing "Only supported files are indexed" and
// document-formats: each format is indexed as its kind, searchable, with
// its locator, and nothing is written in the folder.
func TestDocumentFormatsAreIndexed(t *testing.T) {
	dir := documentsFolder(t)
	before := snapshot(t, dir)
	ix := newIndexer(t, dir)
	sum := mustRun(t, ix)
	if sum.Total != 5 || sum.Indexed != 5 || sum.Files != 5 || len(sum.Problems) != 0 {
		t.Fatalf("summary %+v", sum)
	}
	files, err := ix.Store.Files()
	if err != nil {
		t.Fatal(err)
	}
	for path, kind := range map[string]string{
		"note.md": "markdown", "timetable.txt": "text", "saved/guide.html": "html", "letter.docx": "docx", "story.epub": "epub",
	} {
		rec, ok := files[path]
		if !ok || rec.Kind != kind || rec.Status != StatusOK || rec.Reason != "" {
			t.Errorf("%s: %+v", path, rec)
		}
		if kind != "pdf" && rec.Pages != 0 {
			t.Errorf("%s has %d pages", path, rec.Pages)
		}
	}
	if len(files) != 5 {
		t.Fatalf("%d files in the index", len(files))
	}

	// A word of each file finds it, with the locator of its kind.
	for _, c := range []struct {
		word, path, kind, locator, heading string
	}{
		{"timetable", "timetable.txt", "text", "lines 1-5", ""},
		{"installer OR install", "saved/guide.html", "html", "Guide / Install, characters 128-266", "Guide / Install"},
		{"harbour AND tide AND saved", "saved/guide.html", "html", "document, characters 1-60", ""},
		{"crowns AND large", "letter.docx", "docx", "paragraph 4, characters 105-146", ""},
		{"faithfully", "letter.docx", "docx", "paragraph 6, characters 185-235", ""},
		{"lamplighter AND quay", "story.epub", "epub", "chapter 3, characters 1-65", ""},
		{"snuffed", "story.epub", "epub", "chapter 4, characters 1-66", ""},
		{"Lamplighter", "story.epub", "epub", "chapter 2, characters 1-15", ""},
	} {
		hits, err := ix.Store.SearchKeyword(context.Background(), c.word, 5)
		if err != nil || len(hits) == 0 {
			t.Errorf("%q found nothing: %v", c.word, err)
			continue
		}
		h := hits[0]
		if h.Path != c.path || h.Kind != c.kind || h.Locator() != c.locator || h.HeadingPath != c.heading {
			t.Errorf("%q: %s (%s) at %q under %q; want %s (%s) at %q under %q\n%q",
				c.word, h.Path, h.Kind, h.Locator(), h.HeadingPath, c.path, c.kind, c.locator, c.heading, h.Text)
		}
		if !h.HasSection() {
			t.Errorf("%q: the passage names no section", c.word)
		}
	}
	// What is not text of the document is not found.
	for _, word := range []string{"DELETEDWORD", "TEXTBOXWORD", "NAVWORD", "NONLINEARWORD", "lighthouse", "indexed"} {
		if got := paths(t, ix.Store, word); len(got) != 0 {
			t.Errorf("%q is in the index: %v", word, got)
		}
	}
	// The line that looks like a Markdown heading is text of its section.
	hits, _ := ix.Store.SearchKeyword(context.Background(), "hash AND sign", 5)
	if len(hits) != 1 || hits[0].HeadingPath != "Guide / Install" {
		t.Fatalf("the hash line: %+v", hits)
	}

	// A second run reads nothing again.
	if sum = mustRun(t, ix); sum.Indexed != 0 || sum.Unchanged != 5 {
		t.Fatalf("second run %+v", sum)
	}
	if after := snapshot(t, dir); !reflect.DeepEqual(before, after) {
		t.Fatal("the indexed folder changed")
	}
}

// canonicalOf is the text a passage of the file was cut from: the canonical
// text of the file, or of the chapter the passage names.
func canonicalOf(t *testing.T, dir string, h Hit) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, filepath.FromSlash(h.Path)))
	if err != nil {
		t.Fatal(err)
	}
	var doc extract.Document
	switch extract.Kind(h.Kind) {
	case extract.KindMarkdown:
		return string(data)
	case extract.KindText:
		doc, err = extract.Text(data)
	case extract.KindHTML:
		doc, err = extract.HTML(data, -1)
	case extract.KindDOCX:
		doc, err = extract.DOCX(data)
	case extract.KindEPUB:
		chapters, cerr := extract.EPUB(data)
		if cerr != nil || h.Page < 1 || h.Page > len(chapters) {
			t.Fatalf("%s: chapter %d of %d, %v", h.Path, h.Page, len(chapters), cerr)
		}
		return chapters[h.Page-1]
	default:
		t.Fatalf("kind %q", h.Kind)
	}
	if err != nil {
		t.Fatal(err)
	}
	return doc.Text
}

// Spec "Every chunk carries an exact locator": extracting the file again
// reproduces every stored passage at its locator, for every kind, also when
// a unit is split into several passages.
func TestDocumentLocatorsRoundTrip(t *testing.T) {
	dir := documentsFolder(t)
	long := strings.Repeat("A sentence about lanterns, tides, and the keeper — naïve café. ", 80)
	write(t, dir, "long.txt", strings.Repeat("A line of plain text about the ferry and the quay.\n", 200))
	write(t, dir, "long.html", "<h1>Almanac</h1><p>"+long+"</p><p>"+long+"</p><h2>Tides - spring & neap</h2><p>"+long+"</p>")
	writeBytes(t, dir, "long.docx", doctest.DOCX(doctest.P("Short opening.")+doctest.P(long+long)+`<w:p/>`+doctest.P("Short closing.")))
	writeBytes(t, dir, "long.epub", doctest.EPUB(
		doctest.Chapter{Name: "a.xhtml", Body: ""},
		doctest.Chapter{Name: "b.xhtml", Body: "<p>" + long + "</p><p>" + long + "</p>"},
		doctest.Chapter{Name: "c.xhtml", Body: "<h1>Coda</h1>"}))
	ix := newIndexer(t, dir)
	ix.Settings.ChunkMaxChars, ix.Settings.ChunkOverlap = 600, 100
	if sum := mustRun(t, ix); len(sum.Problems) != 0 {
		t.Fatalf("problems %+v", sum.Problems)
	}
	hits := allHits(t, ix.Store)
	perFile := map[string]int{}
	seen := map[string]bool{}
	for _, h := range hits {
		perFile[h.Path]++
		text := canonicalOf(t, dir, h)
		if got, ok := chunk.SliceChars(text, h.CharStart, h.CharEnd); !ok || got != h.Text {
			t.Fatalf("%s %s: the character range does not reproduce the passage", h.Path, h.Locator())
		}
		lines := strings.Split(text, "\n")
		switch extract.Kind(h.Kind) {
		case extract.KindMarkdown, extract.KindText, extract.KindHTML:
			if h.FirstLine < 1 || h.LastLine > len(lines) || !strings.Contains(strings.Join(lines[h.FirstLine-1:h.LastLine], "\n")+"\n", h.Text) {
				t.Fatalf("%s: lines %d-%d do not hold the passage", h.Path, h.FirstLine, h.LastLine)
			}
		case extract.KindDOCX:
			// The paragraph number is the line of the canonical text.
			if h.FirstLine != h.LastLine || !strings.Contains(lines[h.FirstLine-1], h.Text) {
				t.Fatalf("%s: paragraph %d does not hold the passage", h.Path, h.FirstLine)
			}
			if want := fmt.Sprintf("paragraph %d, characters %d-%d", h.FirstLine, h.CharStart+1, h.CharEnd); h.Locator() != want {
				t.Fatalf("%s: locator %q, want %q", h.Path, h.Locator(), want)
			}
		case extract.KindEPUB:
			if want := fmt.Sprintf("chapter %d, characters %d-%d", h.Page, h.CharStart+1, h.CharEnd); h.Locator() != want {
				t.Fatalf("%s: locator %q, want %q", h.Path, h.Locator(), want)
			}
			if h.SectionPage != h.Page || h.FirstLine != 0 {
				t.Fatalf("%s: section page %d, line %d", h.Path, h.SectionPage, h.FirstLine)
			}
		}
		if h.Kind == "html" {
			label := h.HeadingPath
			if label == "" {
				label = "document"
			}
			if want := fmt.Sprintf("%s, characters %d-%d", label, h.CharStart+1, h.CharEnd); h.Locator() != want {
				t.Fatalf("%s: locator %q, want %q", h.Path, h.Locator(), want)
			}
		}
		// No two passages of a file share a locator.
		key := h.Path + "\x00" + h.Locator()
		if seen[key] && h.Kind != "markdown" && h.Kind != "text" {
			t.Fatalf("%s: two passages are at %q", h.Path, h.Locator())
		}
		seen[key] = true
		// The section holds its passages.
		if !h.HasSection() || h.SectionCharStart > h.CharStart || h.SectionCharEnd < h.CharEnd {
			t.Fatalf("%s %s: section %d-%d", h.Path, h.Locator(), h.SectionCharStart, h.SectionCharEnd)
		}
	}
	for _, path := range []string{"long.txt", "long.html", "long.docx", "long.epub"} {
		if perFile[path] < 8 {
			t.Errorf("%s made %d passages; the long unit was not split", path, perFile[path])
		}
	}
	// The split sections of the HTML file keep their heading path, hyphen
	// and all, and the long DOCX paragraph and the long chapter stay one
	// unit each.
	var headings, paragraphs, chapters []string
	add := func(list *[]string, v string) {
		if len(*list) == 0 || (*list)[len(*list)-1] != v {
			*list = append(*list, v)
		}
	}
	for _, h := range hits {
		switch h.Path {
		case "long.html":
			add(&headings, h.HeadingPath)
		case "long.docx":
			add(&paragraphs, fmt.Sprint(h.FirstLine))
		case "long.epub":
			add(&chapters, fmt.Sprint(h.Page))
		}
	}
	if want := []string{"Almanac", "Almanac / Tides - spring & neap"}; !reflect.DeepEqual(headings, want) {
		t.Errorf("heading paths %q, want %q", headings, want)
	}
	if want := []string{"1", "2", "4"}; !reflect.DeepEqual(paragraphs, want) {
		t.Errorf("paragraphs %q, want %q", paragraphs, want)
	}
	if want := []string{"2", "3"}; !reflect.DeepEqual(chapters, want) {
		t.Errorf("chapters %q, want %q: the empty chapter keeps its number, and the title-only chapter is cut", chapters, want)
	}

	// A section reads back whole from its passages.
	for _, h := range hits {
		if h.Path != "long.docx" || h.FirstLine != 2 {
			continue
		}
		text, complete, err := ix.Store.SectionTextOf(context.Background(), h.SectionID, h.Path, h.SectionHeading, 1<<20)
		if err != nil || !complete || text != long+long {
			t.Fatalf("the long paragraph does not read back: complete=%v, %v", complete, err)
		}
		if want := fmt.Sprintf("paragraph 2, characters %d-%d", h.SectionCharStart+1, h.SectionCharEnd); h.SectionLocator() != want {
			t.Fatalf("section locator %q, want %q", h.SectionLocator(), want)
		}
		break
	}
}

// Spec "A question can be filtered": the kind filter narrows to each kind.
func TestKindFilterNarrowsToEachKind(t *testing.T) {
	dir := documentsFolder(t)
	for rel, text := range map[string]string{"note.md": "# Common\n\nThe commonword appears in the Markdown note, with enough letters.\n"} {
		write(t, dir, rel, text)
	}
	write(t, dir, "timetable.txt", plainText+"The commonword appears here too.\n")
	write(t, dir, "saved/guide.html", strings.Replace(guideHTML, "</body>", "<p>The commonword appears here too.</p></body>", 1))
	writeBytes(t, dir, "letter.docx", doctest.Paragraphs("The commonword appears in the letter, with enough letters to count."))
	writeBytes(t, dir, "story.epub", doctest.EPUB(doctest.Chapter{Name: "c.xhtml", Body: "<p>The commonword appears in the book, with enough letters to count.</p>"}))
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	for kind, want := range map[string][]string{
		"markdown": {"note.md"}, "text": {"timetable.txt"}, "html": {"saved/guide.html"},
		"docx": {"letter.docx"}, "epub": {"story.epub"}, "pdf": nil,
	} {
		if got := filteredPaths(t, ix.Store, "commonword", Filter{Kinds: []string{kind}}); !reflect.DeepEqual(got, want) {
			t.Errorf("kind %s: %v, want %v", kind, got, want)
		}
	}
	if got := filteredPaths(t, ix.Store, "commonword", Filter{Kinds: []string{"docx", "epub"}}); !reflect.DeepEqual(got, []string{"letter.docx", "story.epub"}) {
		t.Errorf("two kinds: %v", got)
	}
	if got := filteredPaths(t, ix.Store, "commonword", Filter{}); len(got) != 5 {
		t.Errorf("no filter: %v", got)
	}
	// The heading filter reaches an HTML heading path.
	if got := filteredPaths(t, ix.Store, "lantern", Filter{Sections: []string{"Guide / Install"}}); !reflect.DeepEqual(got, []string{"saved/guide.html"}) {
		t.Errorf("section filter: %v", got)
	}
}

// Spec: a file that cannot be used is reported with its status and a
// bounded reason, produces no passage, and the run completes.
func TestUnusableDocumentsAreReported(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "good.md", note(1))
	good := doctest.EPUBEntries(doctest.Chapter{Name: "c.xhtml", Body: "<p>A chapter with enough letters to pass the minimum text rule.</p>"})
	replaced := func(name, data string) []byte {
		out := append([]doctest.Entry(nil), good...)
		for i := range out {
			if out[i].Name == name {
				out[i].Data = data
			}
		}
		return doctest.Zip(out...)
	}
	cases := map[string]struct {
		data   []byte
		status string
		reason string
	}{
		"empty.txt":         {nil, StatusNoText, "too little text"},
		"short.txt":         {[]byte("only a few words"), StatusNoText, "too little text: 13 letters"},
		"latin1.txt":        {[]byte("caf\xe9 au lait, a text that is not UTF-8 at all, sadly"), StatusUnreadable, "not UTF-8 text"},
		"binary.txt":        {[]byte("text with a NUL byte\x00 in the middle of a long enough line"), StatusUnreadable, "not UTF-8 text"},
		"huge.txt":          {[]byte(strings.Repeat("a", extract.MaxDocumentBytes+1)), StatusTooLarge, "larger than the 16 MiB limit"},
		"charset.html":      {[]byte(`<meta charset="klingon-8"><p>A page that declares a character set nobody knows.</p>`), StatusUnreadable, "character set"},
		"script.html":       {[]byte(`<html><body><script>var a = "plenty of letters inside a script, none shown to a reader"</script></body></html>`), StatusNoText, "too little text: 0 letters"},
		"nodes.html":        {[]byte(strings.Repeat("<p>x", extract.MaxHTMLNodes)), StatusTooLarge, "nodes"},
		"huge.html":         {[]byte(strings.Repeat("<p>word</p>", extract.MaxDocumentBytes/11+1)), StatusTooLarge, "larger than the 16 MiB limit"},
		"plain.docx":        {[]byte("A file named like a Word document that is plain text, long enough to matter."), StatusUnreadable, "zip"},
		"nopart.docx":       {doctest.Zip(doctest.Entry{Name: "word/styles.xml", Data: "<w/>"}), StatusUnreadable, "word/document.xml"},
		"cut.docx":          {doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: `<w:document ` + doctest.WordNS + `><w:body><w:p><w:r><w:t>cut`}), StatusUnreadable, "word/document.xml"},
		"blank.docx":        {doctest.DOCX(strings.Repeat("<w:p/>", 50)), StatusNoText, "too little text"},
		"paragraphs.docx":   {doctest.DOCX(strings.Repeat("<w:p/>", extract.MaxDOCXParagraphs+1)), StatusTooLarge, "paragraphs"},
		"bomb.docx":         {doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: strings.Repeat(" ", extract.MaxArchiveXMLBytes+1)}), StatusTooLarge, "uncompressed"},
		"plain.epub":        {[]byte("A file named like a book that is plain text, long enough to hold a record."), StatusUnreadable, "zip"},
		"nocontainer.epub":  {doctest.Zip(good[2:]...), StatusUnreadable, "META-INF/container.xml"},
		"nospine.epub":      {replaced("OEBPS/content.opf", `<package><manifest/><spine/></package>`), StatusUnreadable, "no chapter"},
		"escape.epub":       {doctest.EPUB(doctest.Chapter{Name: "c.xhtml", Href: "../../outside.xhtml"}), StatusUnreadable, "not inside the archive"},
		"encrypted.epub":    {doctest.Zip(append(append([]doctest.Entry(nil), good...), doctest.Entry{Name: "META-INF/encryption.xml", Data: `<encryption><EncryptedData><EncryptionMethod Algorithm="http://www.w3.org/2001/04/xmlenc#aes128-cbc"/></EncryptedData></encryption>`})...), StatusUnreadable, "encrypted"},
		"cover.epub":        {doctest.EPUB(doctest.Chapter{Name: "c.xhtml", Body: `<img src="cover.jpg" alt=""/>`}), StatusNoText, "too little text: 0 letters"},
		"chapters.epub":     {replaced("OEBPS/content.opf", `<package><manifest><item id="a" href="c.xhtml" media-type="application/xhtml+xml"/></manifest><spine>`+strings.Repeat(`<itemref idref="a"/>`, extract.MaxEPUBChapters+1)+`</spine></package>`), StatusTooLarge, "chapters"},
		"entries.docx":      {manyEntriesArchive(extract.MaxArchiveEntries + 1), StatusTooLarge, "entries"},
		"headings.html":     {[]byte(strings.Repeat("<h2>heading</h2>", MaxChunksPerFile+1)), StatusTooLarge, "passages"},
		"paths.html":        {[]byte("<h1>" + strings.Repeat("𝔘", 300) + "</h1>" + strings.Repeat("<h2>"+strings.Repeat("𝔘", 300)+"</h2><p>text</p>", 12_000)), StatusTooLarge, "headings repeat"},
		"font-only.epub.md": {[]byte(note(2)), StatusOK, ""},
	}
	for name, c := range cases {
		writeBytes(t, dir, name, c.data)
	}
	before := snapshot(t, dir)
	ix := newIndexer(t, dir)
	sum := mustRun(t, ix)
	if sum.Total != len(cases)+1 || sum.Indexed != len(cases)+1 || sum.Files != 2 {
		t.Fatalf("summary %+v", sum)
	}
	pm := problemMap(sum)
	for name, c := range cases {
		p, reported := pm[name]
		if c.status == StatusOK {
			if reported {
				t.Errorf("%s is reported: %+v", name, p)
			}
			continue
		}
		if p.Status != c.status || !strings.Contains(p.Reason, c.reason) {
			t.Errorf("%s: %s %q; want %s with %q", name, p.Status, p.Reason, c.status, c.reason)
		}
		if p.Reason == "" || len(p.Reason) > 700 || strings.ContainsAny(p.Reason, "\n\r\x1b") {
			t.Errorf("%s: the reason is not one bounded line: %q", name, p.Reason)
		}
		// No reason of a file that has no pages speaks of pages.
		if strings.Contains(p.Reason, "page") {
			t.Errorf("%s: the reason speaks of pages: %q", name, p.Reason)
		}
		var n int
		if err := ix.Store.db.QueryRow(`SELECT count(*) FROM chunks WHERE path = ?`, name).Scan(&n); err != nil || n != 0 {
			t.Errorf("%s has %d passages", name, n)
		}
	}
	if after := snapshot(t, dir); !reflect.DeepEqual(before, after) {
		t.Fatal("the indexed folder changed")
	}
	// An unreadable file is read again by the next run; the others are not.
	sum = mustRun(t, ix)
	unreadable := 0
	for _, c := range cases {
		if c.status == StatusUnreadable {
			unreadable++
		}
	}
	if sum.Indexed != unreadable {
		t.Fatalf("second run read %d files, want the %d unreadable ones", sum.Indexed, unreadable)
	}
}

// manyEntriesArchive is a ZIP archive of n empty entries.
func manyEntriesArchive(n int) []byte {
	entries := make([]doctest.Entry, n)
	for i := range entries {
		entries[i] = doctest.Entry{Name: fmt.Sprintf("f%d", i), Stored: true}
	}
	return doctest.Zip(entries...)
}

// A book that only obfuscates its fonts is read.
func TestFontObfuscationDoesNotHideABook(t *testing.T) {
	dir := t.TempDir()
	entries := doctest.EPUBEntries(doctest.Chapter{Name: "c.xhtml", Body: "<p>A chapter with enough letters to pass the minimum text rule.</p>"})
	entries = append(entries, doctest.Entry{Name: "META-INF/encryption.xml", Data: `<encryption xmlns:enc="http://www.w3.org/2001/04/xmlenc#"><enc:EncryptedData><enc:EncryptionMethod Algorithm="http://www.idpf.org/2008/embedding"/><enc:CipherData><enc:CipherReference URI="OEBPS/font.otf"/></enc:CipherData></enc:EncryptedData></encryption>`})
	writeBytes(t, dir, "book.epub", doctest.Zip(entries...))
	ix := newIndexer(t, dir)
	if sum := mustRun(t, ix); sum.Files != 1 || len(sum.Problems) != 0 {
		t.Fatalf("summary %+v", sum)
	}
}

// A file that changes kind of content is read again, and its old passages go.
func TestDocumentIsReindexedWhenItChanges(t *testing.T) {
	dir := documentsFolder(t)
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	writeBytes(t, dir, "letter.docx", doctest.Paragraphs("A wholly rewritten letter about the semaphore tower on the hill."))
	sum := mustRun(t, ix)
	if sum.Indexed != 1 || sum.Unchanged != 4 {
		t.Fatalf("summary %+v", sum)
	}
	if got := paths(t, ix.Store, "mooring"); len(got) != 0 {
		t.Fatalf("the old text is still found: %v", got)
	}
	if got := paths(t, ix.Store, "semaphore"); !reflect.DeepEqual(got, []string{"letter.docx"}) {
		t.Fatalf("the new text: %v", got)
	}
	if err := os.Remove(filepath.Join(dir, "story.epub")); err != nil {
		t.Fatal(err)
	}
	if sum = mustRun(t, ix); sum.Removed != 1 {
		t.Fatalf("summary %+v", sum)
	}
	if got := paths(t, ix.Store, "lamplighter"); len(got) != 0 {
		t.Fatalf("the removed book is still found: %v", got)
	}
}

// The outline lists a file of a new kind with its kind and status and no
// sections.
func TestOutlineOfDocumentKinds(t *testing.T) {
	dir := documentsFolder(t)
	write(t, dir, "short.txt", "too short")
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	outline, err := ix.Store.Outline(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, f := range outline {
		got[f.Path] = fmt.Sprintf("%s %s pages=%d sections=%d", f.Kind, f.Status, f.Pages, len(f.Sections))
	}
	want := map[string]string{
		"note.md":          "markdown ok pages=0 sections=1",
		"timetable.txt":    "text ok pages=0 sections=0",
		"saved/guide.html": "html ok pages=0 sections=0",
		"letter.docx":      "docx ok pages=0 sections=0",
		"story.epub":       "epub ok pages=0 sections=0",
		"short.txt":        "text no_text pages=0 sections=0",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("outline\n got %v\nwant %v", got, want)
	}
}
