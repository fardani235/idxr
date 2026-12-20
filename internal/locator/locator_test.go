package locator

import (
	"strings"
	"testing"
)

func TestLocatorByKind(t *testing.T) {
	for _, c := range []struct {
		place         Place
		text, display string
	}{
		// Markdown and PDF are written as they always were.
		{Place{Kind: KindMarkdown, FirstLine: 14, LastLine: 38, CharStart: 200, CharEnd: 900}, "lines 14-38", "lines 14–38"},
		{Place{Kind: KindMarkdown, FirstLine: 3, LastLine: 3}, "line 3", "line 3"},
		{Place{Kind: KindMarkdown, Heading: "Pricing / Floor", FirstLine: 5, LastLine: 10}, "lines 5-10", "lines 5–10"},
		{Place{Kind: KindPDF, Page: 12, CharStart: 0, CharEnd: 400}, "page 12", "page 12"},
		// Text is lines.
		{Place{Kind: KindText, FirstLine: 1, LastLine: 20, CharStart: 0, CharEnd: 500}, "lines 1-20", "lines 1–20"},
		{Place{Kind: KindText, FirstLine: 7, LastLine: 7}, "line 7", "line 7"},
		// HTML names the heading and the characters.
		{Place{Kind: KindHTML, Heading: "Guide / Install", FirstLine: 3, LastLine: 9, CharStart: 0, CharEnd: 200}, "Guide / Install, characters 1-200", "Guide / Install, characters 1-200"},
		{Place{Kind: KindHTML, CharStart: 40, CharEnd: 41}, "document, characters 41-41", "document, characters 41-41"},
		{Place{Kind: KindHTML, Heading: "Self-hosting - a how-to", CharStart: 9, CharEnd: 30}, "Self-hosting - a how-to, characters 10-30", "Self-hosting - a how-to, characters 10-30"},
		{Place{Kind: KindHTML, Heading: "Guide / Install"}, "Guide / Install", "Guide / Install"},
		{Place{Kind: KindHTML}, "document", "document"},
		// DOCX names the paragraph and the characters.
		{Place{Kind: KindDOCX, FirstLine: 7, LastLine: 7, CharStart: 119, CharEnd: 180}, "paragraph 7, characters 120-180", "paragraph 7, characters 120-180"},
		{Place{Kind: KindDOCX, FirstLine: 7, LastLine: 9, CharStart: 119, CharEnd: 480}, "paragraphs 7-9, characters 120-480", "paragraphs 7-9, characters 120-480"},
		{Place{Kind: KindDOCX, FirstLine: 7, LastLine: 7}, "paragraph 7", "paragraph 7"},
		// EPUB names the chapter and the characters.
		{Place{Kind: KindEPUB, Page: 3, CharStart: 0, CharEnd: 900}, "chapter 3, characters 1-900", "chapter 3, characters 1-900"},
		{Place{Kind: KindEPUB, Page: 3}, "chapter 3", "chapter 3"},
		// No kind, or one this build does not know: a page when there is
		// one, lines otherwise, as before kinds were told apart.
		{Place{Page: 4, FirstLine: 1, LastLine: 9}, "page 4", "page 4"},
		{Place{FirstLine: 14, LastLine: 38}, "lines 14-38", "lines 14–38"},
		{Place{FirstLine: 2, LastLine: 2}, "line 2", "line 2"},
		{Place{Kind: "spreadsheet", Page: 2}, "page 2", "page 2"},
		{Place{Kind: "spreadsheet", FirstLine: 1, LastLine: 2, Heading: "H"}, "lines 1-2", "lines 1–2"},
	} {
		if got := c.place.String(); got != c.text {
			t.Errorf("%+v: %q, want %q", c.place, got, c.text)
		}
		if got := c.place.Display(); got != c.display {
			t.Errorf("%+v on screen: %q, want %q", c.place, got, c.display)
		}
	}
}

