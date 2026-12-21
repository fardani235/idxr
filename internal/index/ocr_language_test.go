package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"idxr/internal/llm/llmtest"
)

// The Indonesian pages. "pindaian" is in the first one only, and in no
// English page; the keyword index stems, so a marker is a word English has
// no form of.
const (
	indText  = "Halaman pindaian ini menjelaskan hasil survei wombat secara lengkap sekali."
	indText2 = "Halaman kedua menjelaskan tempat makan numbat dengan sangat terperinci."
)

func engineOf(lang string) string {
	return "dpi=300;raster=png;tesseract=5.3.0;lang=" + lang + ";psm=6;fmt=tsv"
}

func metaLanguage(t *testing.T, s *Store) string {
	t.Helper()
	v, err := s.Meta(MetaOCRLanguage)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// pageText is what a source view would show for a page of a file's content.
func pageText(t *testing.T, s *Store, path string, page int) (string, bool) {
	t.Helper()
	text, ok, err := s.OCRPageText(context.Background(), fileRecord(t, s, path).Hash, page)
	if err != nil {
		t.Fatal(err)
	}
	return text, ok
}

func keywordHits(t *testing.T, s *Store, word string) int {
	t.Helper()
	hits, err := s.SearchKeyword(context.Background(), `"`+word+`"`, 10)
	if err != nil {
		t.Fatal(err)
	}
	return len(hits)
}

// ocr-language 2.2: the effective language is the indexer's, then the
// extractor's, then the default, and the indexer's extractor is not changed.
func TestOCRLanguageResolution(t *testing.T) {
	for name, c := range map[string]struct {
		indexer, extractor, want string
	}{
		"neither":        {"", "", "eng"},
		"indexer only":   {"ind", "", "ind"},
		"extractor only": {"", "deu", "deu"},
		"both":           {"ind+eng", "deu", "ind+eng"},
		"slash name":     {"script/Latin+eng", "", "script/Latin+eng"},
	} {
		b := newOCRBench(t)
		b.doc("scan.pdf", "")
		b.page(1, 90, scanText)
		ix := b.newIndexer()
		ix.OCRLanguage, ix.OCR.Language = c.indexer, c.extractor
		if got := ix.ocrLanguage(); got != c.want {
			t.Fatalf("%s: effective language %q, want %q", name, got, c.want)
		}
		sum := mustRun(t, ix)
		if sum.Indexed != 1 || len(sum.Problems) != 0 {
			t.Fatalf("%s: %+v", name, sum)
		}
		if got := b.langs(); !reflect.DeepEqual(got, []string{c.want}) {
			t.Fatalf("%s: tesseract languages %v, want %q", name, got, c.want)
		}
		if rows := cacheRows(t, ix.Store); len(rows) != 1 || rows[0].Engine != engineOf(c.want) {
			t.Fatalf("%s: cache %+v", name, rows)
		}
		if got := metaLanguage(t, ix.Store); got != c.want {
			t.Fatalf("%s: recorded language %q", name, got)
		}
		if ix.OCR.Language != c.extractor {
			t.Fatalf("%s: the run changed the indexer's extractor to %q", name, ix.OCR.Language)
		}
		// The same language again reads nothing, however it is given.
		ix.OCRLanguage, ix.OCR.Language = "", c.want
		b.calls()
		if sum := mustRun(t, ix); sum.Indexed != 0 || len(b.calls()) != 0 {
			t.Fatalf("%s: read again for the same language: %+v", name, sum)
		}
	}
	// The index layout did not move: the language is a meta value.
	if SchemaVersion != "6" {
		t.Fatalf("the schema version moved to %s", SchemaVersion)
	}
	if last := migrations[len(migrations)-1]; last.To != 6 {
		t.Fatalf("a migration to version %d was added", last.To)
	}
}

// ocr-language 2.2: an index without the recorded language was recognized in
// English, so English reads nothing again, and so does an unchanged language.
func TestOCRLanguageUnchangedReadsNothing(t *testing.T) {
	b := newOCRBench(t)
	b.doc("scan.pdf", "")
	b.doc("text.pdf", textPage)
	write(t, b.dir, "note.md", "# Note\n\n"+textPage+"\n")
	b.page(1, 90, scanText)
	ix := b.newIndexer()
	mustRun(t, ix)
	b.calls()
	// As an index written before the key existed.
	if _, err := ix.Store.db.Exec(`DELETE FROM meta WHERE key = ?`, MetaOCRLanguage); err != nil {
		t.Fatal(err)
	}
	for _, lang := range []string{"", "eng"} {
		ix.OCRLanguage = lang
		for range 2 {
			if sum := mustRun(t, ix); sum.Indexed != 0 || sum.Unchanged != 3 || len(b.calls()) != 0 {
				t.Fatalf("language %q: read again: %+v", lang, sum)
			}
		}
	}
	if got := metaLanguage(t, ix.Store); got != "eng" {
		t.Fatalf("recorded language %q", got)
	}
}

// ocr-language 2.2: a changed language reads again the PDFs whose OCR is
// done or incomplete and nothing else, recognizes their pages with the new
// language, and replaces their cache rows. Changing back runs OCR again.
func TestOCRLanguageChangeRerunsEligiblePDFs(t *testing.T) {
	b := newOCRBench(t)
	b.doc("done.pdf", "", "")
	b.doc("incomplete.pdf", "", "", "") // page 3 fails
	b.doc("text.pdf", textPage, textPage+" again")
	write(t, b.dir, "note.md", "# Note\n\n"+textPage+"\n")
	b.page(1, 90, scanText)
	b.page(2, 90, scanText2)
	b.pageFor("ind+eng", 1, 92, indText)
	b.pageFor("ind+eng", 2, 93, indText2)
	b.control("page3.fail", "")
	ix := b.newIndexer()
	sum := mustRun(t, ix)
	if sum.Indexed != 4 {
		t.Fatalf("first run %+v", sum)
	}
	if got := fileRecord(t, ix.Store, "done.pdf").OCR; got != OCRDone {
		t.Fatalf("done.pdf is %q", got)
	}
	if got := fileRecord(t, ix.Store, "incomplete.pdf").OCR; got != OCRIncomplete {
		t.Fatalf("incomplete.pdf is %q", got)
	}
	if got := fileRecord(t, ix.Store, "text.pdf").OCR; got != OCRNone {
		t.Fatalf("text.pdf is %q", got)
	}
	if keywordHits(t, ix.Store, "wombat") != 2 || keywordHits(t, ix.Store, "pindaian") != 0 {
		t.Fatal("the English text is not what is indexed")
	}
	// The failed page is tried again on every run; with the language
	// unchanged that is the only file read.
	b.calls()
	b.langs()
	if sum = mustRun(t, ix); sum.Indexed != 1 {
		t.Fatalf("unchanged language: %+v", sum)
	}
	b.calls()
	b.langs()
	textBefore, noteBefore := fileRecord(t, ix.Store, "text.pdf"), fileRecord(t, ix.Store, "note.md")

	ix.OCRLanguage = "ind+eng"
	sum = mustRun(t, ix)
	if sum.Indexed != 2 || sum.Unchanged != 2 {
		t.Fatalf("after the change: %+v", sum)
	}
	if got := b.langs(); len(got) != 5 || strings.Join(got, ",") != strings.Repeat("ind+eng,", 4)+"ind+eng" {
		t.Fatalf("tesseract languages %v", got)
	}
	if fileRecord(t, ix.Store, "text.pdf") != textBefore || fileRecord(t, ix.Store, "note.md") != noteBefore {
		t.Fatal("a file that needed no OCR was written again")
	}
	rows := cacheRows(t, ix.Store)
	if len(rows) != 4 {
		t.Fatalf("cache %+v", rows)
	}
	for _, r := range rows {
		if r.Engine != engineOf("ind+eng") || (r.Text != indText && r.Text != indText2) {
			t.Fatalf("a row was not replaced: %+v", r)
		}
	}
	if keywordHits(t, ix.Store, "wombat") != 2 || keywordHits(t, ix.Store, "pindaian") != 2 || keywordHits(t, ix.Store, "recognized") != 0 {
		t.Fatal("the pages are not indexed in the new language")
	}
	if text, ok := pageText(t, ix.Store, "done.pdf", 1); !ok || text != indText {
		t.Fatalf("source page %q %v", text, ok)
	}
	if got := metaLanguage(t, ix.Store); got != "ind+eng" {
		t.Fatalf("recorded language %q", got)
	}
	assertLocatorsRoundTrip(t, ix)

	// The language is settled: only the failed page is tried again.
	b.calls()
	b.langs()
	if sum = mustRun(t, ix); sum.Indexed != 1 || !reflect.DeepEqual(b.calls(), []int{3}) {
		t.Fatalf("a retry loop: %+v", sum)
	}

	// Back to the first language: its rows are gone, so OCR runs again.
	b.langs()
	ix.OCRLanguage = ""
	sum = mustRun(t, ix)
	if sum.Indexed != 2 {
		t.Fatalf("after changing back: %+v", sum)
	}
	if got := b.langs(); len(got) != 5 || got[0] != "eng" || got[4] != "eng" {
		t.Fatalf("tesseract languages after changing back %v", got)
	}
	for _, r := range cacheRows(t, ix.Store) {
		if r.Engine != engineOf("eng") {
			t.Fatalf("a row of the other language is left: %+v", r)
		}
	}
	if keywordHits(t, ix.Store, "pindaian") != 0 || keywordHits(t, ix.Store, "recognized") != 2 {
		t.Fatal("the pages are not indexed in the first language again")
	}
	if got := metaLanguage(t, ix.Store); got != "eng" {
		t.Fatalf("recorded language %q", got)
	}
}

// ocr-language 2.2: a mixed PDF read again for the language sends only its
// image pages to OCR, and all its passages are written and embedded again.
func TestOCRLanguageChangeMixedPDF(t *testing.T) {
	b := newOCRBench(t)
	b.doc("mixed.pdf", textPage, "", textPage+" second text page")
	b.doc("text.pdf", textPage+" in a text document")
	b.page(2, 95, scanText)
	b.pageFor("ind", 2, 95, indText)
	ix := b.newIndexer()
	emb := &llmtest.Embedder{}
	ix.Embedder = emb
	sum := mustRun(t, ix)
	if sum.Embedded != 4 || len(sum.Problems) != 0 {
		t.Fatalf("first run %+v", sum)
	}
	_, first := emb.Counts()
	b.calls()
	b.langs()
	// Nothing changes: nothing is embedded.
	if sum = mustRun(t, ix); sum.Indexed != 0 || sum.Embedded != 0 {
		t.Fatalf("unchanged: %+v", sum)
	}

	ix.OCRLanguage = "ind"
	sum = mustRun(t, ix)
	if sum.Indexed != 1 || sum.Unchanged != 1 {
		t.Fatalf("after the change: %+v", sum)
	}
	if got := b.calls(); !reflect.DeepEqual(got, []int{2}) {
		t.Fatalf("OCR ran for pages %v, want only the image page", got)
	}
	if got := b.langs(); !reflect.DeepEqual(got, []string{"ind"}) {
		t.Fatalf("tesseract languages %v", got)
	}
	// The three passages of the mixed PDF are embedded again, the two of
	// its text pages included; the text PDF's passage is not.
	if sum.Embedded != 3 {
		t.Fatalf("embedded %d passages, want 3", sum.Embedded)
	}
	if _, texts := emb.Counts(); texts-first != 3 {
		t.Fatalf("the embedder was sent %d texts, want 3", texts-first)
	}
	if c := countRows(t, ix.Store); c.Chunks != 4 || c.Vectors != 4 {
		t.Fatalf("%+v", c)
	}
	// The text PDF's passage, then the mixed PDF's three under its new record.
	if got := chunkPages(t, ix.Store); !reflect.DeepEqual(got, []int{1, 1, 2, 3}) {
		t.Fatalf("chunk pages %v", got)
	}
	if keywordHits(t, ix.Store, "pindaian") != 1 || keywordHits(t, ix.Store, "recognized") != 0 {
		t.Fatal("the image page is not indexed in the new language")
	}
	assertLocatorsRoundTrip(t, ix)
}

// ocr-language 2.2: a page that cannot be recognized in the new language,
// here because its language pack is missing, produces no passage, is named
// with a reason that quotes nothing, and leaves no text of the old language
// for a source view.
func TestOCRLanguageChangeFailedPagesLeaveNoOldText(t *testing.T) {
	b := newOCRBench(t)
	b.doc("scan.pdf", "", "")
	b.doc("mixed.pdf", textPage, "")
	b.page(1, 90, secretText)
	b.page(2, 90, scanText2)
	ix := b.newIndexer()
	if sum := mustRun(t, ix); len(sum.Problems) != 0 {
		t.Fatalf("first run %+v", sum)
	}
	if _, ok := pageText(t, ix.Store, "scan.pdf", 1); !ok {
		t.Fatal("the page is not cached")
	}
	if len(cacheRows(t, ix.Store)) != 3 {
		t.Fatalf("cache %+v", cacheRows(t, ix.Store))
	}

	b.control("missing.ind", "")
	ix.OCRLanguage = "ind"
	sum := mustRun(t, ix)
	if sum.Indexed != 2 {
		t.Fatalf("after the change: %+v", sum)
	}
	pm := problemMap(sum)
	scan := pm["scan.pdf"]
	if scan.Status != StatusNoText || scan.Reason != "no text layer: page 1: tesseract failed: the data of the language ind is not installed; "+
		"page 2: tesseract failed: the data of the language ind is not installed" {
		t.Fatalf("scan %+v", scan)
	}
	mixed := pm["mixed.pdf"]
	if mixed.Status != StatusOK || mixed.Reason != "1 of 2 pages have no usable text (page 2: tesseract failed: the data of the language ind is not installed)" {
		t.Fatalf("mixed %+v", mixed)
	}
	for _, p := range sum.Problems {
		if strings.Contains(p.Reason, "Confidential") || strings.Contains(p.Reason, "numbat") || strings.ContainsAny(p.Reason, "\n\x1b") {
			t.Fatalf("a reason quotes text or is not one line: %q", p.Reason)
		}
	}
	if rows := cacheRows(t, ix.Store); len(rows) != 0 {
		t.Fatalf("rows of the old language are left: %+v", rows)
	}
	for _, c := range []struct {
		path string
		page int
	}{{"scan.pdf", 1}, {"scan.pdf", 2}, {"mixed.pdf", 2}} {
		if text, ok := pageText(t, ix.Store, c.path, c.page); ok {
			t.Fatalf("%s page %d still shows %q", c.path, c.page, text)
		}
	}
	if keywordHits(t, ix.Store, "numbat") != 0 || keywordHits(t, ix.Store, "quokka") != 1 {
		t.Fatal("a failed page is still found, or the text page is not")
	}
	for _, name := range []string{"scan.pdf", "mixed.pdf"} {
		if got := fileRecord(t, ix.Store, name).OCR; got != OCRIncomplete {
			t.Fatalf("%s is %q", name, got)
		}
	}
	// The run completed, so the language is recorded; the failed pages are
	// tried again by the next run, and recognized once the pack is there.
	if got := metaLanguage(t, ix.Store); got != "ind" {
		t.Fatalf("recorded language %q", got)
	}
	b.uncontrol("missing.ind")
	if sum = mustRun(t, ix); sum.Indexed != 2 || len(sum.Problems) != 0 {
		t.Fatalf("after the pack is installed: %+v", sum)
	}
	if rows := cacheRows(t, ix.Store); len(rows) != 3 || rows[0].Engine != engineOf("ind") {
		t.Fatalf("cache %+v", rows)
	}
}

// ocr-language 2.2: a change while a tool is missing reads nothing again
// and does not move the recorded language, so the run that has the tools
// still sees the change.
func TestOCRLanguageChangeWithoutTools(t *testing.T) {
	b := newOCRBench(t)
	b.doc("scan.pdf", "")
	b.page(1, 90, scanText)
	b.pageFor("ind", 1, 90, indText)
	ix := b.newIndexer()
	mustRun(t, ix)
	b.calls()
	b.langs()

	ix.OCRLanguage = "ind"
	ix.OCR.Tesseract = ""
	ix.OCR.Find = func(string) (string, error) { return "", errors.New("not found") }
	for range 2 {
		if sum := mustRun(t, ix); sum.Indexed != 0 || len(b.calls()) != 0 {
			t.Fatalf("read again without the tools: %+v", sum)
		}
	}
	if got := metaLanguage(t, ix.Store); got != "eng" {
		t.Fatalf("the recorded language moved to %q without the tools", got)
	}
	if keywordHits(t, ix.Store, "wombat") != 1 {
		t.Fatal("the index lost the page")
	}

	ix.OCR = b.ocr
	sum := mustRun(t, ix)
	if sum.Indexed != 1 || !reflect.DeepEqual(b.langs(), []string{"ind"}) {
		t.Fatalf("after install: %+v", sum)
	}
	if got := metaLanguage(t, ix.Store); got != "ind" {
		t.Fatalf("recorded language %q", got)
	}
	if keywordHits(t, ix.Store, "pindaian") != 1 {
		t.Fatal("the page is not indexed in the new language")
	}
	if sum = mustRun(t, ix); sum.Indexed != 0 {
		t.Fatalf("a retry loop: %+v", sum)
	}
}

// ocr-language 2.2: the language is recorded once the files are written,
// also when embedding then fails.
func TestOCRLanguageRecordedWhenEmbeddingFails(t *testing.T) {
	b := newOCRBench(t)
	b.doc("scan.pdf", "")
	b.page(1, 90, scanText)
	b.pageFor("ind", 1, 90, indText)
	ix := b.newIndexer()
	mustRun(t, ix)
	b.calls()

	ix.OCRLanguage = "ind"
	ix.Embedder = failingEmbedder{}
	sum := mustRun(t, ix)
	if sum.EmbedError == "" || sum.Indexed != 1 {
		t.Fatalf("%+v", sum)
	}
	if got := metaLanguage(t, ix.Store); got != "ind" {
		t.Fatalf("recorded language %q", got)
	}
	b.calls()
	// The next run owes the embedding and no OCR.
	if sum = mustRun(t, ix); sum.Indexed != 0 || len(b.calls()) != 0 {
		t.Fatalf("read again after a failed embedding: %+v", sum)
	}
}

// ocr-language 2.2: an interrupted change leaves the index usable and the
// recorded language as it was; the next run reads the eligible PDFs again
// and runs OCR only for the pages the first one did not finish.
func TestOCRLanguageChangeInterrupted(t *testing.T) {
	b := newOCRBench(t)
	b.doc("a.pdf", "")
	b.doc("b.pdf", "", "x")
	b.page(1, 90, scanText)
	b.page(2, 90, scanText2)
	b.pageFor("ind", 1, 91, indText)
	b.pageFor("ind", 2, 91, indText2)
	ix := b.newIndexer()
	ix.readers = 1
	if sum := mustRun(t, ix); len(sum.Problems) != 0 {
		t.Fatalf("first run %+v", sum)
	}
	b.calls()
	b.langs()

	// b.pdf's second page hangs; the run is cancelled once a.pdf is written.
	b.control("page2.sleep", "30")
	ix.OCRLanguage = "ind"
	ctx, cancel := context.WithCancel(context.Background())
	ix.OnProgress = func(p Progress) {
		if p.Phase == "files" && p.Path == "a.pdf" {
			go func() { time.Sleep(300 * time.Millisecond); cancel() }()
		}
	}
	if _, err := ix.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("run: %v", err)
	}
	ix.OnProgress = nil
	// The index holds pages of two languages now, and says so: neither
	// language is recorded as the one applied to it.
	if got := metaLanguage(t, ix.Store); got != ocrLanguageMixed {
		t.Fatalf("an interrupted run recorded the language %q", got)
	}
	// a.pdf is in the new language, b.pdf is as it was, and both answer.
	if err := ix.Store.integrity(); err != nil {
		t.Fatal(err)
	}
	if keywordHits(t, ix.Store, "pindaian") != 1 || keywordHits(t, ix.Store, "numbat") != 1 {
		t.Fatal("the index is not usable after the interruption")
	}
	engines := map[string]int{}
	for _, r := range cacheRows(t, ix.Store) {
		engines[r.Engine]++
	}
	if engines[engineOf("ind")] != 1 || engines[engineOf("eng")] != 2 || len(engines) != 2 {
		t.Fatalf("cache after the interruption: %v", engines)
	}

	// The next run finishes the change: a.pdf's page comes from the cache,
	// and only b.pdf's two pages are recognized.
	b.uncontrol("page2.sleep")
	b.calls()
	b.langs()
	sum := mustRun(t, ix)
	if sum.Indexed != 2 || len(sum.Problems) != 0 {
		t.Fatalf("the resumed run: %+v", sum)
	}
	if got := b.calls(); !reflect.DeepEqual(got, []int{1, 2}) {
		t.Fatalf("the resumed run recognized pages %v, want b.pdf's two", got)
	}
	if got := b.langs(); !reflect.DeepEqual(got, []string{"ind", "ind"}) {
		t.Fatalf("languages %v", got)
	}
	for _, r := range cacheRows(t, ix.Store) {
		if r.Engine != engineOf("ind") {
			t.Fatalf("a row of the old language is left: %+v", r)
		}
	}
	if got := metaLanguage(t, ix.Store); got != "ind" {
		t.Fatalf("recorded language %q", got)
	}
	if sum = mustRun(t, ix); sum.Indexed != 0 {
		t.Fatalf("a retry loop: %+v", sum)
	}
}

