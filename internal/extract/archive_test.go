package extract

import (
	"archive/zip"
	"bytes"
	"compress/flate"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"idxr/internal/extract/doctest"
)

// manyEntries is an archive of n empty entries.
func manyEntries(n int) []byte {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	for i := 0; i < n; i++ {
		if _, err := w.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("f%d", i), Method: zip.Store}); err != nil {
			panic(err)
		}
	}
	if err := w.Close(); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// endRecord is the offset of the end record of a well-formed archive
// without a comment.
func endRecord(data []byte) int { return len(data) - zipEndLen }

func TestZipPreflightCountsTheEntries(t *testing.T) {
	for _, n := range []int{0, 1, 3, 500, MaxArchiveEntries} {
		data := manyEntries(n)
		got, err := zipPreflight(data)
		if err != nil || got != n {
			t.Fatalf("%d entries: got %d, %v", n, got, err)
		}
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil || len(zr.File) != n {
			t.Fatalf("archive/zip disagrees: %v", err)
		}
	}
	// An archive with a comment is still read.
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	w.Create("a")
	w.SetComment("a comment at the end")
	w.Close()
	if n, err := zipPreflight(buf.Bytes()); err != nil || n != 1 {
		t.Fatalf("with a comment: %d, %v", n, err)
	}
}

func TestZipPreflightRefusesCraftedDirectories(t *testing.T) {
	t.Run("too many entries", func(t *testing.T) {
		_, err := zipPreflight(manyEntries(MaxArchiveEntries + 1))
		wantTooLarge(t, err, "entries")
	})
	t.Run("too many entries behind a ZIP64 record", func(t *testing.T) {
		// 65,536 entries do not fit the count of the end record.
		_, err := zipPreflight(manyEntries(1 << 16))
		wantTooLarge(t, err, "entries")
	})
	t.Run("a directory that is too large", func(t *testing.T) {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		for i := 0; i < 140; i++ {
			// Long names make a directory of over 8 MiB from 140 entries.
			w.CreateHeader(&zip.FileHeader{Name: fmt.Sprintf("%d-%s", i, strings.Repeat("n", 60_000)), Method: zip.Store})
		}
		w.Close()
		_, err := zipPreflight(buf.Bytes())
		wantTooLarge(t, err, "directory")
	})
	t.Run("more entries than declared", func(t *testing.T) {
		// archive/zip reads entries for as long as they parse, whatever
		// the end record says. An archive that declares 3 and holds 8 must
		// not be opened.
		data := manyEntries(8)
		binary.LittleEndian.PutUint16(data[endRecord(data)+8:], 3)
		binary.LittleEndian.PutUint16(data[endRecord(data)+10:], 3)
		_, err := zipPreflight(data)
		wantUnreadable(t, err, "entries")
	})
	t.Run("entries hidden behind a shorter directory", func(t *testing.T) {
		// The declared directory covers the last entries only, and the count
		// agrees with it modulo 65,536 is what archive/zip checks.
		data := manyEntries(8)
		end := endRecord(data)
		size := binary.LittleEndian.Uint32(data[end+12:])
		offset := binary.LittleEndian.Uint32(data[end+16:])
		// Find the start of the third entry of the directory.
		pos := int(offset)
		for i := 0; i < 2; i++ {
			pos += zipHeaderLen + int(binary.LittleEndian.Uint16(data[pos+28:])) + int(binary.LittleEndian.Uint16(data[pos+30:])) + int(binary.LittleEndian.Uint16(data[pos+32:]))
		}
		binary.LittleEndian.PutUint32(data[end+16:], uint32(pos))
		binary.LittleEndian.PutUint32(data[end+12:], size-(uint32(pos)-offset))
		// Honest about the 6 it covers: fine.
		binary.LittleEndian.PutUint16(data[end+8:], 6)
		binary.LittleEndian.PutUint16(data[end+10:], 6)
		if n, err := zipPreflight(data); err != nil || n != 6 {
			t.Fatalf("a directory of 6 entries: %d, %v", n, err)
		}
		// A directory offset that does not meet the end record is refused.
		binary.LittleEndian.PutUint32(data[end+16:], offset)
		_, err := zipPreflight(data)
		wantUnreadable(t, err)
	})
	t.Run("bytes in front of the archive", func(t *testing.T) {
		data := append([]byte("#!/bin/sh\nexit 0\n"), manyEntries(2)...)
		_, err := zipPreflight(data)
		wantUnreadable(t, err, "directory")
	})
	t.Run("bytes after the end record", func(t *testing.T) {
		_, err := zipPreflight(append(manyEntries(2), "trailing"...))
		wantUnreadable(t, err)
	})
	t.Run("a second end record in the comment", func(t *testing.T) {
		// Two end records: readers disagree about which one counts.
		a, b := manyEntries(2), manyEntries(1)
		binary.LittleEndian.PutUint16(a[endRecord(a)+20:], uint16(len(b)))
		_, err := zipPreflight(append(a, b...))
		wantUnreadable(t, err)
	})
	t.Run("not an archive", func(t *testing.T) {
		for _, data := range [][]byte{nil, []byte("PK"), []byte("this is not a zip archive at all, just text"), make([]byte, 100)} {
			_, err := zipPreflight(data)
			wantUnreadable(t, err, "zip")
		}
	})
	t.Run("cut short", func(t *testing.T) {
		data := manyEntries(5)
		for _, n := range []int{len(data) - 1, len(data) - zipEndLen, len(data) / 2, 10} {
			if _, err := zipPreflight(data[:n]); err == nil {
				t.Fatalf("an archive cut to %d bytes passed", n)
			}
		}
	})
	t.Run("an entry cut short", func(t *testing.T) {
		data := manyEntries(2)
		offset := binary.LittleEndian.Uint32(data[endRecord(data)+16:])
		binary.LittleEndian.PutUint16(data[offset+30:], 0xffff) // an extra field longer than the directory
		_, err := zipPreflight(data)
		wantUnreadable(t, err)
	})
}

