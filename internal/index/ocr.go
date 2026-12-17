package index

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"strings"
	"sync"
	"unicode/utf8"

	"idxr/internal/chunk"
	"idxr/internal/extract"
	"idxr/internal/safetext"
)

// OCR states of a PDF file record.
const (
	// OCRLegacy marks a PDF indexed before the OCR state existed. The step to
	// schema version 5 sets it.
	OCRLegacy = "legacy"
	// OCRNone: every page had enough text, so none needed OCR.
	OCRNone = "none"
	// OCRDone: every page that needed OCR has a result, usable or not.
	OCRDone = "done"
	// OCRIncomplete: the OCR of at least one page failed.
	OCRIncomplete = "incomplete"
	// OCRUnavailable: a page needed OCR, and an OCR program was missing.
	OCRUnavailable = "unavailable"
)

// ocrPagesSchema is the OCR page cache, which schema version 5 adds. A row is
// the recognized text and confidence of one page of a PDF content, with the
// identity of the engine that recognized it. It is keyed by content, not by
// file, so the same document under two names, or a file read again, finds it.
const ocrPagesSchema = `
CREATE TABLE ocr_pages(
  content_hash TEXT NOT NULL,
  page         INTEGER NOT NULL,
  engine       TEXT NOT NULL,
  text         TEXT NOT NULL,
  confidence   REAL NOT NULL,
  PRIMARY KEY(content_hash, page)
);
`

// addOCR is the step to schema version 5: the OCR page cache, empty, and the
// OCR state of each file. A PDF already in the index is marked legacy, so a
// scanned PDF left without text becomes eligible for OCR; nothing stored is
// otherwise touched.
func addOCR(ctx context.Context, tx *sql.Tx) error {
	for _, q := range []string{
		ocrPagesSchema,
		`ALTER TABLE files ADD COLUMN ocr TEXT NOT NULL DEFAULT ''`,
		`UPDATE files SET ocr = '` + OCRLegacy + `' WHERE kind = '` + string(extract.KindPDF) + `'`,
	} {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return err
		}
	}
	return nil
}

// MetaOCRLanguage records the OCR language last applied to the index: the
// language of the last run that had the OCR programs and wrote every file.
// An index without it was recognized in extract.DefaultOCRLanguage, the only
// language there was before the key. It is never an argument of a program.
const MetaOCRLanguage = "ocr_language"

// ocrLanguageMixed is recorded under MetaOCRLanguage while a change of
// language is under way: from the first PDF written with pages of the new
// language until every file is written. An interrupted change leaves it, so
// the index is known to hold pages of more than one language whatever
// language the next run has, also the one from before the change. It is not
// a language: no value extract.CheckOCRLanguage accepts equals it.
const ocrLanguageMixed = "*"

// ocrRow is one recognized page to cache.
type ocrRow struct {
	page       int
	engine     string
	text       string
	confidence float64
}

// cachedOCR is a cached page found for indexing. size is the length of its
// text in bytes; text is empty when size was above what the caller could
// take.
type cachedOCR struct {
	text       string
	confidence float64
	size       int64
}

// cachedOCRPage looks up the cached page of a content for the engine. The
// text is read only when it is at most maxBytes, so a page over the budget
// costs nothing to find. A row of another engine, or one this build could
// not have written, is not found.
func (s *Store) cachedOCRPage(ctx context.Context, hash string, page int, engine string, maxBytes int64) (cachedOCR, bool, error) {
	var (
		got    cachedOCR
		eng    string
		text   sql.NullString
		maxLen = max(maxBytes, 0)
	)
	err := s.db.QueryRowContext(ctx, `SELECT engine, confidence, length(CAST(text AS BLOB)),
		CASE WHEN length(CAST(text AS BLOB)) <= ? THEN text END
		FROM ocr_pages WHERE content_hash = ? AND page = ?`, maxLen, hash, page).Scan(&eng, &got.confidence, &got.size, &text)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return cachedOCR{}, false, nil
	case err != nil:
		return cachedOCR{}, false, err
	case eng != engine || !validConfidence(got.confidence) || got.size < 0 || got.size > extract.DefaultOCRMaxText:
		return cachedOCR{}, false, nil
	}
	if text.Valid {
		if !validOCRText(text.String) {
			return cachedOCR{}, false, nil
		}
		got.text = text.String
	} else if got.size <= maxLen {
		return cachedOCR{}, false, nil
	}
	return got, true, nil
}

