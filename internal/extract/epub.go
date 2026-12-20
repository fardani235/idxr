package extract

import (
	"encoding/xml"
	"io"
	"net/url"
	"path"
	"strings"
)

// The parts of an EPUB archive that say where its text is.
const (
	epubContainer  = "META-INF/container.xml"
	epubEncryption = "META-INF/encryption.xml"
	epubPackage    = "application/oebps-package+xml"
)

// epubFontObfuscation are the encryption algorithms that only scramble an
// embedded font. A book that uses nothing else is not encrypted.
var epubFontObfuscation = map[string]bool{
	"http://www.idpf.org/2008/embedding": true,
	"http://ns.adobe.com/pdf/enc#RC":     true,
}

// EPUB reads a book into the canonical text of its chapters, in reading
// order. A chapter is an XHTML or HTML item of the spine that is linear and
// is not the navigation document; chapters are numbered from 1 in spine
// order, and one without text is an empty string that keeps its number.
//
// The package is the first one the container names. A chapter's path is
// resolved inside the archive: one that names a place outside it, or an
// entry the archive does not hold, makes the book unreadable, and so does
// text that is encrypted. Each chapter is decoded and read by the rules of
// HTML, one at a time.
//
// Every error is a *DocError.
func EPUB(data []byte) ([]string, error) {
	if len(data) > MaxEPUBBytes {
		return nil, tooLarge("larger than the %d MiB limit", MaxEPUBBytes>>20)
	}
	a, err := openArchive(data)
	if err != nil {
		return nil, err
	}
	// The entries the book says are obfuscated fonts. A chapter among them
	// is not a font: its text is scrambled.
	var obfuscated map[string]bool
	if a.has(epubEncryption) {
		part, err := a.read(epubEncryption)
		if err != nil {
			return nil, err
		}
		encrypted, fonts, err := epubEncrypted(part)
		if err != nil {
			return nil, xmlProblem(epubEncryption, err)
		}
		if encrypted {
			return nil, unreadable("its content is encrypted")
		}
		obfuscated = fonts
	}
	part, err := a.read(epubContainer)
	if err != nil {
		return nil, err
	}
	opf, err := epubRootfile(part)
	if err != nil {
		return nil, xmlProblem(epubContainer, err)
	}
	if part, err = a.read(opf); err != nil {
		return nil, err
	}
	spine, err := epubSpine(part)
	if err != nil {
		return nil, xmlProblem(opf, err)
	}
	if len(spine) == 0 {
		return nil, unreadable("its spine names no chapter")
	}
	chapters := make([]string, 0, len(spine))
	left := MaxDocumentText
	for i, item := range spine {
		problem := func(err error) error {
			if de, ok := err.(*DocError); ok {
				if de.TooLarge {
					return tooLarge("chapter %d: %s", i+1, de.Reason)
				}
				return unreadable("chapter %d: %s", i+1, de.Reason)
			}
			return unreadable("chapter %d cannot be read", i+1)
		}
		name, err := epubResolve(path.Dir(opf), item.href)
		if err != nil {
			return nil, problem(err)
		}
		if obfuscated[name] {
			return nil, problem(unreadable("its text is encrypted"))
		}
		raw, err := a.read(name)
		if err != nil {
			return nil, problem(err)
		}
		decoded, err := decodeHTML(raw, min(int64(len(raw))*4+1024, MaxHTMLDecoded))
		if err != nil {
			return nil, problem(err)
		}
		raw = nil
		doc, err := htmlDocument(decoded, -1, left, item.xhtml)
		if err != nil {
			if err == errTooMuchText {
				// The limit is the book's, not the chapter's.
				return nil, err
			}
			return nil, problem(err)
		}
		// The chapter text is a copy of its own: nothing of the tree or of
		// the decoded bytes is held behind it.
		chapters = append(chapters, doc.Text)
		left -= len(doc.Text)
	}
	return chapters, nil
}

// epubEncrypted reads the encryption list of a book. encrypted reports
// whether it names anything that is not an obfuscated font; fonts are the
// archive entries it names as obfuscated fonts.
func epubEncrypted(part []byte) (encrypted bool, fonts map[string]bool, err error) {
	r := newXMLReader(part)
	fonts = map[string]bool{}
	data := 0 // depth of the open EncryptedData, or 0
	method, uri := "", ""
	for {
		tok, err := r.next()
		if err == io.EOF {
			return false, fonts, nil
		}
		if err != nil {
			return false, nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch {
			case t.Name.Local == "EncryptedData" && data == 0:
				data, method, uri = r.depth, "", ""
			case t.Name.Local == "EncryptionMethod" && data > 0 && r.depth == data+1:
				method = strings.TrimSpace(xmlAttr(t, "Algorithm"))
			case t.Name.Local == "CipherReference" && data > 0 && uri == "":
				uri = strings.Clone(xmlAttr(t, "URI"))
			}
		case xml.EndElement:
			if data > 0 && r.depth+1 == data {
				if !epubFontObfuscation[method] {
					return true, nil, nil
				}
				// The entry is named from the root of the archive, with or
				// without a slash in front.
				if name, err := epubResolve(".", strings.TrimLeft(strings.TrimSpace(uri), "/")); err == nil {
					if len(fonts) >= MaxArchiveEntries {
						return false, nil, tooLarge("its encryption list holds more items than the limit of %d", MaxArchiveEntries)
					}
					fonts[name] = true
				}
				data = 0
			}
		}
	}
}