// ocr-language 2.2: a language the syntax refuses is never an argument of a
// program. OCR is then unavailable for the run, with a reason that does not
// hold the value, and the recorded language stays.
func TestOCRLanguageInvalidRunsNothing(t *testing.T) {
	for _, bad := range []string{"-l", "--tessdata-dir=/tmp", "../../etc/passwd", "eng\n--psm 0", "eng+", strings.Repeat("x", 9000)} {
		b := newOCRBench(t)
		b.doc("scan.pdf", "")
		b.doc("old.pdf", "", "")
		b.page(1, 90, scanText)
		b.page(2, 90, scanText2)
		ix := b.newIndexer()
		os.Remove(filepath.Join(b.dir, "scan.pdf"))
		mustRun(t, ix) // old.pdf is done, in English
		b.calls()
		b.langs()
		b.doc("scan.pdf", "")

		ix.OCRLanguage = bad
		sum := mustRun(t, ix)
		if got := b.calls(); len(got) != 0 {
			t.Fatalf("language %q: tesseract ran for pages %v", bad, got)
		}
		p := problemMap(sum)["scan.pdf"]
		if p.Status != StatusNoText || !strings.Contains(p.Reason, "OCR is unavailable: the OCR language ") {
			t.Fatalf("language %q: %+v", bad, p)
		}
		if len(p.Reason) > fileReasonMax || strings.ContainsAny(p.Reason, "\n\x1b") || (len(bad) > 3 && strings.Contains(p.Reason, bad)) {
			t.Fatalf("language %q: reason %q", bad, p.Reason)
		}
		// The done PDF was not read again, and its text is still found.
		if sum.Indexed != 1 || keywordHits(t, ix.Store, "numbat") != 1 {
			t.Fatalf("language %q: %+v", bad, sum)
		}
		if got := metaLanguage(t, ix.Store); got != "eng" {
			t.Fatalf("language %q was recorded as %q", bad, got)
		}
		if got := fileRecord(t, ix.Store, "scan.pdf").OCR; got != OCRUnavailable {
			t.Fatalf("language %q: scan.pdf is %q", bad, got)
		}
	}
}

