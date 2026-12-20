package extract

import (
	"reflect"
	"strings"
	"testing"

	"idxr/internal/extract/doctest"
)

func mustDOCX(t *testing.T, body string) Document {
	t.Helper()
	d, err := DOCX(doctest.DOCX(body))
	if err != nil {
		t.Fatalf("DOCX: %v", err)
	}
	return d
}

// paragraphs are the lines of the canonical text: one for each paragraph.
func paragraphs(d Document) []string {
	return strings.Split(strings.TrimSuffix(d.Text, "\n"), "\n")
}

func TestDOCXParagraphsInOrder(t *testing.T) {
	body := doctest.P("First body paragraph.") +
		`<w:tbl><w:tblPr/><w:tr><w:tc>` + doctest.P("Cell one.") + `</w:tc><w:tc>` + doctest.P("Cell two.") + doctest.P("Cell two, second paragraph.") + `</w:tc></w:tr>` +
		`<w:tr><w:tc><w:tbl><w:tr><w:tc>` + doctest.P("Nested cell.") + `</w:tc></w:tr></w:tbl>` + doctest.P("After the nested table.") + `</w:tc></w:tr></w:tbl>` +
		`<w:sdt><w:sdtContent>` + doctest.P("Inside a content control.") + `</w:sdtContent></w:sdt>` +
		doctest.P("Last body paragraph.")
	d := mustDOCX(t, body)
	want := []string{"First body paragraph.", "Cell one.", "Cell two.", "Cell two, second paragraph.", "Nested cell.",
		"After the nested table.", "Inside a content control.", "Last body paragraph."}
	if got := paragraphs(d); !reflect.DeepEqual(got, want) {
		t.Fatalf("paragraphs\n got %q\nwant %q", got, want)
	}
	if len(d.Sections) != len(want) {
		t.Fatalf("%d sections for %d paragraphs", len(d.Sections), len(want))
	}
	for i, s := range d.Sections {
		if got := d.Text[s.Start:s.End]; got != want[i] || len(s.HeadingPath) != 0 {
			t.Fatalf("section %d is %q under %v", i, got, s.HeadingPath)
		}
	}
}

func TestDOCXEmptyParagraphsKeepTheNumbers(t *testing.T) {
	d := mustDOCX(t, doctest.P("one")+`<w:p/>`+`<w:p><w:pPr><w:jc w:val="center"/></w:pPr></w:p>`+doctest.P("   ")+doctest.P("five")+`<w:p/>`)
	if got, want := paragraphs(d), []string{"one", "", "", "   ", "five", ""}; !reflect.DeepEqual(got, want) {
		t.Fatalf("paragraphs %q, want %q", got, want)
	}
	// Only a paragraph with text is a section, and its line is its number.
	var lines []int
	for _, s := range d.Sections {
		lines = append(lines, 1+strings.Count(d.Text[:s.Start], "\n"))
	}
	if !reflect.DeepEqual(lines, []int{1, 5}) {
		t.Fatalf("sections at paragraphs %v, want 1 and 5", lines)
	}
}

func TestDOCXRunsTabsAndBreaks(t *testing.T) {
	d := mustDOCX(t, `<w:p><w:r><w:rPr><w:b/></w:rPr><w:t>Bold</w:t></w:r><w:r><w:t xml:space="preserve"> and plain</w:t></w:r>`+
		`<w:r><w:tab/><w:t>tabbed</w:t><w:br/><w:t>broken</w:t><w:cr/><w:t>again</w:t></w:r>`+
		`<w:r><w:t>non</w:t><w:noBreakHyphen/><w:t>breaking</w:t></w:r>`+
		"<w:r><w:t>line\nfeed\ttab\r\nreturn sep\u0085nel</w:t></w:r></w:p>"+doctest.P("next"))
	want := []string{"Bold and plain tabbed broken againnon-breakingline feed tab return sep nel", "next"}
	if got := paragraphs(d); !reflect.DeepEqual(got, want) {
		t.Fatalf("paragraphs\n got %q\nwant %q", got, want)
	}
}

