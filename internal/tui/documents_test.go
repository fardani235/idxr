package tui

import (
	"context"
	"crypto/rand"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/contents"
	"idxr/internal/conversation"
	"idxr/internal/extract"
	"idxr/internal/extract/doctest"
	"idxr/internal/index"
	"idxr/internal/search"
	"idxr/internal/settings"
)

// The documents of the new kinds that the tests of the source view cite.
const (
	docGuideHTML = `<!doctype html><html><head><meta charset="utf-8"><title>Guide page</title></head><body>
<p>This saved page is about the tide tables of the old harbour.</p>
<h1>Guide</h1><p>The guide explains how the keeper reads the tide tables.</p>
<h2>Install</h2><p>To install the lantern, climb the stairs and fasten the brackets carefully.</p>
<p>Then light the wick and close the shutter against the wind.</p>
<h2>Remove</h2><p>To remove the lantern, loosen the brackets and carry it down.</p></body></html>`
	docTimetable = "The ferry timetable for the winter season.\nDepartures leave the quay at seven and at nine.\n\nThe return crossing is at noon.\nThe last ferry waits for the mail coach.\n"
)

func docLetter() []byte {
	return doctest.DOCX(doctest.P("Dear harbour master, this letter concerns the mooring fees.") + `<w:p/>` +
		doctest.P("Small boats pay four crowns for a mooring.") + doctest.P("Large boats pay nine crowns for a mooring.") +
		doctest.P("Yours faithfully, the keeper of the northern light."))
}

func docStory() []byte {
	return doctest.EPUB(
		doctest.Chapter{Name: "title.xhtml", Body: "<h1>The Lamplighter</h1>"},
		doctest.Chapter{Name: "blank.xhtml", Body: ""},
		doctest.Chapter{Name: "c1.xhtml", Body: "<h2>Dusk</h2><p>The lamplighter walked the quay at dusk with his long pole.</p><p>He lit each lantern in turn.</p>"},
		doctest.Chapter{Name: "c2.xhtml", Body: "<h2>Dawn</h2><p>At dawn he snuffed every lantern along the breakwater again.</p>"},
	)
}

// docBench is a folder of documents with its index, for the functions that
// build a source view.
type docBench struct {
	t     *testing.T
	dir   string
	root  *os.Root
	store *index.Store
}

