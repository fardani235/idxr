package extract

import (
	"encoding/xml"
	"io"
	"strings"
	"unicode"
)

// docxMain is the part of a Word archive that holds the text of the
// document.
const docxMain = "word/document.xml"

// The namespaces of WordprocessingML, as Word writes it and as the strict
// form of the standard does, and of the markup that offers one content in
// two forms.
const (
	nsWord       = "http://schemas.openxmlformats.org/wordprocessingml/2006/main"
	nsWordStrict = "http://purl.oclc.org/ooxml/wordprocessingml/main"
	nsCompat     = "http://schemas.openxmlformats.org/markup-compatibility/2006"
)

// docxSkipped are the elements whose text is not text of the document body:
// a drawing or a picture and the text box in it, and text a tracked change
// deleted or moved away.
var docxSkipped = map[string]bool{
	"drawing": true, "pict": true, "txbxContent": true, "del": true, "moveFrom": true,
}

// DOCX reads a Word document into its canonical text: one line for each
// paragraph of the body, in document order, the paragraphs of table cells
// and content controls among them. A paragraph without text is an empty
// line, so the number of a line is the number of its paragraph, and every
// paragraph with text is a section.
//
// Only w:t holds text. A tab or a break inside a paragraph is one space, so
// a paragraph is always one line. Drawings, text boxes, and text a tracked
// change deleted or moved away are left out; headers, footers, notes, and
// comments are other parts of the archive and are never opened.
//
// Every error is a *DocError.
func DOCX(data []byte) (Document, error) {
	if len(data) > MaxDOCXBytes {
		return Document{}, tooLarge("larger than the %d MiB limit", MaxDOCXBytes>>20)
	}
	a, err := openArchive(data)
	if err != nil {
		return Document{}, err
	}
	part, err := a.read(docxMain)
	if err != nil {
		return Document{}, err
	}
	doc, err := docxDocument(part)
	if err != nil {
		return Document{}, xmlProblem(docxMain, err)
	}
	return doc, nil
}

// docxDocument reads the XML of the main document part.
func docxDocument(part []byte) (Document, error) {
	var (
		r          = newXMLReader(part)
		b          strings.Builder
		sections   []Section
		paragraphs int
		body       int  // depth of the open w:body, or 0
		para       int  // depth of the open paragraph, or 0
		paraStart  int  // where its text starts
		paraText   bool // it holds text that is not white space
		text       int  // depth of the open w:t, or 0
		skip       int  // depth of the open element that is left out, or 0
		sawBody    bool
	)
	put := func(s string) error {
		if b.Len()+len(s) > MaxDocumentText {
			return errTooMuchText
		}
		b.WriteString(s)
		return nil
	}
	for {
		tok, err := r.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return Document{}, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			if skip > 0 {
				continue
			}
			word := t.Name.Space == nsWord || t.Name.Space == nsWordStrict
			switch {
			case word && docxSkipped[t.Name.Local], t.Name.Space == nsCompat && t.Name.Local == "Fallback":
				// The fallback of an alternate content repeats its choice.
				skip = r.depth
			case !word:
			case t.Name.Local == "body" && body == 0:
				body, sawBody = r.depth, true
			case body == 0:
			case t.Name.Local == "p" && para == 0:
				if paragraphs++; paragraphs > MaxDOCXParagraphs {
					return Document{}, tooLarge("holds more paragraphs than the limit of %d", MaxDOCXParagraphs)
				}
				para, paraStart, paraText = r.depth, b.Len(), false
			case para == 0:
			case t.Name.Local == "t" && text == 0:
				text = r.depth
			case t.Name.Local == "tab", t.Name.Local == "br", t.Name.Local == "cr":
				if err := put(" "); err != nil {
					return Document{}, err
				}
			case t.Name.Local == "noBreakHyphen":
				if err := put("-"); err != nil {
					return Document{}, err
				}
				paraText = true
			}
		case xml.EndElement:
			// The reader has already counted the element out: it was open
			// at one more than the depth now.
			open := r.depth + 1
			switch {
			case skip > 0:
				if open == skip {
					skip = 0
				}
			case open == text:
				text = 0
			case open == para:
				if paraText {
					sections = append(sections, Section{Start: paraStart, End: b.Len()})
				}
				if err := put("\n"); err != nil {
					return Document{}, err
				}
				para = 0
			case open == body:
				body = 0
			}
		case xml.CharData:
			if skip > 0 || text == 0 {
				continue
			}
			s, letters := docxLine(t)
			if err := put(s); err != nil {
				return Document{}, err
			}
			paraText = paraText || letters
		}
	}
	if !sawBody {
		return Document{}, unreadable("%s has no document body", quoted(docxMain))
	}
	return Document{Text: b.String(), Sections: sections}, nil
}

// docxLine is the text of a run as part of one line: a line break or any
// other control character in it is a space. shown reports whether it holds
// anything but white space.
func docxLine(text []byte) (line string, shown bool) {
	clean := true
	for _, c := range text {
		if c < 0x20 || c == 0x7f || c >= 0x80 {
			clean = false
			break
		}
		if c != ' ' {
			shown = true
		}
	}
	if clean {
		return string(text), shown
	}
	shown = false
	line = strings.Map(func(r rune) rune {
		// The separators a viewer breaks a line at are control characters
		// or the two Unicode ones.
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		if !unicode.IsSpace(r) {
			shown = true
		}
		return r
	}, string(text))
	return line, shown
}