// A heading comes from a file. In a locator it is one clean line.
func TestHeadingInALocatorIsOneCleanLine(t *testing.T) {
	p := Place{Kind: KindHTML, Heading: "Evil\x1b[2J\nheading\r\x07 ‮gnp.exe", CharStart: 0, CharEnd: 5}
	got := p.String()
	if strings.ContainsAny(got, "\x1b\n\r\x07‮") {
		t.Fatalf("the locator holds a control character: %q", got)
	}
	if !strings.HasPrefix(got, "Evil") || !strings.HasSuffix(got, ", characters 1-5") {
		t.Fatalf("locator %q", got)
	}
	if got := (Place{Kind: KindHTML, Heading: " \n\t "}).String(); got != NoHeading {
		t.Fatalf("a heading of white space: %q", got)
	}
}

func TestBeside(t *testing.T) {
	for kind, want := range map[string]string{
		KindMarkdown: "Guide / Install", KindPDF: "Guide / Install", KindText: "Guide / Install",
		KindDOCX: "Guide / Install", KindEPUB: "Guide / Install", "": "Guide / Install", KindHTML: "",
	} {
		if got := Beside(kind, "Guide / Install"); got != want {
			t.Errorf("Beside(%q) = %q, want %q", kind, got, want)
		}
	}
	// A Markdown heading that reads like a locator is still written.
	if got := Beside(KindMarkdown, "line 3"); got != "line 3" {
		t.Fatalf("got %q", got)
	}
}

func TestRedactHeading(t *testing.T) {
	redact := func(label string) string { return strings.ReplaceAll(label, "sk-secret-1234", "[redacted]") }
	loc := Place{Kind: KindHTML, Heading: "Keys / token sk-secret-1234", CharStart: 0, CharEnd: 80}.String()
	if got := RedactHeading(KindHTML, loc, "Keys / token sk-secret-1234", redact); got != "Keys / token [redacted], characters 1-80" {
		t.Fatalf("got %q", got)
	}
	// Nothing to redact, and a kind whose locator names no heading.
	plain := Place{Kind: KindHTML, Heading: "Keys", CharStart: 0, CharEnd: 80}.String()
	if got := RedactHeading(KindHTML, plain, "Keys", redact); got != plain {
		t.Fatalf("got %q", got)
	}
	if got := RedactHeading(KindMarkdown, "lines 1-2", "sk-secret-1234", redact); got != "lines 1-2" {
		t.Fatalf("got %q", got)
	}
	// The heading is redacted as the locator writes it. An invisible
	// character that splits the value in the file is gone from the locator,
	// where the value is whole again.
	for _, split := range []string{"\u200e", "\u202e", "\ufeff", "\x01", "\x7f", "\u0085", "\U000e0041", "\n", "\x1b"} {
		heading := "Keys / token sk-sec" + split + "ret-1234"
		loc := Place{Kind: KindHTML, Heading: heading, CharStart: 0, CharEnd: 80}.String()
		got := RedactHeading(KindHTML, loc, heading, redact)
		if strings.Contains(strings.ReplaceAll(got, "␛", ""), "secret") && !strings.Contains(loc, "␛") {
			t.Errorf("split by %q: the locator %q holds the value", split, got)
		}
		if strings.Contains(loc, "sk-secret-1234") && got != "Keys / token [redacted], characters 1-80" {
			t.Errorf("split by %q: got %q from %q", split, got, loc)
		}
	}
	// A heading redacted away entirely.
	if got := RedactHeading(KindHTML, "secret, characters 1-9", "secret", func(string) string { return "" }); got != "document, characters 1-9" {
		t.Fatalf("got %q", got)
	}
	// A locator that does not name the heading keeps nothing of it.
	for _, loc := range []string{"sk-secret-1234-and-more, characters 1-9", "other", "sk-secret-1234 plus tail", ""} {
		got := RedactHeading(KindHTML, loc, "sk-secret-1234", redact)
		if strings.Contains(got, "secret") || got != "[redacted]" {
			t.Errorf("RedactHeading(%q) = %q", loc, got)
		}
	}
}
