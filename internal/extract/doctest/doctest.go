// Package doctest builds small DOCX and EPUB files for tests. Nothing here
// is used outside tests.
package doctest

import (
	"archive/zip"
	"bytes"
	"fmt"
	"strings"
)

// Entry is one entry of an archive, in the order it is written.
type Entry struct {
	Name string
	Data string
	// Stored writes the entry without compression.
	Stored bool
}

// Zip writes the entries as a ZIP archive.
func Zip(entries ...Entry) []byte {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for _, e := range entries {
		method := zip.Deflate
		if e.Stored {
			method = zip.Store
		}
		f, err := w.CreateHeader(&zip.FileHeader{Name: e.Name, Method: method})
		if err != nil {
			panic(err)
		}
		if _, err := f.Write([]byte(e.Data)); err != nil {
			panic(err)
		}
	}
	if err := w.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// WordNS is the namespace declaration of a WordprocessingML document.
const WordNS = `xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main"`

// DocumentXML wraps body, the XML inside w:body, as word/document.xml.
func DocumentXML(body string) string {
	return `<?xml version="1.0" encoding="UTF-8" standalone="yes"?>` + "\n" +
		`<w:document ` + WordNS + `><w:body>` + body + `<w:sectPr/></w:body></w:document>`
}

// P is one paragraph with one run of text.
func P(text string) string {
	return `<w:p><w:r><w:t xml:space="preserve">` + escape(text) + `</w:t></w:r></w:p>`
}

// DOCX is a Word document whose body is the XML given, with the parts Word
// writes around it.
func DOCX(body string) []byte {
	return Zip(
		Entry{Name: "[Content_Types].xml", Data: `<?xml version="1.0"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types"/>`},
		Entry{Name: "_rels/.rels", Data: `<?xml version="1.0"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships"/>`},
		Entry{Name: "word/document.xml", Data: DocumentXML(body)},
	)
}

// Paragraphs is a Word document of one paragraph for each text.
func Paragraphs(texts ...string) []byte {
	var b strings.Builder
	for _, t := range texts {
		b.WriteString(P(t))
	}
	return DOCX(b.String())
}

// Chapter is one item of a book: an entry of the archive, a manifest item,
// and, unless NoSpine is set, an item of the spine.
type Chapter struct {
	// Name is the entry name relative to the OEBPS folder, and the href of
	// the manifest item unless Href is set.
	Name string
	Href string
	// Body is the XHTML inside the body element; Raw, when set, is the
	// whole file instead.
	Body string
	Raw  string
	// MediaType defaults to application/xhtml+xml.
	MediaType  string
	Properties string
	Linear     string
	NoSpine    bool
	// NoFile leaves the entry out of the archive.
	NoFile bool
}

// XHTML wraps body as an XHTML chapter.
func XHTML(body string) string {
	return `<?xml version="1.0" encoding="UTF-8"?>` + "\n" +
		`<html xmlns="http://www.w3.org/1999/xhtml"><head><title>t</title></head><body>` + body + `</body></html>`
}

// ContainerXML names the packages of a book.
func ContainerXML(rootfiles ...string) string {
	var b strings.Builder
	b.WriteString(`<?xml version="1.0"?><container version="1.0" xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles>`)
	for _, r := range rootfiles {
		fmt.Fprintf(&b, `<rootfile full-path="%s" media-type="application/oebps-package+xml"/>`, escape(r))
	}
	b.WriteString(`</rootfiles></container>`)
	return b.String()
}

// PackageXML is the package of the chapters: their manifest and spine.
func PackageXML(chapters ...Chapter) string {
	var manifest, spine strings.Builder
	for i, c := range chapters {
		href, media := c.Href, c.MediaType
		if href == "" {
			href = c.Name
		}
		if media == "" {
			media = "application/xhtml+xml"
		}
		props := ""
		if c.Properties != "" {
			props = ` properties="` + escape(c.Properties) + `"`
		}
		fmt.Fprintf(&manifest, `<item id="i%d" href="%s" media-type="%s"%s/>`, i, escape(href), escape(media), props)
		if c.NoSpine {
			continue
		}
		linear := ""
		if c.Linear != "" {
			linear = ` linear="` + escape(c.Linear) + `"`
		}
		fmt.Fprintf(&spine, `<itemref idref="i%d"%s/>`, i, linear)
	}
	return `<?xml version="1.0" encoding="UTF-8"?><package xmlns="http://www.idpf.org/2007/opf" version="3.0">` +
		`<metadata/><manifest>` + manifest.String() + `</manifest><spine>` + spine.String() + `</spine></package>`
}

// EPUBEntries are the entries of a book of the chapters, with its package
// at OEBPS/content.opf.
func EPUBEntries(chapters ...Chapter) []Entry {
	entries := []Entry{
		{Name: "mimetype", Data: "application/epub+zip", Stored: true},
		{Name: "META-INF/container.xml", Data: ContainerXML("OEBPS/content.opf")},
		{Name: "OEBPS/content.opf", Data: PackageXML(chapters...)},
	}
	for _, c := range chapters {
		if c.NoFile {
			continue
		}
		data := c.Raw
		if data == "" {
			data = XHTML(c.Body)
		}
		entries = append(entries, Entry{Name: "OEBPS/" + c.Name, Data: data})
	}
	return entries
}

// EPUB is a book of the chapters.
func EPUB(chapters ...Chapter) []byte { return Zip(EPUBEntries(chapters...)...) }

func escape(s string) string {
	return strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&quot;").Replace(s)
}

// proseSyllables make the words of Prose.
var proseSyllables = []string{
	"ka", "lo", "mi", "ren", "tu", "sa", "vel", "dor", "pi", "an",
	"bri", "cos", "fa", "gun", "hel", "ix", "jo", "lum", "nar", "ost",
	"pra", "quin", "ros", "sel", "tor", "ul", "vin", "wex", "yar", "zed",
}

// Prose is a deterministic text of paragraphs, each of words made-up words,
// for tests that need a document long enough to be told from another. The
// same seed gives the same text; different seeds give texts that share
// almost no run of words.
func Prose(seed uint64, paragraphs, words int) []string {
	x := seed*0x9e3779b97f4a7c15 + 1
	next := func(n int) int {
		x ^= x << 13
		x ^= x >> 7
		x ^= x << 17
		return int(x % uint64(n))
	}
	out := make([]string, paragraphs)
	for p := range out {
		var b strings.Builder
		for w := range words {
			if w > 0 {
				b.WriteByte(' ')
			}
			for range 2 + next(2) {
				b.WriteString(proseSyllables[next(len(proseSyllables))])
			}
		}
		b.WriteByte('.')
		out[p] = b.String()
	}
	return out
}