// Whatever passes the preflight, archive/zip reads exactly the entries the
// preflight counted, and never more than the limit.
func FuzzZipPreflight(f *testing.F) {
	f.Add(manyEntries(0))
	f.Add(manyEntries(3))
	f.Add(doctest.Paragraphs("one", "two"))
	f.Add(doctest.EPUB(doctest.Chapter{Name: "c.xhtml", Body: "<p>text</p>"}))
	crafted := manyEntries(8)
	binary.LittleEndian.PutUint16(crafted[endRecord(crafted)+10:], 3)
	f.Add(crafted)
	f.Fuzz(func(t *testing.T, data []byte) {
		n, err := zipPreflight(data)
		if err != nil {
			docProblemFuzz(t, err)
			return
		}
		if n > MaxArchiveEntries {
			t.Fatalf("the preflight passed %d entries", n)
		}
		zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if zr == nil || (err != nil && !errors.Is(err, zip.ErrInsecurePath)) {
			return
		}
		if len(zr.File) != n {
			t.Fatalf("the preflight counted %d entries and archive/zip read %d", n, len(zr.File))
		}
	})
}

func docProblemFuzz(t *testing.T, err error) {
	var de *DocError
	if !errors.As(err, &de) || de.Reason == "" || strings.ContainsAny(de.Reason, "\n\r\x1b") {
		t.Fatalf("not a bounded *DocError: %v", err)
	}
}

// rawEntry writes one entry whose header says what the test wants, whatever
// the data holds.
func rawEntry(name string, compressed []byte, declared uint64, flags uint16) []byte {
	var buf bytes.Buffer
	w := zip.NewWriter(&buf)
	out, err := w.CreateRaw(&zip.FileHeader{Name: name, Method: zip.Deflate, Flags: flags,
		CompressedSize64: uint64(len(compressed)), UncompressedSize64: declared})
	if err != nil {
		panic(err)
	}
	out.Write(compressed)
	w.Close()
	return buf.Bytes()
}

