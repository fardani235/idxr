package extract

import (
	"fmt"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/extract/doctest"
)

func ch(name, body string) doctest.Chapter { return doctest.Chapter{Name: name, Body: body} }

func TestEPUBChaptersInSpineOrder(t *testing.T) {
	book := doctest.EPUB(
		doctest.Chapter{Name: "nav.xhtml", Body: "<nav><ol><li>NAV-TOC</li></ol></nav><p>NAV-TEXT</p>", Properties: "nav"},
		ch("c2.xhtml", "<h1>Second in the manifest</h1><p>First in the spine? No: second.</p>"),
		doctest.Chapter{Name: "cover.xhtml", Body: "<p>NONLINEAR-COVER</p>", Linear: "no"},
		ch("c1.xhtml", "<p>Chapter text one.</p>"),
		doctest.Chapter{Name: "style.css", Raw: "p { color: red } CSS-TEXT", MediaType: "text/css"},
		doctest.Chapter{Name: "pic.svg", Raw: "<svg><text>SVG-TEXT</text></svg>", MediaType: "image/svg+xml"},
		doctest.Chapter{Name: "notes.xhtml", Body: "<p>NOT-IN-SPINE</p>", NoSpine: true},
		doctest.Chapter{Name: "plain.html", Raw: "<html><body><p>An HTML item.</p></body></html>", MediaType: "text/html"},
	)
	chapters, err := EPUB(book)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Second in the manifest\n\nFirst in the spine? No: second.", "Chapter text one.", "An HTML item."}
	if !reflect.DeepEqual(chapters, want) {
		t.Fatalf("chapters\n got %q\nwant %q", chapters, want)
	}
}

func TestEPUBEmptyChaptersKeepTheNumbers(t *testing.T) {
	chapters, err := EPUB(doctest.EPUB(
		ch("cover.xhtml", `<div><img src="cover.jpg" alt=""/></div>`),
		ch("title.xhtml", "<h1>The Title</h1>"),
		ch("blank.xhtml", ""),
		ch("c1.xhtml", "<p>The story begins.</p>"),
	))
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"", "The Title", "", "The story begins."}; !reflect.DeepEqual(chapters, want) {
		t.Fatalf("chapters %q, want %q", chapters, want)
	}
}

func TestEPUBSpineMayRepeatAnItem(t *testing.T) {
	entries := doctest.EPUBEntries(ch("c1.xhtml", "<p>Once.</p>"))
	opf := `<package xmlns="http://www.idpf.org/2007/opf"><manifest><item id="a" href="c1.xhtml" media-type="application/xhtml+xml"/></manifest>` +
		`<spine><itemref idref="a"/><itemref idref="a"/><itemref idref="a"/></spine></package>`
	entries[2].Data = opf
	chapters, err := EPUB(doctest.Zip(entries...))
	if err != nil || !reflect.DeepEqual(chapters, []string{"Once.", "Once.", "Once."}) {
		t.Fatalf("chapters %q, %v", chapters, err)
	}
}