func newDocBench(t *testing.T, files map[string][]byte) *docBench {
	t.Helper()
	b := &docBench{t: t, dir: t.TempDir()}
	for rel, data := range files {
		b.write(rel, data)
	}
	root, err := os.OpenRoot(b.dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	b.root = root
	store, err := index.Open(filepath.Join(t.TempDir(), "index.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	b.store = store
	b.index()
	return b
}

func standardDocs() map[string][]byte {
	return map[string][]byte{
		"saved/guide.html": []byte(docGuideHTML),
		"timetable.txt":    []byte(docTimetable),
		"letter.docx":      docLetter(),
		"story.epub":       docStory(),
	}
}

func (b *docBench) write(rel string, data []byte) {
	b.t.Helper()
	p := filepath.Join(b.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		b.t.Fatal(err)
	}
	if err := os.WriteFile(p, data, 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *docBench) index() {
	b.t.Helper()
	ix := &index.Indexer{Store: b.store, Root: b.root, RootPath: b.dir, Settings: settings.Default(), OCR: extract.NoOCR()}
	sum, err := ix.Run(context.Background())
	if err != nil || len(sum.Problems) != 0 {
		b.t.Fatalf("index: %+v, %v", sum, err)
	}
}

// hit is the first passage the words find in the file.
func (b *docBench) hit(path, words string) search.Hit {
	b.t.Helper()
	hits, err := b.store.SearchKeywordFiltered(context.Background(), words, 5, index.Filter{Files: []string{path}})
	if err != nil || len(hits) == 0 {
		b.t.Fatalf("%q found nothing in %s: %v", words, path, err)
	}
	return search.Hit{Hit: hits[0]}
}

func (b *docBench) source(h search.Hit) sourceData {
	return buildSource(context.Background(), b.root, extract.PDFExtractor{}, nil, h, 1)
}

func numbers(d sourceDoc) (all, marked []int) {
	for _, l := range d.lines {
		all = append(all, l.num)
		if l.marked {
			marked = append(marked, l.num)
		}
	}
	return all, marked
}

// document-formats "Document source views": a citation of each kind opens
// its canonical text with the cited passage marked.
func TestDocumentCitationsOpenTheirCanonicalText(t *testing.T) {
	b := newDocBench(t, standardDocs())

	t.Run("text", func(t *testing.T) {
		h := b.hit("timetable.txt", "timetable")
		d := b.source(h)
		all, marked := docText(d.indexed)
		if d.stale || all != strings.TrimSuffix(docTimetable, "\n") || marked != all || len(d.indexed.banner) != 0 {
			t.Fatalf("source %+v", d)
		}
		if nums, _ := numbers(d.indexed); !reflect.DeepEqual(nums, []int{1, 2, 3, 4, 5}) {
			t.Fatalf("line numbers %v", nums)
		}
	})
	t.Run("html", func(t *testing.T) {
		h := b.hit("saved/guide.html", "wick")
		d := b.source(h)
		all, marked := docText(d.indexed)
		if d.stale || len(d.indexed.banner) != 0 {
			t.Fatalf("source %+v", d)
		}
		// The canonical text, not the HTML: no tags, and no line numbers
		// that a reader could take for lines of the file.
		if strings.Contains(all, "<") || !strings.Contains(all, "This saved page is about the tide tables") {
			t.Fatalf("text %q", all)
		}
		if nums, _ := numbers(d.indexed); !reflect.DeepEqual(nums, make([]int, len(nums))) {
			t.Fatalf("the canonical text has line numbers %v", nums)
		}
		if marked != "Install\n\nTo install the lantern, climb the stairs and fasten the brackets carefully.\n\nThen light the wick and close the shutter against the wind." {
			t.Fatalf("marked %q", marked)
		}
		// The view opens at the heading of the section.
		if got := d.indexed.lines[d.indexed.section].text; got != "Install" || d.indexed.first != d.indexed.section {
			t.Fatalf("section at %q, first at %d, section at %d", got, d.indexed.first, d.indexed.section)
		}
	})
	t.Run("docx", func(t *testing.T) {
		h := b.hit("letter.docx", "nine")
		d := b.source(h)
		all, marked := docText(d.indexed)
		if d.stale || len(d.indexed.banner) != 0 || marked != "Large boats pay nine crowns for a mooring." {
			t.Fatalf("marked %q, %+v", marked, d)
		}
		if !strings.HasPrefix(all, "Dear harbour master") {
			t.Fatalf("text %q", all)
		}
		// The numbers are paragraph numbers: the empty second paragraph
		// keeps its number.
		nums, markedNums := numbers(d.indexed)
		if !reflect.DeepEqual(nums, []int{1, 2, 3, 4, 5}) || !reflect.DeepEqual(markedNums, []int{4}) {
			t.Fatalf("numbers %v, marked %v", nums, markedNums)
		}
	})
	t.Run("epub", func(t *testing.T) {
		h := b.hit("story.epub", "lit")
		d := b.source(h)
		all, marked := docText(d.indexed)
		if d.stale || len(d.indexed.banner) != 0 {
			t.Fatalf("source %+v", d)
		}
		// The chapter and nothing of the others.
		if all != "Dusk\n\nThe lamplighter walked the quay at dusk with his long pole.\n\nHe lit each lantern in turn." || marked != all {
			t.Fatalf("chapter %q, marked %q", all, marked)
		}
		if h.Page != 3 || d.indexed.section != 0 {
			t.Fatalf("chapter %d, section %d", h.Page, d.indexed.section)
		}
	})
}

// The title names the locator of the kind once: a heading the locator
// already names is not named a second time.
func TestDocumentSourceHeader(t *testing.T) {
	b := newDocBench(t, standardDocs())
	header := func(h search.Hit, v sourceView) string {
		v.hit, v.number = h, 2
		return v.header(120)
	}
	for _, c := range []struct {
		path, words, want string
	}{
		{"timetable.txt", "timetable", "timetable.txt · lines 1–5 · citation [2]"},
		{"saved/guide.html", "wick", "saved/guide.html · Guide / Install, characters 128-272 · citation [2]"},
		{"saved/guide.html", "saved", "saved/guide.html · document, characters 1-60 · citation [2]"},
		{"letter.docx", "nine", "letter.docx · paragraph 4, characters 105-146 · citation [2]"},
		{"story.epub", "snuffed", "story.epub · chapter 4, characters 1-66 · citation [2]"},
	} {
		h := b.hit(c.path, c.words)
		if got := header(h, sourceView{}); got != c.want {
			t.Errorf("%s: header %q, want %q", c.path, got, c.want)
		}
	}
	// The heading of an HTML passage is in the title once, however wide.
	h := b.hit("saved/guide.html", "wick")
	if got := header(h, sourceView{}); strings.Count(got, "Guide / Install") != 1 {
		t.Fatalf("header %q", got)
	}
	// A narrow title keeps the character range and the citation number,
	// and shortens the heading.
	h.HeadingPath = "A very long heading path / that goes on and on / for the whole width of a terminal / and further"
	h.SectionHeading = h.HeadingPath
	v := sourceView{hit: h, number: 2}
	got := v.header(78)
	if width(got) > 78 || !strings.Contains(got, ", characters 128-272 · citation [2]") || !strings.Contains(got, "…") {
		t.Fatalf("narrow header %q (%d wide)", got, width(got))
	}
	// A contents entry names the chapter of a book, and nothing for a file
	// opened at its top.
	for kind, want := range map[string]string{"text": "f", "html": "f", "docx": "f", "epub": "f · chapter 1"} {
		var hit search.Hit
		hit.Path, hit.Kind, hit.FirstLine, hit.LastLine = "f", kind, 1, 0
		if kind == "epub" {
			hit.Page = 1
		}
		v := sourceView{hit: hit, contents: true}
		if got := v.header(80); got != want {
			t.Errorf("contents %s: header %q, want %q", kind, got, want)
		}
	}
}

// document-formats "A changed document is stale": the passage is shown as
// it was indexed, and the current text is offered separately.
func TestChangedDocumentIsStale(t *testing.T) {
	b := newDocBench(t, standardDocs())
	hits := map[string]search.Hit{
		"timetable.txt":    b.hit("timetable.txt", "timetable"),
		"saved/guide.html": b.hit("saved/guide.html", "wick"),
		"letter.docx":      b.hit("letter.docx", "nine"),
		"story.epub":       b.hit("story.epub", "snuffed"),
	}
	// Each file gets new text in front of the cited passage, which moves.
	b.write("timetable.txt", []byte("A new first line.\n"+docTimetable))
	b.write("saved/guide.html", []byte(strings.Replace(docGuideHTML, "<h1>Guide</h1>", "<p>A new paragraph in front.</p><h1>Guide</h1>", 1)))
	b.write("letter.docx", doctest.DOCX(doctest.P("A new opening paragraph.")+doctest.P("Large boats pay nine crowns for a mooring.")))
	b.write("story.epub", doctest.EPUB(
		doctest.Chapter{Name: "c0.xhtml", Body: "<p>A new first chapter.</p>"}, doctest.Chapter{Name: "c1.xhtml", Body: "<p>x</p>"},
		doctest.Chapter{Name: "c2.xhtml", Body: "<p>y</p>"},
		doctest.Chapter{Name: "c3.xhtml", Body: "<p>New text.</p><h2>Dawn</h2><p>At dawn he snuffed every lantern along the breakwater again.</p>"}))
	for path, h := range hits {
		d := b.source(h)
		if !d.stale || d.current == nil {
			t.Errorf("%s: not stale: %+v", path, d)
			continue
		}
		if _, marked := docText(d.indexed); marked != strings.TrimSuffix(h.Text, "\n") {
			t.Errorf("%s: the indexed passage is %q", path, marked)
		}
		if banner := strings.Join(d.indexed.banner, " "); !strings.Contains(banner, "changed since it was indexed") {
			t.Errorf("%s: banner %q", path, banner)
		}
		// The current text is the new text, and nothing is marked as the
		// citation unless the passage is still there word for word.
		all, marked := docText(*d.current)
		if !strings.Contains(all, "new") && !strings.Contains(all, "New") {
			t.Errorf("%s: the current text is not the new text: %q", path, all)
		}
		banner := strings.Join(d.current.banner, " ")
		switch path {
		case "letter.docx":
			if marked != "Large boats pay nine crowns for a mooring." || !strings.Contains(banner, "now at paragraphs 2–2") {
				t.Errorf("%s: marked %q, banner %q", path, marked, banner)
			}
		case "timetable.txt":
			if !strings.Contains(banner, "now at lines 2–6") {
				t.Errorf("%s: banner %q", path, banner)
			}
		case "saved/guide.html":
			if !strings.Contains(banner, "file changed since it was indexed") || !strings.Contains(marked, "wick") {
				t.Errorf("%s: marked %q, banner %q", path, marked, banner)
			}
		case "story.epub":
			if !strings.Contains(banner, "Current text of chapter 4") || !strings.Contains(marked, "snuffed") {
				t.Errorf("%s: marked %q, banner %q", path, marked, banner)
			}
		}
	}

	// A file that is gone, or is no longer a document of its kind, is
	// stale too, and says so.
	b.write("letter.docx", []byte("no longer an archive, just some text of a length"))
	d := b.source(hits["letter.docx"])
	if !d.stale || d.current == nil || !strings.Contains(strings.Join(d.current.banner, " "), "cannot be extracted") {
		t.Fatalf("a broken archive: %+v", d)
	}
	os.Remove(filepath.Join(b.dir, "story.epub"))
	d = b.source(hits["story.epub"])
	if !d.stale || !strings.Contains(strings.Join(d.indexed.banner, " "), "can no longer be read") {
		t.Fatalf("a missing file: %+v", d)
	}
}

// document-formats "A stored citation of a new format": the file is read
// again and opens at the stored line, heading, paragraph, or chapter. A
// stored citation holds no character range and no passage, so nothing is
// claimed to be the passage and nothing is compared.
func TestStoredDocumentCitationsOpenTheirPlace(t *testing.T) {
	b := newDocBench(t, standardDocs())
	stored := func(c conversation.Citation) sourceDoc {
		d := buildStoredSource(context.Background(), b.root, extract.PDFExtractor{}, nil, c.Hit(), 1)
		if d.stale || d.current != nil || len(d.indexed.banner) == 0 || d.indexed.banner[0] != storedBanner {
			t.Fatalf("%s: %+v", c.Path, d)
		}
		return d.indexed
	}
	// The citations as a conversation stores them: built from a hit.
	cite := func(path, words string) conversation.Citation {
		h := b.hit(path, words)
		return conversation.Citation{Number: 1, Path: h.Path, Kind: h.Kind, FirstLine: h.FirstLine, LastLine: h.LastLine, Page: h.Page, Heading: h.HeadingPath}
	}

	doc := stored(cite("timetable.txt", "timetable"))
	if _, marked := numbers(doc); !reflect.DeepEqual(marked, []int{1, 2, 3, 4, 5}) {
		t.Fatalf("text: marked %v", marked)
	}

	c := cite("saved/guide.html", "wick")
	if c.Locator() != "Guide / Install" {
		t.Fatalf("stored html locator %q", c.Locator())
	}
	doc = stored(c)
	if _, marked := docText(doc); marked != "" || doc.lines[doc.first].text != "Install" || len(doc.banner) != 1 {
		t.Fatalf("html: marked %q, opens at %q, banner %q", marked, doc.lines[doc.first].text, doc.banner)
	}
	// A heading that is no longer there: the top, and a notice.
	c.Heading = "Guide / Dismantle"
	doc = stored(c)
	if doc.first != 0 || len(doc.banner) != 2 || !strings.Contains(doc.banner[1], "heading is no longer in the file") {
		t.Fatalf("a missing heading: first %d, banner %q", doc.first, doc.banner)
	}
	// No heading: the top, with no notice.
	c.Heading = ""
	if doc = stored(c); doc.first != 0 || len(doc.banner) != 1 {
		t.Fatalf("no heading: first %d, banner %q", doc.first, doc.banner)
	}

	c = cite("letter.docx", "nine")
	if c.Locator() != "paragraph 4" {
		t.Fatalf("stored docx locator %q", c.Locator())
	}
	doc = stored(c)
	if _, marked := numbers(doc); !reflect.DeepEqual(marked, []int{4}) {
		t.Fatalf("docx: marked %v", marked)
	}
	c.FirstLine, c.LastLine = 40, 40
	if doc = stored(c); len(doc.banner) != 2 || !strings.Contains(doc.banner[1], "shorter now than the cited paragraphs") {
		t.Fatalf("a paragraph past the end: %q", doc.banner)
	}

	c = cite("story.epub", "snuffed")
	if c.Locator() != "chapter 4" {
		t.Fatalf("stored epub locator %q", c.Locator())
	}
	doc = stored(c)
	if all, marked := docText(doc); marked != "" || !strings.HasPrefix(all, "Dawn") {
		t.Fatalf("epub: text %q, marked %q", all, marked)
	}
	c.Page = 9
	d := buildStoredSource(context.Background(), b.root, extract.PDFExtractor{}, nil, c.Hit(), 1)
	if len(d.indexed.lines) != 0 || !strings.Contains(strings.Join(d.indexed.banner, " "), "no chapter 9") {
		t.Fatalf("a chapter past the end: %+v", d.indexed)
	}
}

// A citation stored before kinds were told apart has no kind: one with a
// page opens as a PDF page, and one without as lines of a text file.
func TestStoredCitationWithoutAKind(t *testing.T) {
	for _, c := range []struct {
		hit  search.Hit
		want extract.Kind
	}{
		{search.Hit{Hit: index.Hit{Page: 3}}, extract.KindPDF},
		{search.Hit{Hit: index.Hit{FirstLine: 3, LastLine: 9}}, extract.KindMarkdown},
		{search.Hit{Hit: index.Hit{Kind: "spreadsheet", Page: 2}}, extract.KindPDF},
		{search.Hit{Hit: index.Hit{Kind: "epub", Page: 2}}, extract.KindEPUB},
		{search.Hit{Hit: index.Hit{Kind: "docx", FirstLine: 2, LastLine: 2}}, extract.KindDOCX},
		{search.Hit{Hit: index.Hit{Kind: "markdown", Page: 2}}, extract.KindMarkdown},
	} {
		if got := sourceKind(c.hit); got != c.want {
			t.Errorf("%+v is shown as %s, want %s", c.hit.Hit, got, c.want)
		}
	}
	b := newDocBench(t, map[string][]byte{"note.md": []byte("# Note\n\nA note with enough letters to pass the minimum text rule.\n\nMore text.\n")})
	old := conversation.Citation{Path: "note.md", FirstLine: 3, LastLine: 3}
	d := buildStoredSource(context.Background(), b.root, extract.PDFExtractor{}, nil, old.Hit(), 1)
	if _, marked := numbers(d.indexed); !reflect.DeepEqual(marked, []int{3}) || old.Locator() != "line 3" {
		t.Fatalf("marked %v, locator %q", marked, old.Locator())
	}
}

// document-formats "A large document opens": the source view reads a file
// with the limit of its kind, not the limit of a Markdown file.
func TestLargeArchivesOpenInTheSourceView(t *testing.T) {
	if testing.Short() {
		t.Skip("writes archives above 16 MiB")
	}
	// Bytes that do not compress, so the archives stay large.
	media := make([]byte, extract.MaxMarkdownBytes+(1<<20))
	if _, err := rand.Read(media); err != nil {
		t.Fatal(err)
	}
	docx := doctest.Zip(
		doctest.Entry{Name: "word/document.xml", Data: doctest.DocumentXML(doctest.P("A short letter beside a very large picture of the harbour."))},
		doctest.Entry{Name: "word/media/image1.png", Data: string(media), Stored: true})
	entries := doctest.EPUBEntries(doctest.Chapter{Name: "c.xhtml", Body: "<p>A short chapter beside a very large picture of the harbour.</p>"})
	epub := doctest.Zip(append(entries, doctest.Entry{Name: "OEBPS/cover.png", Data: string(media), Stored: true})...)
	if len(docx) <= extract.MaxMarkdownBytes || len(epub) <= extract.MaxMarkdownBytes {
		t.Fatalf("the fixtures are %d and %d bytes", len(docx), len(epub))
	}
	b := newDocBench(t, map[string][]byte{"big.docx": docx, "big.epub": epub})
	for _, path := range []string{"big.docx", "big.epub"} {
		h := b.hit(path, "picture")
		d := b.source(h)
		if _, marked := docText(d.indexed); d.stale || len(d.indexed.banner) != 0 || !strings.Contains(marked, "very large picture") {
			t.Errorf("%s: %+v", path, d)
		}
		stored := conversation.Citation{Path: h.Path, Kind: h.Kind, FirstLine: h.FirstLine, LastLine: h.LastLine, Page: h.Page}
		sd := buildStoredSource(context.Background(), b.root, extract.PDFExtractor{}, nil, stored.Hit(), 1)
		if all, _ := docText(sd.indexed); !strings.Contains(all, "very large picture") {
			t.Errorf("%s as a stored citation: %+v", path, sd.indexed)
		}
		var top search.Hit
		top.Path, top.Kind, top.FirstLine, top.Page = h.Path, h.Kind, 1, h.Page
		cd := buildContentsSource(context.Background(), b.root, extract.PDFExtractor{}, nil, top, 1)
		if all, _ := docText(cd.indexed); !strings.Contains(all, "very large picture") || len(cd.indexed.banner) != 0 {
			t.Errorf("%s from the contents: %+v", path, cd.indexed)
		}
	}
}

// The editor opens a text file at its line, and an HTML, DOCX, or EPUB file
// at its top: a paragraph or a chapter number is not a line of the file.
func TestEditorArgsWithoutALine(t *testing.T) {
	env := func(editor string) func(string) string {
		return func(k string) string { return map[string]string{"EDITOR": editor}[k] }
	}
	const path = "/home/me/notes/saved page.html"
	if got, want := editorArgsTop(env("vim -u NONE"), path), []string{"vim", "-u", "NONE", path}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got, want := editorArgsTop(env("code"), path), []string{"code", path}; !reflect.DeepEqual(got, want) {
		t.Fatalf("got %q, want %q", got, want)
	}
	if got := editorArgsTop(env(""), path); got != nil {
		t.Fatalf("got %q", got)
	}
	if got := editorArgsTop(nil, path); got != nil {
		t.Fatalf("got %q", got)
	}
	// The editor's own arguments are not changed by the call.
	args := editorArgs(env("vim -u NONE"), path, 7)
	if want := []string{"vim", "-u", "NONE", "+7", path}; !reflect.DeepEqual(args, want) {
		t.Fatalf("got %q", args)
	}
}

// documentsChat is a chat over the fixture notes and the documents of the
// new kinds, with no model.
func documentsChat(t *testing.T, width, height int) (*world, *harness) {
	t.Helper()
	needPdftotext(t)
	w := newWorld(t)
	for rel, data := range standardDocs() {
		w.write(rel, string(data))
	}
	w.configure(nil)
	h := w.start(width, height)
	h.untilChat()
	return w, h
}

// cited-chat "A new-format citation names its locator" and "The source view
// opens the editor": in the chat, the rail shows the locator of the kind,
// the source view opens the canonical text, and the edit key opens the file
// at its top.
func TestDocumentCitationsInTheChat(t *testing.T) {
	w, h := documentsChat(t, 100, 30)
	w.environ["EDITOR"] = "/opt/fake/edit"
	runs := h.recordEditor(nil)
	for _, c := range []struct {
		question, path, rail, title, shown string
		args                               []string
	}{
		{"kind:html wick shutter", "saved/guide.html", "saved/guide.html  Guide / Install, characters 128-272",
			"saved/guide.html · Guide / Install, characters 128-272 · citation [1]", "Then light the wick", []string{"/opt/fake/edit", "saved/guide.html"}},
		{"kind:docx nine crowns", "letter.docx", "letter.docx  paragraph 4, characters 105-146",
			"letter.docx · paragraph 4, characters 105-146 · citation [1]", "4 │ Large boats pay nine crowns", []string{"/opt/fake/edit", "letter.docx"}},
		{"kind:epub snuffed", "story.epub", "story.epub  chapter 4, characters 1-66",
			"story.epub · chapter 4, characters 1-66 · citation [1]", "At dawn he snuffed every lantern", []string{"/opt/fake/edit", "story.epub"}},
		{"kind:txt mail coach", "timetable.txt", "timetable.txt  lines 1–5",
			"timetable.txt · lines 1–5 · citation [1]", "5 │ The last ferry waits", []string{"/opt/fake/edit", "+1", "timetable.txt"}},
	} {
		ex := h.ask(c.question)
		if len(ex.hits) == 0 || ex.hits[0].Path != c.path {
			t.Fatalf("%q: hits %v", c.question, hitSummary(ex))
		}
		if s := h.screen(); !strings.Contains(s, "[1] "+c.rail) {
			t.Fatalf("%q: the rail lacks %q:\n%s", c.question, c.rail, s)
		}
		h.keys("tab")
		h.openSourceView()
		s := h.screen()
		if title := strings.TrimSpace(strings.SplitN(s, "\n", 2)[0]); title != c.title {
			t.Fatalf("%q: title %q, want %q", c.question, title, c.title)
		}
		if !strings.Contains(s, c.shown) {
			t.Fatalf("%q: the view lacks %q:\n%s", c.question, c.shown, s)
		}
		before := len(*runs)
		h.keys("e")
		h.until("the editor to exit", func() bool { return len(*runs) == before+1 && !h.app.src.loading })
		want := append([]string(nil), c.args...)
		want[len(want)-1] = filepath.Join(h.app.rootPath, filepath.FromSlash(c.path))
		if got := (*runs)[before]; !reflect.DeepEqual(got, want) {
			t.Fatalf("%q: the editor ran %q, want %q", c.question, got, want)
		}
		if h.app.screen != scrSource || h.app.flash != "" {
			t.Fatalf("%q: after the editor: screen %v, flash %q", c.question, h.app.screen, h.app.flash)
		}
		// Out of the source view, and out of the sources to the question.
		h.keys("esc", "esc")
		if h.app.screen != scrChat || h.app.focus != focusInput {
			t.Fatalf("%q: screen %v, focus %v", c.question, h.app.screen, h.app.focus)
		}
	}
}

// cited-chat "Rail fits a narrow terminal": a locator that names a long
// heading is shortened in its heading, and the number, the path, and the
// character range stay.
func TestRailShortensALongHeading(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	long := "An unusually long heading about the keeping of lanterns in winter, their wicks, their oil, and their shutters"
	w.write("saved/long.html", "<h1>"+long+"</h1><h2>"+long+"</h2><p>The zephyrword passage sits under two very long headings in this page.</p>")
	w.configure(nil)
	h := w.start(80, 30)
	h.untilChat()
	ex := h.ask("zephyrword")
	if len(ex.hits) == 0 || len(ex.hits[0].HeadingPath) < 200 {
		t.Fatalf("hits %v", hitSummary(ex))
	}
	var rail string
	for _, line := range strings.Split(h.screen(), "\n") {
		if strings.Contains(line, "[1] ") && strings.Contains(line, "long.html") {
			rail = line
		}
		if width(line) > 80 {
			t.Fatalf("a line is %d wide: %q", width(line), line)
		}
	}
	if rail == "" || !strings.Contains(rail, "[1] saved/long.html") || !strings.Contains(rail, "…") ||
		!strings.HasSuffix(strings.TrimRight(rail, " "), ", characters "+itoa(ex.hits[0].CharStart+1)+"-"+itoa(ex.hits[0].CharEnd)) {
		t.Fatalf("rail %q", rail)
	}
}

// A heading of an HTML file is text from a file. In the rail, in the title
// of the source view, and in a bookmark it is shown as one clean line.
func TestHostileHTMLHeadingCannotDriveTheTerminal(t *testing.T) {
	needPdftotext(t)
	w := newWorld(t)
	w.write("evil.html", "<h1>Totals &#27;[2J&#27;]0;owned&#7; &#x202e;gnp.exe &#155;31m</h1><p>The quokkaword passage sits under a heading built to drive a terminal.</p>")
	w.configure(nil)
	h := w.start(100, 30)
	h.untilChat()
	ex := h.ask("quokkaword")
	if len(ex.hits) == 0 || !strings.Contains(ex.hits[0].HeadingPath, "\x1b") {
		t.Fatalf("the heading lost its control characters before the test could show them: %q", hitSummary(ex))
	}
	assertNoTerminalControl(t, "the rail", h.raw())
	h.keys("tab")
	h.openSourceView()
	assertNoTerminalControl(t, "the source view", h.raw())
	if !strings.Contains(h.screen(), "Totals") {
		t.Fatalf("the title lost the heading:\n%s", h.screen())
	}
	loc := ex.hits[0].Locator()
	if strings.ContainsAny(loc, "\x1b\x07\u009b\u202e\n") {
		t.Fatalf("locator %q", loc)
	}
	stored := conversation.Citation{Number: 1, Path: "evil.html", Kind: "html", Heading: ex.hits[0].HeadingPath}
	row := bookmarkRow(conversation.Bookmark{Citation: 1, Source: stored, Question: "q"})
	if strings.ContainsAny(row, "\x1b\x07\u009b\u202e\n") {
		t.Fatalf("bookmark row %q", row)
	}
}

// corpus-contents "Counts", "A document opens at its top", and "An EPUB
// opens its first chapter".
func TestContentsShowsAndOpensDocuments(t *testing.T) {
	w, h := documentsChat(t, 100, 30)
	w.write("short.txt", "too short")
	h.keys("ctrl+r")
	h.untilChat()
	h.openContents()
	s := h.screen()
	for _, want := range []string{
		"  ▸ saved/  1 file, 0 sections", "    letter.docx  document", "    story.epub  document",
		"    timetable.txt  document", "    short.txt  no text", "    paper.pdf  3 pages", "  ▸ pricing.md  4 sections",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("the screen lacks %q:\n%s", want, s)
		}
	}
	file := func(path, kind string) *contents.Node {
		return &contents.Node{Type: contents.File, Name: filepath.Base(path), Path: path, Kind: kind, Status: index.StatusOK}
	}
	for _, c := range []struct {
		node         *contents.Node
		title, shown string
		numbered     bool
	}{
		{file("timetable.txt", "text"), "timetable.txt", "1 │ The ferry timetable", true},
		{file("saved/guide.html", "html"), "saved/guide.html", "This saved page is about the tide tables", false},
		{file("letter.docx", "docx"), "letter.docx", "1 │ Dear harbour master", true},
		{file("story.epub", "epub"), "story.epub · chapter 1", "The Lamplighter", false},
	} {
		h.run(h.app.openContentsSource(c.node))
		h.untilSource()
		s := h.screen()
		if title := strings.TrimSpace(strings.SplitN(s, "\n", 2)[0]); title != c.title {
			t.Errorf("%s: title %q, want %q", c.node.Path, title, c.title)
		}
		doc := h.app.src.doc()
		if !strings.Contains(s, c.shown) || len(doc.banner) != 0 || h.app.src.offset != 0 {
			t.Errorf("%s: banner %q, offset %d:\n%s", c.node.Path, doc.banner, h.app.src.offset, s)
		}
		for _, l := range doc.lines {
			if l.marked || (l.num > 0) != c.numbered {
				t.Errorf("%s: line %d marked=%v", c.node.Path, l.num, l.marked)
				break
			}
		}
		// Not a citation: no number, and no copy action.
		if strings.Contains(s, "citation [") || strings.Contains(h.lastLines(1)[0], "y copy") {
			t.Errorf("%s: the view offers citation actions:\n%s", c.node.Path, s)
		}
		h.keys("esc")
		if h.app.screen != scrContents {
			t.Fatalf("esc returned to %v", h.app.screen)
		}
	}
	// A file with no text says its status and opens nothing.
	short := file("short.txt", "text")
	short.Status = index.StatusNoText
	if cmd := h.app.openContentsSource(short); cmd != nil || h.app.screen != scrContents || !strings.Contains(h.app.flash, "no text") {
		t.Fatalf("a file with no text: screen %v, flash %q", h.app.screen, h.app.flash)
	}
}
