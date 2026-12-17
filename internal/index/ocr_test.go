package index

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"idxr/internal/chunk"
	"idxr/internal/extract"
	"idxr/internal/llm/llmtest"
)

// ocrBench is a folder with fake PDF tools. pdftotext prints the pages of
// the document it is given: a PDF stand-in in this test is the page texts
// separated by "|". pdftoppm sends the page number as the image. tesseract
// answers each page from files in its control directory: pageN.tsv is the
// output, pageN.fail makes it fail, pageN.sleep makes it hang; every call is
// logged to calls.
type ocrBench struct {
	t     *testing.T
	dir   string // the indexed folder
	ctl   string // the fake tesseract's control directory
	pdf   extract.PDFExtractor
	ocr   extract.OCRExtractor
	slots string // where running pipelines and extractions leave markers
}

func newOCRBench(t *testing.T) *ocrBench {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake programs are shell scripts")
	}
	b := &ocrBench{t: t, dir: t.TempDir(), ctl: t.TempDir(), slots: t.TempDir()}
	tools := t.TempDir()
	script := func(name, body string) string {
		p := filepath.Join(tools, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	// Each running extraction and pipeline leaves a marker; more markers than
	// slots at once is written down as a violation.
	enter := `touch ` + b.slots + `/run.$$; n=$(ls ` + b.slots + ` | grep -c '^run\.'); echo $n >> ` + b.slots + `/peak; `
	// With -f N it prints page N alone, as pdftotext does.
	b.pdf = extract.PDFExtractor{Program: script("pdftotext",
		enter+`doc=$(cat); [ -f `+b.ctl+`/pdftotext.sleep ] && sleep 0.2; rm -f `+b.slots+`/run.$$
if [ "$4" = "-f" ]; then printf '%s' "$doc" | awk -v RS='|' -v n="$5" 'NR==n{printf "%s\f", $0}'; else printf '%s' "$doc" | tr '|' '\f'; fi`)}
	b.ocr = extract.OCRExtractor{
		Pdftoppm: script("pdftoppm", enter+`cat > /dev/null; printf '%s %s' "$4" "$$"`),
		// The language is the fourth of seven fixed arguments; it is logged
		// with the count, so a language split into two arguments shows. A
		// file missing.L makes language L fail as a missing language pack
		// does, and pageN.L.tsv answers page N for language L alone; in a
		// file name the "/" and "+" of a language are "_".
		Tesseract: script("tesseract", `read n pid; echo "$n" >> `+b.ctl+`/calls
c=`+b.ctl+`
echo "$#:$3:$4" >> $c/langs
l=$(printf '%s' "$4" | tr '/+' '__')
[ -f $c/page$n.sleep ] && sleep $(cat $c/page$n.sleep)
rm -f `+b.slots+`/run.$pid
if [ -f $c/missing.$l ]; then printf "Error opening data file /usr/share/tessdata/%s.traineddata\nFailed loading language '%s'\n" "$4" "$4" >&2; exit 1; fi
if [ -f $c/page$n.fail ]; then echo "tesseract: page $n could not be read" >&2; exit 1; fi
if [ -f $c/page$n.$l.tsv ]; then cat $c/page$n.$l.tsv; elif [ -f $c/page$n.tsv ]; then cat $c/page$n.tsv; else printf '%s\n' "`+tsvHeaderForTest+`"; fi`),
		Version: func(context.Context, string) (string, error) { return "5.3.0", nil },
	}
	return b
}

const tsvHeaderForTest = "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext"

// page makes tesseract recognize page n as text with confidence conf.
func (b *ocrBench) page(n int, conf float64, text string) {
	b.t.Helper()
	b.control(fmt.Sprintf("page%d.tsv", n), pageTSV(conf, text))
}

// pageTSV is tesseract's output for a page of text with confidence conf.
func pageTSV(conf float64, text string) string {
	var s strings.Builder
	s.WriteString(tsvHeaderForTest + "\n")
	for i, w := range strings.Fields(text) {
		fmt.Fprintf(&s, "5\t1\t1\t1\t1\t%d\t0\t0\t1\t1\t%g\t%s\n", i+1, conf, w)
	}
	return s.String()
}

func (b *ocrBench) control(name, content string) {
	b.t.Helper()
	if err := os.WriteFile(filepath.Join(b.ctl, name), []byte(content), 0o644); err != nil {
		b.t.Fatal(err)
	}
}

func (b *ocrBench) uncontrol(name string) { os.Remove(filepath.Join(b.ctl, name)) }

// calls are the pages tesseract was run for since the last reset.
func (b *ocrBench) calls() []int {
	data, _ := os.ReadFile(filepath.Join(b.ctl, "calls"))
	var out []int
	for _, f := range strings.Fields(string(data)) {
		n, _ := strconv.Atoi(f)
		out = append(out, n)
	}
	os.Remove(filepath.Join(b.ctl, "calls"))
	return out
}

// langs are the languages tesseract was run with since the last reset, one
// per call. A call whose language was not the one argument after -l among
// the seven fixed ones fails the test.
func (b *ocrBench) langs() []string {
	b.t.Helper()
	data, _ := os.ReadFile(filepath.Join(b.ctl, "langs"))
	var out []string
	for _, line := range strings.Split(strings.TrimSpace(string(data)), "\n") {
		if line == "" {
			continue
		}
		f := strings.SplitN(line, ":", 3)
		if len(f) != 3 || f[0] != "7" || f[1] != "-l" {
			b.t.Fatalf("tesseract arguments %q: the language is not the single -l argument", line)
		}
		out = append(out, f[2])
	}
	os.Remove(filepath.Join(b.ctl, "langs"))
	return out
}

// pageFor makes tesseract recognize page n as text with confidence conf when
// it is run with the language lang, and only then.
func (b *ocrBench) pageFor(lang string, n int, conf float64, text string) {
	b.t.Helper()
	b.control(fmt.Sprintf("page%d.%s.tsv", n, strings.NewReplacer("/", "_", "+", "_").Replace(lang)), pageTSV(conf, text))
}

// doc writes a PDF stand-in of the given page texts.
func (b *ocrBench) doc(name string, pages ...string) {
	b.t.Helper()
	write(b.t, b.dir, name, strings.Join(pages, "|")+"|")
}

func (b *ocrBench) indexer(file string) *Indexer {
	b.t.Helper()
	rootPath, err := ResolveRoot(b.dir)
	if err != nil {
		b.t.Fatal(err)
	}
	ix := indexerAt(b.t, rootPath, file)
	ix.PDF, ix.OCR = b.pdf, b.ocr
	return ix
}

func (b *ocrBench) newIndexer() *Indexer {
	_, file := Location(b.t.TempDir(), b.dir)
	return b.indexer(file)
}

// touch changes a file's modification time and not its content, so the
// next run reads it again with the same content hash.
func touch(t *testing.T, path string) {
	t.Helper()
	later := time.Now().Add(time.Duration(time.Now().UnixNano()%1000+1) * time.Second)
	if err := os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}
}

