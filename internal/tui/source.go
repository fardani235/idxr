package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/chunk"
	"idxr/internal/extract"
	"idxr/internal/index"
	locate "idxr/internal/locator"
	"idxr/internal/safetext"
	"idxr/internal/search"
)

// srcLine is one line of the source view. num is the line number in the
// file, or 0 when there is none to show (a PDF page has no line numbers).
type srcLine struct {
	num    int
	text   string
	marked bool
}

// sourceDoc is one way of showing a cited passage: the file as it is, or the
// passage as it was indexed.
type sourceDoc struct {
	lines  []srcLine
	banner []string // why this is not simply the file, when it is not
	first  int      // index of the first marked line, or 0
	// section is the index of the first line of the section the passage sits
	// in: its heading in a Markdown file, the top of the page in a PDF. The
	// view opens there only when it is before first; a document that does
	// not know its section leaves it at first, or at 0 with first, and the
	// view then opens at the passage.
	section int
}

// sourceData is what loading a citation produces.
type sourceData struct {
	id      int
	stale   bool       // the file changed since it was indexed
	indexed sourceDoc  // shown first: never shifted lines
	current *sourceDoc // the file as it is now; only set when stale
}

// sourceView is the full-screen view of one citation.
type sourceView struct {
	id      int
	hit     search.Hit
	number  int
	loading bool
	data    sourceData
	current bool // showing the current file text of a stale citation
	offset  int
	// stored says the citation is of a stored conversation: the hit names
	// the place of the source and holds no passage text, so the file is
	// shown as it is now.
	stored bool
	// contents says the view was opened from the contents screen: the hit
	// names a file and a section of the index, not a citation. The file is
	// shown as it is now, with no citation number and no citation actions.
	contents bool
	// related says the view was opened from a row of the related screen: the
	// hit is a passage of the index, with its text, and not a citation. The
	// file is shown as a citation's is, with no citation number and no
	// citation actions.
	related bool
	// from is the screen esc returns to.
	from screen
}

func (v *sourceView) doc() *sourceDoc {
	if v.current && v.data.current != nil {
		return v.data.current
	}
	return &v.data.indexed
}

// setData shows what loading the citation produced, in a view of w by h, and
// positions it at the cited passage.
func (v *sourceView) setData(d sourceData, w, h int) {
	v.data, v.loading, v.current = d, false, false
	v.toMark(w, h)
}

// The lines kept above where the view opens, for context, and the lines of
// the passage that must be on screen for the view to open at its section.
const (
	sourceContextLines = 2
	sourcePassageLines = 3
)

// toMark positions the view, of w by h, at the cited passage. The view opens
// at the section the passage sits in, so the heading the passage belongs
// under is on screen above it. When the passage starts too far into its
// section to be on screen from there, the view opens at the passage instead,
// with two lines of context above it, and without them when they alone
// would fill the screen. The marked lines are so always visible, and the
// whole file stays above and below to scroll through.
//
// What fits is counted in rows of the screen, not in lines of the file: a
// long line takes several rows, and a section of a few long paragraphs is
// taller than its line numbers say.
func (v *sourceView) toMark(w, h int) {
	doc := v.doc()
	open := func(line int) int { return max(line-sourceContextLines, 0) }
	body := v.bodyHeight(w, h)
	// The passage is on screen when its first lines end within the body.
	until := min(doc.first+sourcePassageLines, len(doc.lines))
	candidates := []int{open(doc.first), doc.first}
	if doc.section >= 0 && doc.section < doc.first {
		candidates = append([]int{open(doc.section)}, candidates...)
	}
	v.offset = max(min(doc.first, len(doc.lines)-1), 0)
	bodyW := max(1, w-1)
	for _, at := range candidates {
		if v.rows(at, until, bodyW, body) <= body {
			v.offset = at
			return
		}
	}
}