func validConfidence(c float64) bool { return !math.IsNaN(c) && c >= 0 && c <= 100 }

func validOCRText(s string) bool { return utf8.ValidString(s) && strings.IndexByte(s, 0) < 0 }

// OCRPageText is the cached OCR text of a page of a PDF content, for showing
// the page: found only when the page was recognized with enough confidence
// for its text to be used. It reads nothing but the cache and starts no
// program.
func (s *Store) OCRPageText(ctx context.Context, hash string, page int) (string, bool, error) {
	var (
		conf float64
		text sql.NullString
	)
	err := s.db.QueryRowContext(ctx, `SELECT confidence,
		CASE WHEN length(CAST(text AS BLOB)) <= ? THEN text END
		FROM ocr_pages WHERE content_hash = ? AND page = ?`, extract.DefaultOCRMaxText, hash, page).Scan(&conf, &text)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return "", false, nil
	case err != nil:
		return "", false, err
	case !text.Valid || !validConfidence(conf) || conf < extract.OCRMinConfidence || !validOCRText(text.String):
		return "", false, nil
	}
	return text.String, true, nil
}

// writeOCRPages caches recognized pages in the transaction that writes their
// file. A row of another engine for the same page is replaced.
//
// engine is the identity of the engine that handled the file's pages, or ""
// when OCR did not run for it. With one, every cached page of the content
// from another engine goes first, also a page with no new result: a page
// whose OCR now fails, or that the text limit refuses, would otherwise keep
// the text of another language, and a source view would show it.
func writeOCRPages(tx *sql.Tx, hash, engine string, rows []ocrRow) error {
	if engine != "" {
		if _, err := tx.Exec(`DELETE FROM ocr_pages WHERE content_hash = ? AND engine <> ?`, hash, engine); err != nil {
			return err
		}
	}
	if len(rows) == 0 {
		return nil
	}
	stmt, err := tx.Prepare(`INSERT OR REPLACE INTO ocr_pages(content_hash, page, engine, text, confidence) VALUES (?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, r := range rows {
		if _, err := stmt.Exec(hash, r.page, r.engine, r.text, r.confidence); err != nil {
			return err
		}
	}
	return nil
}

// pruneOCR removes cached pages of contents no PDF in the index holds. A
// content two files share keeps its rows while either is there.
func (s *Store) pruneOCR(ctx context.Context) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM ocr_pages WHERE content_hash NOT IN
		(SELECT content_hash FROM files WHERE kind = ?)`, string(extract.KindPDF))
	return err
}

// ocrRun is the OCR fallback of one indexing run: a prepared engine, or why
// there is none. It also shares recognized pages between parallel readers of
// the same content before the first file's cache rows are committed.
type ocrRun struct {
	engine      *extract.OCREngine
	unavailable string
	// language is the effective OCR language of the run. languageChanged
	// says it is not the one recorded in the index; it is only ever true
	// with an engine, so nothing is read again while the tools are missing.
	language        string
	languageChanged bool
	// mixed says this run has recorded ocrLanguageMixed. Only the goroutine
	// that writes files reads and sets it.
	mixed bool
	mu    sync.Mutex
	memo  map[ocrMemoKey]*ocrMemo
}

// ocrMemoKey identifies a page result shared by two readers in one run.
type ocrMemoKey struct {
	hash   string
	page   int
	engine string
}

// ocrMemo is one shared OCR page: while done is open, one reader is running
// OCR; after it closes, ok says whether the result is kept.
type ocrMemo struct {
	done chan struct{}
	page extract.OCRPage
	ok   bool
}

// ocrLanguage is the effective OCR language of a run: the indexer's own,
// then its extractor's, then the default. It is the one value the engine is
// prepared with and the index's recorded language is compared with.
func (ix *Indexer) ocrLanguage() string {
	switch {
	case ix.OCRLanguage != "":
		return ix.OCRLanguage
	case ix.OCR.Language != "":
		return ix.OCR.Language
	}
	return extract.DefaultOCRLanguage
}