// ocr-language 2.2: the recorded language is only compared. A value put in
// the index by something else is never run, and the next complete run
// replaces it.
func TestOCRLanguageRecordedValueIsNeverRun(t *testing.T) {
	b := newOCRBench(t)
	b.doc("scan.pdf", "")
	b.page(1, 90, scanText)
	ix := b.newIndexer()
	mustRun(t, ix)
	b.calls()
	b.langs()
	if err := ix.Store.SetMeta(MetaOCRLanguage, "--tessdata-dir /tmp/evil\n"); err != nil {
		t.Fatal(err)
	}
	sum := mustRun(t, ix)
	if sum.Indexed != 1 {
		t.Fatalf("%+v", sum)
	}
	// The page is read again, from the cache: the engine is the same.
	if got := b.langs(); len(got) != 0 {
		t.Fatalf("tesseract ran with %v", got)
	}
	if got := metaLanguage(t, ix.Store); got != "eng" {
		t.Fatalf("recorded language %q", got)
	}
}

// ocr-language 2.2: a change that is interrupted and then taken back still
// reads again the PDFs the interrupted run wrote: the index never keeps
// pages of a language that is not the configured one.
func TestOCRLanguageChangeInterruptedThenTakenBack(t *testing.T) {
	b := newOCRBench(t)
	b.doc("a.pdf", "")
	b.doc("b.pdf", "", "x")
	b.doc("text.pdf", textPage)
	b.page(1, 90, scanText)
	b.page(2, 90, scanText2)
	b.pageFor("ind", 1, 91, indText)
	b.pageFor("ind", 2, 91, indText2)
	ix := b.newIndexer()
	ix.readers = 1
	mustRun(t, ix)

	b.control("page2.sleep", "30")
	ix.OCRLanguage = "ind"
	ctx, cancel := context.WithCancel(context.Background())
	ix.OnProgress = func(p Progress) {
		if p.Phase == "files" && p.Path == "a.pdf" {
			go func() { time.Sleep(300 * time.Millisecond); cancel() }()
		}
	}
	if _, err := ix.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("run: %v", err)
	}
	ix.OnProgress = nil
	b.uncontrol("page2.sleep")
	if keywordHits(t, ix.Store, "pindaian") != 1 {
		t.Fatal("the interrupted run did not write a.pdf in the new language")
	}
	b.calls()
	b.langs()

	// Back to the language of before the change. a.pdf holds Indonesian
	// pages; it is read again, and recognized again, in English. b.pdf is
	// read again too, from its cached English pages.
	ix.OCRLanguage = "eng"
	sum := mustRun(t, ix)
	if sum.Indexed != 2 || sum.Unchanged != 1 {
		t.Fatalf("the run after taking the change back: %+v", sum)
	}
	if got := b.langs(); !reflect.DeepEqual(got, []string{"eng"}) {
		t.Fatalf("tesseract languages %v, want a.pdf's page alone, in English", got)
	}
	if keywordHits(t, ix.Store, "pindaian") != 0 || keywordHits(t, ix.Store, "recognized") != 2 {
		t.Fatal("pages of the abandoned language are still indexed")
	}
	for _, r := range cacheRows(t, ix.Store) {
		if r.Engine != engineOf("eng") {
			t.Fatalf("a row of the abandoned language is left: %+v", r)
		}
	}
	if text, ok := pageText(t, ix.Store, "a.pdf", 1); !ok || text != scanText {
		t.Fatalf("source page %q %v", text, ok)
	}
	if got := metaLanguage(t, ix.Store); got != "eng" {
		t.Fatalf("recorded language %q", got)
	}
	if sum = mustRun(t, ix); sum.Indexed != 0 {
		t.Fatalf("a retry loop: %+v", sum)
	}
}