func fileRecord(t *testing.T, s *Store, path string) FileRecord {
	t.Helper()
	files, err := s.Files()
	if err != nil {
		t.Fatal(err)
	}
	return files[path]
}

type cacheRow struct {
	Page   int
	Engine string
	Text   string
	Conf   float64
}

func cacheRows(t *testing.T, s *Store) []cacheRow {
	t.Helper()
	rows, err := s.db.Query(`SELECT page, engine, text, confidence FROM ocr_pages ORDER BY content_hash, page`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []cacheRow
	for rows.Next() {
		var r cacheRow
		if err := rows.Scan(&r.Page, &r.Engine, &r.Text, &r.Conf); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}

func chunkPages(t *testing.T, s *Store) []int {
	t.Helper()
	rows, err := s.db.Query(`SELECT page FROM chunks ORDER BY file_id, ordinal`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []int
	for rows.Next() {
		var p int
		rows.Scan(&p)
		out = append(out, p)
	}
	return out
}

const (
	textPage   = "This page has a real text layer about the quokka colony and its burrows."
	scanText   = "Recognized words from a scanned page about the wombat survey results."
	scanText2  = "Another scanned page describes the numbat feeding grounds in detail."
	secretText = "ConfidentialRecognizedWordsThatMustNeverAppearInReasons and more words here"
)

// Tasks 2.3 and 1.1: a scanned PDF becomes searchable at its page numbers,
// and its pages are cached with the engine identity.
func TestOCRScannedPDFBecomesSearchable(t *testing.T) {
	b := newOCRBench(t)
	b.doc("scan.pdf", "", "  \n")
	b.page(1, 91, scanText)
	b.page(2, 88, scanText2)
	ix := b.newIndexer()
	sum := mustRun(t, ix)
	if sum.Files != 1 || len(sum.Problems) != 0 {
		t.Fatalf("summary %+v", sum)
	}
	hits, _ := ix.Store.SearchKeyword(context.Background(), `"numbat"`, 5)
	if len(hits) != 1 || hits[0].Page != 2 || hits[0].Pages != 2 || hits[0].Path != "scan.pdf" {
		t.Fatalf("hits %+v", hits)
	}
	if got := b.calls(); !reflect.DeepEqual(got, []int{1, 2}) {
		t.Fatalf("OCR calls %v", got)
	}
	// ocr-language 2.2: without a configured language every page is
	// recognized with -l eng, as one argument.
	if got := b.langs(); !reflect.DeepEqual(got, []string{"eng", "eng"}) {
		t.Fatalf("OCR languages %v", got)
	}
	if rec := fileRecord(t, ix.Store, "scan.pdf"); rec.OCR != OCRDone || rec.Status != StatusOK {
		t.Fatalf("record %+v", rec)
	}
	rows := cacheRows(t, ix.Store)
	if len(rows) != 2 || rows[0].Text != scanText || rows[0].Conf != 91 ||
		rows[0].Engine != "dpi=300;raster=png;tesseract=5.3.0;lang=eng;psm=6;fmt=tsv" {
		t.Fatalf("cache %+v", rows)
	}
	// The locator round-trips through the cached page text, and only through
	// it: pdftotext has nothing on these pages.
	assertLocatorsRoundTrip(t, ix)
}

// assertLocatorsRoundTrip checks every PDF chunk against the cached OCR
// page text when its page is cached, and the pdftotext page otherwise.
func assertLocatorsRoundTrip(t *testing.T, ix *Indexer) {
	t.Helper()
	rows, err := ix.Store.db.Query(`SELECT c.path, c.page, c.char_start, c.char_end, c.text, f.content_hash
		FROM chunks c JOIN files f ON f.id = c.file_id WHERE f.kind = 'pdf'`)
	if err != nil {
		t.Fatal(err)
	}
	type row struct {
		path, text, hash    string
		page, start, end, _ int
	}
	var all []row
	for rows.Next() {
		var r row
		rows.Scan(&r.path, &r.page, &r.start, &r.end, &r.text, &r.hash)
		all = append(all, r)
	}
	rows.Close()
	for _, r := range all {
		page, ok, err := ix.Store.OCRPageText(context.Background(), r.hash, r.page)
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			data, _, err := ReadFile(ix.Root, r.path, MaxPDFBytes)
			if err != nil {
				t.Fatal(err)
			}
			if page, err = ix.PDF.Page(context.Background(), data, r.page); err != nil {
				t.Fatal(err)
			}
		}
		if got, ok := chunk.SliceChars(page, r.start, r.end); !ok || got != r.text {
			t.Fatalf("chunk of page %d does not round-trip (cached %v)", r.page, ok)
		}
	}
}

// Task 2.3: in a mixed PDF only the image page is recognized, and both pages
// are searchable at their own numbers.
func TestOCRMixedPDF(t *testing.T) {
	b := newOCRBench(t)
	b.doc("mixed.pdf", textPage, "", textPage+" second text page")
	b.page(2, 95, scanText)
	ix := b.newIndexer()
	sum := mustRun(t, ix)
	if len(sum.Problems) != 0 || sum.Files != 1 {
		t.Fatalf("summary %+v", sum)
	}
	if got := b.calls(); !reflect.DeepEqual(got, []int{2}) {
		t.Fatalf("OCR ran for pages %v", got)
	}
	if got := chunkPages(t, ix.Store); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("chunk pages %v", got)
	}
	hits, _ := ix.Store.SearchKeyword(context.Background(), `"wombat"`, 5)
	if len(hits) != 1 || hits[0].Page != 2 {
		t.Fatalf("hits %+v", hits)
	}
	assertLocatorsRoundTrip(t, ix)

	// A PDF whose every page has text needs no OCR.
	b.doc("mixed.pdf", textPage)
	mustRun(t, ix)
	if got := b.calls(); len(got) != 0 {
		t.Fatalf("OCR ran for a text PDF: %v", got)
	}
	if rec := fileRecord(t, ix.Store, "mixed.pdf"); rec.OCR != OCRNone {
		t.Fatalf("record %+v", rec)
	}
}

// Task 2.3: low-confidence, failed, and too-short pages produce no chunks and
// are named with their reasons, without quoting text; the confidence
// boundary is 60.
func TestOCRPageProblems(t *testing.T) {
	b := newOCRBench(t)
	b.doc("pages.pdf", "", "", "", "", "")
	b.page(1, 90, scanText)
	b.page(2, 59, secretText)
	b.control("page3.fail", "")
	b.page(4, 99, "tiny")
	b.page(5, 60, scanText2)
	ix := b.newIndexer()
	sum := mustRun(t, ix)
	p := problemMap(sum)["pages.pdf"]
	want := "3 of 5 pages have no usable text (page 2: OCR confidence 59 is below 60; " +
		"page 3: tesseract failed: tesseract: page 3 could not be read; page 4: OCR found too little text)"
	if p.Status != StatusOK || p.Reason != want {
		t.Fatalf("problem %+v", p)
	}
	if strings.Contains(p.Reason, "Confidential") {
		t.Fatal("the reason quotes recognized text")
	}
	if got := chunkPages(t, ix.Store); !reflect.DeepEqual(got, []int{1, 5}) {
		t.Fatalf("chunk pages %v", got)
	}
	if hits, _ := ix.Store.SearchKeyword(context.Background(), `"ConfidentialRecognizedWordsThatMustNeverAppearInReasons"`, 5); len(hits) != 0 {
		t.Fatal("a low-confidence page can be cited")
	}
	rec := fileRecord(t, ix.Store, "pages.pdf")
	if rec.OCR != OCRIncomplete {
		t.Fatalf("state %q", rec.OCR)
	}
	var cached []int
	for _, r := range cacheRows(t, ix.Store) {
		cached = append(cached, r.Page)
	}
	if !reflect.DeepEqual(cached, []int{1, 2, 4, 5}) {
		t.Fatalf("cached pages %v: a failure was cached or a result was not", cached)
	}
	b.calls()

	// The unchanged file is retried while a page failed; only the failed
	// page runs, and once it reads the file is done and left alone.
	b.uncontrol("page3.fail")
	b.page(3, 80, scanText+" page three")
	sum = mustRun(t, ix)
	if sum.Indexed != 1 {
		t.Fatalf("an incomplete file was not retried: %+v", sum)
	}
	if got := b.calls(); !reflect.DeepEqual(got, []int{3}) {
		t.Fatalf("OCR calls on retry %v", got)
	}
	if rec := fileRecord(t, ix.Store, "pages.pdf"); rec.OCR != OCRDone {
		t.Fatalf("state %q", rec.OCR)
	}
	if p := problemMap(sum)["pages.pdf"]; p.Reason != "2 of 5 pages have no usable text (page 2: OCR confidence 59 is below 60; page 4: OCR found too little text)" {
		t.Fatalf("problem %+v", p)
	}
	if sum = mustRun(t, ix); sum.Indexed != 0 || len(b.calls()) != 0 {
		t.Fatalf("a done file was read again: %+v", sum)
	}
}

// Task 2.3: a PDF whose every page is unusable stays no_text, with the pages
// and their reasons, bounded.
func TestOCRAllPagesUnusable(t *testing.T) {
	b := newOCRBench(t)
	pages := make([]string, 12)
	b.doc("bad.pdf", pages...)
	for n := 1; n <= 12; n++ {
		switch n % 3 {
		case 0:
			b.page(n, 10, secretText)
		case 1:
			b.control(fmt.Sprintf("page%d.fail", n), "")
		}
	}
	ix := b.newIndexer()
	sum := mustRun(t, ix)
	p := problemMap(sum)["bad.pdf"]
	if p.Status != StatusNoText || !strings.HasPrefix(p.Reason, "no text layer: page 1: tesseract failed") {
		t.Fatalf("problem %+v", p)
	}
	for _, want := range []string{"page 2: OCR found too little text", "page 3: OCR confidence 10 is below 60", "; and 4 more"} {
		if !strings.Contains(p.Reason, want) {
			t.Fatalf("reason %q lacks %q", p.Reason, want)
		}
	}
	if strings.Contains(p.Reason, "page 9:") || len(p.Reason) > fileReasonMax || strings.Contains(p.Reason, "Confidential") {
		t.Fatalf("reason %q", p.Reason)
	}
	if sum.Chunks != 0 {
		t.Fatalf("%d chunks", sum.Chunks)
	}
}

// Task 2.3: all pages can be below the page minimum while their combined
// letters reach the file minimum; the no-text reason still names the pages.
func TestOCRAllPagesUnusableBelowPageMinimum(t *testing.T) {
	b := newOCRBench(t)
	short1, short2 := strings.Repeat("a", 25), strings.Repeat("b", 25)
	b.doc("short.pdf", short1, short2)
	b.page(1, 40, scanText)
	b.page(2, 41, scanText)
	ix := b.newIndexer()
	sum := mustRun(t, ix)
	p := problemMap(sum)["short.pdf"]
	want := "no text layer: page 1: OCR confidence 40 is below 60; page 2: OCR confidence 41 is below 60"
	if p.Status != StatusNoText || p.Reason != want || sum.Chunks != 0 {
		t.Fatalf("problem %+v, %d chunks", p, sum.Chunks)
	}
	b2 := newOCRBench(t)
	b2.doc("short.pdf", short1, short2)
	ix2 := b2.newIndexer()
	ix2.OCR = extract.NoOCR()
	p2 := problemMap(mustRun(t, ix2))["short.pdf"]
	if p2.Status != StatusNoText || !strings.HasPrefix(p2.Reason, "no text layer:") ||
		p2.Reason == "no usable text" || !strings.Contains(p2.Reason, "pdftoppm") {
		t.Fatalf("problem with tools missing %+v", p2)
	}
}

// Task 2.3: the reasons are bounded whatever the error says.
func TestOCRReasonBounds(t *testing.T) {
	long := strings.Repeat("é", 300)
	o := ocrOutcome{reasons: map[int]string{}}
	for n := 1; n <= 20; n++ {
		o.refuse(n, long)
	}
	if len(o.reasons) != pageReasonsShow {
		t.Fatalf("%d reasons kept", len(o.reasons))
	}
	empty := make([]int, 20)
	for i := range empty {
		empty[i] = i + 1
	}
	for _, r := range []string{o.noTextReason(empty), o.partReason(empty, 30)} {
		// The pages listed and the count of the rest always add up, and the
		// count is never cut off.
		shown := len(regexp.MustCompile(`page \d+: `).FindAllString(r, -1))
		var more int
		if _, err := fmt.Sscanf(r[strings.LastIndex(r, "and "):], "and %d more", &more); err != nil ||
			shown+more != 20 || shown == 0 || len(r) > fileReasonMax {
			t.Fatalf("reason of %d bytes, %d shown and %d more: %q", len(r), shown, more, r)
		}
		for _, part := range strings.Split(r, "; ") {
			if len(part) > pageReasonMax+len("no text layer: ")+len("20 of 30 pages have no usable text (") {
				t.Fatalf("page detail of %d bytes", len(part))
			}
		}
	}
	if got := clipBytes("abc\x1b[31mdef\nghi", 100); strings.ContainsAny(got, "\x1b\n") {
		t.Fatalf("clip kept a control character: %q", got)
	}
	if got := clipBytes(strings.Repeat("é", 50), 11); got != "éééé…" {
		t.Fatalf("clip = %q", got)
	}
}

// Task 2.3: missing tools keep the no-text behavior, naming the missing
// program; installing them later repairs the file, once.
func TestOCRToolsMissingThenInstalled(t *testing.T) {
	b := newOCRBench(t)
	b.doc("scan.pdf", "")
	b.doc("mixed.pdf", textPage, "")
	b.page(1, 90, scanText)
	b.page(2, 90, scanText2)
	ix := b.newIndexer()
	ix.OCR = b.ocr
	ix.OCR.Pdftoppm = ""
	ix.OCR.Find = func(string) (string, error) { return "", errors.New("not found") }
	sum := mustRun(t, ix)
	pm := problemMap(sum)
	if p := pm["scan.pdf"]; p.Status != StatusNoText || p.Reason != "no text layer: the pages hold no extractable text, and OCR is unavailable: pdftoppm is not installed" {
		t.Fatalf("scan %+v", p)
	}
	if p := pm["mixed.pdf"]; p.Status != StatusOK || p.Reason != "1 of 2 pages have no text layer (page 2); OCR is unavailable: pdftoppm is not installed" {
		t.Fatalf("mixed %+v", p)
	}
	if len(b.calls()) != 0 || fileRecord(t, ix.Store, "scan.pdf").OCR != OCRUnavailable {
		t.Fatal("OCR ran without its tools")
	}
	// Still missing: not read again.
	if sum = mustRun(t, ix); sum.Indexed != 0 {
		t.Fatalf("read again while the tools are missing: %+v", sum)
	}
	// Installed: both are read again without being edited, and become
	// searchable; the run after that reads nothing.
	ix.OCR = b.ocr
	if sum = mustRun(t, ix); sum.Indexed != 2 || len(sum.Problems) != 0 {
		t.Fatalf("after install: %+v", sum)
	}
	for _, word := range []string{"wombat", "numbat"} {
		if hits, _ := ix.Store.SearchKeyword(context.Background(), `"`+word+`"`, 5); len(hits) != 1 {
			t.Fatalf("%s: hits %+v", word, hits)
		}
	}
	if sum = mustRun(t, ix); sum.Indexed != 0 || len(b.calls()) != 2 {
		t.Fatalf("a retry loop: %+v", sum)
	}
}

// Task 2.2: re-reading the same content reuses the cache, low-confidence and
// empty results included; another engine misses and replaces; new content
// does not reuse old rows, which are pruned.
func TestOCRCacheReuse(t *testing.T) {
	b := newOCRBench(t)
	b.doc("scan.pdf", "", "", "")
	b.page(1, 90, scanText)
	b.page(2, 30, secretText)
	// Page 3 is an empty valid TSV.
	ix := b.newIndexer()
	sum := mustRun(t, ix)
	first := problemMap(sum)["scan.pdf"]
	if got := b.calls(); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("calls %v", got)
	}
	if rows := cacheRows(t, ix.Store); len(rows) != 3 || rows[2].Text != "" || rows[2].Conf != 0 {
		t.Fatalf("cache %+v", rows)
	}

	touch(t, filepath.Join(b.dir, "scan.pdf"))
	sum = mustRun(t, ix)
	if sum.Indexed != 1 || len(b.calls()) != 0 {
		t.Fatalf("the cache was not used: %+v", sum)
	}
	if p := problemMap(sum)["scan.pdf"]; p != first {
		t.Fatalf("problem changed: %+v, was %+v", p, first)
	}

	// Another engine: the cached rows are not used, and are replaced.
	ix.OCR.Version = func(context.Context, string) (string, error) { return "5.4.0", nil }
	touch(t, filepath.Join(b.dir, "scan.pdf"))
	mustRun(t, ix)
	if got := b.calls(); !reflect.DeepEqual(got, []int{1, 2, 3}) {
		t.Fatalf("calls with another engine %v", got)
	}
	for _, r := range cacheRows(t, ix.Store) {
		if !strings.Contains(r.Engine, "tesseract=5.4.0") {
			t.Fatalf("row not replaced: %+v", r)
		}
	}
	// An unchanged done file is not read again only for the engine.
	ix.OCR.Version = func(context.Context, string) (string, error) { return "6.0.0", nil }
	if sum := mustRun(t, ix); sum.Indexed != 0 || len(b.calls()) != 0 {
		t.Fatalf("read again for the engine alone: %+v", sum)
	}

	// New content: no old row is reused, and the old ones are pruned.
	b.doc("scan.pdf", "", "", "", "")
	mustRun(t, ix)
	if got := b.calls(); !reflect.DeepEqual(got, []int{1, 2, 3, 4}) {
		t.Fatalf("calls for new content %v", got)
	}
	if rows := cacheRows(t, ix.Store); len(rows) != 4 {
		t.Fatalf("old content was not pruned: %d rows", len(rows))
	}
}