// rows is the number of screen rows the lines [from, to) of the document
// take in a view w wide, counted up to limit and no further: a caller only
// needs to know whether they fit.
func (v *sourceView) rows(from, to, w, limit int) int {
	doc := v.doc()
	textW := v.textWidth(w)
	n := 0
	for i := max(from, 0); i < to && i < len(doc.lines) && n <= limit; i++ {
		n += len(wrap(safetext.Display(doc.lines[i].text), textW))
	}
	return n
}

// numberWidth is the width of the line number column, and 0 for a document
// without line numbers; textWidth is what a view w wide leaves for the text.
func (v *sourceView) numberWidth() int {
	doc := v.doc()
	if n := len(doc.lines); n > 0 && doc.lines[n-1].num > 0 {
		return len(itoa(doc.lines[n-1].num))
	}
	return 0
}

func (v *sourceView) textWidth(w int) int {
	return max(w-2-v.numberWidth()-3, 8)
}

// bodyHeight is the number of lines the view of w by h has for the text:
// what the title, the banners, the two rules, and the footer leave.
func (v *sourceView) bodyHeight(w, h int) int {
	used := 1 // the title
	for _, b := range v.doc().banner {
		used += len(wrap(b, w-4))
	}
	used++ // the rule under the title
	return max(h-used-2, 1)
}

// heading is the heading path of the section the passage sits in, as the
// title names it. A passage that names no section has its own heading path,
// which is the same thing. A PDF page, a paragraph of a Word document, and
// a chapter of an EPUB have no heading. It is not named for a
// stale citation: the file changed, and the view shows the passage as it was
// indexed, not the section.
func (v *sourceView) heading() string {
	if v.data.stale {
		return ""
	}
	if v.hit.HasSection() {
		return v.hit.SectionHeading
	}
	return v.hit.HeadingPath
}

func (v *sourceView) scroll(n int) {
	max := len(v.doc().lines) - 1
	v.offset += n
	if v.offset > max {
		v.offset = max
	}
	if v.offset < 0 {
		v.offset = 0
	}
}

// barState is the source body's thumb: its top row and length. A zero thumb
// means the file fits.
func (v *sourceView) barState(body int) scrollBar {
	total := len(v.doc().lines)
	if v.loading || total <= body {
		return scrollBar{}
	}
	thumb := max(1, body*body/total)
	if thumb > body {
		thumb = body
	}
	pos := v.offset * (body - thumb) / max(1, total-body)
	if pos > body-thumb {
		pos = body - thumb
	}
	if pos < 0 {
		pos = 0
	}
	return scrollBar{pos, thumb}
}

// scrollbar is the right-hand column of the source body.
func (v *sourceView) scrollbar(th theme, body int) []string {
	bars := make([]string, body)
	b := v.barState(body)
	for i := range bars {
		switch {
		case b.thumb == 0:
			bars[i] = " "
		case i >= b.pos && i < b.pos+b.thumb:
			bars[i] = th.accent.Render("█")
		default:
			bars[i] = th.dim.Render("│")
		}
	}
	return bars
}

// bodyTop is the first row of the source body: the title, the banners, and
// the rule above it.
func (v *sourceView) bodyTop(w int) int {
	n := 1 // the title
	for _, b := range v.doc().banner {
		n += len(wrap(b, w-4))
	}
	return n + 1 // the rule
}

// minHeadingWidth is the least room worth giving a heading in the title.
const minHeadingWidth = 8

