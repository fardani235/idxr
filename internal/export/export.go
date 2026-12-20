// Package export holds the one Markdown form of a citation and of a saved
// answer, and the writer that puts it in a file.
//
// The terminal copies a citation and exports an answer, and the ask command
// writes an answer with --out. All three build their text here, so the forms
// cannot drift, and all files are written by Write, so the mode and the
// existing-file rule are the same everywhere.
//
// Everything in an export comes from somewhere idxr does not control: note
// text, file names, and model output. Control characters are removed or made
// visible before the text is written, so a file that is later shown with cat
// cannot drive a terminal.
package export

import (
	"fmt"
	"regexp"
	"strings"

	"idxr/internal/locator"
	"idxr/internal/safetext"
	"idxr/internal/search"
)

// MaxPassageRunes is the most of a passage a quote holds; the rest is cut
// and the cut is marked.
const MaxPassageRunes = 1000

// Source is one cited passage.
type Source struct {
	// Number is the citation number the answer used for it.
	Number int
	// Path is the file, relative to the indexed folder.
	Path string
	// Locator is the place in the file: "lines 14-38", "page 3", or, for a
	// kind whose locator names the heading, "Guide / Install, characters
	// 1-200".
	Locator string
	// Heading is the heading path, and empty when there is none or when the
	// locator already names it.
	Heading string
	// Text is the passage.
	Text string
}

// Answer is a question with its answer and the sources the answer was shown
// with.
type Answer struct {
	Question string
	Answer   string
	Sources  []Source
}

// FromHit describes hit as source number n.
func FromHit(n int, h search.Hit) Source {
	return Source{Number: n, Path: h.Path, Locator: h.Locator(), Heading: locator.Beside(h.Kind, h.HeadingPath), Text: h.Text}
}

// Citation is one citation: a reference line with the path, the locator, and
// the heading, then the passage as a quote. It ends with a newline. A source
// with no passage, which is what a stored conversation keeps of one, is the
// reference line alone: no empty quote is added.
func Citation(s Source) string {
	if !s.quoted() {
		return reference(s) + "\n"
	}
	return reference(s) + "\n" + quote(s.Text, "")
}

// quoted reports whether the source has a passage to quote.
func (s Source) quoted() bool { return strings.TrimSpace(safetext.Display(s.Text)) != "" }

// Plain is a single-line value as literal Markdown text: control characters
// are removed or made visible, line breaks become spaces, and the characters
// Markdown acts on are escaped. It is for a value put in a heading or a line
// of a file built around the forms here.
func Plain(s string) string { return plain(s) }

// Markdown is a saved answer: the question as a heading, the answer, and the
// sources under their citation numbers. A gap in the numbers stays a gap, so
// a marker in the answer never points at another source. It ends with one
// newline.
//
// The answer is model output and the passages are note text, and neither may
// change what the file shows of the other: an answer cannot hide, replace,
// or relabel the source list. The answer is written as the model wrote it
// when the finished file reads back with the list whole (see sound). When it
// does not, the answer is written as a quote and the labels are escaped,
// which no text can get out of.
func Markdown(a Answer) string {
	if len(a.Sources) == 0 {
		return oneNewline(markdown(a, formPlain))
	}
	// What each source item must read back as: a reference and its quote,
	// or the reference alone for a source with no passage.
	quoted := make([]bool, len(a.Sources))
	for i, s := range a.Sources {
		quoted[i] = s.quoted()
	}
	for _, form := range []form{formPlain, formQuoted, formCode} {
		doc := markdown(a, form)
		if sound(doc, quoted) {
			return oneNewline(doc)
		}
	}
	// The source list is made safe by quoteLines, but if a shape ever gets
	// past it, the answer is left out rather than written where it could
	// break the list.
	return oneNewline(markdown(a, formOmit))
}

// oneNewline ends s with exactly one newline.
func oneNewline(s string) string { return strings.TrimRight(s, "\n") + "\n" }

// form is how the answer is written in a saved answer.
type form int

const (
	// formPlain writes the answer as Markdown.
	formPlain form = iota
	// formQuoted writes the answer as a quote, so it cannot leave its block.
	formQuoted
	// formCode writes the answer as an indented code block.
	formCode
	// formOmit leaves the answer out, as a last resort.
	formOmit
)

// sourcesHeading is the heading of the source list.
const sourcesHeading = "Sources cited"