// Task 2.2: two identical PDFs in one parallel run share the first OCR
// result instead of recognizing the same content twice.
func TestOCRDuplicateContentSharedInParallel(t *testing.T) {
	b := newOCRBench(t)
	b.doc("one.pdf", "", "")
	b.doc("two.pdf", "", "")
	b.page(1, 90, scanText)
	b.page(2, 90, scanText2)
	ix := b.newIndexer()
	ix.readers = 4
	sum := mustRun(t, ix)
	if sum.Files != 2 || len(sum.Problems) != 0 {
		t.Fatalf("summary %+v", sum)
	}
	calls := b.calls()
	slices.Sort(calls)
	if !reflect.DeepEqual(calls, []int{1, 2}) {
		t.Fatalf("OCR ran %v, want each page once", calls)
	}
	if rows := cacheRows(t, ix.Store); len(rows) != 2 {
		t.Fatalf("cache %+v", rows)
	}
	for _, path := range []string{"one.pdf", "two.pdf"} {
		hits, _ := ix.Store.SearchKeyword(context.Background(), `"wombat"`, 5)
		found := false
		for _, h := range hits {
			found = found || h.Path == path
		}
		if !found {
			t.Fatalf("%s is not searchable: %+v", path, hits)
		}
	}
}

// Task 2.2: a row this build could not have written, or another engine's, is
// a miss; the source lookup wants a confident page.
func TestOCRCacheLookupRules(t *testing.T) {
	ix := newIndexer(t, t.TempDir())
	s := ix.Store
	ctx := context.Background()
	for _, q := range []string{
		`INSERT INTO ocr_pages VALUES ('h', 1, 'e', 'good text', 75)`,
		`INSERT INTO ocr_pages VALUES ('h', 2, 'e', 'low', 40)`,
		`INSERT INTO ocr_pages VALUES ('h', 3, 'e', 'bad conf', 1000)`,
		`INSERT INTO ocr_pages VALUES ('h', 4, 'e', CAST(X'61FF62' AS TEXT), 90)`,
		`INSERT INTO ocr_pages VALUES ('h', 5, 'e', 'a' || char(0) || 'b', 90)`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if c, ok, err := s.cachedOCRPage(ctx, "h", 1, "e", 100); err != nil || !ok || c.text != "good text" || c.confidence != 75 {
		t.Fatalf("hit: %+v %v %v", c, ok, err)
	}
	if _, ok, _ := s.cachedOCRPage(ctx, "h", 1, "other", 100); ok {
		t.Fatal("another engine's row was used")
	}
	if c, ok, _ := s.cachedOCRPage(ctx, "h", 1, "e", 3); !ok || c.text != "" || c.size != 9 {
		t.Fatalf("over the room: %+v %v", c, ok)
	}
	if _, ok, _ := s.cachedOCRPage(ctx, "other", 1, "e", 100); ok {
		t.Fatal("another content's row was used")
	}
	for _, n := range []int{3, 4, 5} {
		if _, ok, _ := s.cachedOCRPage(ctx, "h", n, "e", 100); ok {
			t.Fatalf("invalid row %d was used", n)
		}
		if _, ok, _ := s.OCRPageText(ctx, "h", n); ok {
			t.Fatalf("invalid row %d was shown", n)
		}
	}
	if text, ok, _ := s.OCRPageText(ctx, "h", 1); !ok || text != "good text" {
		t.Fatal("a confident row was not shown")
	}
	if _, ok, _ := s.OCRPageText(ctx, "h", 2); ok {
		t.Fatal("a low-confidence row was shown")
	}
}

// Task 2.3: the page text budget covers the text-layer pages and every OCR
// page, cached or new; past it nothing more runs, and the pages are named.
func TestOCRTextBudget(t *testing.T) {
	b := newOCRBench(t)
	word := strings.Repeat("budget ", 40) // 280 bytes
	b.doc("big.pdf", textPage, "", "", "", "")
	for n := 2; n <= 5; n++ {
		b.page(n, 90, word)
	}
	ix := b.newIndexer()
	// The output limit the file is charged for: the text layer and two OCR
	// pages fit, the third does not.
	ix.PDF.MaxOutput = int64(len(textPage)+5) + 2*int64(len(strings.TrimSpace(word))) + 100
	sum := mustRun(t, ix)
	p := problemMap(sum)["big.pdf"]
	if p.Status != StatusOK || p.Reason != "2 of 5 pages have no usable text (page 4: OCR text limit reached; page 5: OCR text limit reached)" {
		t.Fatalf("problem %+v", p)
	}
	// Page 4 was recognized and then refused; page 5 never ran.
	if got := b.calls(); !reflect.DeepEqual(got, []int{2, 3, 4}) {
		t.Fatalf("calls %v", got)
	}
	if got := chunkPages(t, ix.Store); slices.Contains(got, 4) || slices.Contains(got, 5) {
		t.Fatalf("chunk pages %v", got)
	}
	if rows := cacheRows(t, ix.Store); len(rows) != 2 {
		t.Fatalf("a refused page was cached: %+v", rows)
	}
	// Cached text counts too: with a smaller limit the cached second page no
	// longer fits, and nothing runs.
	ix.PDF.MaxOutput = int64(len(textPage)+5) + int64(len(strings.TrimSpace(word))) + 100
	touch(t, filepath.Join(b.dir, "big.pdf"))
	sum = mustRun(t, ix)
	if p := problemMap(sum)["big.pdf"]; !strings.Contains(p.Reason, "page 3: OCR text limit reached") {
		t.Fatalf("problem %+v", p)
	}
	if got := b.calls(); len(got) != 0 {
		t.Fatalf("calls %v", got)
	}
}

// Task 2.3: OCR text counts toward the file's letter minimum.
func TestOCRFileLetterThreshold(t *testing.T) {
	b := newOCRBench(t)
	// Digits only: every page has text, and too few letters.
	b.doc("digits.pdf", strings.Repeat("1 2 3 4 5 6 7 8 9 0 ", 5))
	if p := problemMap(mustRun(t, b.newIndexer()))["digits.pdf"]; p.Status != StatusNoText || p.Reason != "no text layer: the pages hold too little text" {
		t.Fatalf("digits: %+v", p)
	}
	os.Remove(filepath.Join(b.dir, "digits.pdf"))
	b.doc("short.pdf", "1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2", "")
	ix := b.newIndexer()
	if p := problemMap(mustRun(t, ix))["short.pdf"]; p.Status != StatusNoText || p.Reason != "no text layer: page 2: OCR found too little text" {
		t.Fatalf("without OCR text: %+v", p)
	}
	b.doc("short.pdf", "1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2 3 4 5 6 7 8 9 0 1 2", " ")
	b.page(2, 90, scanText)
	if sum := mustRun(t, ix); sum.Files != 1 || problemMap(sum)["short.pdf"].Status != "" {
		t.Fatalf("with OCR text: %+v", sum)
	}
}

// Task 2.4: OCR progress names the file and counts handled pages, not page
// numbers; only one goroutine calls back; file progress stays in order.
func TestOCRProgress(t *testing.T) {
	b := newOCRBench(t)
	pages := make([]string, 100)
	for i := range pages {
		pages[i] = textPage
	}
	pages[2], pages[99] = "", ""
	b.doc("a.pdf", pages...)
	b.doc("b.pdf", "", "")
	write(t, b.dir, "c.md", "# Notes\n\n"+textPage+"\n")
	b.page(3, 90, scanText)
	b.page(100, 90, scanText2)
	b.page(1, 90, scanText)
	b.page(2, 90, scanText2)
	ix := b.newIndexer()
	ix.readers = 4
	var (
		inside atomic.Int32
		mu     sync.Mutex
		events []Progress
	)
	ix.OnProgress = func(p Progress) {
		if inside.Add(1) != 1 {
			t.Error("OnProgress was called from two goroutines at once")
		}
		time.Sleep(time.Millisecond)
		mu.Lock()
		events = append(events, p)
		mu.Unlock()
		inside.Add(-1)
	}
	mustRun(t, ix)
	ocr := map[string][]string{}
	var files []int
	written := map[string]bool{}
	for _, e := range events {
		switch e.Phase {
		case "ocr":
			if written[e.Path] {
				t.Fatalf("OCR progress for %s after it was written", e.Path)
			}
			ocr[e.Path] = append(ocr[e.Path], fmt.Sprintf("%d/%d", e.Done, e.Total))
		case "files":
			files = append(files, e.Done)
			written[e.Path] = true
		}
	}
	want := map[string][]string{"a.pdf": {"1/2", "2/2"}, "b.pdf": {"1/2", "2/2"}}
	if !reflect.DeepEqual(ocr, want) {
		t.Fatalf("OCR progress %v", ocr)
	}
	if !slices.IsSorted(files) || files[len(files)-1] != 3 {
		t.Fatalf("file progress %v", files)
	}
}

// Task 2.4: OCR pipelines and pdftotext runs share the PDF slots, and a
// parallel run builds the index a sequential one does.
func TestOCRSharesPDFSlotsAndMatchesSequential(t *testing.T) {
	b := newOCRBench(t)
	for i := range 6 {
		b.doc(fmt.Sprintf("doc%d.pdf", i), textPage, "", "", textPage)
	}
	for n := 2; n <= 3; n++ {
		b.page(n, 90, scanText)
		b.control(fmt.Sprintf("page%d.sleep", n), "0.05")
	}
	b.control("pdftotext.sleep", "")
	snapshot := func(readers int) ([]string, Summary) {
		ix := b.newIndexer()
		ix.readers, ix.pdfSlots = readers, 2
		sum := mustRun(t, ix)
		rows, _ := ix.Store.db.Query(`SELECT path, page, text FROM chunks ORDER BY path, ordinal`)
		defer rows.Close()
		var out []string
		for rows.Next() {
			var p, text string
			var page int
			rows.Scan(&p, &page, &text)
			out = append(out, fmt.Sprintf("%s:%d:%s", p, page, text))
		}
		files, _ := ix.Store.Files()
		for _, f := range files {
			out = append(out, f.Path+" "+f.Status+" "+f.Reason+" "+f.OCR)
		}
		slices.Sort(out)
		return out, sum
	}
	par, psum := snapshot(6)
	peak, _ := os.ReadFile(filepath.Join(b.slots, "peak"))
	for _, n := range strings.Fields(string(peak)) {
		if v, _ := strconv.Atoi(n); v > 2 {
			t.Fatalf("%d extractions and pipelines at once, the bound is 2", v)
		}
	}
	seq, ssum := snapshot(1)
	if !reflect.DeepEqual(par, seq) {
		t.Fatalf("parallel and sequential differ:\n%v\n%v", par, seq)
	}
	if psum.Files != ssum.Files || psum.Chunks != ssum.Chunks || len(psum.Problems) != len(ssum.Problems) {
		t.Fatalf("summaries differ: %+v %+v", psum, ssum)
	}
}

// Task 2.4: cancelling during OCR keeps the previous index, writes nothing
// of the file, and does not prune.
func TestOCRCancelledKeepsIndex(t *testing.T) {
	b := newOCRBench(t)
	write(t, b.dir, "keep.md", "# Keep\n\n"+textPage+"\n")
	ix := b.newIndexer()
	mustRun(t, ix)
	if _, err := ix.Store.db.Exec(`INSERT INTO ocr_pages VALUES ('orphan', 1, 'e', 't', 90)`); err != nil {
		t.Fatal(err)
	}
	b.doc("scan.pdf", "", "")
	b.page(1, 90, scanText)
	b.page(2, 90, scanText2)
	b.control("page2.sleep", "30")
	ctx, cancel := context.WithCancel(context.Background())
	ix.OnProgress = func(p Progress) {
		if p.Phase == "ocr" && p.Done == 1 {
			cancel()
		}
	}
	start := time.Now()
	sum, err := ix.Run(ctx)
	if !errors.Is(err, context.Canceled) || !sum.Cancelled {
		t.Fatalf("run: %v %+v", err, sum)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("cancel did not stop the OCR process")
	}
	files, _ := ix.Store.Files()
	if _, ok := files["scan.pdf"]; ok {
		t.Fatal("the cancelled file was written")
	}
	if hits, _ := ix.Store.SearchKeyword(context.Background(), `"quokka"`, 5); len(hits) != 1 {
		t.Fatal("the previous index does not answer")
	}
	rows := cacheRows(t, ix.Store)
	if len(rows) != 1 || rows[0].Engine != "e" {
		t.Fatalf("the cancelled run wrote or pruned the cache: %+v", rows)
	}
}

// failingEmbedder refuses every request.
type failingEmbedder struct{}

func (failingEmbedder) Model() string   { return "m" }
func (failingEmbedder) Backend() string { return "local" }
func (failingEmbedder) Address() string { return "http://127.0.0.1:1" }
func (failingEmbedder) Embed(context.Context, []string) ([][]float32, error) {
	return nil, errors.New("backend down")
}

// Task 2.2: pruning keeps a content another PDF holds, removes the rest, and
// happens even when embedding then fails.
func TestOCRPrune(t *testing.T) {
	b := newOCRBench(t)
	b.doc("one.pdf", "")
	b.doc("two.pdf", "")
	b.page(1, 90, scanText)
	ix := b.newIndexer()
	mustRun(t, ix)
	if n := len(cacheRows(t, ix.Store)); n != 1 {
		t.Fatalf("%d rows for a shared content", n)
	}
	os.Remove(filepath.Join(b.dir, "one.pdf"))
	mustRun(t, ix)
	if n := len(cacheRows(t, ix.Store)); n != 1 {
		t.Fatal("a row another PDF holds was pruned")
	}
	os.Remove(filepath.Join(b.dir, "two.pdf"))
	write(t, b.dir, "keep.md", "# Keep\n\n"+textPage+"\n")
	ix.Embedder = failingEmbedder{}
	sum := mustRun(t, ix)
	if sum.EmbedError == "" {
		t.Fatal("embedding did not fail")
	}
	if n := len(cacheRows(t, ix.Store)); n != 0 {
		t.Fatal("rows of removed content survived")
	}
}

// Task 2.2: rows written with a file survive an interrupted later file.
func TestOCRRowsSurviveLaterInterruption(t *testing.T) {
	b := newOCRBench(t)
	b.doc("a.pdf", "")
	b.doc("b.pdf", "", "x")
	b.page(1, 90, scanText)
	b.page(2, 90, scanText2)
	b.control("page2.sleep", "30")
	ix := b.newIndexer()
	ix.readers = 1
	ctx, cancel := context.WithCancel(context.Background())
	ix.OnProgress = func(p Progress) {
		if p.Phase == "files" && p.Path == "a.pdf" {
			go func() { time.Sleep(300 * time.Millisecond); cancel() }()
		}
	}
	if _, err := ix.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("run: %v", err)
	}
	if rows := cacheRows(t, ix.Store); len(rows) != 1 || rows[0].Text != scanText {
		t.Fatalf("cache %+v", rows)
	}
}

