package extract

import (
	"bytes"
	"errors"
	"fmt"
	"unicode/utf8"

	"idxr/internal/safetext"
)

// Size limits for one source file, by kind. A file above its limit is
// reported and skipped, so one huge file cannot exhaust memory. The indexer
// and the source view read a file with the same limit.
const (
	MaxMarkdownBytes = 16 << 20
	MaxPDFBytes      = 256 << 20
	// MaxDocumentBytes bounds a plain text file and an HTML file.
	MaxDocumentBytes = 16 << 20
	MaxDOCXBytes     = 64 << 20
	MaxEPUBBytes     = 128 << 20
)

// Limits on what reading one document may produce or hold, whatever the size
// of the file. They are checked while the document is read, so a file
// crafted to expand is refused before the memory exists.
const (
	// MaxHTMLDecoded bounds an HTML file decoded to UTF-8. No character set
	// decodes to more than four times its bytes.
	MaxHTMLDecoded = 4*MaxDocumentBytes + 1024
	// MaxDocumentText bounds the canonical text of one file.
	MaxDocumentText = 32 << 20
	// MaxHTMLNodes and MaxHTMLDepth bound the tree of one HTML document or
	// one EPUB chapter. MaxHTMLAttrs bounds the attributes of its elements
	// together: the parser keeps a record of each.
	MaxHTMLNodes = 200_000
	MaxHTMLDepth = 1000
	MaxHTMLAttrs = 2 * MaxHTMLNodes
	// MaxArchiveEntries and MaxZipDirectoryBytes bound the directory of a
	// DOCX or EPUB archive.
	MaxArchiveEntries    = 10_000
	MaxZipDirectoryBytes = 8 << 20
	// MaxArchiveXMLBytes bounds the XML and HTML parts read from one
	// archive, uncompressed and together.
	MaxArchiveXMLBytes = 32 << 20
	// MaxDOCXParagraphs and MaxEPUBChapters bound the units of one file.
	MaxDOCXParagraphs = 100_000
	MaxEPUBChapters   = 2000
	// MaxXMLDepth bounds the nesting of the XML parts of an archive, and
	// MaxXMLTokenBytes one tag or one run of text in them. The XML reader
	// keeps a record for every open element and for every attribute of a
	// tag, so both are held before the records exist.
	MaxXMLDepth      = 256
	MaxXMLTokenBytes = 1 << 20
)

// MaxBytes is the size limit of a file of kind k. A kind this build does not
// know is read with the smallest limit.
func MaxBytes(k Kind) int64 {
	switch k {
	case KindPDF:
		return MaxPDFBytes
	case KindDOCX:
		return MaxDOCXBytes
	case KindEPUB:
		return MaxEPUBBytes
	case KindText, KindHTML:
		return MaxDocumentBytes
	}
	return MaxMarkdownBytes
}

// DocError says why a document cannot be indexed. TooLarge is set when a
// limit was passed, and unset when the file cannot be read as its format.
// Reason is one clean line of bounded length, safe to store and to show.
type DocError struct {
	TooLarge bool
	Reason   string
}

func (e *DocError) Error() string { return e.Reason }

// maxReason bounds the reason of a DocError.
const maxReason = 200

func unreadable(format string, args ...any) error {
	return &DocError{Reason: safetext.Truncate(safetext.Line(fmt.Sprintf(format, args...)), maxReason)}
}

func tooLarge(format string, args ...any) error {
	return &DocError{TooLarge: true, Reason: safetext.Truncate(safetext.Line(fmt.Sprintf(format, args...)), maxReason)}
}

// ErrTooManySections is returned when a document has more headings than the
// caller's bound: it would be cut into more passages than one file may add.
var ErrTooManySections = errors.New("more sections than the limit")

// Document is the canonical text of a file and the sections it is cut at.
// The text is the source of truth for a locator: extracting the same bytes
// again gives the same text, so a stored line or character range names the
// same passage. Sections are in text order and do not overlap; text between
// two sections is white space.
type Document struct {
	Text     string
	Sections []Section
}

// Text reads a plain text file: UTF-8 without a NUL byte, kept as it is, as
// one section. Nothing in it is read as Markdown.
func Text(data []byte) (Document, error) {
	if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
		return Document{}, unreadable("not UTF-8 text")
	}
	text := string(data)
	doc := Document{Text: text}
	if len(text) > 0 {
		doc.Sections = []Section{{Start: 0, End: len(text)}}
	}
	return doc, nil
}

// quoted is a value from a file as a reason shows it: short and on one line.
func quoted(s string) string {
	return `"` + safetext.Truncate(safetext.Line(s), 60) + `"`
}