func TestDOCXLeavesOutWhatIsNotBodyText(t *testing.T) {
	body := `<w:p><w:r><w:t>Kept start. </w:t></w:r>` +
		`<w:del w:id="1"><w:r><w:delText>DELETED-TEXT</w:delText><w:t>DELETED-RUN</w:t></w:r></w:del>` +
		`<w:ins w:id="2"><w:r><w:t>Inserted. </w:t></w:r></w:ins>` +
		`<w:moveFrom><w:r><w:t>MOVED-AWAY</w:t></w:r></w:moveFrom><w:moveTo><w:r><w:t>Moved here. </w:t></w:r></w:moveTo>` +
		`<w:r><w:fldChar w:fldCharType="begin"/><w:instrText>PAGE-INSTRUCTION</w:instrText><w:fldChar w:fldCharType="end"/></w:r>` +
		`<w:r><w:drawing><wp:inline xmlns:wp="urn:wp"><a:graphic xmlns:a="urn:a"><wps:txbx xmlns:wps="urn:wps"><w:txbxContent>` + doctest.P("TEXT-BOX") + `</w:txbxContent></wps:txbx></a:graphic></wp:inline></w:drawing></w:r>` +
		`<w:r><w:pict><v:textbox xmlns:v="urn:v"><w:txbxContent>` + doctest.P("PICT-BOX") + `</w:txbxContent></v:textbox></w:pict></w:r>` +
		`<mc:AlternateContent xmlns:mc="http://schemas.openxmlformats.org/markup-compatibility/2006"><mc:Choice Requires="wps"><w:r><w:t>Choice. </w:t></w:r></mc:Choice><mc:Fallback><w:r><w:t>FALLBACK</w:t></w:r></mc:Fallback></mc:AlternateContent>` +
		`<w:r><w:footnoteReference w:id="3"/><w:commentReference w:id="4"/><w:t>Kept end.</w:t></w:r>` +
		`<x:t xmlns:x="urn:other">OTHER-NAMESPACE</x:t></w:p>` +
		doctest.P("Second paragraph.")
	d := mustDOCX(t, body)
	want := []string{"Kept start. Inserted. Moved here. Choice. Kept end.", "Second paragraph."}
	if got := paragraphs(d); !reflect.DeepEqual(got, want) {
		t.Fatalf("paragraphs\n got %q\nwant %q", got, want)
	}
}

// Headers, footers, notes, and comments are other parts of the archive.
func TestDOCXReadsOnlyTheMainPart(t *testing.T) {
	part := func(root, text string) string {
		return `<w:` + root + ` ` + doctest.WordNS + `><w:p><w:r><w:t>` + text + `</w:t></w:r></w:p></w:` + root + `>`
	}
	data := doctest.Zip(
		doctest.Entry{Name: "word/document.xml", Data: doctest.DocumentXML(doctest.P("Only the body."))},
		doctest.Entry{Name: "word/header1.xml", Data: part("hdr", "HEADER")},
		doctest.Entry{Name: "word/footer1.xml", Data: part("ftr", "FOOTER")},
		doctest.Entry{Name: "word/footnotes.xml", Data: part("footnotes", "FOOTNOTE")},
		doctest.Entry{Name: "word/endnotes.xml", Data: part("endnotes", "ENDNOTE")},
		doctest.Entry{Name: "word/comments.xml", Data: part("comments", "COMMENT")},
		doctest.Entry{Name: "word/broken.xml", Data: "<not closed"},
	)
	d, err := DOCX(data)
	if err != nil || d.Text != "Only the body.\n" {
		t.Fatalf("text %q, %v", d.Text, err)
	}
}

func TestDOCXStrictNamespace(t *testing.T) {
	xml := `<w:document xmlns:w="http://purl.oclc.org/ooxml/wordprocessingml/main"><w:body><w:p><w:r><w:t>Strict form.</w:t></w:r></w:p></w:body></w:document>`
	d, err := DOCX(doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: xml}))
	if err != nil || d.Text != "Strict form.\n" {
		t.Fatalf("text %q, %v", d.Text, err)
	}
	// Another prefix for the same namespace is the same element.
	xml = `<x:document xmlns:x="http://schemas.openxmlformats.org/wordprocessingml/2006/main"><x:body><x:p><x:r><x:t>Other prefix.</x:t></x:r></x:p></x:body></x:document>`
	d, err = DOCX(doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: xml}))
	if err != nil || d.Text != "Other prefix.\n" {
		t.Fatalf("text %q, %v", d.Text, err)
	}
}