func TestEPUBRootfiles(t *testing.T) {
	first := doctest.PackageXML(ch("a.xhtml", ""))
	second := doctest.PackageXML(ch("b.xhtml", ""))
	entries := []doctest.Entry{
		{Name: "mimetype", Data: "application/epub+zip", Stored: true},
		{Name: "one/content.opf", Data: first},
		{Name: "two/content.opf", Data: second},
		{Name: "one/a.xhtml", Data: doctest.XHTML("<p>From the first package.</p>")},
		{Name: "two/b.xhtml", Data: doctest.XHTML("<p>From the second package.</p>")},
	}
	with := func(container string) []byte {
		return doctest.Zip(append([]doctest.Entry{{Name: "META-INF/container.xml", Data: container}}, entries...)...)
	}
	t.Run("the first of several", func(t *testing.T) {
		chapters, err := EPUB(with(doctest.ContainerXML("one/content.opf", "two/content.opf")))
		if err != nil || !reflect.DeepEqual(chapters, []string{"From the first package."}) {
			t.Fatalf("chapters %q, %v", chapters, err)
		}
	})
	t.Run("a package before another rendition", func(t *testing.T) {
		container := `<container xmlns="urn:oasis:names:tc:opendocument:xmlns:container"><rootfiles>` +
			`<rootfile full-path="other/book.pdf" media-type="application/pdf"/>` +
			`<rootfile full-path="two/content.opf" media-type="application/oebps-package+xml"/>` +
			`<rootfile full-path="one/content.opf" media-type="application/oebps-package+xml"/></rootfiles></container>`
		chapters, err := EPUB(with(container))
		if err != nil || !reflect.DeepEqual(chapters, []string{"From the second package."}) {
			t.Fatalf("chapters %q, %v", chapters, err)
		}
	})
	t.Run("the package at the top of the archive", func(t *testing.T) {
		data := doctest.Zip(
			doctest.Entry{Name: "META-INF/container.xml", Data: doctest.ContainerXML("content.opf")},
			doctest.Entry{Name: "content.opf", Data: doctest.PackageXML(ch("text/c.xhtml", ""))},
			doctest.Entry{Name: "text/c.xhtml", Data: doctest.XHTML("<p>At the top.</p>")})
		chapters, err := EPUB(data)
		if err != nil || !reflect.DeepEqual(chapters, []string{"At the top."}) {
			t.Fatalf("chapters %q, %v", chapters, err)
		}
	})
	for name, path := range map[string]string{
		"absolute": "/content.opf", "climbing": "../content.opf", "climbing through a folder": "one/../../content.opf", "empty": "",
	} {
		t.Run("a package path that is "+name, func(t *testing.T) {
			_, err := EPUB(with(doctest.ContainerXML(path)))
			wantUnreadable(t, err, "package")
		})
	}
}

func TestEPUBChapterPaths(t *testing.T) {
	book := func(href string, entry string) []byte {
		entries := doctest.EPUBEntries(doctest.Chapter{Name: "c.xhtml", Href: href, NoFile: true})
		if entry != "" {
			entries = append(entries, doctest.Entry{Name: entry, Data: doctest.XHTML("<p>Chapter found.</p>")})
		}
		// A file outside the package folder, which a climbing path would
		// reach if it were followed.
		entries = append(entries, doctest.Entry{Name: "secret.xhtml", Data: doctest.XHTML("<p>OUTSIDE</p>")})
		return doctest.Zip(entries...)
	}
	for _, c := range []struct{ href, entry string }{
		{"c.xhtml", "OEBPS/c.xhtml"},
		{"text/c.xhtml", "OEBPS/text/c.xhtml"},
		{"./text/../c.xhtml", "OEBPS/c.xhtml"},
		{"my%20chapter.xhtml", "OEBPS/my chapter.xhtml"},
		{"c.xhtml#part2", "OEBPS/c.xhtml"},
		{"caf%C3%A9.xhtml", "OEBPS/café.xhtml"},
		{"../shared/c.xhtml", "shared/c.xhtml"},      // up to the archive root is inside the archive
		{"%2561.xhtml", "OEBPS/%61.xhtml"},           // decoded once, not twice
		{"100% done.xhtml", "OEBPS/100% done.xhtml"}, // not a URL: the name as it is
		{"%zz%2e.xhtml#x", "OEBPS/%zz%2e.xhtml"},     // and nothing in it is decoded
	} {
		chapters, err := EPUB(book(c.href, c.entry))
		if err != nil || !reflect.DeepEqual(chapters, []string{"Chapter found."}) {
			t.Errorf("href %q: chapters %q, %v", c.href, chapters, err)
		}
	}
	for _, href := range []string{
		"../../secret.xhtml", "../../../etc/passwd", "%2e%2e/%2e%2e/secret.xhtml", "..%2f..%2fsecret.xhtml",
		"text/../../../secret.xhtml", "/secret.xhtml", "/OEBPS/c.xhtml", "//host/c.xhtml", "http://example.com/c.xhtml",
		"file:///etc/passwd", "mailto:a@example.com", "..\\..\\secret.xhtml", "c%00.xhtml", "#only-a-fragment", "..",
		"%zz/../../../secret.xhtml", "100%/../../../secret.xhtml",
	} {
		_, err := EPUB(book(href, "OEBPS/c.xhtml"))
		if err == nil {
			t.Errorf("href %q was followed", href)
			continue
		}
		wantUnreadable(t, err, "chapter 1", "not inside the archive")
	}
}