// header names the file, the section the passage sits in, and the cited
// location, for a title of w columns. The heading comes from a file, so it
// is shown as one escaped line, like the path. It is the part that gives
// way in a narrow terminal: it is shortened to the room the rest leaves, and
// left out when that is too little, so the location and the citation number
// are not what is cut.
//
// A view opened from the contents screen is not a citation: it names the
// file, the section, and the place, and no citation number. A file opened
// with no section has no place to name.
func (v *sourceView) header(w int) string {
	h := v.hit
	// A locator that names a heading gives way like a heading does: it is
	// shortened to half the title, and its character range is kept.
	loc := shortLocator(h, max(w/2, minHeadingWidth))
	if sourceKind(h) == extract.KindPDF && h.Page > 0 && h.Pages > 0 {
		loc = fmt.Sprintf("page %d of %d", h.Page, h.Pages)
	}
	path := safetext.Line(h.Path)
	rest := fmt.Sprintf("%s · citation [%d]", loc, v.number)
	if v.contents {
		rest = loc
		if h.Page == 0 && h.LastLine < h.FirstLine {
			rest = ""
		}
	}
	if v.related {
		// A related passage has a place and no number.
		rest = loc
	}
	tail := ""
	if rest != "" {
		tail = " · " + rest
	}
	// A heading the locator already names is not named a second time.
	heading := strings.TrimSpace(safetext.Line(locate.Beside(h.Kind, v.heading())))
	if room := w - width(path+" · "+tail); heading != "" && room >= minHeadingWidth {
		return path + " · " + elideMiddle(heading, room) + tail
	}
	return path + tail
}

// view renders the source view at w by h. A flash takes the place of the
// keys in the footer, so the text keeps its height.
func (v *sourceView) view(w, h int, th theme, flash string) string {
	var out []string
	out = append(out, th.title.Render(fit(" "+elideMiddle(v.header(w-2), w-2), w)))
	doc := v.doc()
	for _, b := range doc.banner {
		for i, l := range wrap(b, w-4) {
			sign := "! "
			if i > 0 {
				sign = "  "
			}
			out = append(out, " "+th.warn.Render(sign+l))
		}
	}
	out = append(out, th.dim.Render(strings.Repeat("─", w)))

	// The related key is named where the row has room for it.
	footer := footerFor(w, " e edit · y copy · R related · j/k scroll · g cited passage · G end · esc back",
		" e edit · y copy · j/k scroll · g cited passage · G end · esc back")
	if v.contents {
		// Not a citation: there is none to copy.
		footer = " e edit · j/k scroll · g section · G end · esc back"
	}
	if v.related {
		// Not a citation either: a passage of another file.
		footer = " e edit · j/k scroll · g passage · G end · esc back"
	}
	if v.data.stale {
		switch {
		case v.related && v.current:
			footer = " c indexed passage · r re-index · e edit · j/k scroll · esc back"
		case v.related:
			footer = " c current file text · r re-index · e edit · j/k scroll · esc back"
		case v.current:
			footer = footerFor(w, " c indexed passage · r re-index · e edit · y copy · R related · j/k scroll · esc back",
				" c indexed passage · r re-index · e edit · y copy · j/k scroll · esc back")
		default:
			footer = footerFor(w, " c current file text · r re-index · e edit · y copy · R related · j/k scroll · esc back",
				" c current file text · r re-index · e edit · y copy · j/k scroll · esc back")
		}
	}
	body := v.bodyHeight(w, h)
	bodyW := max(1, w-1)

	var lines []string
	if v.loading {
		lines = append(lines, " "+th.dim.Render("Reading the file…"))
	} else {
		numW, textW := v.numberWidth(), v.textWidth(bodyW)
		for i := v.offset; i < len(doc.lines) && len(lines) < body; i++ {
			l := doc.lines[i]
			bar, style := "  ", th.dim
			if l.marked {
				bar, style = th.mark.Render("▌ "), th.marked
			}
			num := strings.Repeat(" ", numW)
			if l.num > 0 {
				num = fmt.Sprintf("%*d", numW, l.num)
			}
			for j, part := range wrap(safetext.Display(l.text), textW) {
				if len(lines) == body {
					break
				}
				gutter := num
				if j > 0 {
					gutter = strings.Repeat(" ", numW)
				}
				text := part
				if l.marked {
					text = style.Render(part)
				}
				lines = append(lines, bar+th.dim.Render(gutter+" │ ")+text)
			}
		}
	}
	for len(lines) < body {
		lines = append(lines, "")
	}
	bars := v.scrollbar(th, body)
	for i := range lines {
		lines[i] = fit(lines[i], bodyW) + bars[i]
	}
	out = append(out, lines...)
	out = append(out, th.dim.Render(strings.Repeat("─", w)))
	if flash != "" {
		out = append(out, th.accent.Render(flashLine(flash, w)))
	} else {
		out = append(out, th.dim.Render(fit(footer, w)))
	}
	return strings.Join(out, "\n")
}

