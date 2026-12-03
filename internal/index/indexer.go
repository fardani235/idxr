package index

import (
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
	"unicode/utf8"

	"idxr/internal/chunk"
	"idxr/internal/extract"
	"idxr/internal/llm"
	"idxr/internal/safetext"
	"idxr/internal/settings"
	"idxr/internal/vec"
)

// Size limits for one source file. A file above the limit is reported and
// skipped, so one huge file cannot exhaust memory.
const (
	MaxMarkdownBytes = 16 << 20
	MaxPDFBytes      = 256 << 20
)

// MaxChunksPerFile bounds what one file can add to the index. Dense text at
// the size limit produces about 13,000 chunks; a file crafted to be nothing
// but headings would produce millions of tiny ones. The limit is applied
// while the file is parsed and chunked, not to the finished chunk list, so
// such a file is refused before its chunks exist.
const MaxChunksPerFile = 50_000

// ChunkCeiling is the corpus size above which the brute-force vector scan is
// no longer comfortably fast. Passing it produces a warning, not a failure.
const ChunkCeiling = 200_000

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
	// Phase is "files" while files are read, and "embed" while chunks are
	// embedded.
	Phase string
	Done  int
	Total int
	Path  string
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
	// EmbedError reports an embedding failure once, with the backend address.
	EmbedError string
	// Warning is a non-fatal note, such as passing the chunk ceiling.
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
}

// Indexer brings an index up to date with a folder.
type Indexer struct {
	Store    *Store
	Root     *os.Root // the indexed folder; every read goes through it
	RootPath string   // the resolved absolute path of the folder
	Settings settings.Settings
	PDF      extract.PDFExtractor
	// Embedder is nil for keyword-only indexing.
	Embedder Embedder
	// RebuildReason is why the index was discarded and created again before
	// this run, or "". It becomes Summary.Rebuilt. When it is empty, a reason
	// an earlier run recorded in the index and did not report is used.
	RebuildReason string
	// OnProgress, when set, is called from the indexing goroutine.
	OnProgress func(Progress)
}