// Task 2.1: an index of version 4 upgrades in place: everything stored is
// kept, the cache is empty, and PDFs read as legacy.
func TestOCRUpgradeFromVersion4(t *testing.T) {
	dir := copyFixtures(t)
	ix := newIndexer(t, dir)
	ix.Embedder = &llmtest.Embedder{}
	mustRun(t, ix)
	if err := ix.Store.SetMeta(MetaConfirmedEgress, "confirmed-value"); err != nil {
		t.Fatal(err)
	}
	file := ix.Store.Path()
	before := countRows(t, ix.Store)
	vectors := vectorSum(t, ix.Store)
	makeVersion4(t, ix.Store)
	ix.Store.Close()

	s, rebuilt, err := OpenUpgrade(context.Background(), file)
	if err != nil || rebuilt != "" {
		t.Fatalf("upgrade: %q %v", rebuilt, err)
	}
	defer s.Close()
	if v, _ := s.Meta(MetaSchemaVersion); v != "5" {
		t.Fatalf("version %q", v)
	}
	if after := countRows(t, s); after != before || vectorSum(t, s) != vectors {
		t.Fatalf("rows changed: %+v %+v", before, after)
	}
	if v, _ := s.Meta(MetaConfirmedEgress); v != "confirmed-value" {
		t.Fatalf("confirmation %q", v)
	}
	if n := len(cacheRows(t, s)); n != 0 {
		t.Fatalf("%d cache rows", n)
	}
	files, _ := s.Files()
	for _, f := range files {
		want := ""
		if f.Kind == "pdf" {
			want = OCRLegacy
		}
		if f.OCR != want {
			t.Fatalf("%s: state %q, want %q", f.Path, f.OCR, want)
		}
	}
}