// prepareOCR prepares the OCR fallback of a run with the effective language
// and compares that language with the one recorded in the index. The
// extractor is copied: the indexer's own is not changed. The only error is a
// failure to read the index.
func (ix *Indexer) prepareOCR() (ocrRun, error) {
	e := ix.OCR
	e.Language = ix.ocrLanguage()
	g, err := e.Prepare()
	if err != nil {
		// Missing tools, or a language the extractor refuses: the recorded
		// language stays, so a later run that can recognize sees the change.
		return ocrRun{unavailable: reasonText(err), language: e.Language}, nil
	}
	recorded, err := ix.Store.Meta(MetaOCRLanguage)
	if err != nil {
		return ocrRun{}, err
	}
	if recorded == "" {
		recorded = extract.DefaultOCRLanguage
	}
	return ocrRun{engine: g, language: e.Language, languageChanged: recorded != e.Language}, nil
}

// markOCRLanguageMixed records, in the transaction that writes the first PDF
// whose pages the engine handled in a language the index does not record,
// that the index now holds pages of more than one language. It reports
// whether it recorded it, for the caller to remember once the transaction is
// committed.
func (ix *Indexer) markOCRLanguageMixed(tx *sql.Tx, res fileResult) (bool, error) {
	if res.ocrEngine == "" || !ix.ocr.languageChanged || ix.ocr.mixed {
		return false, nil
	}
	return true, setMeta(tx, MetaOCRLanguage, ocrLanguageMixed)
}

// recordOCRLanguage records the run's language as the one applied to the
// index, once every file is written. Without the tools nothing was
// recognized, and nothing is recorded.
func (ix *Indexer) recordOCRLanguage() error {
	if ix.ocr.engine == nil {
		return nil
	}
	return ix.Store.SetMeta(MetaOCRLanguage, ix.ocr.language)
}

// recognize runs OCR for a page once per run. Two readers of identical content
// miss the database cache before either file is written; the first runs the
// program and the other waits for its successful result. A failure is removed
// so another reader can try it, matching a sequential run where failures are
// not cached.
func (r *ocrRun) recognize(ctx context.Context, g *extract.OCREngine, data []byte, key ocrMemoKey, gate chan struct{}) (extract.OCRPage, error) {
	for {
		if err := ctx.Err(); err != nil {
			return extract.OCRPage{}, err
		}
		r.mu.Lock()
		if m, ok := r.memo[key]; ok {
			if m.ok {
				page := m.page
				r.mu.Unlock()
				return page, nil
			}
			done := m.done
			r.mu.Unlock()
			select {
			case <-done:
				continue
			case <-ctx.Done():
				return extract.OCRPage{}, ctx.Err()
			}
		}
		m := &ocrMemo{done: make(chan struct{})}
		if r.memo == nil {
			r.memo = map[ocrMemoKey]*ocrMemo{}
		}
		r.memo[key] = m
		r.mu.Unlock()

		if err := acquire(ctx, gate); err != nil {
			r.remove(key, m)
			return extract.OCRPage{}, err
		}
		page, err := g.Page(ctx, data, key.page)
		release(gate)

		r.mu.Lock()
		if err == nil {
			m.page, m.ok = page, true
		} else if r.memo[key] == m {
			delete(r.memo, key)
		}
		close(m.done)
		r.mu.Unlock()
		if err != nil {
			if ctx.Err() != nil {
				return extract.OCRPage{}, ctx.Err()
			}
			return extract.OCRPage{}, err
		}
		return page, nil
	}
}

func (r *ocrRun) remove(key ocrMemoKey, m *ocrMemo) {
	r.mu.Lock()
	if r.memo[key] == m {
		delete(r.memo, key)
	}
	close(m.done)
	r.mu.Unlock()
}