// footerFor is the first of the footers that fits a row of w columns, and
// the last when none does.
func footerFor(w int, footers ...string) string {
	for _, f := range footers {
		if width(f) <= w {
			return f
		}
	}
	return footers[len(footers)-1]
}

type sourceLoadedMsg struct{ data sourceData }

// loadSource reads a citation's file and decides what can honestly be shown.
//
// The file is opened through the folder root, so a path taken from the index
// cannot reach outside the indexed folder. Its content hash is compared with
// the hash recorded at indexing time. When they match, the file is shown with
// the cited range marked. When they differ, the lines recorded in the index
// may now point at other text, so the passage is shown as it was indexed,
// with a notice, and the current file text is offered separately.
//
// A citation of a stored conversation has no passage text and no hash to
// compare with: the file is shown as it is now, at the place that was cited,
// and the view says so.
//
// An entry of the contents screen is not a citation either: the file is
// shown as it is now, at the section, with nothing compared.
//
// A PDF page that was recognized by OCR when it was indexed is shown from the
// OCR text cached in the index, found by the content hash of the bytes just
// read and the page number; ocr looks it up, and nil means no cache. No OCR
// program is ever started here. A page without a cached text is extracted
// with pdftotext, as before.
func loadSource(ctx context.Context, root *os.Root, pdf extract.PDFExtractor, ocr ocrLookup, v sourceView) tea.Cmd {
	hit, id := v.hit, v.id
	return func() tea.Msg {
		switch {
		case v.contents:
			return sourceLoadedMsg{data: buildContentsSource(ctx, root, pdf, ocr, hit, id)}
		case v.stored:
			return sourceLoadedMsg{data: buildStoredSource(ctx, root, pdf, ocr, hit, id)}
		}
		return sourceLoadedMsg{data: buildSource(ctx, root, pdf, ocr, hit, id)}
	}
}

// ocrLookup returns the cached OCR text of a page of the PDF whose content
// hash is hash, when the index holds one that may be shown.
type ocrLookup func(ctx context.Context, hash string, page int) (string, bool)

// storeOCR is the lookup of the cached OCR pages in store, or nil without an
// index. A page that cannot be read from the index is not found.
func storeOCR(store *index.Store) ocrLookup {
	if store == nil {
		return nil
	}
	return func(ctx context.Context, hash string, page int) (string, bool) {
		text, ok, err := store.OCRPageText(ctx, hash, page)
		return text, ok && err == nil
	}
}

// pdfPage is the text of a page of the PDF data: the cached OCR text of its
// content when there is one, and pdftotext's otherwise.
func pdfPage(ctx context.Context, pdf extract.PDFExtractor, ocr ocrLookup, data []byte, page int) (string, error) {
	if ocr != nil && page > 0 {
		if text, ok := ocr(ctx, contentHash(data), page); ok {
			return text, nil
		}
	}
	return pdf.Page(ctx, data, page)
}

