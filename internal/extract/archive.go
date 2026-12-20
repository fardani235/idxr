package extract

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"strings"

	"golang.org/x/net/html/charset"
)

// The records of a ZIP archive this file reads by itself, before the
// archive is opened.
const (
	zipEndSig       = 0x06054b50 // end of central directory
	zipEndLen       = 22
	zipLocator64Sig = 0x07064b50 // ZIP64 end of central directory locator
	zipLocator64Len = 20
	zipEnd64Sig     = 0x06064b50 // ZIP64 end of central directory
	zipEnd64Len     = 56
	zipHeaderSig    = 0x02014b50 // one entry of the central directory
	zipHeaderLen    = 46
)

// zipPreflight checks the directory of a ZIP archive from its bytes, before
// archive/zip builds a record for every entry: it returns the number of
// entries, or an error for an archive with more than MaxArchiveEntries, a
// directory above MaxZipDirectoryBytes, or a layout that is not the plain
// one a DOCX or an EPUB has.
//
// archive/zip does not stop at the number of entries the archive declares:
// it reads directory entries from the declared offset for as long as they
// parse. So the declared numbers are not trusted here either. The entries
// are walked from that offset, and the walk must end, after exactly the
// declared number of them, exactly where the end record begins. An archive
// that passes holds no entry archive/zip could read beyond those, and one
// that does not is refused as malformed, which no well-formed archive is.
//
// The layout is held to what leaves archive/zip no choice of its own: the
// end record is the last one in the file and its comment ends the file, and
// the directory sits right before it, with no bytes in front of the archive.
func zipPreflight(data []byte) (entries int, err error) {
	malformed := func(why string) (int, error) {
		return 0, unreadable("not a valid zip archive: %s", why)
	}
	// The end record: the last signature in the tail it can lie in.
	tail := max(len(data)-(zipEndLen+0xffff), 0)
	if len(data) < zipEndLen {
		return malformed("it has no end record")
	}
	end := bytes.LastIndex(data[tail:len(data)-zipEndLen+4], []byte{0x50, 0x4b, 0x05, 0x06})
	if end < 0 {
		return malformed("it has no end record")
	}
	end += tail
	rec := data[end : end+zipEndLen]
	if comment := int(binary.LittleEndian.Uint16(rec[20:])); end+zipEndLen+comment != len(data) {
		return malformed("its end record does not end the file")
	}
	if binary.LittleEndian.Uint16(rec[4:]) != 0 || binary.LittleEndian.Uint16(rec[6:]) != 0 {
		return malformed("it spans several disks")
	}
	records := uint64(binary.LittleEndian.Uint16(rec[10:]))
	dirSize := uint64(binary.LittleEndian.Uint32(rec[12:]))
	dirOffset := uint64(binary.LittleEndian.Uint32(rec[16:]))
	dirEnd := uint64(end)

	// archive/zip reads the ZIP64 record when one of these says so and the
	// locator in front of the end record is whole; so does this.
	if records == 0xffff || dirSize == 0xffff || dirOffset == 0xffffffff {
		if at, ok := zip64End(data, end); ok {
			if at > uint64(len(data)) || uint64(len(data))-at < zipEnd64Len {
				return malformed("its ZIP64 end record is outside the file")
			}
			r64 := data[at : at+zipEnd64Len]
			if binary.LittleEndian.Uint32(r64) != zipEnd64Sig {
				return malformed("its ZIP64 end record is missing")
			}
			records64 := binary.LittleEndian.Uint64(r64[32:])
			size64 := binary.LittleEndian.Uint64(r64[40:])
			offset64 := binary.LittleEndian.Uint64(r64[48:])
			// A directory of exactly 0xffff bytes asks for the ZIP64 record
			// without needing it. The two records must then agree, so the
			// answer does not rest on which of them a reader prefers.
			if records != 0xffff && dirOffset != 0xffffffff && dirSize != 0xffffffff &&
				(records64 != records || size64 != dirSize || offset64 != dirOffset || at != dirOffset+dirSize) {
				return malformed("its two end records disagree")
			}
			records, dirSize, dirOffset, dirEnd = records64, size64, offset64, at
		}
	}

	switch {
	case records > MaxArchiveEntries:
		return 0, tooLarge("holds more archive entries than the limit of %d", MaxArchiveEntries)
	case dirSize > MaxZipDirectoryBytes:
		return 0, tooLarge("its archive directory is larger than the %d MiB limit", MaxZipDirectoryBytes>>20)
	case dirOffset > dirEnd || dirEnd-dirOffset != dirSize:
		// Bytes in front of the archive, or between the directory and its
		// end record, move where a reader looks for the entries.
		return malformed("its directory is not where the end record says")
	}

	// Walk the entries as archive/zip does: each is a fixed header and three
	// fields of the lengths it names.
	pos, stop := int(dirOffset), int(dirEnd)
	for n := uint64(0); ; n++ {
		if pos == stop {
			if n != records {
				return malformed("its directory holds another number of entries than it declares")
			}
			return int(n), nil
		}
		if n == records || stop-pos < zipHeaderLen || binary.LittleEndian.Uint32(data[pos:]) != zipHeaderSig {
			return malformed("its directory holds another number of entries than it declares")
		}
		h := data[pos : pos+zipHeaderLen]
		pos += zipHeaderLen + int(binary.LittleEndian.Uint16(h[28:])) +
			int(binary.LittleEndian.Uint16(h[30:])) + int(binary.LittleEndian.Uint16(h[32:]))
		if pos > stop {
			return malformed("an entry of its directory is cut short")
		}
	}
}