// Run updates the index. A file whose size and modification time match the
// index is skipped; a new or changed file is re-read; a file that is gone is
// removed. Each file is written in its own transaction, so cancelling ctx
// leaves an index that is consistent and usable: files finished before the
// cancel are current, the rest keep their previous state.
func (ix *Indexer) Run(ctx context.Context) (Summary, error) {
	sum := Summary{Rebuilt: ix.RebuildReason}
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

	found, err := extract.Walk(ctx, ix.Root)
	if err != nil {
		return ix.finish(ctx, sum, err)
	}
	known, err := ix.Store.Files()
	if err != nil {
		return sum, err
	}
	sum.Total = len(found)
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

	for i, f := range found {
		if err := ctx.Err(); err != nil {
			return ix.finish(ctx, sum, err)
		}
		rec, ok := known[f.Rel]
		// An unreadable file is retried: the cause may be gone, for example
		// pdftotext was installed since the last run.
		if ok && rec.Size == f.Size && rec.MTimeNS == f.ModTimeNS && rec.Status != StatusUnreadable {
			sum.Unchanged++
		} else {
			res, err := ix.read(ctx, f)
			if err != nil {
				return ix.finish(ctx, sum, err)
			}
			if err := ix.writeFile(rec.ID, ok, res); err != nil {
				return sum, fmt.Errorf("write %s to the index: %w", f.Rel, err)
			}
			sum.Indexed++
		}
		ix.progress("files", i+1, sum.Total, f.Rel)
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
	ix.maintain(ctx, &sum)
	return ix.finish(ctx, sum, nil)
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
	if runErr != nil && ctx.Err() != nil {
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
	if ix.Embedder != nil && sum.Chunks > ChunkCeiling {
		sum.warn(fmt.Sprintf("%d chunks is above the %d this tool is designed for; meaning-based search will be slow",
			sum.Chunks, ChunkCeiling))
	}
	return sum, runErr
}

func (ix *Indexer) progress(phase string, done, total int, path string) {
	if ix.OnProgress != nil {
		ix.OnProgress(Progress{Phase: phase, Done: done, Total: total, Path: path})
	}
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
		if _, err := tx.Exec(`DELETE FROM chunks`); err != nil {
			return err
		}
		if _, err := tx.Exec(`DELETE FROM files`); err != nil {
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
}

// read loads and chunks one file. A file that cannot be used is not an
// error: it comes back with a status and a reason and no chunks. The only
// error returned is a cancelled context.
func (ix *Indexer) read(ctx context.Context, f extract.File) (fileResult, error) {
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

	limit := int64(MaxMarkdownBytes)
	if f.Kind == extract.KindPDF {
		limit = MaxPDFBytes
	}
	data, info, err := ReadFile(ix.Root, f.Rel, limit)
	if info != nil {
		// Record what was read, not what the walk saw a moment earlier.
		res.rec.Size, res.rec.MTimeNS = info.Size(), info.ModTime().UnixNano()
	}
	switch {
	case errors.Is(err, ErrTooLarge):
		return fail(StatusTooLarge, fmt.Sprintf("larger than the %d MiB limit", limit>>20))
	case err != nil:
		return fail(StatusUnreadable, "cannot be read: "+reasonText(err))
	}
	sumBytes := sha256.Sum256(data)
	res.rec.Hash = hex.EncodeToString(sumBytes[:])

	switch f.Kind {
	case extract.KindMarkdown:
		if !utf8.Valid(data) || strings.IndexByte(string(data), 0) >= 0 {
			return fail(StatusUnreadable, "not UTF-8 text")
		}
		src := string(data)
		if n := chunk.Letters(src); n < ix.Settings.MinFileLetters {
			return fail(StatusNoText, fmt.Sprintf("too little text: %d letters, the minimum is %d", n, ix.Settings.MinFileLetters))
		}
		sections, more := extract.ParseMarkdownLimit(src, MaxChunksPerFile)
		if more {
			return tooManyChunks()
		}
		if res.chunks, more = chunk.MarkdownLimit(src, sections, ix.Settings, MaxChunksPerFile); more {
			return tooManyChunks()
		}

	case extract.KindPDF:
		pages, err := ix.PDF.Pages(ctx, data)
		if err != nil {
			if ctx.Err() != nil {
				return res, ctx.Err()
			}
			return fail(StatusUnreadable, reasonText(err))
		}
		res.rec.Pages = len(pages)
		letters := 0
		for _, p := range pages {
			letters += chunk.Letters(p)
		}
		if letters < ix.Settings.MinFileLetters {
			return fail(StatusNoText, "no text layer: the pages hold no extractable text, and OCR is not supported")
		}
		var empty []int
		var more bool
		if res.chunks, empty, more = chunk.PDFLimit(pages, ix.Settings, MaxChunksPerFile); more {
			return tooManyChunks()
		}
		if len(empty) > 0 {
			res.rec.Reason = fmt.Sprintf("%d of %d pages have no text layer (%s)", len(empty), len(pages), pageList(empty))
		}
	}
	if len(res.chunks) == 0 {
		return fail(StatusNoText, "no usable text")
	}
	return res, nil
}

// ErrTooLarge is returned by ReadFile for a file above the limit.
var ErrTooLarge = errors.New("file is larger than the limit")

// ReadFile reads a regular file below root. root refuses any path that
// leaves the folder, including through a symbolic link, so a relative path
// taken from the index can never open a file outside the indexed folder.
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
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, info, err
	}
	if int64(len(data)) > limit {
		return nil, info, ErrTooLarge
	}
	return data, info, nil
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

// writeFile replaces one file's record and chunks in a single transaction.
func (ix *Indexer) writeFile(oldID int64, hadOld bool, res fileResult) error {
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
	out, err := tx.Exec(`INSERT INTO files(path, kind, size, mtime_ns, content_hash, status, reason, pages)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, r.Path, r.Kind, r.Size, r.MTimeNS, r.Hash, r.Status, r.Reason, r.Pages)
	if err != nil {
		return err
	}
	fileID, err := out.LastInsertId()
	if err != nil {
		return err
	}
	stmt, err := tx.Prepare(`INSERT INTO chunks(file_id, ordinal, path, text, heading_path, code_langs,
		first_line, last_line, page, char_start, char_end) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	for _, c := range res.chunks {
		if _, err := stmt.Exec(fileID, c.Ordinal, r.Path, c.Text, c.HeadingPath, strings.Join(c.CodeLangs, ","),
			c.FirstLine, c.LastLine, c.Page, c.CharStart, c.CharEnd); err != nil {
			return err
		}
	}
	return tx.Commit()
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
// the full-text index in step; vectors go with their chunks.
func deleteFile(tx *sql.Tx, id int64) error {
	if _, err := tx.Exec(`DELETE FROM chunks WHERE file_id = ?`, id); err != nil {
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

	total := st.Chunks - st.Vectors
	done := 0
	size := maxEmbedBatch
	ix.progress("embed", 0, total, "")
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		ids, texts, err := ix.pending(ctx, size)
		if err != nil {
			return err
		}
		if len(ids) == 0 {
			return nil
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
		done += len(ids)
		sum.Embedded += len(ids)
		ix.progress("embed", done, total, "")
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
