// Package locator writes the place of a passage in its file, in the words
// of the file's kind: lines of a Markdown or text file, a page of a PDF, a
// heading and characters of an HTML file, a paragraph and characters of a
// Word document, a chapter and characters of an EPUB. Every citation, in
// the terminal, in JSON, in a prompt, and in an export, is written here, so
// the forms cannot drift.
package locator

import (
	"fmt"
	"strings"

	"idxr/internal/safetext"
)

// The source kinds, as the index stores them.
const (
	KindMarkdown = "markdown"
	KindPDF      = "pdf"
	KindText     = "text"
	KindHTML     = "html"
	KindDOCX     = "docx"
	KindEPUB     = "epub"
)

// NoHeading is what stands for the heading of an HTML passage that has
// none: text before the first heading, or a page without headings.
const NoHeading = "document"

// Place is where a passage is, in the fields the index stores for it.
//
// FirstLine and LastLine are lines of a Markdown or text file, and the
// paragraph numbers of a Word document. Page is the page of a PDF and the
// chapter of an EPUB. CharStart and CharEnd are the character range, with
// CharEnd exclusive; a place that knows no range, as a stored citation's,
// leaves both at zero.
type Place struct {
	Kind      string
	Heading   string
	FirstLine int
	LastLine  int
	Page      int
	CharStart int
	CharEnd   int
}

// String is the locator: "line 14" or "lines 14-38", "page 12",
// "Guide / Install, characters 1-200", "paragraph 7, characters 120-180",
// or "chapter 3, characters 1-900". The characters are counted from 1 and
// the last one is included. A range is written with a plain hyphen.
//
// A kind this build does not know, or none, as an index or a conversation
// written before kinds were told apart, is a page when it has one and lines
// otherwise.
func (p Place) String() string {
	switch p.Kind {
	case KindMarkdown, KindText:
		return lines("line", p.FirstLine, p.LastLine)
	case KindPDF:
		return fmt.Sprintf("page %d", p.Page)
	case KindHTML:
		return headingLabel(p.Heading) + p.characters()
	case KindDOCX:
		return lines("paragraph", p.FirstLine, p.LastLine) + p.characters()
	case KindEPUB:
		return fmt.Sprintf("chapter %d", p.Page) + p.characters()
	}
	if p.Page > 0 {
		return fmt.Sprintf("page %d", p.Page)
	}
	return lines("line", p.FirstLine, p.LastLine)
}

// Display is String as a screen shows it: with an en dash in a range of
// lines. Nothing else is changed, so a hyphen in a heading stays one.
func (p Place) Display() string {
	s := p.String()
	if p.linesOnly() {
		return strings.Replace(s, "-", "–", 1)
	}
	return s
}

// linesOnly reports whether the locator is a line or a range of lines.
func (p Place) linesOnly() bool {
	switch p.Kind {
	case KindMarkdown, KindText:
		return true
	case KindPDF, KindHTML, KindDOCX, KindEPUB:
		return false
	}
	return p.Page <= 0
}

func lines(unit string, first, last int) string {
	if first == last {
		return fmt.Sprintf("%s %d", unit, first)
	}
	return fmt.Sprintf("%ss %d-%d", unit, first, last)
}

// characters is the character range as it is added to a locator, or "" for
// a place that knows none.
func (p Place) characters() string {
	if p.CharStart < 0 || p.CharEnd <= p.CharStart {
		return ""
	}
	return fmt.Sprintf(", characters %d-%d", p.CharStart+1, p.CharEnd)
}

// headingLabel is a heading path as a locator names it: one clean line, so
// a heading taken from a file cannot put a control character or a line
// break where a locator is written, and NoHeading when there is none.
func headingLabel(heading string) string {
	if h := strings.TrimSpace(safetext.Line(heading)); h != "" {
		return h
	}
	return NoHeading
}

// NamesHeading reports whether the locator of a kind begins with the
// heading path of the passage.
func NamesHeading(kind string) bool { return kind == KindHTML }

// Beside is the heading to write next to a locator of the kind: the heading
// itself, or "" when the locator already names it, so no reference names a
// heading twice.
func Beside(kind, heading string) string {
	if NamesHeading(kind) {
		return ""
	}
	return heading
}

// RedactHeading is the locator loc of a passage under heading, with the
// heading it names passed through redact, for a locator that is sent
// somewhere a value in the heading must not go. Only a locator that names
// its heading holds one; any other is returned as it is.
//
// redact is given the heading as the locator writes it, on one clean line,
// and not the heading as the file has it. The two differ: a value that an
// invisible character splits in the file is whole again once the character
// is dropped, and it is the whole value that would be sent.
//
// A locator that should name the heading and does not is replaced by the
// redacted heading alone, so nothing of the heading is kept.
func RedactHeading(kind, loc, heading string, redact func(label string) string) string {
	if !NamesHeading(kind) {
		return loc
	}
	label := headingLabel(heading)
	changed := headingLabel(redact(label))
	rest, ok := strings.CutPrefix(loc, label)
	if !ok || (rest != "" && !strings.HasPrefix(rest, ", characters ")) {
		return changed
	}
	return changed + rest
}