// zip64End is the offset of the ZIP64 end record that the locator in front
// of the end record at end names, when that locator is whole.
func zip64End(data []byte, end int) (uint64, bool) {
	at := end - zipLocator64Len
	if at < 0 {
		return 0, false
	}
	loc := data[at:end]
	if binary.LittleEndian.Uint32(loc) != zipLocator64Sig ||
		binary.LittleEndian.Uint32(loc[4:]) != 0 || binary.LittleEndian.Uint32(loc[16:]) != 1 {
		return 0, false
	}
	return binary.LittleEndian.Uint64(loc[8:]), true
}

// archive is an opened DOCX or EPUB: its entries by name, and how much of
// the uncompressed budget is left. Nothing is ever written to disk.
type archive struct {
	files map[string]*zip.File
	// twice holds the names more than one entry has. Readers of an archive
	// disagree about which of two such entries is the part, so a part that
	// is named twice is not read at all.
	twice map[string]bool
	left  int64
}

// openArchive checks the directory of data and opens it. Every error is a
// *DocError.
func openArchive(data []byte) (*archive, error) {
	want, err := zipPreflight(data)
	if err != nil {
		return nil, err
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil && !(errors.Is(err, zip.ErrInsecurePath) && zr != nil) {
		// A name that would leave a folder is no danger here: no entry is
		// written anywhere, and a part is looked up by its exact name.
		return nil, unreadable("not a valid zip archive: %s", err.Error())
	}
	if len(zr.File) != want || len(zr.File) > MaxArchiveEntries {
		return nil, unreadable("not a valid zip archive: its directory holds another number of entries than it declares")
	}
	a := &archive{files: make(map[string]*zip.File, len(zr.File)), twice: map[string]bool{}, left: MaxArchiveXMLBytes}
	for _, f := range zr.File {
		if _, dup := a.files[f.Name]; dup {
			a.twice[f.Name] = true
		}
		a.files[f.Name] = f
	}
	return a, nil
}

// has reports whether the archive holds an entry of that exact name.
func (a *archive) has(name string) bool {
	_, ok := a.files[name]
	return ok
}

// read returns the uncompressed bytes of the entry name. What it reads is
// taken from the budget of the archive, whether or not the entry was read
// before, so an archive that names one large part many times is stopped
// like one of many large parts. A missing entry is a *DocError that says it
// is missing.
func (a *archive) read(name string) ([]byte, error) {
	f, ok := a.files[name]
	switch {
	case !ok:
		return nil, unreadable("the archive has no %s", quoted(name))
	case a.twice[name]:
		return nil, unreadable("the archive holds %s more than once", quoted(name))
	case f.Flags&0x1 != 0:
		return nil, unreadable("%s is encrypted", quoted(name))
	case f.UncompressedSize64 > uint64(a.left):
		return nil, a.overBudget()
	}
	rc, err := f.Open()
	if err != nil {
		return nil, unreadable("%s cannot be read: %s", quoted(name), err.Error())
	}
	defer rc.Close()
	// The entry is read into one buffer of the size it declares, which is
	// within the budget. The size is not trusted: an entry that holds more
	// is refused, and so is one that holds less.
	buf := make([]byte, f.UncompressedSize64)
	n, err := io.ReadFull(rc, buf)
	a.left -= int64(n)
	if err == nil {
		// One more read verifies the checksum at the end of the entry.
		var one [1]byte
		if m, rerr := io.ReadFull(rc, one[:]); m > 0 {
			err = errors.New("it holds more than it declares")
		} else if rerr != io.EOF {
			err = rerr
		}
	}
	if err != nil {
		return nil, unreadable("%s cannot be read: %s", quoted(name), err.Error())
	}
	return buf, nil
}

func (a *archive) overBudget() error {
	return tooLarge("its text parts hold more than %d MiB uncompressed", MaxArchiveXMLBytes>>20)
}

// xmlSource feeds an XML decoder one byte at a time and counts the bytes
// one token takes. The decoder builds a record for every attribute of a tag
// before it returns the tag, each several times the size of a short
// attribute, so a tag is held to MaxXMLTokenBytes while it is read.
type xmlSource struct {
	data  []byte
	pos   int
	token int // bytes read since the last token was returned
}

var errXMLToken = errors.New("one tag or run of text is longer than the limit")

func (s *xmlSource) ReadByte() (byte, error) {
	if s.pos >= len(s.data) {
		return 0, io.EOF
	}
	room := s.room()
	if room <= 0 {
		return 0, errXMLToken
	}
	b := s.data[s.pos]
	s.pos++
	s.token++
	return b, nil
}

func (s *xmlSource) Read(p []byte) (int, error) {
	if s.pos >= len(s.data) {
		return 0, io.EOF
	}
	room := s.room()
	if room <= 0 {
		return 0, errXMLToken
	}
	n := copy(p, s.data[s.pos:min(len(s.data), s.pos+room)])
	s.pos += n
	s.token += n
	return n, nil
}

// room is how many bytes of the current token may still be read. The XML
// decoder reads the '<' that ends a text run before putting it back as the
// first byte of the next token, so that one lookahead byte is allowed when
// the run itself is exactly at the limit.
func (s *xmlSource) room() int {
	room := MaxXMLTokenBytes - s.token
	if room == 0 && s.pos < len(s.data) && s.data[s.pos] == '<' {
		return 1
	}
	return room
}

// The bounds of the namespaces and the names of an XML part. A part keeps
// what it declares for as long as the declaring element is open, so what an
// open element may hold is bounded, and with MaxXMLDepth what all of them
// hold together.
const (
	// maxXMLBindings is the most namespace declarations in scope at once.
	// Word declares about forty on the root of a document.
	maxXMLBindings = 1024
	// maxXMLName is the longest element name, and the longest namespace
	// prefix, in bytes.
	maxXMLName = 256
)

// xmlKnown are the namespaces whose elements a reader of a part tells
// apart. An element of any other namespace, or of none, has an empty
// Name.Space.
var xmlKnown = []string{nsWord, nsWordStrict, nsCompat}

// xmlOpen is one open element: its name as it is written, for its end tag
// to be compared with, and how many namespaces it declared.
type xmlOpen struct {
	name     xml.Name
	bindings int
}

// xmlReader reads the tokens of one XML part of an archive within fixed
// bounds: the nesting, the size of one token, and the names and namespaces
// that are in scope.
//
// It reads the raw tokens of the decoder and keeps the open elements and
// the namespaces itself. The decoder's own bookkeeping keeps a record for
// every namespace declaration of every open element, however many a tag
// repeats, so a part of a few nested tags of nothing but declarations
// would hold many times its size.
type xmlReader struct {
	src   *xmlSource
	dec   *xml.Decoder
	depth int // the open elements
	open  []xmlOpen
	// bound are the prefixes declared by the open elements, innermost last,
	// and scope what each prefix is bound to, innermost last: an index
	// into xmlKnown and one, or 0 for another namespace.
	bound []string
	scope map[string][]uint8
}

func newXMLReader(data []byte) *xmlReader {
	utf16 := ""
	switch {
	case bytes.HasPrefix(data, []byte{0xEF, 0xBB, 0xBF}):
		// A UTF-8 byte order mark is not part of the document.
		data = data[3:]
	case bytes.HasPrefix(data, []byte{0xFF, 0xFE}):
		utf16 = "utf-16le"
	case bytes.HasPrefix(data, []byte{0xFE, 0xFF}):
		utf16 = "utf-16be"
	}
	if utf16 != "" {
		// The XML reader takes UTF-8 only. UTF-16 is at most half again as
		// long in UTF-8, and a part is already within the archive budget.
		if decoded, err := decodeWith(data[2:], utf16, int64(len(data))*2); err == nil {
			data = decoded
		}
	}
	src := &xmlSource{data: data}
	dec := xml.NewDecoder(src)
	dec.Strict = true
	dec.Entity = xml.HTMLEntity
	dec.CharsetReader = func(label string, input io.Reader) (io.Reader, error) {
		if utf16 != "" {
			return input, nil // decoded above, whatever the declaration says
		}
		return charset.NewReaderLabel(label, input)
	}
	return &xmlReader{src: src, dec: dec, scope: map[string][]uint8{}}
}

// The errors of an XML part that passes a bound or is not well formed in a
// way the decoder leaves to its caller.
var (
	errXMLDepth      = errors.New("its elements are nested deeper than the limit")
	errXMLNamespaces = errors.New("it declares more namespaces at once than the limit")
	errXMLName       = errors.New("a name in it is longer than the limit")
	errXMLMismatch   = errors.New("an end tag does not match its start tag")
)

// next returns the next token, io.EOF at the end of a whole document, and
// any other error for XML that cannot be read or passes a bound. The name
// of a start element has the namespace it is bound to in Name.Space when
// that is one of xmlKnown, and "" otherwise; attribute names are as they
// are written. The token is only valid until the next call.
func (r *xmlReader) next() (xml.Token, error) {
	r.src.token = 0
	tok, err := r.dec.RawToken()
	if err != nil {
		if err == io.EOF && len(r.open) > 0 {
			return nil, io.ErrUnexpectedEOF
		}
		return nil, err
	}
	switch t := tok.(type) {
	case xml.StartElement:
		if len(r.open) >= MaxXMLDepth {
			return nil, errXMLDepth
		}
		if len(t.Name.Space) > maxXMLName || len(t.Name.Local) > maxXMLName {
			return nil, errXMLName
		}
		declared := 0
		for _, a := range t.Attr {
			prefix := ""
			switch {
			case a.Name.Space == "xmlns":
				prefix = a.Name.Local
			case a.Name.Space == "" && a.Name.Local == "xmlns":
			default:
				continue
			}
			if len(prefix) > maxXMLName {
				return nil, errXMLName
			}
			if len(r.bound) >= maxXMLBindings {
				return nil, errXMLNamespaces
			}
			prefix = strings.Clone(prefix) // nothing of the tag is held behind it
			known := uint8(0)
			for i, ns := range xmlKnown {
				if a.Value == ns {
					known = uint8(i + 1)
				}
			}
			r.bound = append(r.bound, prefix)
			r.scope[prefix] = append(r.scope[prefix], known)
			declared++
		}
		r.open = append(r.open, xmlOpen{
			name:     xml.Name{Space: strings.Clone(t.Name.Space), Local: strings.Clone(t.Name.Local)},
			bindings: declared,
		})
		r.depth = len(r.open)
		t.Name.Space = r.namespace(t.Name.Space)
		return t, nil
	case xml.EndElement:
		if len(r.open) == 0 || r.open[len(r.open)-1].name != t.Name {
			return nil, errXMLMismatch
		}
		t.Name.Space = r.namespace(t.Name.Space)
		top := r.open[len(r.open)-1]
		r.open = r.open[:len(r.open)-1]
		for i := 0; i < top.bindings; i++ {
			prefix := r.bound[len(r.bound)-1]
			r.bound = r.bound[:len(r.bound)-1]
			if stack := r.scope[prefix]; len(stack) > 1 {
				r.scope[prefix] = stack[:len(stack)-1]
			} else {
				delete(r.scope, prefix)
			}
		}
		r.depth = len(r.open)
		return t, nil
	}
	return tok, nil
}

// namespace is the namespace a prefix is bound to, when it is one of
// xmlKnown, and "" otherwise.
func (r *xmlReader) namespace(prefix string) string {
	if stack := r.scope[prefix]; len(stack) > 0 {
		if known := stack[len(stack)-1]; known > 0 {
			return xmlKnown[known-1]
		}
	}
	return ""
}

// xmlProblem turns the error of reading the XML part name into a *DocError.
func xmlProblem(name string, err error) error {
	var de *DocError
	if errors.As(err, &de) {
		return de
	}
	return unreadable("%s cannot be read as XML: %s", quoted(name), err.Error())
}