func xmlAttr(t xml.StartElement, name string) string {
	for _, a := range t.Attr {
		if a.Name.Local == name && a.Name.Space == "" {
			return a.Value
		}
	}
	return ""
}

// epubRootfile is the archive path of the package the container names: the
// first rootfile that says it is a package, or the first rootfile.
func epubRootfile(part []byte) (string, error) {
	r := newXMLReader(part)
	first, pkg := "", ""
	for seen := 0; ; {
		tok, err := r.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", err
		}
		t, ok := tok.(xml.StartElement)
		if !ok || t.Name.Local != "rootfile" {
			continue
		}
		if seen++; seen > MaxArchiveEntries {
			return "", tooLarge("its container names more packages than the limit of %d", MaxArchiveEntries)
		}
		full := xmlAttr(t, "full-path")
		if first == "" {
			first = full
		}
		if pkg == "" && strings.EqualFold(strings.TrimSpace(xmlAttr(t, "media-type")), epubPackage) {
			pkg = full
		}
	}
	if pkg == "" {
		pkg = first
	}
	if pkg == "" {
		return "", unreadable("its container names no package")
	}
	clean := path.Clean(pkg)
	if path.IsAbs(pkg) || clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
		return "", unreadable("its package path %s is not inside the archive", quoted(pkg))
	}
	return clean, nil
}

// epubItem is one chapter of the spine.
type epubItem struct {
	href  string
	xhtml bool
}

// epubSpine reads a package: the chapters its spine names, in order. An
// item of the spine that is not linear, is the navigation document, or is
// not XHTML or HTML is not a chapter. An item the manifest does not hold
// makes the book unreadable.
func epubSpine(part []byte) ([]epubItem, error) {
	type manifestItem struct {
		epubItem
		chapter bool
	}
	var (
		r         = newXMLReader(part)
		manifest  = map[string]manifestItem{}
		refs      []string
		items     int    // manifest items seen, including duplicate ids
		spineRefs int    // spine itemrefs seen, including nonlinear ones
		in        string // "manifest" or "spine" while one is open
		inDepth   int
	)
	for {
		tok, err := r.next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		switch t := tok.(type) {
		case xml.StartElement:
			switch {
			case in == "" && (t.Name.Local == "manifest" || t.Name.Local == "spine"):
				in, inDepth = t.Name.Local, r.depth
			case in == "manifest" && t.Name.Local == "item":
				if items++; items > MaxArchiveEntries {
					return nil, tooLarge("its manifest holds more items than the limit of %d", MaxArchiveEntries)
				}
				id := xmlAttr(t, "id")
				if _, dup := manifest[id]; dup {
					continue
				}
				var item manifestItem
				switch strings.ToLower(strings.TrimSpace(xmlAttr(t, "media-type"))) {
				case "application/xhtml+xml":
					item.chapter, item.xhtml = true, true
				case "text/html":
					item.chapter = true
				}
				for _, p := range strings.Fields(xmlAttr(t, "properties")) {
					if p == "nav" {
						item.chapter = false
					}
				}
				if item.chapter {
					// Only a chapter's path is kept.
					item.href = strings.Clone(xmlAttr(t, "href"))
				}
				manifest[strings.Clone(id)] = item
			case in == "spine" && t.Name.Local == "itemref":
				if spineRefs++; spineRefs > MaxArchiveEntries {
					return nil, tooLarge("its spine holds more items than the limit of %d", MaxArchiveEntries)
				}
				if strings.EqualFold(strings.TrimSpace(xmlAttr(t, "linear")), "no") {
					continue
				}
				refs = append(refs, strings.Clone(xmlAttr(t, "idref")))
			}
		case xml.EndElement:
			if in != "" && r.depth+1 == inDepth {
				in = ""
			}
		}
	}
	var spine []epubItem
	for _, id := range refs {
		item, ok := manifest[id]
		if !ok {
			return nil, unreadable("its spine names %s, which the manifest does not hold", quoted(id))
		}
		if !item.chapter {
			continue
		}
		if len(spine) == MaxEPUBChapters {
			return nil, tooLarge("holds more chapters than the limit of %d", MaxEPUBChapters)
		}
		spine = append(spine, item.epubItem)
	}
	return spine, nil
}

// errOutside is a chapter path that names no entry of the archive.
func errOutside(href string) error {
	return unreadable("its path %s is not inside the archive", quoted(href))
}

// epubResolve is the archive entry a manifest href names, relative to the
// folder of the package. The href is a URL reference: its fragment is
// dropped and its escapes are decoded before the path is cleaned, so an
// escaped .. is treated as the .. it is. A URL with a scheme or a host, an
// absolute path, and a path that climbs out of the archive are refused.
//
// An href that is not a URL, as a file name with a bare % is, names the
// entry of exactly that name: nothing in it is decoded, and it is held to
// the same rules.
func epubResolve(dir, href string) (string, error) {
	href = strings.TrimSpace(href)
	p := ""
	if u, err := url.Parse(href); err != nil {
		p, _, _ = strings.Cut(href, "#")
		if strings.Contains(p, "://") || strings.HasPrefix(p, "//") {
			return "", errOutside(href)
		}
	} else if u.Scheme != "" || u.Host != "" || u.Opaque != "" || u.User != nil {
		return "", errOutside(href)
	} else {
		p = u.Path
	}
	if p == "" || strings.HasPrefix(p, "/") || strings.ContainsAny(p, "\\\x00") {
		return "", errOutside(href)
	}
	name := path.Join(dir, p)
	if name == "." || name == ".." || strings.HasPrefix(name, "../") {
		return "", errOutside(href)
	}
	return name, nil
}