// Task 2.3: a legacy scanned PDF is read again once the tools are there,
// without embedding other files again; a legacy text PDF is not.
func TestOCRLegacyPDFsBecomeEligible(t *testing.T) {
	b := newOCRBench(t)
	b.doc("scan.pdf", "")
	b.doc("text.pdf", textPage)
	write(t, b.dir, "note.md", "# Note\n\n"+textPage+"\n")
	b.page(1, 90, scanText)
	ix := b.newIndexer()
	ix.OCR = extract.NoOCR()
	emb := &llmtest.Embedder{}
	ix.Embedder = emb
	mustRun(t, ix)
	// What a version 4 build left, carried forward.
	if _, err := ix.Store.db.Exec(`UPDATE files SET ocr = 'legacy' WHERE kind = 'pdf'`); err != nil {
		t.Fatal(err)
	}
	if sum := mustRun(t, ix); sum.Indexed != 0 {
		t.Fatalf("a legacy file was read without the tools: %+v", sum)
	}
	_, before := emb.Counts()
	ix.OCR = b.ocr
	sum := mustRun(t, ix)
	// Only the passage of the scanned page is embedded.
	if _, after := emb.Counts(); sum.Indexed != 1 || sum.Embedded != 1 || after-before != 1 || len(sum.Problems) != 0 {
		t.Fatalf("after the tools: %+v (embedded texts %d)", sum, after-before)
	}
	if fileRecord(t, ix.Store, "text.pdf").OCR != OCRLegacy {
		t.Fatal("a legacy text PDF was read again")
	}
	if sum := mustRun(t, ix); sum.Indexed != 0 {
		t.Fatalf("a retry loop: %+v", sum)
	}
}