func deflated(data []byte) []byte {
	var buf bytes.Buffer
	w, _ := flate.NewWriter(&buf, flate.BestCompression)
	w.Write(data)
	w.Close()
	return buf.Bytes()
}

func TestArchiveReadIsBounded(t *testing.T) {
	t.Run("a part that expands past the limit", func(t *testing.T) {
		bomb := doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: strings.Repeat(" ", MaxArchiveXMLBytes+1)})
		if len(bomb) > 1<<20 {
			t.Fatalf("the fixture is %d bytes", len(bomb))
		}
		_, err := DOCX(bomb)
		wantTooLarge(t, err, "uncompressed")
	})
	t.Run("parts that expand past the limit together", func(t *testing.T) {
		a, err := openArchive(doctest.Zip(
			doctest.Entry{Name: "a", Data: strings.Repeat("a", MaxArchiveXMLBytes/2)},
			doctest.Entry{Name: "b", Data: strings.Repeat("b", MaxArchiveXMLBytes/2)},
			doctest.Entry{Name: "c", Data: "c"}))
		if err != nil {
			t.Fatal(err)
		}
		for _, name := range []string{"a", "b"} {
			if _, err := a.read(name); err != nil {
				t.Fatalf("%s: %v", name, err)
			}
		}
		_, err = a.read("c")
		wantTooLarge(t, err, "uncompressed")
	})
	t.Run("one part read again and again", func(t *testing.T) {
		a, err := openArchive(doctest.Zip(doctest.Entry{Name: "a", Data: strings.Repeat("a", MaxArchiveXMLBytes/4)}))
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 4; i++ {
			if _, err := a.read("a"); err != nil {
				t.Fatalf("read %d: %v", i, err)
			}
		}
		_, err = a.read("a")
		wantTooLarge(t, err, "uncompressed")
	})
	t.Run("a part that holds more than it declares", func(t *testing.T) {
		data := rawEntry("word/document.xml", deflated(bytes.Repeat([]byte("x"), 1<<20)), 16, 0)
		_, err := DOCX(data)
		wantUnreadable(t, err, "word/document.xml")
	})
	t.Run("a part that holds less than it declares", func(t *testing.T) {
		data := rawEntry("word/document.xml", deflated([]byte("short")), 4096, 0)
		_, err := DOCX(data)
		wantUnreadable(t, err, "word/document.xml")
	})
	t.Run("an encrypted part", func(t *testing.T) {
		data := rawEntry("word/document.xml", deflated([]byte("x")), 1, 0x1)
		_, err := DOCX(data)
		wantUnreadable(t, err, "encrypted")
	})
	t.Run("a part named twice", func(t *testing.T) {
		data := doctest.Zip(
			doctest.Entry{Name: "word/document.xml", Data: doctest.DocumentXML(doctest.P("the first one"))},
			doctest.Entry{Name: "word/document.xml", Data: doctest.DocumentXML(doctest.P("the second one"))})
		_, err := DOCX(data)
		wantUnreadable(t, err, "more than once")
	})
	t.Run("an unknown compression", func(t *testing.T) {
		var buf bytes.Buffer
		w := zip.NewWriter(&buf)
		out, _ := w.CreateRaw(&zip.FileHeader{Name: "word/document.xml", Method: 99, CompressedSize64: 1, UncompressedSize64: 1})
		out.Write([]byte("x"))
		w.Close()
		_, err := DOCX(buf.Bytes())
		wantUnreadable(t, err, "word/document.xml")
	})
}

