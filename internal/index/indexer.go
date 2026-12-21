package index

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"idxr/internal/chunk"
	"idxr/internal/egress"
	"idxr/internal/extract"
	"idxr/internal/llm"
	"idxr/internal/safetext"
	"idxr/internal/settings"
	"idxr/internal/vec"
)

// Size limits for one source file. A file above the limit is reported and
// skipped, so one huge file cannot exhaust memory. extract.MaxBytes is the
// limit of every kind.
const (
	MaxMarkdownBytes = extract.MaxMarkdownBytes
	MaxPDFBytes      = extract.MaxPDFBytes
)

// MaxChunksPerFile bounds what one file can add to the index. Dense text at
// the size limit produces about 13,000 chunks; a file crafted to be nothing
// but headings would produce millions of tiny ones. The limit is applied
// while the file is parsed and chunked, not to the finished chunk list, so
// such a file is refused before its chunks exist.
const MaxChunksPerFile = 50_000

// MaxHeadingBytesPerFile bounds the heading paths one Markdown file holds:
// the sum, over its sections, of the heading path its chunks carry. A path is
// clipped to a few hundred characters, but a file of many small sections
// under long headings would otherwise hold one such path per section, about
// 100 MB from a file of under 1 MB. The bound is checked after parsing and
// before any chunk exists.
const MaxHeadingBytesPerFile = 16 << 20

// MaxCodeBlocksPerFile bounds the fenced code blocks of one Markdown file.
// The parser keeps a record per block; a file of nothing but minimal blocks
// would hold several times its size in records.
const MaxCodeBlocksPerFile = 50_000

// maxEmbedBatch is the most chunks sent to the embedding backend at once. A
// run starts there and halves the batch each time the backend rejects one as
// too large.
const maxEmbedBatch = 32