func TestDOCXMalformedIsUnreadable(t *testing.T) {
	whole := doctest.DocumentXML(doctest.P("A paragraph of text.") + doctest.P("Another one."))
	for _, c := range []struct {
		name string
		data []byte
		say  string
	}{
		{"not a zip archive", []byte("This is plain text with a .docx name, long enough to hold a record."), "zip"},
		{"an empty file", nil, "zip"},
		{"an old .doc file", append([]byte{0xD0, 0xCF, 0x11, 0xE0, 0xA1, 0xB1, 0x1A, 0xE1}, make([]byte, 600)...), "zip"},
		{"no main part", doctest.Zip(doctest.Entry{Name: "word/styles.xml", Data: "<w/>"}), "word/document.xml"},
		{"the main part under another case", doctest.Zip(doctest.Entry{Name: "Word/Document.xml", Data: whole}), "word/document.xml"},
		{"XML cut short", doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: whole[:len(whole)-40]}), "word/document.xml"},
		{"not XML", doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: "<w:document><<<"}), "word/document.xml"},
		{"mismatched tags", doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: strings.Replace(whole, "</w:p>", "</w:r>", 1)}), "word/document.xml"},
		{"no body", doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: `<w:document ` + doctest.WordNS + `><w:p><w:r><w:t>text</w:t></w:r></w:p></w:document>`}), "no document body"},
		{"plain text as the main part", doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: "no markup here"}), "no document body"},
		{"nested too deep", doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: doctest.DocumentXML(strings.Repeat("<w:tbl>", 400))}), "word/document.xml"},
		{"a tag past the token limit", doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: `<w:document ` + doctest.WordNS + strings.Repeat(` a=""`, 300_000) + `/>`}), "word/document.xml"},
	} {
		_, err := DOCX(c.data)
		if err == nil {
			t.Errorf("%s: read without an error", c.name)
			continue
		}
		de := docProblem(t, err)
		if de.TooLarge || !strings.Contains(de.Reason, c.say) {
			t.Errorf("%s: %+v does not say %q as unreadable", c.name, de, c.say)
		}
	}
}

func TestDOCXLimits(t *testing.T) {
	t.Run("paragraphs at the limit", func(t *testing.T) {
		d := mustDOCX(t, strings.Repeat("<w:p/>", MaxDOCXParagraphs-1)+doctest.P("the last one"))
		if n := strings.Count(d.Text, "\n"); n != MaxDOCXParagraphs || len(d.Sections) != 1 {
			t.Fatalf("%d paragraphs, %d sections", n, len(d.Sections))
		}
	})
	t.Run("too many paragraphs", func(t *testing.T) {
		_, err := DOCX(doctest.DOCX(strings.Repeat("<w:p/>", MaxDOCXParagraphs+1)))
		wantTooLarge(t, err, "paragraphs")
	})
	t.Run("too much text", func(t *testing.T) {
		// 33 MiB of text does not fit the archive budget, which is checked
		// first: the text limit is never reached through a real archive.
		run := `<w:r><w:t>` + strings.Repeat("word ", 100_000) + `</w:t></w:r>`
		_, err := DOCX(doctest.DOCX(`<w:p>` + strings.Repeat(run, 68) + `</w:p>`))
		wantTooLarge(t, err)
	})
	t.Run("larger than the limit", func(t *testing.T) {
		_, err := DOCX(make([]byte, MaxDOCXBytes+1))
		wantTooLarge(t, err, "64 MiB")
	})
	t.Run("a long paragraph is one line", func(t *testing.T) {
		long := strings.Repeat("A long paragraph of several sentences. ", 2000)
		d := mustDOCX(t, doctest.P("short")+doctest.P(long)+doctest.P("short again"))
		if got := paragraphs(d); len(got) != 3 || got[1] != long {
			t.Fatalf("%d paragraphs", len(got))
		}
	})
}

func FuzzDOCXBody(f *testing.F) {
	f.Add(doctest.P("one") + `<w:p/>` + doctest.P("two"))
	f.Add(`<w:tbl><w:tr><w:tc><w:p><w:r><w:t>c</w:t><w:tab/></w:r></w:p></w:tc></w:tr></w:tbl>`)
	f.Add(`<w:p><w:del><w:r><w:t>x</w:t></w:r></w:del><w:p><w:r><w:t>nested</w:t></w:r></w:p></w:p>`)
	f.Fuzz(func(t *testing.T, body string) {
		d, err := docxDocument([]byte(doctest.DocumentXML(body)))
		if err != nil {
			return
		}
		lines := strings.Count(d.Text, "\n")
		if d.Text != "" && !strings.HasSuffix(d.Text, "\n") {
			t.Fatalf("the text does not end a line: %q", d.Text)
		}
		end := 0
		for _, s := range d.Sections {
			if s.Start < end || s.End <= s.Start || s.End > len(d.Text) {
				t.Fatalf("section [%d,%d) after %d", s.Start, s.End, end)
			}
			text := d.Text[s.Start:s.End]
			if strings.Contains(text, "\n") || strings.TrimSpace(text) == "" {
				t.Fatalf("a section is not one line of text: %q", text)
			}
			if s.Start > 0 && d.Text[s.Start-1] != '\n' {
				t.Fatalf("a section does not start a line")
			}
			end = s.End
		}
		if len(d.Sections) > lines {
			t.Fatalf("%d sections in %d paragraphs", len(d.Sections), lines)
		}
	})
}