func TestXMLReaderBounds(t *testing.T) {
	read := func(src string) error {
		r := newXMLReader([]byte(src))
		for {
			if _, err := r.next(); err != nil {
				return err
			}
		}
	}
	if err := read("<a><b>text</b><c x='1'/></a>"); err != io.EOF {
		t.Fatalf("a small document: %v", err)
	}
	if err := read(strings.Repeat("<a>", MaxXMLDepth) + strings.Repeat("</a>", MaxXMLDepth)); err != io.EOF {
		t.Fatalf("nesting at the limit: %v", err)
	}
	if err := read(strings.Repeat("<a>", MaxXMLDepth+1)); !errors.Is(err, errXMLDepth) {
		t.Fatalf("nesting past the limit: %v", err)
	}
	// One tag of a million attributes: the reader stops inside the tag.
	if err := read("<a" + strings.Repeat(` b=""`, 1<<20) + "/>"); !errors.Is(err, errXMLToken) {
		t.Fatalf("a tag past the limit: %v", err)
	}
	if err := read("<a>" + strings.Repeat("t", MaxXMLTokenBytes) + "</a>"); err != io.EOF {
		t.Fatalf("a run of text at the limit: %v", err)
	}
	if err := read("<a>" + strings.Repeat("t", MaxXMLTokenBytes+1) + "</a>"); !errors.Is(err, errXMLToken) {
		t.Fatalf("a run of text past the limit: %v", err)
	}
	// Many tokens, each within the limit, are read.
	if err := read("<a>" + strings.Repeat("<b>"+strings.Repeat("t", 1000)+"</b>", 3000) + "</a>"); err != io.EOF {
		t.Fatalf("many tokens: %v", err)
	}
	for _, src := range []string{"<a><b></a>", "<a>", "<a>&unknown;</a>", "<a></a><b></b>trailing<", "</a>", "<a></b>", "<x:a></y:a>", "<a></a></a>"} {
		if err := read(src); err == nil || err == io.EOF {
			t.Errorf("%q was read to its end: %v", src, err)
		}
	}
	// A byte order mark and UTF-16 are read.
	for _, data := range [][]byte{
		append([]byte{0xEF, 0xBB, 0xBF}, "<a>é</a>"...),
		append([]byte{0xFF, 0xFE}, utf16le(`<?xml version="1.0" encoding="UTF-16"?><a>é</a>`)...),
		[]byte("<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><a>\xe9</a>"),
	} {
		r := newXMLReader(data)
		var text string
		for {
			tok, err := r.next()
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("%q: %v", data, err)
			}
			if c, ok := tok.(xml.CharData); ok {
				text += string(c)
			}
		}
		if text != "é" {
			t.Errorf("%q: text %q", data, text)
		}
	}
}