// Embedder computes embeddings. Address is where the text is sent, for the
// failure report; Backend distinguishes two services that offer a model of
// the same name.
type Embedder interface {
	Model() string
	Backend() string
	Address() string
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// Progress is one step of an indexing run.
type Progress struct {
	// Phase is "files" while files are read, "ocr" while the pages of the
	// PDF at Path that lack text are recognized (Done and Total then count
	// those pages, not page numbers; the event is supplemental and comes
	// between the "files" events of the run), "embed" while chunks are
	// embedded, "ivf" while the approximate vector index is built or brought
	// up to date (Done and Total then count vectors), and "maintain" while
	// the index is tidied.
	Phase string
	Done  int
	Total int
	Path  string
	// Plan is the estimate of the embedding run. Every "embed" event of a
	// run that has passages to embed carries it, starting with the first,
	// whose Done is 0 and which comes before the first request; a consumer
	// that sees only the newest event still has it. It is nil in every
	// other phase and when nothing is embedded. It is shared and not to be
	// changed.
	Plan *EmbedPlan
}

// Summary is the result of an indexing run.
type Summary struct {
	Total     int // supported files found in the folder
	Indexed   int // files read in this run
	Unchanged int // files skipped because size and modification time match
	Removed   int // files dropped because they no longer exist
	Files     int // files with chunks after the run
	Chunks    int // chunks after the run
	Problems  []Problem
	// Rebuilt is the reason every file was re-read, or "": the index was
	// discarded for a schema change, or the chunk settings changed. It
	// completes the sentence "The index was rebuilt because ...".
	Rebuilt string
	// Embedded counts the chunks embedded in this run.
	Embedded int
	// EmbedPlan is the estimate made before the first embedding request: what
	// the run set out to embed. It is nil when no passage lacked a vector. A
	// run that stopped part way still carries it.
	EmbedPlan *EmbedPlan
	// EmbedError reports an embedding failure once, with the backend address.
	EmbedError string
	// Warning is a non-fatal note, such as an approximate vector index that
	// could not be built.
	Warning   string
	Cancelled bool
	// Maintained says the run was large enough to maintain the index after
	// it: the full-text index was optimised and the database analysed.
	// Vacuumed says the database was also compacted. The sizes are measured
	// after that, and are zero when the index was not maintained.
	Maintained  bool
	Vacuumed    bool
	IndexBytes  int64
	VectorBytes int64
	// VectorIndex is the kind of vector index a query uses after the run:
	// one of the VectorKind constants. VectorIndexBytes estimates the memory
	// one query needs with it.
	VectorIndex      string
	VectorIndexBytes int64
	// VectorBuild is how long this run took to build the approximate index,
	// and zero when it built none. VectorLists is the number of lists of the
	// approximate index in use, and VectorAssigned the vectors this run added
	// to an index that was already built.
	VectorBuild    time.Duration
	VectorLists    int
	VectorAssigned int
	// Tokenizer is the keyword tokenizer the run was asked for, one of the
	// tokenizer names. It is set before anything else, so a run that ends
	// early still names it. KeywordRebuilt says this run replaced the
	// full-text table, because the recorded tokenizer was another one; the
	// stored passages and vectors were kept.
	Tokenizer      string
	KeywordRebuilt bool
}

// Indexer brings an index up to date with a folder.
type Indexer struct {
	Store    *Store
	Root     *os.Root // the indexed folder; every read goes through it
	RootPath string   // the resolved absolute path of the folder
	Settings settings.Settings
	PDF      extract.PDFExtractor
	// OCR recognizes PDF pages without enough text. The zero value looks
	// tesseract and pdftoppm up on PATH; without them such pages are left
	// without text, as before.
	OCR extract.OCRExtractor
	// OCRLanguage is the tesseract language scanned pages are recognized
	// with, as extract.CheckOCRLanguage accepts. Empty means OCR.Language,
	// and extract.DefaultOCRLanguage when that is empty too. A run whose
	// language is not the one recorded in the index reads again the PDFs
	// whose pages were recognized.
	OCRLanguage string
	// Embedder is nil for keyword-only indexing.
	Embedder Embedder
	// EmbeddingPricePerMillion is the price of the embedding backend in US
	// dollars per million tokens, for the estimate; 0 means it is not set.
	// RemoteEmbeddings says the passages leave the machine, which is when a
	// cost applies. It is the configuration's rule: Embedder.Backend names
	// the host of a remote backend, so it cannot be compared with a word.
	// Neither changes what is stored or sent.
	EmbeddingPricePerMillion float64
	RemoteEmbeddings         bool
	// RebuildReason is why the index was discarded and created again before
	// this run, or "". It becomes Summary.Rebuilt. When it is empty, a reason
	// an earlier run recorded in the index and did not report is used.
	RebuildReason string
	// OnProgress, when set, is called from the indexing goroutine.
	OnProgress func(Progress)
	// Recorder, when set, is told of every embedding batch just before it is
	// sent: the number of texts and their estimated tokens, never the texts.
	// It is set only when the embeddings leave the machine; the caller
	// decides that.
	Recorder egress.Recorder
	// VectorLimits are the sizes the vector index is chosen with. The zero
	// value is the defaults; it is a field so a test can use a small corpus.
	VectorLimits VectorLimits

	// Test seams. readFile replaces the reader of one file; nil is the real
	// one. readers, readBudget, and pdfSlots replace the fixed bounds; zero
	// is the default.
	readFile   readFunc
	readers    int
	readBudget int64
	pdfSlots   int

	// ocr is the OCR fallback of the current run, prepared when it starts.
	ocr ocrRun
}

// Run updates the index. A file whose size and modification time match the
// index is skipped; a new or changed file is re-read; a file that is gone is
// removed. Each file is written in its own transaction, so cancelling ctx
// leaves an index that is consistent and usable: files finished before the
// cancel are current, the rest keep their previous state.
func (ix *Indexer) Run(ctx context.Context) (Summary, error) {
	sum := Summary{Rebuilt: ix.RebuildReason}
	if ix.Settings.Tokenizer.Valid() {
		// Only a real tokenizer is named: the summary is printed.
		sum.Tokenizer = ix.Settings.Tokenizer.String()
	}
	if err := ix.Settings.Validate(); err != nil {
		return sum, err
	}
	// One run writes an index at a time. A second run, from another process
	// or a scheduled job that overlaps the last one, waits here and then
	// finds most of the work done. Readers are not held up.
	unlock, err := lockWrite(ctx, ix.Store.path)
	if err != nil {
		if ctx.Err() != nil {
			return ix.finish(ctx, sum, err)
		}
		return sum, fmt.Errorf("lock the index: %w", err)
	}
	defer unlock()
	if sum.Rebuilt == "" {
		// An earlier run discarded the index and never got to report it.
		pending, err := ix.Store.Meta(MetaRebuildReason)
		if err != nil {
			return sum, err
		}
		sum.Rebuilt = safetext.Truncate(safetext.Line(pending), 200)
	}
	if err := ix.syncMeta(&sum); err != nil {
		return sum, err
	}
	// After syncMeta, which may delete every passage through the old
	// triggers, and before the walk, which writes passages through the new
	// ones. It is not skipped when the index was rebuilt: the table would
	// keep the old tokenizer while the setting says another.
	if err := ix.syncTokenizer(ctx, &sum); err != nil {
		return ix.finish(ctx, sum, err)
	}

	found, err := extract.Walk(ctx, ix.Root)
	if err != nil {
		return ix.finish(ctx, sum, err)
	}
	known, err := ix.Store.Files()
	if err != nil {
		return sum, err
	}
	sum.Total = len(found)
	if ix.ocr, err = ix.prepareOCR(); err != nil {
		return sum, err
	}
	ix.progress("files", 0, sum.Total, "")

	present := make(map[string]bool, len(found))
	for _, f := range found {
		present[f.Rel] = true
	}
	for path, rec := range known {
		if present[path] {
			continue
		}
		if err := ix.removeFile(rec.ID); err != nil {
			return sum, err
		}
		sum.Removed++
	}

	// The record of the approximate index cannot outlive the vectors it was
	// built from. When the folder has lost every vector, drop the record: a
	// restored folder with the same count would otherwise make the old record
	// valid while no vector is in any list.
	if ix.Embedder != nil {
		if err := ix.dropVectorIndexIfEmpty(ctx); err != nil {
			return ix.finish(ctx, sum, err)
		}
	}

	// Files are read by a pool of readers and written here in the folder's
	// order; see files.
	if err := ix.files(ctx, found, known, &sum); err != nil {
		if we, ok := errors.AsType[errWrite](err); ok {
			return sum, we.err
		}
		return ix.finish(ctx, sum, err)
	}
	// Every file is written, so every PDF whose pages were recognized was
	// read with the run's OCR language. It is recorded now, before
	// embedding, which may fail. A run interrupted before this leaves the
	// index marked as holding more than one language, if it wrote any such
	// PDF, and the next run reads those PDFs again, from the pages cached.
	if err := ix.recordOCRLanguage(); err != nil {
		return sum, err
	}
	// Cached OCR pages of contents no PDF holds any more go now too.
	if err := ix.Store.pruneOCR(ctx); err != nil {
		if ctx.Err() != nil {
			return ix.finish(ctx, sum, err)
		}
		return sum, fmt.Errorf("prune the OCR cache: %w", err)
	}

	if ix.Embedder != nil {
		if err := ix.embed(ctx, &sum); err != nil {
			return ix.finish(ctx, sum, err)
		}
	}
	if err := ix.Store.SetMeta(MetaStale, ""); err != nil {
		return sum, err
	}
	// The run is complete, and its summary carries the reason for a rebuild.
	// The reason is kept while embedding is still owed: a run whose backend
	// failed embedded nothing, and the run that does send every passage must
	// still say that it does so because the index was rebuilt.
	if sum.EmbedError == "" {
		if err := ix.Store.SetMeta(MetaRebuildReason, ""); err != nil {
			return sum, err
		}
	}
	if ix.Embedder != nil {
		if err := ix.vectorIndex(ctx, &sum); err != nil {
			return ix.finish(ctx, sum, err)
		}
	}
	ix.maintain(ctx, &sum)
	sum, err = ix.finish(ctx, sum, nil)
	if err == nil && !sum.Cancelled && ctx.Err() == nil {
		// The run completed. The time is kept beside the index, for a reader
		// that does not open it. A record that cannot be written changes
		// nothing about the run: the previous time stays.
		_ = setLastIndexed(ix.Store.path, time.Now())
	}
	return sum, err
}

// vectorIndex keeps the approximate vector index in step with the vectors,
// after embedding and still under the write lock:
//
//   - at or below the size an exact scan handles there is nothing to build;
//     an index left from when the corpus was larger is not used and is left;
//   - above it, without an index built for the stored vectors, one is built;
//   - with one, the vectors it does not hold are assigned to their nearest
//     lists, unless the vectors added since the build pass 20 percent of the
//     corpus: the lists then no longer fit it, and the index is built again.
//
// The only error returned is an interrupted run, which leaves the index
// marked as building or behind the vectors; either way no query uses it. Any
// other failure is a warning: the exact scan answers.
func (ix *Indexer) vectorIndex(ctx context.Context, sum *Summary) error {
	limits := ix.VectorLimits.Filled()
	failed := func(what string, err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		sum.warn("the approximate vector index " + what + ", so meaning-based search scans every vector: " + reasonText(err))
		return nil
	}
	st, err := ix.Store.Embedding()
	if err != nil {
		return failed("could not be checked", err)
	}
	if st.Vectors <= limits.ExactMax || st.Dims <= 0 {
		return nil
	}
	state, err := ix.Store.VectorIndexState(ctx)
	if err != nil {
		return failed("could not be checked", err)
	}
	progress := func(done, total int) { ix.progress("ivf", done, total, "") }
	if state.Matches(st) {
		vectors, unmapped, err := ix.Store.unmappedVectors(ctx)
		if err != nil {
			return failed("could not be checked", err)
		}
		// The share is of the vectors assigned since the build, so many
		// small runs add up to a rebuild as one large run does.
		if unmapped >= 0 && (int64(state.Assigned)+int64(unmapped))*ivfRebuildDivisor <= int64(vectors) {
			if unmapped == 0 && state.Count == vectors {
				return nil
			}
			progress(0, unmapped)
			n, err := ix.Store.AssignVectors(ctx, state, limits.Workers, func(done int) { progress(done, unmapped) })
			if err == nil {
				sum.VectorAssigned = n
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Lists that cannot take the new vectors are replaced below.
		}
	}
	built, err := ix.Store.BuildVectorIndex(ctx, limits.Workers, progress)
	if err != nil {
		return failed("could not be built", err)
	}
	sum.VectorBuild = built.Took
	return nil
}

// dropVectorIndexIfEmpty removes the approximate index when the index holds no
// vectors. The record would otherwise survive a corpus that lost every vector
// and come back as valid when a restored folder reaches the recorded count.
func (ix *Indexer) dropVectorIndexIfEmpty(ctx context.Context) error {
	st, err := ix.Store.Embedding()
	if err != nil {
		return err
	}
	if st.Vectors > 0 {
		return nil
	}
	state, err := ix.Store.VectorIndexState(ctx)
	if err != nil {
		return err
	}
	if state.State == "" {
		return nil
	}
	return ix.Store.dropVectorIndexNow(ctx)
}

// maintain tidies the index after a run that rebuilt it or changed a large
// part of it. It runs after the file work, outside the per-file
// transactions, and still under the write lock. A failure is a warning: the
// index is correct without it.
func (ix *Indexer) maintain(ctx context.Context, sum *Summary) {
	if sum.Rebuilt == "" && sum.Indexed+sum.Removed < MaintainFiles {
		return
	}
	ix.progress("maintain", 0, 0, "")
	m, err := ix.Store.Maintain(ctx)
	if err != nil {
		why := reasonText(err)
		if ctx.Err() != nil {
			why = "it was interrupted"
		}
		sum.warn("the index is complete but was not tidied afterwards: " + why)
		return
	}
	sum.Maintained, sum.Vacuumed = true, m.Vacuumed
	sum.IndexBytes, sum.VectorBytes = m.IndexBytes, m.VectorBytes
}

// warn adds a non-fatal note to the summary.
func (s *Summary) warn(text string) {
	if s.Warning != "" {
		s.Warning += "; "
	}
	s.Warning += text
}

// finish fills the counts that describe the index as it now is. A cancelled
// run is reported through Summary.Cancelled together with the context error.
func (ix *Indexer) finish(ctx context.Context, sum Summary, runErr error) (Summary, error) {
	if ctx.Err() != nil {
		sum.Cancelled = true
		runErr = ctx.Err()
	}
	var err error
	if sum.Files, sum.Chunks, err = ix.Store.Counts(); err != nil && runErr == nil {
		runErr = err
	}
	if sum.Problems, err = ix.Store.Problems(); err != nil && runErr == nil {
		runErr = err
	}
	// The vector index a query uses now. It is read after the run, also
	// after one that was interrupted, whose context is over.
	pctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), measureTimeout)
	defer cancel()
	sum.VectorIndex = VectorKindNone
	if st, err := ix.Store.Embedding(); err == nil {
		if plan, err := ix.Store.PlanVectors(pctx, st, ix.VectorLimits); err == nil {
			sum.VectorIndex, sum.VectorIndexBytes, sum.VectorLists = plan.Kind, plan.Bytes, plan.Lists
		}
	}
	return sum, runErr
}