// retryForOCR says an unchanged PDF is read again because OCR can now do
// what it could not: the tools were missing, a page's OCR failed, or the file
// was indexed before OCR existed and has a page without text. A file whose
// OCR is done is read again when the OCR language is not the one recorded in
// the index, and not only because the engine's version changed. Nothing is
// retried while the tools are missing. A file no page of which needed OCR is
// never read again for OCR.
func (ix *Indexer) retryForOCR(f extract.File, rec FileRecord) bool {
	if f.Kind != extract.KindPDF || rec.Kind != string(extract.KindPDF) || ix.ocr.engine == nil {
		return false
	}
	switch rec.OCR {
	case OCRUnavailable, OCRIncomplete:
		return true
	case OCRDone:
		return ix.ocr.languageChanged
	case OCRLegacy:
		return rec.Status == StatusNoText || strings.Contains(rec.Reason, "no text layer")
	}
	return false
}

// ocrOutcome is what the OCR fallback did for one PDF.
type ocrOutcome struct {
	state string
	// rows are the new results to cache with the file.
	rows []ocrRow
	// reasons says why a page that needed OCR has no usable text, for the
	// first pageReasonsShow such pages: no more are ever shown, and a
	// document of many pages would otherwise hold a reason for each.
	reasons map[int]string
	// unavailable says why OCR could not run, when it could not.
	unavailable string
	// engine is the identity of the engine that handled the pages, or ""
	// when none did: no page needed OCR, or OCR could not run.
	engine string
}

// ocrPages fills the pages without enough text with OCR text, in place.
//
// Each such page is looked up in the cache first, by content, page, and
// engine identity, and only a miss runs OCR, holding a slot of gate while it
// does. A result is cached whether or not its text is used, including an
// empty page; a failure is not, so it is tried again. A page's text is used
// when it has at least MinPageChars non-space characters and confidence at
// least OCRMinConfidence.
//
// What the file holds is bounded by OCRFileTextMax, and by the pdftotext
// output limit the file is charged for when that is lower: the pages from
// pdftotext and every OCR text taken, cached or new. Once a page's text would pass it,
// that page and every later one are refused, and no more OCR runs.
//
// progress is told after each page is handled. The only error is a
// cancelled ctx.
func (ix *Indexer) ocrPages(ctx context.Context, data []byte, hash string, pages []string, gate chan struct{}, progress func(done, total int)) (ocrOutcome, error) {
	var candidates []int
	for i, p := range pages {
		if chunk.NonSpace(p) < ix.Settings.MinPageChars {
			candidates = append(candidates, i+1)
		}
	}
	if len(candidates) == 0 {
		return ocrOutcome{state: OCRNone}, nil
	}
	g := ix.ocr.engine
	if g == nil {
		why := ix.ocr.unavailable
		if why == "" {
			why = "the OCR programs were not looked for"
		}
		return ocrOutcome{state: OCRUnavailable, unavailable: why}, nil
	}
	identity := g.Identity()
	out := ocrOutcome{state: OCRDone, reasons: map[int]string{}, engine: identity}
	// The pages share the extracted text, which the page breaks are part of.
	held := int64(len(pages))
	for _, p := range pages {
		held += int64(len(p))
	}
	budget := min(int64(extract.OCRFileTextMax), ix.pdfOutputLimit())
	reached := false
	for k, n := range candidates {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if !reached {
			room := budget - held
			var (
				page extract.OCRPage
				have bool
			)
			hit, found, err := ix.Store.cachedOCRPage(ctx, hash, n, identity, min(room, g.MaxText()))
			if err != nil && ctx.Err() != nil {
				return out, ctx.Err()
			}
			switch {
			case err == nil && found && hit.size > room:
				reached = true
			case err == nil && found:
				page, have = extract.OCRPage{Text: hit.text, Confidence: hit.confidence}, true
			case room <= 0:
				reached = true
			default:
				// A cache that cannot be read is a miss: the page is
				// recognized again. Parallel readers of the same content
				// share one run of the program.
				r, err := ix.ocr.recognize(ctx, g, data, ocrMemoKey{hash: hash, page: n, engine: identity}, gate)
				switch {
				case err != nil && ctx.Err() != nil:
					return out, ctx.Err()
				case err != nil:
					out.state = OCRIncomplete
					out.refuse(n, reasonText(err))
				case int64(len(r.Text)) > room:
					reached = true
				default:
					page, have = r, true
					out.rows = append(out.rows, ocrRow{page: n, engine: identity, text: r.Text, confidence: r.Confidence})
				}
			}
			if have {
				held += int64(len(page.Text))
				switch {
				case chunk.NonSpace(page.Text) < ix.Settings.MinPageChars:
					out.refuse(n, "OCR found too little text")
				case !page.Confident():
					out.refuse(n, fmt.Sprintf("OCR confidence %s is below %d", page.ConfidenceText(), extract.OCRMinConfidence))
				default:
					pages[n-1] = page.Text
				}
			}
		}
		if reached {
			out.refuse(n, "OCR text limit reached")
		}
		if progress != nil {
			progress(k+1, len(candidates))
		}
	}
	return out, nil
}

