package tui

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"idxr/internal/extract"
	"idxr/internal/index"
	"idxr/internal/search"
)

// ocrSourceBench is a folder with one PDF stand-in, a pdftotext that leaves
// a mark when it runs and prints text-layer text, and an OCR cache lookup
// that counts its calls.
type ocrSourceBench struct {
	root    *os.Root
	data    []byte
	pdf     extract.PDFExtractor
	ran     string
	lookups int
	cache   map[string]string // "hash/page" to text
}

const ocrPageText = "Recognized heading\nThe wombat survey counted forty burrows.\nA closing line."

func newOCRSourceBench(t *testing.T) *ocrSourceBench {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake pdftotext is a shell script")
	}
	dir := t.TempDir()
	b := &ocrSourceBench{data: []byte("%PDF-1.4 scanned stand-in"), cache: map[string]string{}}
	if err := os.WriteFile(filepath.Join(dir, "scan.pdf"), b.data, 0o644); err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	b.root = root
	tools := t.TempDir()
	b.ran = filepath.Join(tools, "ran")
	prog := filepath.Join(tools, "pdftotext")
	script := "#!/bin/sh\ncat > /dev/null\ntouch " + b.ran + "\nprintf 'text layer page\\f'\n"
	if err := os.WriteFile(prog, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	b.pdf = extract.PDFExtractor{Program: prog}
	return b
}

func (b *ocrSourceBench) lookup() ocrLookup {
	return func(_ context.Context, hash string, page int) (string, bool) {
		b.lookups++
		text, ok := b.cache[hash+"/"+itoa(page)]
		return text, ok
	}
}

func (b *ocrSourceBench) extracted() bool {
	_, err := os.Stat(b.ran)
	os.Remove(b.ran)
	return err == nil
}

func (b *ocrSourceBench) hit() search.Hit {
	start := strings.Index(ocrPageText, "The wombat")
	text := "The wombat survey counted forty burrows."
	return search.Hit{Hit: index.Hit{
		Path: "scan.pdf", Kind: "pdf", Page: 2, Pages: 2, FileHash: contentHash(b.data),
		CharStart: start, CharEnd: start + len(text), Text: text,
	}}
}

func docText(d sourceDoc) (all, marked string) {
	var a, m []string
	for _, l := range d.lines {
		a = append(a, l.text)
		if l.marked {
			m = append(m, l.text)
		}
	}
	return strings.Join(a, "\n"), strings.Join(m, "\n")
}

// Task 3.1: a citation of an OCR page opens the cached page with the cited
// range marked, and runs nothing.
func TestSourceShowsCachedOCRPage(t *testing.T) {
	b := newOCRSourceBench(t)
	b.cache[contentHash(b.data)+"/2"] = ocrPageText
	d := buildSource(context.Background(), b.root, b.pdf, b.lookup(), b.hit(), 1)
	all, marked := docText(d.indexed)
	if d.stale || all != ocrPageText || marked != "The wombat survey counted forty burrows." || len(d.indexed.banner) != 0 {
		t.Fatalf("source %+v", d)
	}
	if b.extracted() {
		t.Fatal("pdftotext ran for a cached OCR page")
	}

	// A cached page that does not reproduce the passage is not used: the
	// page is extracted as before.
	b.cache[contentHash(b.data)+"/2"] = "other text entirely, of some length to slice"
	d = buildSource(context.Background(), b.root, b.pdf, b.lookup(), b.hit(), 1)
	if !b.extracted() || strings.Contains(strings.Join(d.indexed.banner, " "), "changed") {
		t.Fatalf("mismatched cache: %+v", d)
	}
}

// Task 3.1: a changed file keeps the stale-citation behavior, whatever the
// cache holds.
func TestSourceChangedOCRPageIsStale(t *testing.T) {
	b := newOCRSourceBench(t)
	b.cache[contentHash(b.data)+"/2"] = ocrPageText
	hit := b.hit()
	hit.FileHash = strings.Repeat("0", 64)
	d := buildSource(context.Background(), b.root, b.pdf, b.lookup(), hit, 1)
	if !d.stale || d.current == nil || b.lookups != 0 {
		t.Fatalf("source %+v, %d lookups", d, b.lookups)
	}
	if _, marked := docText(d.indexed); marked != hit.Text {
		t.Fatalf("the indexed passage is not shown: %q", marked)
	}
}

// Task 3.1: a stored conversation citation and a contents entry use the hash
// of the file as it is now.
func TestStoredAndContentsSourcesShowCachedOCRPage(t *testing.T) {
	b := newOCRSourceBench(t)
	b.cache[contentHash(b.data)+"/2"] = ocrPageText
	b.cache[contentHash(b.data)+"/1"] = "Cached first page text."
	stored := b.hit()
	stored.FileHash, stored.Text = "", ""
	d := buildStoredSource(context.Background(), b.root, b.pdf, b.lookup(), stored, 1)
	if all, _ := docText(d.indexed); all != ocrPageText || b.extracted() {
		t.Fatalf("stored source %q", all)
	}
	contents := search.Hit{Hit: index.Hit{Path: "scan.pdf", Kind: "pdf", Page: 1, Pages: 2}}
	d = buildContentsSource(context.Background(), b.root, b.pdf, b.lookup(), contents, 1)
	if all, _ := docText(d.indexed); all != "Cached first page text." || b.extracted() {
		t.Fatalf("contents source %q", all)
	}
	// A page with no cached text is extracted.
	delete(b.cache, contentHash(b.data)+"/1")
	d = buildContentsSource(context.Background(), b.root, b.pdf, b.lookup(), contents, 1)
	if all, _ := docText(d.indexed); all != "text layer page" || !b.extracted() {
		t.Fatalf("uncached contents source %q", all)
	}
}

// Task 3.1: without a cache the views behave as before.
func TestSourceWithoutOCRCache(t *testing.T) {
	b := newOCRSourceBench(t)
	hit := b.hit()
	hit.CharStart, hit.CharEnd, hit.Text = 0, len("text layer page"), "text layer page"
	d := buildSource(context.Background(), b.root, b.pdf, nil, hit, 1)
	if all, _ := docText(d.indexed); d.stale || all != "text layer page" || !b.extracted() {
		t.Fatalf("source %+v", d)
	}
	if storeOCR(nil) != nil {
		t.Fatal("a lookup without an index")
	}
}

// Task 3.1: the lookup on a real index shows only confident cached pages.
func TestStoreOCRLookup(t *testing.T) {
	store, err := index.Open(filepath.Join(t.TempDir(), "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	lookup := storeOCR(store)
	if _, ok := lookup(context.Background(), "h", 1); ok {
		t.Fatal("an empty cache found a page")
	}
}