func (ix *Indexer) progress(phase string, done, total int, path string) {
	if ix.OnProgress != nil {
		ix.OnProgress(Progress{Phase: phase, Done: done, Total: total, Path: path})
	}
}

// embedProgress reports a step of the embedding run, with its estimate.
func (ix *Indexer) embedProgress(done, total int, plan *EmbedPlan) {
	if ix.OnProgress != nil {
		ix.OnProgress(Progress{Phase: "embed", Done: done, Total: total, Plan: plan})
	}
}

// syncTokenizer rebuilds the full-text table when the index was built with a
// tokenizer other than the configured one, or when the table is missing. Only
// that table changes: no file is read, no passage is chunked again, and no
// vector is computed.
//
// A recorded value that is not a tokenizer is repaired the same way. The
// table is replaced whole, so what it was built with does not matter, and
// leaving it would leave an index no question can use.
func (ix *Indexer) syncTokenizer(ctx context.Context, sum *Summary) error {
	want := ix.Settings.Tokenizer
	have, err := ix.Store.KeywordTokenizer()
	if _, unknown := errors.AsType[*TokenizerError](err); err != nil && !unknown {
		return err
	}
	if err == nil && have == want {
		present, err := ix.Store.HasKeywordTable()
		if err != nil {
			return err
		}
		if present {
			return nil
		}
	}
	if err := ix.Store.RebuildKeyword(ctx, want); err != nil {
		return err
	}
	sum.KeywordRebuilt = true
	return nil
}