// ocr-language 2.2: a run that changes the language and stops before it
// writes a PDF with recognized pages leaves the recorded language alone, so
// taking the change back reads nothing.
func TestOCRLanguageMarkIsWrittenWithTheFirstPDF(t *testing.T) {
	b := newOCRBench(t)
	b.doc("scan.pdf", "")
	b.page(1, 90, scanText)
	ix := b.newIndexer()
	mustRun(t, ix)
	b.calls()

	b.control("page1.sleep", "30")
	ix.OCRLanguage = "ind"
	ctx, cancel := context.WithCancel(context.Background())
	ix.OnProgress = func(p Progress) {
		if p.Phase == "files" && p.Done == 0 {
			go func() { time.Sleep(300 * time.Millisecond); cancel() }()
		}
	}
	if _, err := ix.Run(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("run: %v", err)
	}
	ix.OnProgress = nil
	b.uncontrol("page1.sleep")
	if got := metaLanguage(t, ix.Store); got != "eng" {
		t.Fatalf("a run that wrote nothing recorded %q", got)
	}
	b.calls()
	ix.OCRLanguage = ""
	if sum := mustRun(t, ix); sum.Indexed != 0 || len(b.calls()) != 0 {
		t.Fatalf("read again after a change that wrote nothing: %+v", sum)
	}
}