func TestEPUBMalformedIsUnreadable(t *testing.T) {
	good := doctest.EPUBEntries(ch("c1.xhtml", "<p>A chapter.</p>"))
	without := func(name string) []byte {
		var out []doctest.Entry
		for _, e := range good {
			if e.Name != name {
				out = append(out, e)
			}
		}
		return doctest.Zip(out...)
	}
	replace := func(name, data string) []byte {
		out := append([]doctest.Entry(nil), good...)
		for i := range out {
			if out[i].Name == name {
				out[i].Data = data
			}
		}
		return doctest.Zip(out...)
	}
	opf := func(manifest, spine string) string {
		return `<package xmlns="http://www.idpf.org/2007/opf"><manifest>` + manifest + `</manifest><spine>` + spine + `</spine></package>`
	}
	item := `<item id="a" href="c1.xhtml" media-type="application/xhtml+xml"/>`
	for _, c := range []struct {
		name string
		data []byte
		say  string
	}{
		{"not a zip archive", []byte("An .epub name on a file of plain text, long enough for a record."), "zip"},
		{"no container", without("META-INF/container.xml"), "META-INF/container.xml"},
		{"no package", without("OEBPS/content.opf"), "OEBPS/content.opf"},
		{"a container that names no package", replace("META-INF/container.xml", `<container><rootfiles/></container>`), "no package"},
		{"a container that is not XML", replace("META-INF/container.xml", `<container><rootfiles>`), "META-INF/container.xml"},
		{"a package that is not XML", replace("OEBPS/content.opf", `<package><manifest>`), "OEBPS/content.opf"},
		{"an empty spine", replace("OEBPS/content.opf", opf(item, "")), "no chapter"},
		{"no spine", replace("OEBPS/content.opf", `<package><manifest>`+item+`</manifest></package>`), "no chapter"},
		{"a spine of no chapter", replace("OEBPS/content.opf", opf(item+`<item id="n" href="n.xhtml" media-type="application/xhtml+xml" properties="nav"/>`, `<itemref idref="n"/><itemref idref="a" linear="no"/>`)), "no chapter"},
		{"an item the manifest does not hold", replace("OEBPS/content.opf", opf(item, `<itemref idref="a"/><itemref idref="missing"/>`)), "manifest"},
		{"a chapter the archive does not hold", without("OEBPS/c1.xhtml"), "chapter 1"},
		{"a chapter in an unknown character set", replace("OEBPS/c1.xhtml", `<?xml version="1.0" encoding="klingon-8"?><html><body><p>x</p></body></html>`), "character set"},
	} {
		_, err := EPUB(c.data)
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

func TestEPUBMalformedXHTMLIsReadLikeHTML(t *testing.T) {
	chapters, err := EPUB(doctest.EPUB(
		doctest.Chapter{Name: "c1.xhtml", Raw: `<html><head><title/><script src="x.js"/></head><body><div class="break"/><p>Unclosed <b>bold<p>Next &nbsp; paragraph &copy; someone</body>`},
		doctest.Chapter{Name: "c2.xhtml", Raw: "<?xml version=\"1.0\" encoding=\"ISO-8859-1\"?><html><body><p>caf\xe9 cr\xe8me</p></body></html>"},
		doctest.Chapter{Name: "c3.xhtml", Raw: "no markup at all"},
	))
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"Unclosed bold\n\nNext paragraph © someone", "café crème", "no markup at all"}
	if !reflect.DeepEqual(chapters, want) {
		t.Fatalf("chapters\n got %q\nwant %q", chapters, want)
	}
}

func TestEPUBEncryption(t *testing.T) {
	encryption := func(data ...string) string {
		return `<encryption xmlns="urn:oasis:names:tc:opendocument:xmlns:container" xmlns:enc="http://www.w3.org/2001/04/xmlenc#">` +
			strings.Join(data, "") + `</encryption>`
	}
	encrypted := func(algorithm, uri string) string {
		return `<enc:EncryptedData><enc:EncryptionMethod Algorithm="` + algorithm + `"/>` +
			`<ds:KeyInfo xmlns:ds="http://www.w3.org/2000/09/xmldsig#"><enc:EncryptedKey><enc:EncryptionMethod Algorithm="http://www.w3.org/2001/04/xmlenc#rsa-1_5"/></enc:EncryptedKey></ds:KeyInfo>` +
			`<enc:CipherData><enc:CipherReference URI="` + uri + `"/></enc:CipherData></enc:EncryptedData>`
	}
	book := func(list string) []byte {
		entries := doctest.EPUBEntries(ch("c1.xhtml", "<p>Readable chapter.</p>"))
		return doctest.Zip(append(entries, doctest.Entry{Name: "META-INF/encryption.xml", Data: list})...)
	}
	for name, list := range map[string]string{
		"an empty list":            encryption(),
		"an IDPF obfuscated font":  encryption(encrypted("http://www.idpf.org/2008/embedding", "OEBPS/fonts/a.otf")),
		"an Adobe obfuscated font": encryption(encrypted("http://ns.adobe.com/pdf/enc#RC", "OEBPS/fonts/b.otf")),
		"two obfuscated fonts":     encryption(encrypted("http://www.idpf.org/2008/embedding", "a.otf"), encrypted("http://ns.adobe.com/pdf/enc#RC", "b.otf")),
		"a key and no content":     encryption(`<enc:EncryptedKey><enc:EncryptionMethod Algorithm="http://www.w3.org/2001/04/xmlenc#rsa-1_5"/></enc:EncryptedKey>`),
	} {
		chapters, err := EPUB(book(list))
		if err != nil || !reflect.DeepEqual(chapters, []string{"Readable chapter."}) {
			t.Errorf("%s: chapters %q, %v", name, chapters, err)
		}
	}
	for name, list := range map[string]string{
		"an encrypted chapter":            encryption(encrypted("http://www.w3.org/2001/04/xmlenc#aes128-cbc", "OEBPS/c1.xhtml")),
		"a font and an encrypted chapter": encryption(encrypted("http://www.idpf.org/2008/embedding", "a.otf"), encrypted("http://www.w3.org/2001/04/xmlenc#aes256-cbc", "OEBPS/c1.xhtml")),
		"an unknown algorithm":            encryption(encrypted("urn:example:drm", "OEBPS/c1.xhtml")),
		"no algorithm named":              encryption(`<enc:EncryptedData><enc:CipherData><enc:CipherReference URI="OEBPS/c1.xhtml"/></enc:CipherData></enc:EncryptedData>`),
	} {
		_, err := EPUB(book(list))
		if err == nil {
			t.Errorf("%s: the book was read", name)
			continue
		}
		wantUnreadable(t, err, "encrypted")
	}
	// A chapter listed as an obfuscated font is not a font: its text is
	// scrambled, and the book is not read.
	for _, uri := range []string{"OEBPS/c1.xhtml", "OEBPS/./c1.xhtml", "OEBPS/x/../c1.xhtml", "OEBPS/c1%2Exhtml", "OEBPS/c1.xhtml#frag", "/OEBPS/c1.xhtml", " //OEBPS/c1.xhtml"} {
		_, err := EPUB(book(encryption(encrypted("http://www.idpf.org/2008/embedding", "OEBPS/fonts/a.otf"), encrypted("http://ns.adobe.com/pdf/enc#RC", uri))))
		if err == nil {
			t.Errorf("a chapter obfuscated as %q was read", uri)
			continue
		}
		wantUnreadable(t, err, "chapter 1", "encrypted")
	}

	// A list that cannot be read does not say the book is clear.
	_, err := EPUB(book("<encryption><enc:EncryptedData>"))
	wantUnreadable(t, err, "META-INF/encryption.xml")
}

func TestEPUBLimits(t *testing.T) {
	spineOf := func(n int) []byte {
		var refs strings.Builder
		for i := 0; i < n; i++ {
			refs.WriteString(`<itemref idref="a"/>`)
		}
		entries := doctest.EPUBEntries(ch("c1.xhtml", "<p>x</p>"))
		entries[2].Data = `<package><manifest><item id="a" href="c1.xhtml" media-type="application/xhtml+xml"/></manifest><spine>` + refs.String() + `</spine></package>`
		return doctest.Zip(entries...)
	}
	t.Run("chapters at the limit", func(t *testing.T) {
		chapters, err := EPUB(spineOf(MaxEPUBChapters))
		if err != nil || len(chapters) != MaxEPUBChapters {
			t.Fatalf("%d chapters, %v", len(chapters), err)
		}
	})
	t.Run("too many chapters", func(t *testing.T) {
		_, err := EPUB(spineOf(MaxEPUBChapters + 1))
		wantTooLarge(t, err, "chapters")
	})
	t.Run("a spine of very many items", func(t *testing.T) {
		_, err := EPUB(spineOf(MaxArchiveEntries + 1))
		wantTooLarge(t, err)
	})
	t.Run("a manifest of very many items", func(t *testing.T) {
		var items strings.Builder
		for i := 0; i <= MaxArchiveEntries; i++ {
			fmt.Fprintf(&items, `<item id="i%d" href="x" media-type="image/png"/>`, i)
		}
		entries := doctest.EPUBEntries(ch("c1.xhtml", "<p>x</p>"))
		entries[2].Data = `<package><manifest>` + items.String() + `</manifest><spine/></package>`
		_, err := EPUB(doctest.Zip(entries...))
		wantTooLarge(t, err, "manifest")
	})
	t.Run("a manifest of repeated ids past the limit", func(t *testing.T) {
		var items strings.Builder
		for i := 0; i <= MaxArchiveEntries; i++ {
			items.WriteString(`<item id="a" href="c1.xhtml" media-type="application/xhtml+xml"/>`)
		}
		entries := doctest.EPUBEntries(ch("c1.xhtml", "<p>x</p>"))
		entries[2].Data = `<package><manifest>` + items.String() + `</manifest><spine><itemref idref="a"/></spine></package>`
		_, err := EPUB(doctest.Zip(entries...))
		wantTooLarge(t, err, "manifest")
	})
	t.Run("a spine of nonlinear items past the limit", func(t *testing.T) {
		entries := doctest.EPUBEntries(ch("c1.xhtml", "<p>x</p>"))
		entries[2].Data = `<package><manifest><item id="a" href="c1.xhtml" media-type="application/xhtml+xml"/></manifest><spine>` +
			strings.Repeat(`<itemref idref="a" linear="no"/>`, MaxArchiveEntries+1) + `<itemref idref="a"/></spine></package>`
		_, err := EPUB(doctest.Zip(entries...))
		wantTooLarge(t, err, "spine")
	})
	t.Run("one large chapter named many times", func(t *testing.T) {
		// 1 MiB of chapter, 40 times in the spine: the parts read are
		// counted each time, so the book stops at the archive budget.
		entries := doctest.EPUBEntries(ch("c1.xhtml", "<p>"+strings.Repeat("word ", 1<<20/5)+"</p>"))
		entries[2].Data = `<package><manifest><item id="a" href="c1.xhtml" media-type="application/xhtml+xml"/></manifest><spine>` +
			strings.Repeat(`<itemref idref="a"/>`, 40) + `</spine></package>`
		_, err := EPUB(doctest.Zip(entries...))
		wantTooLarge(t, err, "uncompressed")
	})
	t.Run("a chapter of too many nodes", func(t *testing.T) {
		_, err := EPUB(doctest.EPUB(ch("c1.xhtml", "<p>fine</p>"), ch("c2.xhtml", strings.Repeat("<i>x</i>", MaxHTMLNodes))))
		wantTooLarge(t, err, "chapter 2", "nodes")
	})
	t.Run("a chapter nested too deep", func(t *testing.T) {
		_, err := EPUB(doctest.EPUB(ch("c1.xhtml", strings.Repeat("<div>", 5000)+"deep")))
		de := docProblem(t, err)
		if !strings.Contains(de.Reason, "chapter 1") {
			t.Fatalf("reason %q", de.Reason)
		}
	})
	t.Run("a chapter of open formatting elements", func(t *testing.T) {
		// Formatting elements left open are not made again in every
		// paragraph: the chapter is as large as its tokens, and is read.
		var open strings.Builder
		for i := 0; i < 300; i++ {
			fmt.Fprintf(&open, `<b id="b%d"/>`, i)
		}
		chapters, err := EPUB(doctest.EPUB(doctest.Chapter{Name: "c1.xhtml", Raw: "<p>" + open.String() + "x" + strings.Repeat("<p>word", 3000)}))
		if err != nil || len(chapters) != 1 || strings.Count(chapters[0], "word") != 3000 {
			t.Fatalf("%d chapters, %v", len(chapters), err)
		}
		// Past the node limit it is refused from its bytes.
		_, err = EPUB(doctest.EPUB(doctest.Chapter{Name: "c1.xhtml", Raw: "<p>" + open.String() + "x" + strings.Repeat("<p>word", MaxHTMLNodes)}))
		wantTooLarge(t, err, "chapter 1", "nodes")
	})
	t.Run("larger than the limit", func(t *testing.T) {
		_, err := EPUB(make([]byte, MaxEPUBBytes+1))
		wantTooLarge(t, err, "128 MiB")
	})
}