// syncMeta records the folder and the chunk settings. When the chunk
// settings differ from the ones the index was built with, every file record
// is dropped so the run re-reads the folder.
func (ix *Indexer) syncMeta(sum *Summary) error {
	s := ix.Settings
	fp := s.ChunkFingerprint()
	have, err := ix.Store.Meta(MetaChunkFingerprint)
	if err != nil {
		return err
	}
	tx, err := ix.Store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if have != "" && have != fp {
		// Passages first, through their trigger; then the sections they named.
		if _, err := tx.Exec(`DELETE FROM chunks`); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM chunk_sections`); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM files`); err != nil {
			return err
		}
		// The approximate index was built from the vectors these chunks held.
		// Drop its record in the same transaction: the rebuilt corpus can
		// reach the same vector count, and the old record would then look
		// valid while no vector is in any list.
		if err := dropVectorIndex(tx); err != nil {
			return err
		}
		sum.Rebuilt = "the chunk settings changed"
	}
	for _, kv := range [][2]string{
		{MetaRootPath, ix.RootPath},
		{MetaChunkFingerprint, fp},
		{MetaChunkMaxChars, strconv.Itoa(s.ChunkMaxChars)},
		{MetaChunkOverlap, strconv.Itoa(s.ChunkOverlap)},
		{MetaMinPageChars, strconv.Itoa(s.MinPageChars)},
		{MetaMinFileLetters, strconv.Itoa(s.MinFileLetters)},
	} {
		if err := setMeta(tx, kv[0], kv[1]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

type fileResult struct {
	rec    FileRecord
	chunks []chunk.Chunk
	// ocr are the OCR pages to cache with the file. ocrEngine is the
	// identity of the engine that handled its pages, or "" when none did.
	ocr       []ocrRow
	ocrEngine string
}

// read loads and chunks one file. A file that cannot be used is not an
// error: it comes back with a status and a reason and no chunks. The only
// error returned is a cancelled context.
//
// allow is the most bytes read, the size the file was charged for. A file
// that grew past it since the walk is recorded as unreadable, which the next
// run retries. pdf bounds the pdftotext runs and OCR pipelines at once; nil
// means no bound. ocrProgress, when set, is told of each page OCR handles.
func (ix *Indexer) read(ctx context.Context, f extract.File, allow int64, pdf chan struct{}, ocrProgress func(done, total int)) (fileResult, error) {
	res := fileResult{rec: FileRecord{
		Path: f.Rel, Kind: string(f.Kind), Size: f.Size, MTimeNS: f.ModTimeNS, Status: StatusOK,
	}}
	fail := func(status, reason string) (fileResult, error) {
		res.rec.Status, res.rec.Reason, res.chunks = status, reason, nil
		return res, nil
	}
	tooManyChunks := func() (fileResult, error) {
		// Parsing and chunking stop one past the limit, so the full count is
		// never known; the reason states the least it would have been.
		return fail(StatusTooLarge, fmt.Sprintf("splits into at least %d passages, more than the limit of %d", MaxChunksPerFile+1, MaxChunksPerFile))
	}

	limit := readLimit(f.Kind)
	if allow <= 0 || allow > limit {
		allow = limit
	}
	data, info, err := ReadFile(ix.Root, f.Rel, allow)
	if info != nil {
		// Record what was read, not what the walk saw a moment earlier.
		res.rec.Size, res.rec.MTimeNS = info.Size(), info.ModTime().UnixNano()
	}
	switch {
	case errors.Is(err, ErrTooLarge) && allow < limit && (info == nil || info.Size() <= limit):
		return fail(StatusUnreadable, "changed while the folder was indexed; it is read again on the next run")
	case errors.Is(err, ErrTooLarge):
		return fail(StatusTooLarge, fmt.Sprintf("larger than the %d MiB limit", limit>>20))
	case err != nil:
		return fail(StatusUnreadable, "cannot be read: "+reasonText(err))
	}
	sumBytes := sha256.Sum256(data)
	res.rec.Hash = hex.EncodeToString(sumBytes[:])

	// docProblem records why a document extractor refused the file.
	docProblem := func(err error) (fileResult, error) {
		var de *extract.DocError
		switch {
		case errors.Is(err, extract.ErrTooManySections):
			return tooManyChunks()
		case errors.As(err, &de) && de.TooLarge:
			return fail(StatusTooLarge, de.Reason)
		case errors.As(err, &de):
			return fail(StatusUnreadable, de.Reason)
		}
		return fail(StatusUnreadable, reasonText(err))
	}
	tooFewLetters := func(n int) (fileResult, error) {
		return fail(StatusNoText, fmt.Sprintf("too little text: %d letters, the minimum is %d", n, ix.Settings.MinFileLetters))
	}

	switch f.Kind {
	case extract.KindMarkdown:
		if !utf8.Valid(data) || bytes.IndexByte(data, 0) >= 0 {
			return fail(StatusUnreadable, "not UTF-8 text")
		}
		src := string(data)
		data = nil // the text is the one copy kept from here on
		if n := chunk.Letters(src); n < ix.Settings.MinFileLetters {
			return tooFewLetters(n)
		}
		sections, more, moreBlocks := extract.ParseMarkdownLimits(src, MaxChunksPerFile, MaxCodeBlocksPerFile)
		if more {
			return tooManyChunks()
		}
		if moreBlocks {
			return fail(StatusTooLarge, fmt.Sprintf("holds more code blocks than the limit of %d", MaxCodeBlocksPerFile))
		}
		if headingBytes(sections) > MaxHeadingBytesPerFile {
			return fail(StatusTooLarge, fmt.Sprintf("its headings repeat into its passages more than the limit of %d MiB", MaxHeadingBytesPerFile>>20))
		}
		if res.chunks, more = chunk.MarkdownLimit(src, sections, ix.Settings, MaxChunksPerFile); more {
			return tooManyChunks()
		}

	case extract.KindText, extract.KindHTML, extract.KindDOCX:
		// The three are read into a canonical text and its sections, and cut
		// from there like Markdown. Nothing is written anywhere.
		var (
			doc extract.Document
			err error
		)
		// The bytes are handed over: the extractor holds them no longer
		// than it reads them, and the text is the one copy kept after.
		raw := data
		data = nil
		switch f.Kind {
		case extract.KindText:
			doc, err = extract.Text(raw)
		case extract.KindHTML:
			doc, err = extract.HTML(raw, MaxChunksPerFile)
		default:
			doc, err = extract.DOCX(raw)
		}
		if err != nil {
			return docProblem(err)
		}
		if n := chunk.Letters(doc.Text); n < ix.Settings.MinFileLetters {
			return tooFewLetters(n)
		}
		if headingBytes(doc.Sections) > MaxHeadingBytesPerFile {
			return fail(StatusTooLarge, fmt.Sprintf("its headings repeat into its passages more than the limit of %d MiB", MaxHeadingBytesPerFile>>20))
		}
		var more bool
		if res.chunks, more = chunk.DocumentLimit(doc, ix.Settings, MaxChunksPerFile); more {
			return tooManyChunks()
		}

	case extract.KindEPUB:
		raw := data
		data = nil // only the chapter text is kept from here on
		chapters, err := extract.EPUB(raw)
		if err != nil {
			return docProblem(err)
		}
		letters := 0
		for _, c := range chapters {
			letters += chunk.Letters(c)
		}
		if letters < ix.Settings.MinFileLetters {
			return tooFewLetters(letters)
		}
		var more bool
		if res.chunks, more = chunk.UnitsLimit(chapters, ix.Settings, MaxChunksPerFile); more {
			return tooManyChunks()
		}

	case extract.KindPDF:
		if err := acquire(ctx, pdf); err != nil {
			return res, err
		}
		pages, err := ix.PDF.Pages(ctx, data)
		release(pdf)
		if err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			if errors.Is(err, extract.ErrTooManyPages) {
				return fail(StatusTooLarge, fmt.Sprintf("has more pages than the limit of %d", extract.MaxPDFPages))
			}
			return fail(StatusUnreadable, reasonText(err))
		}
		res.rec.Pages = len(pages)
		// The bytes are kept until OCR is over: the renderer reads them.
		ocr, err := ix.ocrPages(ctx, data, res.rec.Hash, pages, pdf, ocrProgress)
		if err != nil {
			return res, err
		}
		data = nil // only the page text is kept from here on
		res.rec.OCR, res.ocr, res.ocrEngine = ocr.state, ocr.rows, ocr.engine
		letters := 0
		var empty []int
		for i, p := range pages {
			letters += chunk.Letters(p)
			if chunk.NonSpace(p) < ix.Settings.MinPageChars {
				empty = append(empty, i+1)
			}
		}
		if letters < ix.Settings.MinFileLetters {
			return fail(StatusNoText, ocr.noTextReason(empty))
		}
		var more bool
		if res.chunks, empty, more = chunk.PDFLimit(pages, ix.Settings, MaxChunksPerFile); more {
			return tooManyChunks()
		}
		if len(res.chunks) == 0 {
			return fail(StatusNoText, ocr.noTextReason(empty))
		}
		if len(empty) > 0 {
			res.rec.Reason = ocr.partReason(empty, len(pages))
		}
	}
	if len(res.chunks) == 0 {
		return fail(StatusNoText, "no usable text")
	}
	return res, nil
}

// headingBytes is at least the memory the heading paths of the chunks of
// sections take: one path per section, as chunk.MarkdownLimit shares it, each
// counted with what the allocator adds when it rounds a string up to a size
// it keeps, at most an eighth and 16 bytes. It allocates nothing.
func headingBytes(sections []extract.Section) int64 {
	const most = 4 * extract.MaxHeadingPathChars // the clip counts characters
	var total int64
	for _, sec := range sections {
		n := 0
		for i, h := range sec.HeadingPath {
			if i > 0 {
				n += len(" / ")
			}
			n += len(h)
			if n >= most {
				break
			}
		}
		if n = min(n, most); n > 0 {
			total += int64(n + n/8 + 16)
		}
	}
	return total
}

// ErrTooLarge is returned by ReadFile for a file above the limit.
var ErrTooLarge = errors.New("file is larger than the limit")

// ReadFile reads a regular file below root. root refuses any path that
// leaves the folder, including through a symbolic link, so a relative path
// taken from the index can never open a file outside the indexed folder.
//
// The file is read into one buffer of its size, so reading holds the bytes of
// the file once. Only a file that holds more than its size when it is read,
// because something is appending to it or the file system reports a size
// that is too small, takes a second buffer, of the limit.
func ReadFile(root *os.Root, rel string, limit int64) ([]byte, os.FileInfo, error) {
	f, err := root.OpenFile(filepath.FromSlash(rel), os.O_RDONLY|openFlags, 0)
	if err != nil {
		return nil, nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, errors.New("not a regular file")
	}
	if info.Size() > limit {
		return nil, info, ErrTooLarge
	}
	data, err := readSized(f, info.Size(), limit)
	return data, info, err
}

// readSized reads a source that is expected to hold size bytes, and at most
// limit. It allocates one buffer of size and one byte, which shows whether
// the source holds more. If it does, the rest is read into a second buffer
// of limit and one byte, and a source that fills that too is ErrTooLarge.
// What it holds at once is therefore at most size+limit+2 bytes, and what it
// returns at most limit+1.
func readSized(r io.Reader, size, limit int64) ([]byte, error) {
	buf := make([]byte, size+1)
	n, err := io.ReadFull(r, buf)
	if err == nil && size < limit {
		// The source holds more than its size.
		grown := make([]byte, limit+1)
		copy(grown, buf)
		buf = grown
		var more int
		more, err = io.ReadFull(r, buf[n:])
		n += more
	}
	switch {
	case err == nil:
		return nil, ErrTooLarge
	case err == io.EOF || err == io.ErrUnexpectedEOF:
		return buf[:n], nil
	}
	return nil, err
}

func reasonText(err error) string {
	var pe *os.PathError
	if errors.As(err, &pe) {
		err = pe.Err
	}
	return safetext.Truncate(safetext.Line(err.Error()), 200)
}

func pageList(pages []int) string {
	const show = 8
	var b strings.Builder
	b.WriteString("page")
	if len(pages) > 1 {
		b.WriteString("s")
	}
	for i, p := range pages {
		if i == show {
			fmt.Fprintf(&b, ", and %d more", len(pages)-show)
			break
		}
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, " %d", p)
	}
	return b.String()
}