// ocr-language 2.2: two PDFs with the same content share their cached pages
// across a change of language: both are read again, the page is recognized
// once, and no row of the other language is left.
func TestOCRLanguageChangeSharedContent(t *testing.T) {
	for _, readers := range []int{1, 4} {
		b := newOCRBench(t)
		b.doc("one.pdf", "")
		b.doc("two.pdf", "")
		b.page(1, 90, scanText)
		b.pageFor("ind", 1, 90, indText)
		ix := b.newIndexer()
		ix.readers = readers
		mustRun(t, ix)
		b.calls()
		b.langs()
		ix.OCRLanguage = "ind"
		sum := mustRun(t, ix)
		if sum.Indexed != 2 {
			t.Fatalf("%d readers: %+v", readers, sum)
		}
		if got := b.langs(); !reflect.DeepEqual(got, []string{"ind"}) {
			t.Fatalf("%d readers: tesseract ran %v, want once", readers, got)
		}
		rows := cacheRows(t, ix.Store)
		if len(rows) != 1 || rows[0].Engine != engineOf("ind") || rows[0].Text != indText {
			t.Fatalf("%d readers: cache %+v", readers, rows)
		}
		if keywordHits(t, ix.Store, "pindaian") != 2 || keywordHits(t, ix.Store, "recognized") != 0 {
			t.Fatalf("%d readers: the pages are not both in the new language", readers)
		}
		if got := metaLanguage(t, ix.Store); got != "ind" {
			t.Fatalf("%d readers: recorded language %q", readers, got)
		}
	}
}