func markdown(a Answer, f form) string {
	var b strings.Builder
	b.WriteString("# ")
	b.WriteString(plain(a.Question))
	b.WriteString("\n\n")
	answer := strings.TrimSpace(safetext.Display(a.Answer))
	switch f {
	case formPlain:
		b.WriteString(closed(neutral(answer)))
		b.WriteString("\n")
	case formQuoted:
		b.WriteString(quoteLines(neutral(answer), ""))
	case formCode:
		b.WriteString(indentCode(answer))
	case formOmit:
		b.WriteString("The answer could not be written here safely; see the sources below.\n")
	}
	if len(a.Sources) > 0 {
		b.WriteString("\n---\n\n## " + sourcesHeading + "\n\n")
		for _, s := range a.Sources {
			label := fmt.Sprintf("[%d]", s.Number)
			if f == formQuoted {
				label = fmt.Sprintf(`\[%d\]`, s.Number)
			}
			fmt.Fprintf(&b, "- %s %s\n", label, reference(s))
			if s.quoted() {
				b.WriteString(quote(s.Text, "  "))
			}
		}
	}
	return b.String()
}

// indentCode writes text as an indented code block. A blank line stays
// blank; every other line is indented, so no line can start a list, a quote,
// or a fence.
func indentCode(text string) string {
	var b strings.Builder
	for _, line := range strings.Split(text, "\n") {
		if line != "" {
			b.WriteString("    ")
			b.WriteString(line)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// reference is the line that names a passage: `path`, locator, heading.
func reference(s Source) string {
	path := oneLine(s.Path)
	if path == "" {
		// An index that names no file: an empty code span is not a span.
		path = "(no file)"
	}
	parts := []string{codeSpan(path)}
	if loc := plain(s.Locator); loc != "" {
		parts = append(parts, loc)
	}
	if heading := oneLine(s.Heading); heading != "" {
		// A heading is text, not Markdown: a note's heading cannot put a
		// link, an image, or a tag in the reference. One that holds a
		// backtick is put in a code span, so the backtick cannot open a span
		// of its own.
		if strings.Contains(heading, "`") {
			heading = codeSpan(heading)
		} else {
			heading = escape(heading)
		}
		parts = append(parts, heading)
	}
	return strings.Join(parts, ", ")
}

func oneLine(s string) string { return strings.TrimSpace(safetext.Line(s)) }

// plain is a single-line value as literal text.
func plain(s string) string { return escape(oneLine(s)) }

// escape writes s so that Markdown reads it as text: the characters that
// start emphasis, a link, an image, a tag, a character reference, or a code
// span are escaped.
func escape(s string) string {
	if !strings.ContainsAny(s, markdownSpecial) {
		return s
	}
	var b strings.Builder
	for _, r := range s {
		if r < 0x80 && strings.ContainsRune(markdownSpecial, r) {
			b.WriteByte('\\')
		}
		b.WriteRune(r)
	}
	return b.String()
}

const markdownSpecial = "\\`*_[]<>!&#|~"

// codeSpan puts s in a Markdown code span. The delimiter is one backtick
// longer than the longest run in s, so s cannot close the span, and a value
// that starts or ends with a backtick is padded, as Markdown asks.
func codeSpan(s string) string {
	longest, run := 0, 0
	for _, r := range s {
		if r == '`' {
			run++
			longest = max(longest, run)
		} else {
			run = 0
		}
	}
	fence := strings.Repeat("`", longest+1)
	if strings.HasPrefix(s, "`") || strings.HasSuffix(s, "`") {
		s = " " + s + " "
	}
	return fence + s + fence
}

// quote is the passage as a Markdown quote, each line after indent. The
// passage keeps its own line breaks, so a blank line is a bare ">", and a
// code fence in the passage stays inside the quote.
func quote(text, indent string) string {
	text = strings.Trim(safetext.Display(text), "\n")
	text = strings.TrimRight(safetext.Truncate(text, MaxPassageRunes), "\n")
	return quoteLines(neutral(text), indent)
}

// quoteLines prefixes every line of text with indent and the quote mark. A
// line that is only a list marker is escaped: inside a list item, an empty
// item followed by a blank quote line can end the item, and the rest of the
// text would be written after the source list.
func quoteLines(text, indent string) string {
	var b strings.Builder
	for _, line := range strings.Split(text, "\n") {
		b.WriteString(indent)
		b.WriteString(">")
		if line = strings.TrimRight(line, " \t"); line != "" {
			if m := bareListMarker.FindStringSubmatch(line); m != nil {
				line = m[1] + `\` + m[2]
			}
			b.WriteString(" ")
			b.WriteString(line)
		}
		b.WriteString("\n")
	}
	return b.String()
}

// bareListMarker matches a line that is nothing but a list marker, with the
// leading space kept in the first group.
var bareListMarker = regexp.MustCompile(`^([ \t]*)([-+*]|[0-9]{1,9}[.)])$`)