// writeFile replaces one file's record, sections, chunks, sketch, and new
// OCR pages in a single transaction: the old passages go first, then the old
// sections, then the new sections are inserted, then the new passages, each
// naming its section, and last the sketch of the new passages.
func (ix *Indexer) writeFile(oldID int64, hadOld bool, res fileResult) error {
	// The sketch is made before the transaction, so the write lock is not
	// held while the file's text is hashed.
	sketch, sketched := sketchChunks(res.chunks)
	tx, err := ix.Store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if hadOld {
		if err := deleteFile(tx, oldID); err != nil {
			return err
		}
	}
	r := res.rec
	out, err := tx.Exec(`INSERT INTO files(path, kind, size, mtime_ns, content_hash, status, reason, pages, ocr)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`, r.Path, r.Kind, r.Size, r.MTimeNS, r.Hash, r.Status, r.Reason, r.Pages, r.OCR)
	if err != nil {
		return err
	}
	fileID, err := out.LastInsertId()
	if err != nil {
		return err
	}
	// The pages OCR recognized for this file are cached with it, so a file
	// that is not written caches nothing, and one that is keeps its pages
	// whatever happens to a later file. Pages of the same content cached
	// by another engine go in the same step.
	if err := writeOCRPages(tx, r.Hash, res.ocrEngine, res.ocr); err != nil {
		return err
	}
	// The first PDF recognized in a changed language marks the index as
	// holding more than one, in this transaction: the mark and the pages
	// are there together or not at all.
	marked, err := ix.markOCRLanguageMixed(tx, res)
	if err != nil {
		return err
	}
	sectionIDs, err := writeSections(tx, fileID, res.chunks)
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO chunks(file_id, ordinal, path, text, heading_path, code_langs,
		first_line, last_line, page, char_start, char_end, section_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for i, c := range res.chunks {
		if _, err := stmt.Exec(fileID, c.Ordinal, r.Path, c.Text, c.HeadingPath, strings.Join(c.CodeLangs, ","),
			c.FirstLine, c.LastLine, c.Page, c.CharStart, c.CharEnd, sectionIDs[i]); err != nil {
			return err
		}
	}
	// The sketch is made from the passages just written, as the step to
	// schema version 6 makes it from stored ones. The old sketch went with
	// the old file row.
	if err := writeFingerprint(tx, fileID, sketch, sketched); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if marked {
		ix.ocr.mixed = true
	}
	return nil
}

func (ix *Indexer) removeFile(id int64) error {
	tx, err := ix.Store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := deleteFile(tx, id); err != nil {
		return err
	}
	return tx.Commit()
}

// deleteFile removes chunks before the file row so the delete trigger keeps
// the full-text index in step; vectors go with their chunks. The sections go
// after the chunks that name them and before the file: deleting a section
// first would remove its chunks through the cascade, not through this delete.
func deleteFile(tx *sql.Tx, id int64) error {
	if _, err := tx.Exec(`DELETE FROM chunks WHERE file_id = ?`, id); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM chunk_sections WHERE file_id = ?`, id); err != nil {
		return err
	}
	_, err := tx.Exec(`DELETE FROM files WHERE id = ?`, id)
	return err
}

// embed computes vectors for every chunk that has none. A change of model or
// backend discards the old vectors first, because vectors from two models
// cannot be compared. A backend failure stops embedding, is reported once in
// the summary with the backend address, and is not an error: the run
// completes with keyword search.
//
// A batch the backend rejects as too large is not such a failure while it
// can still be made smaller: the batch is halved, down to one chunk, the same
// chunks are fetched again, and the smaller size is kept for the rest of the
// run. It never grows back, because the limit it met cannot be seen.
//
// Before the first request the run is estimated: the passages without a
// vector are counted after the discard, so a change of model counts the whole
// corpus and a resumed run counts the rest; see plan. Every progress event
// carries the estimate. A run that completes records its pace for the next
// estimate; see recordRate. The pace is measured from after the estimate to
// the last batch stored, so neither the scan of the estimate nor the final
// query that finds nothing left is in it.
func (ix *Indexer) embed(ctx context.Context, sum *Summary) error {
	e := ix.Embedder
	st, err := ix.Store.Embedding()
	if err != nil {
		return err
	}
	if st.Model != e.Model() || st.Backend != e.Backend() {
		tx, err := ix.Store.db.Begin()
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if _, err := tx.Exec(`DELETE FROM vectors`); err != nil {
			return err
		}
		// The approximate index was built from those vectors.
		if err := dropVectorIndex(tx); err != nil {
			return err
		}
		for _, kv := range [][2]string{
			{MetaEmbeddingModel, e.Model()}, {MetaEmbeddingBackend, e.Backend()}, {MetaEmbeddingDims, "0"},
		} {
			if err := setMeta(tx, kv[0], kv[1]); err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		st.Dims, st.Vectors = 0, 0
	}

	// The count uses the rule the batches are fetched by, not the difference
	// of two table sizes: in a damaged index, vectors without a chunk would
	// make the difference too small, and passages would be sent that no
	// estimate named.
	total, err := ix.Store.pendingCount(ctx)
	if err != nil {
		return err
	}
	var plan *EmbedPlan
	if total > 0 {
		if plan, err = ix.plan(ctx, e); err != nil {
			return err
		}
		sum.EmbedPlan, total = plan, plan.Passages
	}
	done := 0
	size := maxEmbedBatch
	started := time.Now()
	stored := started // when the last batch was committed
	ix.embedProgress(0, total, plan)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ids, texts, err := ix.pending(ctx, size)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			// Every passage has a vector. A backend failure and an
			// interruption both return above and record nothing.
			if ctx.Err() == nil {
				ix.recordRate(e, done, stored.Sub(started), sum)
			}
			return nil
		}
		// An interruption between the batch being chosen and the line being
		// written sends nothing and records nothing.
		if err := ctx.Err(); err != nil {
			return err
		}
		// One line per attempted batch: a batch the backend rejects as too
		// large is sent again in smaller pieces, and each is a request.
		if ix.Recorder != nil {
			ix.Recorder.Record(egress.KindEmbed, e.Model(), len(texts), llm.EstimateTexts(texts), "")
		}
		vectors, err := e.Embed(ctx, texts)
		if err == nil {
			err = checkEmbeddings(vectors, len(ids), st.Dims)
		}
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if len(ids) > 1 && llm.ClassOf(err) == llm.TooLarge {
				// Nothing was stored, so the same chunks are pending still.
				size = len(ids) / 2
				continue
			}
			sum.EmbedError = fmt.Sprintf("embedding backend %s failed: %s", e.Address(), reasonText(err))
			return nil
		}
		if st.Dims == 0 {
			st.Dims = len(vectors[0])
		}
		tx, err := ix.Store.db.Begin()
		if err != nil {
			return err
		}
		if err := setMeta(tx, MetaEmbeddingDims, strconv.Itoa(st.Dims)); err != nil {
			tx.Rollback()
			return err
		}
		for i, v := range vectors {
			q, scale := vec.Quantize(v)
			if _, err := tx.Exec(`INSERT OR REPLACE INTO vectors(chunk_id, dims, scale, blob) VALUES (?, ?, ?, ?)`,
				ids[i], st.Dims, scale, vectorBlob(q)); err != nil {
				tx.Rollback()
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		stored = time.Now()
		done += len(ids)
		sum.Embedded += len(ids)
		ix.embedProgress(done, total, plan)
	}
}

// pending is the next chunks without a vector, at most limit of them.
func (ix *Indexer) pending(ctx context.Context, limit int) ([]int64, []string, error) {
	rows, err := ix.Store.db.QueryContext(ctx, `
		SELECT c.id, c.text FROM chunks c
		LEFT JOIN vectors v ON v.chunk_id = c.id
		WHERE v.chunk_id IS NULL ORDER BY c.id LIMIT ?`, min(max(limit, 1), maxEmbedBatch))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var ids []int64
	var texts []string
	for rows.Next() {
		var id int64
		var text string
		if err := rows.Scan(&id, &text); err != nil {
			return nil, nil, err
		}
		ids = append(ids, id)
		texts = append(texts, text)
	}
	return ids, texts, rows.Err()
}

func checkEmbeddings(vectors [][]float32, want, dims int) error {
	if len(vectors) != want {
		return fmt.Errorf("backend returned %d embeddings for %d texts", len(vectors), want)
	}
	if dims == 0 && len(vectors) > 0 {
		dims = len(vectors[0])
	}
	for _, v := range vectors {
		if err := vec.Validate(v, dims); err != nil {
			return err
		}
	}
	return nil
}
