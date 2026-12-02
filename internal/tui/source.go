package tui

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"

	"idxr/internal/chunk"
	"idxr/internal/extract"
	"idxr/internal/index"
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
}

func (v *sourceView) doc() *sourceDoc {
	if v.current && v.data.current != nil {
		return v.data.current
	}
	return &v.data.indexed
}

// open resets the view for a citation and positions it at the cited range.
func (v *sourceView) setData(d sourceData) {
	v.data, v.loading, v.current = d, false, false
	v.toMark()
}

func (v *sourceView) toMark() {
	v.offset = v.doc().first - 2
	if v.offset < 0 {
		v.offset = 0
	}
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

// header names the file and the cited location.
func (v *sourceView) header() string {
	h := v.hit
	loc := locator(h)
	if h.Page > 0 && h.Pages > 0 {
		loc = fmt.Sprintf("page %d of %d", h.Page, h.Pages)
	}
	return fmt.Sprintf("%s · %s · citation [%d]", safetext.Line(h.Path), loc, v.number)
}

// view renders the source view at w by h.
func (v *sourceView) view(w, h int, th theme) string {
	var out []string
	out = append(out, th.title.Render(fit(" "+elideMiddle(v.header(), w-2), w)))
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

	footer := " ↑/↓ scroll · pgup/pgdn page · g cited passage · esc back"
	if v.data.stale {
		if v.current {
			footer = " c indexed passage · r re-index · ↑/↓ scroll · esc back"
		} else {
			footer = " c current file text · r re-index · ↑/↓ scroll · esc back"
		}
	}
	body := h - len(out) - 2
	if body < 1 {
		body = 1
	}

	var lines []string
	if v.loading {
		lines = append(lines, " "+th.dim.Render("Reading the file…"))
	} else {
		numW := 0
		if n := len(doc.lines); n > 0 && doc.lines[n-1].num > 0 {
			numW = len(itoa(doc.lines[n-1].num))
		}
		textW := w - 2 - numW - 3
		if textW < 8 {
			textW = 8
		}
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
	out = append(out, lines...)
	out = append(out, th.dim.Render(strings.Repeat("─", w)))
	out = append(out, th.dim.Render(fit(footer, w)))
	return strings.Join(out, "\n")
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
func loadSource(ctx context.Context, root *os.Root, pdf extract.PDFExtractor, hit search.Hit, id int) tea.Cmd {
	return func() tea.Msg {
		return sourceLoadedMsg{data: buildSource(ctx, root, pdf, hit, id)}
	}
}

func buildSource(ctx context.Context, root *os.Root, pdf extract.PDFExtractor, hit search.Hit, id int) sourceData {
	d := sourceData{id: id}
	limit := int64(index.MaxMarkdownBytes)
	if hit.Kind == string(extract.KindPDF) {
		limit = index.MaxPDFBytes
	}
	data, _, err := index.ReadFile(root, hit.Path, limit)
	if err != nil {
		d.stale = true
		d.indexed = storedDoc(hit, "This file can no longer be read. Showing the passage as it was indexed.")
		return d
	}
	sum := sha256.Sum256(data)
	changed := hex.EncodeToString(sum[:]) != hit.FileHash

	if hit.Kind == string(extract.KindPDF) {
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
			markFound(&cur, page, hit.Text, false)
		}
		d.current = &cur
		return d
	}

	if !utf8.Valid(data) {
		d.stale = true
		d.indexed = storedDoc(hit, "This file is no longer UTF-8 text. Showing the passage as it was indexed.")
		return d
	}
	src := string(data)
	if !changed {
		// The hash matches; the stored range must reproduce the stored text.
		if got, ok := chunk.SliceChars(src, hit.CharStart, hit.CharEnd); ok && got == hit.Text {
			d.indexed = sourceDoc{lines: numberedLines(src, 1)}
			for i := range d.indexed.lines {
				n := d.indexed.lines[i].num
				d.indexed.lines[i].marked = n >= hit.FirstLine && n <= hit.LastLine
			}
			d.indexed.first = hit.FirstLine - 1
			return d
		}
	}
	d.stale = true
	d.indexed = storedDoc(hit, "This file changed since it was indexed. Showing the passage as it was indexed.")
	cur := sourceDoc{lines: numberedLines(src, 1)}
	markFound(&cur, src, hit.Text, true)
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
// it had when it was indexed.
func storedDoc(hit search.Hit, banner string) sourceDoc {
	doc := sourceDoc{banner: []string{banner}}
	if hit.Page > 0 {
		doc.lines = plainLines(hit.Text)
	} else {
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
	return doc, true
}

// markFound marks the passage in the current text when it is still there
// word for word, and says so; otherwise it says the passage is gone.
func markFound(doc *sourceDoc, text, passage string, numbered bool) {
	at := strings.Index(text, passage)
	if at < 0 || strings.TrimSpace(passage) == "" {
		doc.banner = append(doc.banner, "Current file text. The cited passage is no longer in the file in the form it was indexed.")
		return
	}
	start := utf8.RuneCountInString(text[:at])
	markRange(doc, text, start, start+utf8.RuneCountInString(passage))
	if numbered && len(doc.lines) > 0 {
		last := doc.first
		for i := doc.first; i < len(doc.lines) && doc.lines[i].marked; i++ {
			last = i
		}
		doc.banner = append(doc.banner, fmt.Sprintf("Current file text. The cited passage is unchanged and is now at lines %d–%d.",
			doc.lines[doc.first].num, doc.lines[last].num))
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
	doc.first = first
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
