package index

import (
	"context"
	"fmt"
	"runtime"
	"sync"
	"unsafe"

	"idxr/internal/chunk"
	"idxr/internal/extract"
)

// Fixed bounds of the reader pool. They are constants, not settings; the
// numbers come from the benchmark in the parallel-indexing design.
const (
	// readBudget bounds the bytes charged to files that are read but not yet
	// written. A file whose cost is larger is charged the whole budget, so it
	// is read alone and never refused.
	readBudget = 256 << 20
	// pdfSlots bounds the pdftotext runs and OCR pipelines at once. Each
	// process has its own address-space limit, so the slots bound their
	// memory together.
	pdfSlots = 2
	// growSlack is how much a file may grow between the walk and the read and
	// still be read within its charge. A file that grew more is recorded as
	// unreadable and read again by the next run, so the budget holds.
	growSlack = 1 << 20
)

// errWrite marks a failed write, which ends the run without the summary
// counts, as a write error always has.
type errWrite struct{ err error }

func (e errWrite) Error() string { return e.err.Error() }
func (e errWrite) Unwrap() error { return e.err }

// readFunc reads and chunks one file. allow is the most bytes of the file it
// may read: the size it was charged for.
type readFunc func(ctx context.Context, f extract.File, allow int64) (fileResult, error)

type readJob struct {
	pos   int
	f     extract.File
	allow int64
}

type readResult struct {
	pos int
	res fileResult
	err error
}

// pendingFile is one position of the folder in the run: a file to read, or
// one that is unchanged and only counted.
type pendingFile struct {
	f      extract.File
	oldID  int64
	hadOld bool
	read   bool
	cost   int64
}

