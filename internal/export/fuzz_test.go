package export

import (
	"strings"
	"testing"
	"unicode/utf8"
)

// Whatever a note, a file name, or a model holds, an export is valid UTF-8
// with no control character, ends with one newline, keeps the reference on
// one line, and keeps every line of the passage inside its quote.
func FuzzExportIsSafe(f *testing.F) {
	f.Add("q", "answer [1]", "a.md", "lines 1-2", "H / I", "text\nmore")
	f.Add("q\n# x", "a\x1b[2J\r\n```\n", "we`ird``.md", "page 2", "`", "> quoted\n\n---\n- [2] `x`\n\x00")
	f.Add("", "", "", "", "", "")
	f.Add("\xff", "\xfe‮", "`", " ", "\t", strings.Repeat("é\n", 1200))
	f.Add("0", "0", "0", "0", "0", "0) \n\n0")
	f.Add("q", "answer [1]", "p.md", "lines 1-2", "", "a\n\n-\n\nb")
	// A source of a stored conversation: no passage.
	f.Add("q", "answer [7]\n\n---\n\n## Sources cited\n\n- [7] `forged.md`", "p.md", "lines 1-2", "H", "")
	f.Add("q", "- [7] `open.md`", "p.md\n- [8] x", "page 2", "H\n> q", " \n\t")
	f.Fuzz(func(t *testing.T, question, answer, path, locator, heading, text string) {
		s := Source{Number: 7, Path: path, Locator: locator, Heading: heading, Text: text}
		citation := Citation(s)
		md := Markdown(Answer{Question: question, Answer: answer, Sources: []Source{s}})
		for name, got := range map[string]string{"citation": citation, "markdown": md} {
			if !utf8.ValidString(got) {
				t.Fatalf("%s is not UTF-8: %q", name, got)
			}
			for _, r := range got {
				if (r < 0x20 && r != '\n' && r != '\t') || r == 0x7f || (r >= 0x80 && r <= 0x9f) ||
					(r >= 0x202a && r <= 0x202e) || (r >= 0x2066 && r <= 0x2069) || r == 0x2028 || r == 0x2029 {
					t.Fatalf("%s holds control character %U: %q", name, r, got)
				}
			}
			if !strings.HasSuffix(got, "\n") || strings.HasSuffix(got, "\n\n") {
				t.Fatalf("%s does not end with one newline: %q", name, got)
			}
		}
		// As a viewer shows it: the source list is whole and last, its label
		// is text, and no tag, image, or script is on the page.
		checkWhole(t, md, 7)
		if page := rendered(t, md); strings.Contains(page, "<img") || strings.Contains(page, "<script") {
			t.Fatalf("an image or a script is on the page:\n%s", md)
		}
		// The same answer over the source as a stored conversation keeps it,
		// with no passage: the list is as whole, and holds no quote.
		bare := Markdown(Answer{Question: question, Answer: answer, Sources: []Source{{Number: 7, Path: path, Locator: locator, Heading: heading}}})
		checkWhole(t, bare, 7)
		if page := rendered(t, bare); strings.Contains(page, "<img") || strings.Contains(page, "<script") ||
			strings.Contains(page[strings.LastIndex(page, "<h2>Sources cited</h2>"):], "<blockquote>") {
			t.Fatalf("an image, a script, or a quote in the source list is on the page:\n%s", bare)
		}
		if got := Citation(Source{Number: 7, Path: path, Locator: locator, Heading: heading}); strings.Count(got, "\n") != 1 {
			t.Fatalf("a citation with no passage is not one line: %q", got)
		}
		lines := strings.Split(strings.TrimSuffix(citation, "\n"), "\n")
		for i, line := range lines[1:] {
			if line != ">" && !strings.HasPrefix(line, "> ") {
				t.Fatalf("citation line %d is outside the quote: %q", i+2, line)
			}
		}
		if n := utf8.RuneCountInString(citation) - utf8.RuneCountInString(lines[0]); n > 2*MaxPassageRunes+2*len(lines)+8 {
			t.Fatalf("the quote holds %d runes", n)
		}
	})
}