// Review finding: the XML decoder keeps a record for every namespace
// declaration of every open element. A part of a few nested tags of nothing
// but declarations held many times its size. The reader keeps the
// namespaces itself, within a bound.
func TestXMLNamespacesAreBounded(t *testing.T) {
	// 29 nested tags, never closed, each just under the token limit and
	// made of declarations: 30 MiB.
	tag := "<e" + strings.Repeat(` xmlns:a=""`, (MaxXMLTokenBytes-16)/11) + ">"
	part := `<w:document ` + doctest.WordNS + `><w:body>` + strings.Repeat(tag, 29)
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	_, err := docxDocument([]byte(part))
	runtime.ReadMemStats(&after)
	if !errors.Is(err, errXMLNamespaces) {
		t.Fatalf("got %v", err)
	}
	// It stops inside the first tag: nothing like the part is allocated.
	if grew := after.TotalAlloc - before.TotalAlloc; grew > 64<<20 {
		t.Fatalf("reading %d MiB of declarations allocated %d MiB", len(part)>>20, grew>>20)
	}
	// Through the archive it is one bounded reason.
	_, err = DOCX(doctest.Zip(doctest.Entry{Name: "word/document.xml", Data: part}))
	wantUnreadable(t, err, "word/document.xml", "namespaces")

	// Many declarations spread over open elements are held to the bound too.
	var nested strings.Builder
	for i := 0; i < 200; i++ {
		nested.WriteString("<e")
		for j := 0; j < 10; j++ {
			fmt.Fprintf(&nested, ` xmlns:p%d_%d="urn:x"`, i, j)
		}
		nested.WriteString(">")
	}
	r := newXMLReader([]byte(nested.String()))
	var rerr error
	for rerr == nil {
		_, rerr = r.next()
	}
	if !errors.Is(rerr, errXMLNamespaces) || len(r.bound) > maxXMLBindings {
		t.Fatalf("got %v with %d bindings", rerr, len(r.bound))
	}
	// The same number closed again is read: the bound is on what is open.
	var closed strings.Builder
	for i := 0; i < 5000; i++ {
		fmt.Fprintf(&closed, `<e xmlns:p="urn:x" xmlns:q%d="urn:y"/>`, i)
	}
	r = newXMLReader([]byte("<root>" + closed.String() + "</root>"))
	for rerr = nil; rerr == nil; {
		_, rerr = r.next()
	}
	if rerr != io.EOF || len(r.bound) != 0 || len(r.scope) != 0 || r.depth != 0 {
		t.Fatalf("got %v, %d bindings, %d prefixes, depth %d", rerr, len(r.bound), len(r.scope), r.depth)
	}
	// A name or a prefix past the bound.
	for _, src := range []string{
		"<" + strings.Repeat("n", maxXMLName+1) + "/>", "<" + strings.Repeat("p", maxXMLName+1) + ":a/>",
		`<a xmlns:` + strings.Repeat("p", maxXMLName+1) + `="urn:x"/>`,
	} {
		r := newXMLReader([]byte(src))
		if _, err := r.next(); !errors.Is(err, errXMLName) {
			t.Errorf("%.40q…: got %v", src, err)
		}
	}
}

// A prefix is what it was last bound to by an open element, and an element
// without a prefix is in the default namespace.
func TestXMLNamespaceScope(t *testing.T) {
	const other = "urn:other"
	src := `<w:a xmlns:w="` + nsWord + `" xmlns:x="` + other + `">` +
		`<w:b xmlns:w="` + other + `"><w:c/><x:c/></w:b>` + // w is another namespace in here
		`<w:d/>` + // and the word namespace again out here
		`<e xmlns="` + nsWordStrict + `"><f/><g xmlns=""><h/></g><i/></e>` + // the default namespace, set and unset
		`<j/><mc:k xmlns:mc="` + nsCompat + `"/><mc:l/></w:a>`
	want := []string{
		nsWord + " a", " b", " c", " c", nsWord + " d", nsWordStrict + " e", nsWordStrict + " f", " g", " h", nsWordStrict + " i",
		" j", nsCompat + " k", " l",
	}
	r := newXMLReader([]byte(src))
	var got []string
	for {
		tok, err := r.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if s, ok := tok.(xml.StartElement); ok {
			got = append(got, s.Name.Space+" "+s.Name.Local)
		}
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("names\n got %q\nwant %q", got, want)
	}
	// A Word document in the default namespace is read.
	d, err := docxDocument([]byte(`<document xmlns="` + nsWord + `"><body><p><r><t>Default namespace.</t></r></p></body></document>`))
	if err != nil || d.Text != "Default namespace.\n" {
		t.Fatalf("text %q, %v", d.Text, err)
	}
	// An element that only looks like a paragraph, in another namespace
	// under the usual prefix, is not one.
	d, err = docxDocument([]byte(`<w:document ` + doctest.WordNS + `><w:body><w:p><w:r><w:t>Real.</w:t></w:r></w:p>` +
		`<w:p xmlns:w="urn:other"><w:r><w:t>FAKE</w:t></w:r></w:p></w:body></w:document>`))
	if err != nil || d.Text != "Real.\n" {
		t.Fatalf("text %q, %v", d.Text, err)
	}
}