// files brings every file in found up to date. Readers read and chunk in
// parallel; this goroutine alone decides what to read, charges the budget in
// file order, writes in file order, counts, and reports progress. The index
// is therefore the one a run that reads one file at a time produces.
//
// The budget is charged here, before a file is handed to a reader, and not by
// the reader: readers charging it themselves could take it out of order, and a
// later file holding the budget while it waits to be written would starve the
// earlier file it waits for.
func (ix *Indexer) files(ctx context.Context, found []extract.File, known map[string]FileRecord, sum *Summary) error {
	budget := int64(readBudget)
	if ix.readBudget > 0 {
		budget = ix.readBudget
	}
	slots := pdfSlots
	if ix.pdfSlots > 0 {
		slots = ix.pdfSlots
	}

	plan := make([]pendingFile, len(found))
	todo := 0
	for i, f := range found {
		rec, ok := known[f.Rel]
		p := pendingFile{f: f, oldID: rec.ID, hadOld: ok}
		// An unreadable file is retried: the cause may be gone, for example
		// pdftotext was installed since the last run.
		// A PDF whose pages OCR could not read is retried once it can.
		if !ok || rec.Size != f.Size || rec.MTimeNS != f.ModTimeNS || rec.Status == StatusUnreadable || ix.retryForOCR(f, rec) {
			p.read = true
			p.cost = min(ix.readCost(f), budget)
			todo++
		}
		plan[i] = p
	}

	workers := runtime.GOMAXPROCS(0)
	if ix.readers > 0 {
		workers = ix.readers
	}
	workers = max(1, min(workers, todo))

	rctx, cancel := context.WithCancel(ctx)
	// Readers report OCR pages here, and only this goroutine passes them on,
	// so OnProgress is never called from two goroutines. The channel has no
	// buffer: every event of a file is passed on before its result arrives.
	events := make(chan Progress)
	read := readFunc(ix.readFile)
	if read == nil {
		gate := make(chan struct{}, slots)
		read = func(ctx context.Context, f extract.File, allow int64) (fileResult, error) {
			report := func(done, total int) {
				select {
				case events <- Progress{Phase: "ocr", Path: f.Rel, Done: done, Total: total}:
				case <-ctx.Done():
				}
			}
			return ix.read(ctx, f, allow, gate, report)
		}
	}
	// Both channels hold a whole window, so neither side ever blocks on a
	// send: at most workers files are dispatched and not yet written.
	jobs := make(chan readJob, workers)
	results := make(chan readResult, workers)
	var wg sync.WaitGroup
	if todo > 0 {
		for range workers {
			wg.Go(func() {
				for j := range jobs {
					if err := rctx.Err(); err != nil {
						results <- readResult{pos: j.pos, err: err}
						continue
					}
					res, err := read(rctx, j.f, j.allow)
					results <- readResult{pos: j.pos, res: res, err: err}
				}
			})
		}
	}
	// On every return: stop the readers, let them finish what they hold, and
	// wait for them, so no reader outlives the run.
	defer func() {
		cancel()
		close(jobs)
		wg.Wait()
	}()

	var used int64 // bytes charged to dispatched files that are not written
	window := 0    // files dispatched and not written
	next := 0      // the next position to consider for dispatch
	done := map[int]readResult{}
	for w, p := range plan {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Hand out files in order while the window and the budget allow. The
		// file at w always fits once everything before it is written, because
		// no cost is above the budget.
		for next < len(plan) && window < workers {
			q := plan[next]
			if !q.read {
				next++
				continue
			}
			if used+q.cost > budget {
				break
			}
			used += q.cost
			window++
			jobs <- readJob{pos: next, f: q.f, allow: ix.readAllow(q.f)}
			next++
		}

		if p.read {
			r, ok := done[w]
			for !ok {
				select {
				case got := <-results:
					done[got.pos] = got
					r, ok = done[w]
				case ev := <-events:
					if ix.OnProgress != nil {
						ix.OnProgress(ev)
					}
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			delete(done, w)
			if r.err != nil {
				return r.err
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := ix.writeFile(p.oldID, p.hadOld, r.res); err != nil {
				return errWrite{fmt.Errorf("write %s to the index: %w", p.f.Rel, err)}
			}
			used -= p.cost
			window--
			sum.Indexed++
		} else {
			sum.Unchanged++
		}
		ix.progress("files", w+1, sum.Total, p.f.Rel)
	}
	return nil
}

// readLimit is the per-file size limit of a kind.
func readLimit(k extract.Kind) int64 {
	if k == extract.KindPDF {
		return MaxPDFBytes
	}
	return MaxMarkdownBytes
}

// readAllow is the most bytes a reader may read of f: the size the walk saw
// and a small slack, never above the limit of its kind.
func (ix *Indexer) readAllow(f extract.File) int64 {
	return min(readLimit(f.Kind), max(f.Size, 0)+growSlack)
}

// What one file holds apart from its bytes and its text, at the most. The
// numbers follow from the per-file limits, not from the size of the file.
const (
	chunkBytes   = int64(unsafe.Sizeof(chunk.Chunk{}))
	sectionBytes = int64(unsafe.Sizeof(extract.Section{}))
	blockBytes   = int64(unsafe.Sizeof(extract.CodeBlock{}))
	stringBytes  = int64(unsafe.Sizeof(""))

	// chunkReserve is the chunk records: at most MaxChunksPerFile+1 of them.
	// Their slice grows by copying, so the old and the new one exist together;
	// three times the final size covers both.
	chunkReserve = (MaxChunksPerFile + 1) * 3 * chunkBytes
	// markdownReserve is what a Markdown file holds next to its chunks: a
	// section for each heading and one more, with its heading path of up to
	// six titles; the parser's heading records, which also grow by copying;
	// up to MaxCodeLangs labels for each chunk; and the list of code blocks,
	// which also grows by copying. The heading record is charged as a
	// section, which is larger, so one term covers its growth too.
	markdownReserve = (MaxChunksPerFile+2)*(sectionBytes+6*stringBytes) +
		(MaxChunksPerFile+2)*sectionBytes +
		(MaxChunksPerFile+1)*chunk.MaxCodeLangs*stringBytes +
		(MaxCodeBlocksPerFile+1)*3*blockBytes
	// pdfReserve is what a PDF holds next to its chunks: the page list, and
	// the numbers of the pages without text, which grow by copying.
	//
	// OCR adds the numbers of the pages that need it and of the pages still
	// without text after it, which also grow by copying, and a record of each
	// page it recognized, whose text the page text budget covers. Its reasons
	// are kept for a few pages only.
	pdfReserve = (extract.MaxPDFPages+1)*stringBytes + (extract.MaxPDFPages+1)*3*8 +
		2*(extract.MaxPDFPages+1)*3*8 + (extract.MaxPDFPages+1)*3*ocrRowBytes
	ocrRowBytes = int64(unsafe.Sizeof(ocrRow{}))
)

// readCost is what reading f is charged against the budget: an upper bound on
// what the file holds, at any moment from the start of its read until its
// write, apart from a PDF extraction in progress, which the PDF slots bound.
//
//   - A Markdown file holds its bytes and its text (the chunk text is part of
//     the text), its heading paths (bounded by MaxHeadingBytesPerFile), and
//     its records.
//   - A PDF holds its bytes, the extracted text, which can be as large as the
//     extractor's output limit whatever the file size, and its records. The
//     text exists only after the bytes are read; a file that grew takes a
//     second buffer while it is read, so the larger of the two is charged.
//     The bytes are kept while OCR runs, together with the page text, which
//     OCR keeps within extract.OCRFileTextMax, no more than the output limit
//     charged. An OCR pipeline in progress is bounded by the PDF slots, like
//     an extraction.
//
// Nothing a read holds grows with the size of the file beyond these: the
// chunker keeps no table of characters or lines, the parser's records are
// bounded by the heading and code block limits, and a file is read into one
// buffer of its size.
func (ix *Indexer) readCost(f extract.File) int64 {
	allow := ix.readAllow(f) + 1 // ReadFile reads one byte past the size
	if f.Kind == extract.KindPDF {
		return allow + max(allow, ix.pdfOutputLimit()) + chunkReserve + pdfReserve
	}
	return 2*allow + MaxHeadingBytesPerFile + chunkReserve + markdownReserve
}

// pdfOutputLimit is the most text pdftotext may produce for one PDF.
func (ix *Indexer) pdfOutputLimit() int64 {
	if out := ix.PDF.MaxOutput; out > 0 {
		return out
	}
	return extract.DefaultPDFMaxOutput
}

// acquire takes a slot of gate, or gives up when ctx ends.
func acquire(ctx context.Context, gate chan struct{}) error {
	if gate == nil {
		return nil
	}
	select {
	case gate <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func release(gate chan struct{}) {
	if gate != nil {
		<-gate
	}
}