// refuse records why page n has no usable text.
func (o *ocrOutcome) refuse(n int, why string) {
	if len(o.reasons) < pageReasonsShow {
		o.reasons[n] = clipBytes(why, pageReasonMax)
	}
}

// Bounds of the reason of a PDF with pages OCR could not read.
const (
	pageReasonMax   = 80
	fileReasonMax   = 512
	pageReasonsShow = 8
)

// noTextReason is the reason of a PDF with no usable text.
func (o ocrOutcome) noTextReason(empty []int) string {
	const prefix = "no text layer: "
	if o.unavailable != "" {
		return clipBytes(prefix+"the pages hold no extractable text, and OCR is unavailable: "+o.unavailable, fileReasonMax)
	}
	if len(empty) == 0 && o.state != "" {
		// Every page has text, and together too few letters.
		return prefix + "the pages hold too little text"
	}
	if detail := o.pageDetail(empty, fileReasonMax-len(prefix)); detail != "" {
		return prefix + detail
	}
	return prefix + "the pages hold no extractable text"
}

// partReason is the reason of a PDF of which only some pages have usable
// text: the pages without, by number, and why.
func (o ocrOutcome) partReason(empty []int, total int) string {
	if o.unavailable != "" || len(o.reasons) == 0 {
		r := fmt.Sprintf("%d of %d pages have no text layer (%s)", len(empty), total, pageList(empty))
		if o.unavailable != "" {
			r += "; OCR is unavailable: " + o.unavailable
		}
		return clipBytes(r, fileReasonMax)
	}
	head := fmt.Sprintf("%d of %d pages have no usable text (", len(empty), total)
	return head + o.pageDetail(empty, fileReasonMax-len(head)-len(")")) + ")"
}

// pageDetail lists the pages and their reasons in at most room bytes: at
// most pageReasonsShow pages, each a line of at most pageReasonMax bytes,
// then how many more there are. Fewer pages are listed when that is what
// fits, so the count of the rest is never cut off.
func (o ocrOutcome) pageDetail(empty []int, room int) string {
	const sep = "; "
	tail := func(more int) string {
		if more == 0 {
			return ""
		}
		return fmt.Sprintf("%sand %d more", sep, more)
	}
	var b strings.Builder
	shown := 0
	for _, n := range empty[:min(len(empty), pageReasonsShow)] {
		why, ok := o.reasons[n]
		if !ok {
			why = "no text layer"
		}
		part := clipBytes(fmt.Sprintf("page %d: %s", n, why), pageReasonMax)
		if shown > 0 {
			part = sep + part
		}
		// The longest tail that could follow is kept free.
		if b.Len()+len(part)+len(tail(len(empty))) > room {
			break
		}
		b.WriteString(part)
		shown++
	}
	if shown == 0 {
		return strings.TrimPrefix(tail(len(empty)), sep)
	}
	b.WriteString(tail(len(empty) - shown))
	return b.String()
}

// clipBytes shortens s, made one line, to at most n bytes, ending in an
// ellipsis when it was cut, and never inside a character.
func clipBytes(s string, n int) string {
	s = safetext.Line(s)
	if len(s) <= n {
		return s
	}
	const ellipsis = "…"
	cut := n - len(ellipsis)
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return string(bytes.TrimRight([]byte(s[:cut]), " ;,")) + ellipsis
}