func contentHash(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// storedBanner says what the view of a stored citation is.
const storedBanner = "From a stored conversation: the passage was not kept, so this is the file as it is now. The cited place may have moved since the answer was written."

// buildStoredSource shows the file of a stored citation as it is now, with
// the cited lines or paragraphs marked, at the cited heading of an HTML
// file, or the cited page of a PDF or chapter of an EPUB. The file is opened
// through the folder root, like any citation's, so a path from the store
// cannot reach outside the indexed folder.
func buildStoredSource(ctx context.Context, root *os.Root, pdf extract.PDFExtractor, ocr ocrLookup, hit search.Hit, id int) sourceData {
	return buildPlaceSource(ctx, root, pdf, ocr, hit, id, placeTexts{
		banner: storedBanner,
		gone:   " A stored conversation keeps the place of a source, not its text.",
		short:  "The file is shorter now than the cited lines.",
	})
}

// placeTexts are the sentences of a view that shows a place in a file and
// has no passage text to compare it with: banner is said above the file and
// may be empty, gone is added to the reason a file cannot be shown, and
// short is said when the file ends before the lines of the place, and is
// empty for a place that names no lines.
type placeTexts struct {
	banner, gone, short string
}

// sourceKind is the kind a hit is shown as: its own, or, for a hit of no
// kind this build knows, as a citation stored before kinds were told apart,
// a PDF when it names a page and Markdown otherwise.
func sourceKind(h search.Hit) extract.Kind {
	switch k := extract.Kind(h.Kind); k {
	case extract.KindMarkdown, extract.KindPDF, extract.KindText, extract.KindHTML, extract.KindDOCX, extract.KindEPUB:
		return k
	}
	if h.Page > 0 {
		return extract.KindPDF
	}
	return extract.KindMarkdown
}

// canon is the canonical text of a file as the source view shows it: the
// text the index cut its passages from, extracted again from the bytes.
type canon struct {
	text string
	// numbered says the lines carry numbers a locator names: the lines of
	// a Markdown or text file, and the paragraphs of a Word document. The
	// text of an HTML file and of a chapter has lines of its own, which
	// are not lines of the file, and shows none.
	numbered bool
	// unit is what a numbered line is called: "lines" or "paragraphs".
	unit string
	// sections are the sections of an HTML file.
	sections []extract.Section
}

// canonical extracts the text of data the way the indexer does for the
// kind: the file itself for Markdown and text, the canonical text of an
// HTML file or a Word document, and chapter page of an EPUB. A PDF is not
// read here. The error is one clean sentence part, as errText writes it.
func canonical(kind extract.Kind, data []byte, page int) (canon, error) {
	switch kind {
	case extract.KindHTML:
		doc, err := extract.HTML(data, index.MaxChunksPerFile)
		if err != nil {
			return canon{}, err
		}
		return canon{text: doc.Text, sections: doc.Sections}, nil
	case extract.KindDOCX:
		doc, err := extract.DOCX(data)
		if err != nil {
			return canon{}, err
		}
		return canon{text: doc.Text, numbered: true, unit: "paragraphs"}, nil
	case extract.KindEPUB:
		chapters, err := extract.EPUB(data)
		if err != nil {
			return canon{}, err
		}
		if page < 1 || page > len(chapters) {
			return canon{}, fmt.Errorf("the book has no chapter %d", page)
		}
		return canon{text: chapters[page-1]}, nil
	}
	if !utf8.Valid(data) {
		return canon{}, errNotUTF8
	}
	return canon{text: string(data), numbered: true, unit: "lines"}, nil
}

var errNotUTF8 = errors.New("not UTF-8 text")

// lines are the lines of the text, numbered when the kind numbers them.
func (c canon) lines() []srcLine {
	if c.numbered {
		return numberedLines(c.text, 1)
	}
	return plainLines(c.text)
}

// lineOfChar is the index of the line of text that holds character n.
func lineOfChar(text string, n int) int {
	line, count := 0, 0
	for _, r := range text {
		if count == n {
			break
		}
		if r == '\n' {
			line++
		}
		count++
	}
	return line
}

// buildPlaceSource shows the file of hit as it is now: a Markdown or text
// file with the lines from FirstLine to LastLine marked, a Word document
// with those paragraphs marked, an HTML file at its heading, the chapter
// Page of an EPUB, or the text of page Page of a PDF, from the cached OCR
// text of the file's current content when the page was recognized by OCR.
// Nothing else is compared with the index, and no character range is
// marked: the place holds none.
func buildPlaceSource(ctx context.Context, root *os.Root, pdf extract.PDFExtractor, ocr ocrLookup, hit search.Hit, id int, texts placeTexts) sourceData {
	d := sourceData{id: id}
	gone := func(why string) sourceData {
		d.indexed = sourceDoc{banner: []string{why + texts.gone}}
		return d
	}
	var banner []string
	if texts.banner != "" {
		banner = []string{texts.banner}
	}
	kind := sourceKind(hit)
	data, _, err := index.ReadFile(root, hit.Path, extract.MaxBytes(kind))
	if err != nil {
		return gone("This file can no longer be read.")
	}
	if kind == extract.KindPDF {
		page, perr := pdfPage(ctx, pdf, ocr, data, hit.Page)
		if perr != nil {
			return gone("The page text could not be extracted (" + errText(perr) + ").")
		}
		d.indexed = sourceDoc{lines: plainLines(page), banner: banner}
		return d
	}
	c, err := canonical(kind, data, hit.Page)
	switch {
	case errors.Is(err, errNotUTF8):
		return gone("This file is no longer UTF-8 text.")
	case err != nil:
		return gone("The text of this file could not be extracted (" + errText(err) + ").")
	}
	doc := sourceDoc{lines: c.lines(), banner: banner}
	switch {
	case kind == extract.KindHTML:
		// The place is the heading: the view opens there, and marks
		// nothing, because the place names no range.
		if hit.HeadingPath != "" {
			found := false
			for _, sec := range c.sections {
				if sec.Path() == hit.HeadingPath {
					doc.first = strings.Count(c.text[:sec.Start], "\n")
					found = true
					break
				}
			}
			if !found && texts.short != "" {
				doc.banner = append(doc.banner, "The cited heading is no longer in the file.")
			}
		}
	case c.numbered:
		marked := false
		for i := range doc.lines {
			n := doc.lines[i].num
			if n >= hit.FirstLine && n <= hit.LastLine {
				doc.lines[i].marked = true
				if !marked {
					doc.first, marked = i, true
				}
			}
		}
		if !marked && texts.short != "" {
			doc.banner = append(doc.banner, strings.Replace(texts.short, "lines", c.unit, 1))
		}
	}
	doc.section = doc.first
	d.indexed = doc
	return d
}

func buildSource(ctx context.Context, root *os.Root, pdf extract.PDFExtractor, ocr ocrLookup, hit search.Hit, id int) sourceData {
	d := sourceData{id: id}
	kind := sourceKind(hit)
	data, _, err := index.ReadFile(root, hit.Path, extract.MaxBytes(kind))
	if err != nil {
		d.stale = true
		d.indexed = storedDoc(hit, "This file can no longer be read. Showing the passage as it was indexed.")
		return d
	}
	hash := contentHash(data)
	changed := hash != hit.FileHash

	if kind == extract.KindPDF {
		// A page recognized by OCR is shown from its cached text, which the
		// stored range must reproduce, as pdftotext's text must otherwise.
		if !changed && ocr != nil {
			if text, ok := ocr(ctx, hash, hit.Page); ok {
				if doc, ok := pdfDoc(text, nil, hit); ok {
					d.indexed = doc
					return d
				}
			}
		}
		page, perr := pdf.Page(ctx, data, hit.Page)
		if !changed {
			if doc, ok := pdfDoc(page, perr, hit); ok {
				d.indexed = doc
				return d
			}
			d.indexed = storedDoc(hit, "The page text could not be extracted again ("+errText(perr)+"). Showing the passage as it was indexed.")
			return d
		}
		d.stale = true
		d.indexed = storedDoc(hit, "This file changed since it was indexed. Showing the passage as it was indexed.")
		cur := sourceDoc{banner: []string{fmt.Sprintf("Current text of page %d. The file changed since it was indexed, so the cited passage may have moved.", hit.Page)}}
		if perr != nil {
			cur.banner = []string{"The current file has no readable page " + itoa(hit.Page) + " (" + errText(perr) + ")."}
		} else {
			cur.lines = plainLines(page)
			markFound(&cur, page, hit.Text, "")
		}
		d.current = &cur
		return d
	}

	// Every other kind is shown from its canonical text, extracted again
	// from the bytes just read. The kind decides how before anything else
	// is asked of the bytes: an archive is not UTF-8 text.
	c, err := canonical(kind, data, hit.Page)
	if err != nil {
		d.stale = true
		switch {
		case errors.Is(err, errNotUTF8):
			d.indexed = storedDoc(hit, "This file is no longer UTF-8 text. Showing the passage as it was indexed.")
		case !changed:
			d.stale = false
			d.indexed = storedDoc(hit, "The text of this file could not be extracted again ("+errText(err)+"). Showing the passage as it was indexed.")
		default:
			d.indexed = storedDoc(hit, "This file changed since it was indexed. Showing the passage as it was indexed.")
			d.current = &sourceDoc{banner: []string{"The text of the current file cannot be extracted (" + errText(err) + ")."}}
		}
		return d
	}
	if !changed {
		// The hash matches; the stored range must reproduce the stored text.
		if got, ok := chunk.SliceChars(c.text, hit.CharStart, hit.CharEnd); ok && got == hit.Text {
			if !c.numbered {
				// The canonical text of an HTML file or of a chapter: the
				// range is marked, and the view opens at the top of the
				// section when the passage is on screen from there.
				doc := sourceDoc{lines: c.lines()}
				markRange(&doc, c.text, hit.CharStart, hit.CharEnd)
				switch {
				case kind == extract.KindEPUB:
					doc.section = 0 // a chapter is a section
				case hit.HasSection() && hit.SectionCharStart >= 0 && hit.SectionCharStart <= hit.CharStart:
					doc.section = min(lineOfChar(c.text, hit.SectionCharStart), doc.first)
				}
				d.indexed = doc
				return d
			}
			d.indexed = sourceDoc{lines: c.lines()}
			for i := range d.indexed.lines {
				n := d.indexed.lines[i].num
				d.indexed.lines[i].marked = n >= hit.FirstLine && n <= hit.LastLine
			}
			d.indexed.first = hit.FirstLine - 1
			// The section the passage sits in starts at or above it. A
			// section that claims to start anywhere else is not used.
			d.indexed.section = d.indexed.first
			if hit.HasSection() && hit.SectionFirstLine >= 1 && hit.SectionFirstLine <= hit.FirstLine {
				d.indexed.section = hit.SectionFirstLine - 1
			}
			return d
		}
	}
	d.stale = true
	d.indexed = storedDoc(hit, "This file changed since it was indexed. Showing the passage as it was indexed.")
	cur := sourceDoc{lines: c.lines()}
	switch kind {
	case extract.KindEPUB:
		cur.banner = []string{fmt.Sprintf("Current text of chapter %d. The file changed since it was indexed, so the cited passage may have moved.", hit.Page)}
	case extract.KindHTML:
		cur.banner = []string{"Current text of the file. The file changed since it was indexed, so the cited passage may have moved."}
	}
	markFound(&cur, c.text, hit.Text, c.unit)
	d.current = &cur
	return d
}

func errText(err error) string {
	if err == nil {
		return "no text"
	}
	return safetext.Truncate(safetext.Line(err.Error()), 120)
}

// storedDoc shows the chunk text kept in the index, numbered with the lines
// or the paragraph it had when it was indexed. The text of a PDF page, an
// HTML file, and a chapter has no numbers to show.
func storedDoc(hit search.Hit, banner string) sourceDoc {
	doc := sourceDoc{banner: []string{banner}}
	switch sourceKind(hit) {
	case extract.KindPDF, extract.KindHTML, extract.KindEPUB:
		doc.lines = plainLines(hit.Text)
	default:
		doc.lines = numberedLines(hit.Text, hit.FirstLine)
	}
	for i := range doc.lines {
		doc.lines[i].marked = true
	}
	return doc
}

// pdfDoc shows a page's extracted text with the cited character range marked.
func pdfDoc(page string, err error, hit search.Hit) (sourceDoc, bool) {
	if err != nil {
		return sourceDoc{}, false
	}
	got, ok := chunk.SliceChars(page, hit.CharStart, hit.CharEnd)
	if !ok || got != hit.Text {
		return sourceDoc{}, false
	}
	doc := sourceDoc{lines: plainLines(page)}
	markRange(&doc, page, hit.CharStart, hit.CharEnd)
	// A page is a section: the view opens at the top of the page when the
	// passage is on screen from there.
	doc.section = 0
	return doc, true
}

// markFound marks the passage in the current text when it is still there
// word for word, and says so; otherwise it says the passage is gone. unit
// is what the numbers of the text are called, "lines" or "paragraphs", and
// "" for a text without numbers.
func markFound(doc *sourceDoc, text, passage string, unit string) {
	at := strings.Index(text, passage)
	if at < 0 || strings.TrimSpace(passage) == "" {
		doc.banner = append(doc.banner, "Current file text. The cited passage is no longer in the file in the form it was indexed.")
		return
	}
	start := utf8.RuneCountInString(text[:at])
	markRange(doc, text, start, start+utf8.RuneCountInString(passage))
	if unit != "" && len(doc.lines) > 0 {
		last := doc.first
		for i := doc.first; i < len(doc.lines) && doc.lines[i].marked; i++ {
			last = i
		}
		doc.banner = append(doc.banner, fmt.Sprintf("Current file text. The cited passage is unchanged and is now at %s %d–%d.",
			unit, doc.lines[doc.first].num, doc.lines[last].num))
	}
}

// markRange marks the lines that overlap the character range [start, end).
func markRange(doc *sourceDoc, text string, start, end int) {
	pos, first := 0, -1
	for i, line := range strings.Split(text, "\n") {
		n := utf8.RuneCountInString(line)
		// A line covers [pos, pos+n]; the +1 is its newline.
		if i < len(doc.lines) && pos < end && pos+n+1 > start && (n > 0 || (pos >= start && pos < end)) {
			doc.lines[i].marked = true
			if first < 0 {
				first = i
			}
		}
		pos += n + 1
	}
	// Blank lines at the edges of the range carry no text to cite.
	for first >= 0 && first < len(doc.lines) && strings.TrimSpace(doc.lines[first].text) == "" && doc.lines[first].marked {
		doc.lines[first].marked = false
		first++
	}
	for i := len(doc.lines) - 1; i >= 0 && doc.lines[i].marked && strings.TrimSpace(doc.lines[i].text) == ""; i-- {
		doc.lines[i].marked = false
	}
	if first < 0 || first >= len(doc.lines) {
		first = 0
	}
	doc.first, doc.section = first, first
}

func numberedLines(text string, from int) []srcLine {
	parts := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	out := make([]srcLine, len(parts))
	for i, p := range parts {
		out[i] = srcLine{num: from + i, text: strings.TrimSuffix(p, "\r")}
	}
	return out
}

func plainLines(text string) []srcLine {
	parts := strings.Split(text, "\n")
	out := make([]srcLine, len(parts))
	for i, p := range parts {
		out[i] = srcLine{text: strings.TrimSuffix(p, "\r")}
	}
	return out
}
