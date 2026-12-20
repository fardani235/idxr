package index

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"testing"
	"testing/iotest"
	"time"

	"idxr/internal/chunk"
	"idxr/internal/extract"
)

// fakePDF writes a pdftotext stand-in that prints its input as one page, so
// a ".pdf" holding plain text indexes as that text.
func fakePDF(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "pdftotext")
	if err := os.WriteFile(p, []byte("#!/bin/sh\ncat\nprintf '\\f'\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// countingPDF is fakePDF that also records, in its log, how many runs were
// active when each one started, and takes hold for a while to overlap.
func countingPDF(t *testing.T, hold string) (program, log string) {
	t.Helper()
	dir := t.TempDir()
	runs := filepath.Join(dir, "runs")
	if err := os.Mkdir(runs, 0o755); err != nil {
		t.Fatal(err)
	}
	log = filepath.Join(dir, "log")
	program = filepath.Join(dir, "pdftotext")
	script := fmt.Sprintf("#!/bin/sh\n: > '%[1]s/run.'$$\nls '%[1]s' | grep -c '^run\\.' >> '%[2]s'\ncat\nsleep %[3]s\nrm -f '%[1]s/run.'$$\nprintf '\\f'\n", runs, log, hold)
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return program, log
}

func maxCount(t *testing.T, log string) (runs, most int) {
	t.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range strings.Fields(string(data)) {
		n, err := strconv.Atoi(line)
		if err != nil {
			t.Fatal(err)
		}
		runs++
		most = max(most, n)
	}
	return runs, most
}

// dump is every file and chunk row in insertion order, ids included.
func dump(t *testing.T, s *Store) []string {
	t.Helper()
	var out []string
	q := func(query string, n int) {
		rows, err := s.db.Query(query)
		if err != nil {
			t.Fatal(err)
		}
		defer rows.Close()
		for rows.Next() {
			vals := make([]any, n)
			ptrs := make([]any, n)
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				t.Fatal(err)
			}
			out = append(out, fmt.Sprintf("%q", vals))
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
	}
	q(`SELECT id, path, kind, size, mtime_ns, content_hash, status, reason, pages FROM files ORDER BY id`, 9)
	q(`SELECT id, file_id, ordinal, path, text, heading_path, code_langs, first_line, last_line, page,
		char_start, char_end FROM chunks ORDER BY id`, 12)
	q(`SELECT rowid, text FROM chunks_fts ORDER BY rowid`, 2)
	return out
}

// counts is the part of a summary that describes the index and the run.
func counts(s Summary) string {
	return fmt.Sprintf("total=%d indexed=%d unchanged=%d removed=%d files=%d chunks=%d problems=%v",
		s.Total, s.Indexed, s.Unchanged, s.Removed, s.Files, s.Chunks, s.Problems)
}

// shuffled wraps the real reader with a random delay, so files finish
// reading out of order.
func shuffled(ix *Indexer, seed uint64) readFunc {
	var mu sync.Mutex
	r := rand.New(rand.NewPCG(seed, seed))
	return func(ctx context.Context, f extract.File, allow int64) (fileResult, error) {
		mu.Lock()
		d := time.Duration(r.IntN(4000)) * time.Microsecond
		mu.Unlock()
		time.Sleep(d)
		return ix.read(ctx, f, allow, nil, nil)
	}
}

// noReaders fails when a reader of the pool is still running.
func noReaders(t *testing.T) {
	t.Helper()
	buf := make([]byte, 4<<20)
	n := runtime.Stack(buf, true)
	if bytes.Contains(buf[:n], []byte("(*Indexer).files")) {
		t.Fatalf("a reader outlived the run:\n%s", buf[:n])
	}
}

func mixedFolder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for i := 0; i < 40; i++ {
		content := note(i)
		if i%3 == 0 {
			content = longNote(i)
		}
		write(t, dir, fmt.Sprintf("d%d/n%02d.md", i%4, i), content)
	}
	write(t, dir, "tiny.md", "hi")
	write(t, dir, "binary.md", "# Bad\x00\xff\xfe not text at all, really not")
	for i := 0; i < 8; i++ {
		write(t, dir, fmt.Sprintf("p%02d.pdf", i), longNote(100+i))
	}
	write(t, dir, "empty.pdf", "  ")
	return dir
}

// Spec: the index matches a sequential run. The same folder, indexed with one
// reader and with several that finish in a random order, gives the same rows
// with the same ids, and the same summary; also after a change to the folder.
func TestParallelIndexMatchesSequential(t *testing.T) {
	dir := mixedFolder(t)
	pdf := fakePDF(t)
	one := newIndexer(t, dir)
	one.PDF = extract.PDFExtractor{Program: pdf}
	one.readers = 1
	many := newIndexer(t, dir)
	many.PDF = extract.PDFExtractor{Program: pdf}
	many.readers = 8
	many.readFile = shuffled(many, 1)

	compare := func(step string) {
		t.Helper()
		a, b := mustRun(t, one), mustRun(t, many)
		if counts(a) != counts(b) {
			t.Fatalf("%s: summaries differ:\n one  %s\n many %s", step, counts(a), counts(b))
		}
		da, db := dump(t, one.Store), dump(t, many.Store)
		if !reflect.DeepEqual(da, db) {
			for i := range min(len(da), len(db)) {
				if da[i] != db[i] {
					t.Fatalf("%s: row %d differs:\n one  %s\n many %s", step, i, da[i], db[i])
				}
			}
			t.Fatalf("%s: %d rows against %d", step, len(da), len(db))
		}
		if a.Indexed == 0 && step == "first run" {
			t.Fatalf("%s: nothing indexed", step)
		}
		noReaders(t)
	}
	compare("first run")

	// Change some files, remove some, add some.
	for i := 0; i < 40; i += 7 {
		write(t, dir, fmt.Sprintf("d%d/n%02d.md", i%4, i), longNote(i)+"\nChanged.\n")
	}
	for _, rel := range []string{"d1/n01.md", "d2/n02.md", "p03.pdf"} {
		if err := os.Remove(filepath.Join(dir, rel)); err != nil {
			t.Fatal(err)
		}
	}
	for i := 50; i < 55; i++ {
		write(t, dir, fmt.Sprintf("new/n%02d.md", i), note(i))
	}
	compare("after a change")
	compare("unchanged")
}

// Spec: progress follows the folder order. Files finish reading in reverse,
// yet the count rises by one in file order, and each file is in the index
// when its progress is reported.
func TestProgressFollowsFileOrder(t *testing.T) {
	dir := t.TempDir()
	const n = 16
	for i := 0; i < n; i++ {
		write(t, dir, fmt.Sprintf("n%02d.md", i), note(i))
	}
	ix := newIndexer(t, dir)
	ix.readers = 4
	var mu sync.Mutex
	var finished []string
	ix.readFile = func(ctx context.Context, f extract.File, allow int64) (fileResult, error) {
		// The earlier the file, the slower its read.
		pos, _ := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(f.Rel, "n"), ".md"))
		time.Sleep(time.Duration(n-pos) * 2 * time.Millisecond)
		res, err := ix.read(ctx, f, allow, nil, nil)
		mu.Lock()
		finished = append(finished, f.Rel)
		mu.Unlock()
		return res, err
	}
	check := func(want int) {
		t.Helper()
		var seen []Progress
		ix.OnProgress = func(p Progress) {
			if p.Phase != "files" {
				return
			}
			seen = append(seen, p)
			if p.Done == 0 {
				return
			}
			if want := fmt.Sprintf("n%02d.md", p.Done-1); p.Path != want {
				t.Errorf("progress %d names %s, want %s", p.Done, p.Path, want)
			}
			var in int
			if err := ix.Store.db.QueryRow(`SELECT count(*) FROM files WHERE path = ?`, p.Path).Scan(&in); err != nil || in != 1 {
				t.Errorf("progress passed %s before it was written (%v)", p.Path, err)
			}
		}
		sum := mustRun(t, ix)
		if sum.Indexed != want || len(seen) != n+1 {
			t.Fatalf("indexed %d, %d events", sum.Indexed, len(seen))
		}
		for i, p := range seen {
			if p.Done != i || p.Total != n {
				t.Fatalf("event %d: %+v", i, p)
			}
		}
	}
	check(n)
	sorted := append([]string(nil), finished...)
	sort.Strings(sorted)
	if reflect.DeepEqual(finished, sorted) {
		t.Fatalf("the reads finished in file order, so the test proves nothing: %v", finished)
	}

	// Unchanged files are counted in their place among the changed ones.
	for i := 1; i < n; i += 3 {
		write(t, dir, fmt.Sprintf("n%02d.md", i), note(i)+"\nAgain.\n")
	}
	check(5)
	noReaders(t)
}

// inflight follows the files a reader has started and whose progress has not
// been reported, which is when the budget is given back.
type inflight struct {
	mu        sync.Mutex
	cost      map[string]int64
	used      int64
	most      int64
	mostFiles int
	alone     map[string]bool // files that must be read with no other
	violation string
}

func (f *inflight) start(rel string, cost int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.alone[rel] && len(f.cost) > 0 {
		f.violation = fmt.Sprintf("%s started next to %d other files", rel, len(f.cost))
	}
	for other := range f.cost {
		if f.alone[other] {
			f.violation = fmt.Sprintf("%s started while %s was in flight", rel, other)
		}
	}
	f.cost[rel] = cost
	f.used += cost
	f.most = max(f.most, f.used)
	f.mostFiles = max(f.mostFiles, len(f.cost))
}

func (f *inflight) done(rel string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.used -= f.cost[rel]
	delete(f.cost, rel)
}

func watchBudget(ix *Indexer, budget int64, alone ...string) *inflight {
	w := &inflight{cost: map[string]int64{}, alone: map[string]bool{}}
	for _, a := range alone {
		w.alone[a] = true
	}
	ix.readFile = func(ctx context.Context, f extract.File, allow int64) (fileResult, error) {
		w.start(f.Rel, min(ix.readCost(f), budget))
		time.Sleep(10 * time.Millisecond)
		return ix.read(ctx, f, allow, nil, nil)
	}
	ix.OnProgress = func(p Progress) {
		if p.Phase == "files" && p.Path != "" {
			w.done(p.Path)
		}
	}
	return w
}

// Spec: indexing memory is bounded. With room in the budget for two notes,
// never more than two are read and not written, whatever the reader count.
func TestByteBudgetBoundsFilesInFlight(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 12; i++ {
		write(t, dir, fmt.Sprintf("n%02d.md", i), note(i))
	}
	ix := newIndexer(t, dir)
	ix.readers = 6
	one := ix.readCost(extract.File{Kind: extract.KindMarkdown, Size: int64(len(note(10)))})
	ix.readBudget = 2*one + one/2
	w := watchBudget(ix, ix.readBudget)
	sum := mustRun(t, ix)
	if sum.Indexed != 12 || sum.Files != 12 {
		t.Fatalf("summary %+v", sum)
	}
	if w.most > ix.readBudget || w.mostFiles > 2 {
		t.Fatalf("%d bytes in %d files in flight, the budget is %d", w.most, w.mostFiles, ix.readBudget)
	}
	if w.mostFiles < 2 {
		t.Fatalf("the files were read one at a time: %d at most", w.mostFiles)
	}
	noReaders(t)
}

// Spec: one file larger than the budget is read alone, not refused, and the
// run completes.
func TestFileLargerThanTheBudgetIsReadAlone(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 10; i++ {
		write(t, dir, fmt.Sprintf("n%02d.md", i), note(i))
	}
	// A PDF whose extractor may print 1 GiB is charged more than the budget.
	big := longNote(99)
	write(t, dir, "n05-big.pdf", big)
	ix := newIndexer(t, dir)
	ix.PDF = extract.PDFExtractor{Program: fakePDF(t), MaxOutput: 1 << 30}
	ix.readers = 4
	small := ix.readCost(extract.File{Kind: extract.KindMarkdown, Size: int64(len(note(10)))})
	ix.readBudget = 2*small + small/2
	if c := ix.readCost(extract.File{Kind: extract.KindPDF, Size: int64(len(big))}); c <= ix.readBudget {
		t.Fatalf("the big file costs %d, within the budget of %d", c, ix.readBudget)
	}
	w := watchBudget(ix, ix.readBudget, "n05-big.pdf")
	sum := mustRun(t, ix)
	if w.violation != "" {
		t.Fatal(w.violation)
	}
	if sum.Indexed != 11 || sum.Files != 11 || len(sum.Problems) != 0 {
		t.Fatalf("summary %+v", sum)
	}
	if w.mostFiles < 2 {
		t.Fatalf("the small files were read one at a time")
	}
	if w.most > ix.readBudget {
		t.Fatalf("%d bytes in flight, the budget is %d", w.most, ix.readBudget)
	}
	noReaders(t)
}

// Spec: many large PDFs stay within the bounds. More PDFs than readers, and
// never more pdftotext runs at once than the slots; a Markdown read never
// waits for a slot.
func TestPDFSlotsBoundExtractions(t *testing.T) {
	for _, slots := range []int{0, 1} {
		want := pdfSlots
		if slots > 0 {
			want = slots
		}
		t.Run(fmt.Sprintf("slots=%d", want), func(t *testing.T) {
			dir := t.TempDir()
			const n = 8
			for i := 0; i < n; i++ {
				write(t, dir, fmt.Sprintf("p%02d.pdf", i), longNote(i))
			}
			write(t, dir, "n.md", note(1))
			program, log := countingPDF(t, "0.3")
			ix := newIndexer(t, dir)
			ix.PDF = extract.PDFExtractor{Program: program}
			ix.readers = 6
			ix.pdfSlots = slots
			sum := mustRun(t, ix)
			if sum.Indexed != n+1 || sum.Files != n+1 {
				t.Fatalf("summary %+v", sum)
			}
			runs, most := maxCount(t, log)
			if runs != n || most > want {
				t.Fatalf("%d runs, %d at once, the bound is %d", runs, most, want)
			}
			if most < want {
				t.Fatalf("at most %d runs at once, the slots allow %d", most, want)
			}
			noReaders(t)
		})
	}
	// A Markdown read with every slot taken does not wait.
	dir := t.TempDir()
	write(t, dir, "n.md", note(1))
	ix := newIndexer(t, dir)
	full := make(chan struct{}, 1)
	full <- struct{}{}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	f := extract.File{Rel: "n.md", Kind: extract.KindMarkdown, Size: int64(len(note(1)))}
	res, err := ix.read(ctx, f, ix.readAllow(f), full, nil)
	if err != nil || res.rec.Status != StatusOK {
		t.Fatalf("markdown read: %v %+v", err, res.rec)
	}
}

// A cancel while readers are busy or waiting for a PDF slot ends the run
// promptly: the files written before it stay, the rest keep their state, and
// no reader is left behind.
func TestCancelStopsTheReaders(t *testing.T) {
	t.Run("busy reader", func(t *testing.T) {
		dir := t.TempDir()
		for i := 0; i < 12; i++ {
			write(t, dir, fmt.Sprintf("n%02d.md", i), note(i))
		}
		ix := newIndexer(t, dir)
		ix.readers = 4
		// n03 never finishes on its own; the cancel comes once the three
		// files before it are written.
		ix.readFile = func(ctx context.Context, f extract.File, allow int64) (fileResult, error) {
			if f.Rel == "n03.md" {
				<-ctx.Done()
				return fileResult{}, ctx.Err()
			}
			return ix.read(ctx, f, allow, nil, nil)
		}
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()
		ix.OnProgress = func(p Progress) {
			if p.Phase == "files" && p.Done == 3 {
				cancel()
			}
		}
		sum, err := ix.Run(ctx)
		if !errors.Is(err, context.Canceled) || !sum.Cancelled {
			t.Fatalf("err %v, summary %+v", err, sum)
		}
		if sum.Indexed != 3 || sum.Files != 3 {
			t.Fatalf("cancelled run %+v", sum)
		}
		if err := ix.Store.integrity(); err != nil {
			t.Fatal(err)
		}
		noReaders(t)
		// The next run finishes the job.
		ix.readFile, ix.OnProgress = nil, nil
		if sum := mustRun(t, ix); sum.Indexed != 9 || sum.Files != 12 {
			t.Fatalf("resume %+v", sum)
		}
	})
	t.Run("a slot that is never given back", func(t *testing.T) {
		// The only slot is held for good, so only the cancel can end the wait.
		dir := t.TempDir()
		write(t, dir, "p.pdf", longNote(1))
		ix := newIndexer(t, dir)
		ix.PDF = extract.PDFExtractor{Program: fakePDF(t)}
		held := make(chan struct{}, 1)
		held <- struct{}{}
		ctx, cancel := context.WithCancel(context.Background())
		f := extract.File{Rel: "p.pdf", Kind: extract.KindPDF, Size: int64(len(longNote(1)))}
		done := make(chan error, 1)
		go func() {
			_, err := ix.read(ctx, f, ix.readAllow(f), held, nil)
			done <- err
		}()
		select {
		case err := <-done:
			t.Fatalf("the read did not wait for the slot: %v", err)
		case <-time.After(50 * time.Millisecond):
		}
		cancel()
		select {
		case err := <-done:
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("err %v", err)
			}
		case <-time.After(10 * time.Second):
			t.Fatal("the cancel did not end the wait for a PDF slot")
		}
		if len(held) != 1 {
			t.Fatal("the slot changed hands")
		}
	})
	t.Run("waiting for a PDF slot", func(t *testing.T) {
		dir := t.TempDir()
		for i := 0; i < 6; i++ {
			write(t, dir, fmt.Sprintf("p%02d.pdf", i), longNote(i))
		}
		stuck := filepath.Join(t.TempDir(), "pdftotext")
		if err := os.WriteFile(stuck, []byte("#!/bin/sh\nexec sleep 30\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		ix := newIndexer(t, dir)
		ix.PDF = extract.PDFExtractor{Program: stuck}
		ix.readers = 4
		ix.pdfSlots = 1
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		start := time.Now()
		sum, err := ix.Run(ctx)
		if !errors.Is(err, context.DeadlineExceeded) || !sum.Cancelled || sum.Indexed != 0 {
			t.Fatalf("err %v, summary %+v", err, sum)
		}
		if took := time.Since(start); took > 10*time.Second {
			t.Fatalf("the cancel took %s", took)
		}
		noReaders(t)
	})
}

// A reader that fails ends the run with its error; the files before it are
// written and no reader is left behind.
func TestFailingReaderEndsTheRun(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 12; i++ {
		write(t, dir, fmt.Sprintf("n%02d.md", i), note(i))
	}
	ix := newIndexer(t, dir)
	ix.readers = 4
	boom := errors.New("the disk is on fire")
	ix.readFile = func(ctx context.Context, f extract.File, allow int64) (fileResult, error) {
		if f.Rel == "n05.md" {
			return fileResult{}, boom
		}
		return ix.read(ctx, f, allow, nil, nil)
	}
	sum, err := ix.Run(context.Background())
	if !errors.Is(err, boom) || sum.Cancelled {
		t.Fatalf("err %v, summary %+v", err, sum)
	}
	if sum.Indexed != 5 || sum.Files != 5 {
		t.Fatalf("summary %+v", sum)
	}
	noReaders(t)
}

// A write that fails is returned as before, and the readers stop.
func TestWriteErrorEndsTheRun(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 12; i++ {
		write(t, dir, fmt.Sprintf("n%02d.md", i), note(i))
	}
	ix := newIndexer(t, dir)
	ix.readers = 4
	if _, err := ix.Store.db.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON files WHEN NEW.path = 'n05.md'
		BEGIN SELECT RAISE(ABORT, 'refused by the test'); END`); err != nil {
		t.Fatal(err)
	}
	sum, err := ix.Run(context.Background())
	// The run ends without finish, as a write error always has: the summary
	// carries no counts of the index.
	if sum.Indexed != 5 || sum.Files != 0 || sum.Chunks != 0 || sum.Problems != nil || sum.VectorIndex != "" {
		t.Fatalf("summary after a write error %+v", sum)
	}
	if err == nil || !strings.Contains(err.Error(), "write n05.md to the index") || !strings.Contains(err.Error(), "refused by the test") {
		t.Fatalf("err %v", err)
	}
	var n int
	ix.Store.db.QueryRow(`SELECT count(*) FROM files`).Scan(&n)
	if n != 5 {
		t.Fatalf("%d files written before the failure, want 5", n)
	}
	noReaders(t)
	if _, err := ix.Store.db.Exec(`DROP TRIGGER refuse`); err != nil {
		t.Fatal(err)
	}
	if sum := mustRun(t, ix); sum.Indexed != 7 || sum.Files != 12 {
		t.Fatalf("resume %+v", sum)
	}
}

// A file that grew past its charge after the walk is not read beyond it: it
// is recorded as unreadable, which the next run retries in full.
func TestFileThatGrewIsReadNextRun(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "grows.md", note(1))
	ix := newIndexer(t, dir)
	found, err := extract.Walk(context.Background(), ix.Root)
	if err != nil || len(found) != 1 {
		t.Fatal(found, err)
	}
	f := found[0]
	write(t, dir, "grows.md", note(1)+strings.Repeat("x", growSlack+64<<10)) // past the slack
	res, err := ix.read(context.Background(), f, ix.readAllow(f), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.rec.Status != StatusUnreadable || !strings.Contains(res.rec.Reason, "changed while") || len(res.chunks) != 0 {
		t.Fatalf("record %+v, %d chunks", res.rec, len(res.chunks))
	}
	if err := ix.writeFile(0, false, res); err != nil {
		t.Fatal(err)
	}
	sum := mustRun(t, ix)
	if sum.Indexed != 1 || sum.Files != 1 || len(sum.Problems) != 0 {
		t.Fatalf("summary %+v", sum)
	}

	// A file at the limit of its kind is still refused as too large, not as
	// changed.
	write(t, dir, "huge.md", strings.Repeat("a", MaxMarkdownBytes+1))
	sum = mustRun(t, ix)
	if p := problemMap(sum)["huge.md"]; p.Status != StatusTooLarge {
		t.Fatalf("huge.md: %+v", p)
	}
}

// The cost charged to the budget covers what a file may read and what is made
// from it, and is never below what the reader is allowed to read.
func TestReadCost(t *testing.T) {
	ix := &Indexer{}
	md := extract.File{Kind: extract.KindMarkdown, Size: 10}
	if got := ix.readAllow(md); got != 10+growSlack {
		t.Fatalf("allow %d", got)
	}
	// The bytes and the text, the heading paths, and the records.
	if got := ix.readCost(md); got != 2*(10+growSlack+1)+MaxHeadingBytesPerFile+chunkReserve+markdownReserve {
		t.Fatalf("markdown cost %d", got)
	}
	// The reserve is the sections, the parser's heading records, the code
	// language labels, and the code blocks. Removing the heading records
	// would leave the charge short of what the parser holds.
	wantReserve := (MaxChunksPerFile+2)*(sectionBytes+6*stringBytes+sectionBytes) +
		(MaxChunksPerFile+1)*chunk.MaxCodeLangs*stringBytes +
		(MaxCodeBlocksPerFile+1)*3*blockBytes
	if markdownReserve != wantReserve {
		t.Fatalf("markdownReserve = %d, want %d", markdownReserve, wantReserve)
	}
	huge := extract.File{Kind: extract.KindMarkdown, Size: 1 << 40}
	if got := ix.readAllow(huge); got != MaxMarkdownBytes {
		t.Fatalf("allow %d", got)
	}
	// The bytes, the extracted text, and the records.
	pdf := extract.File{Kind: extract.KindPDF, Size: 10}
	if got := ix.readCost(pdf); got != 10+growSlack+1+extract.DefaultPDFMaxOutput+chunkReserve+pdfReserve {
		t.Fatalf("pdf cost %d", got)
	}
	ix.PDF.MaxOutput = 1 << 20
	if got := ix.readCost(pdf); got != 2*(10+growSlack+1)+chunkReserve+pdfReserve {
		t.Fatalf("pdf cost with a small output limit %d", got)
	}
	if got := ix.readAllow(extract.File{Kind: extract.KindPDF, Size: -5}); got != growSlack {
		t.Fatalf("allow of a negative size %d", got)
	}
	// Every file fits the default budget with room for others: no file is
	// charged the whole budget only because of the fixed reserves, and a
	// Markdown file at its size limit still shares the budget.
	for _, f := range []extract.File{md, pdf, {Kind: extract.KindMarkdown, Size: MaxMarkdownBytes}} {
		if c := (&Indexer{}).readCost(f); 2*c > readBudget {
			t.Fatalf("%s of %d bytes costs %d, more than half the budget", f.Kind, f.Size, c)
		}
	}
	t.Logf("a small Markdown file costs %d MiB, a small PDF %d MiB", (&Indexer{}).readCost(md)>>20, (&Indexer{}).readCost(pdf)>>20)
}

// document-formats: the charge of a text, HTML, DOCX, or EPUB file covers
// its bytes and everything reading it can hold, whatever its size: the
// decoded text and the tree of an HTML file, the directory and the parts of
// an archive, and the records made from them.
func TestReadCostOfDocumentKinds(t *testing.T) {
	ix := &Indexer{}
	const size = 10
	allow := int64(size + growSlack + 1)
	// A text file is charged as the Markdown file it could be.
	md := ix.readCost(extract.File{Kind: extract.KindMarkdown, Size: size})
	if got := ix.readCost(extract.File{Kind: extract.KindText, Size: size}); got != md {
		t.Fatalf("text cost %d, markdown cost %d", got, md)
	}
	// HTML: the bytes, the decoded text four times (itself, the copy made
	// before the parse, the tokenizer's token, the text of the tree), the
	// node and attribute records, the canonical text, and the records of a
	// file with sections.
	decoded := 4*allow + 1024
	wantHTML := 4*decoded + min(3*extract.MaxHTMLNodes, decoded)*htmlNodeBytes +
		2*min(extract.MaxHTMLAttrs, decoded/2)*htmlAttrBytes + min(decoded, extract.MaxDocumentText)
	if got := htmlCost(allow); got != wantHTML {
		t.Fatalf("htmlCost %d, want %d", got, wantHTML)
	}
	if got := ix.readCost(extract.File{Kind: extract.KindHTML, Size: size}); got != 2*allow+wantHTML+MaxHeadingBytesPerFile+chunkReserve+markdownReserve {
		t.Fatalf("html cost %d", got)
	}
	// The decoded text is charged up to its limit and no further.
	if htmlCost(1<<40) != htmlCost(extract.MaxDocumentBytes) || htmlCost(extract.MaxDocumentBytes) <= htmlCost(1<<20) {
		t.Fatalf("htmlCost is not capped at the size limit: %d, %d", htmlCost(1<<40), htmlCost(extract.MaxDocumentBytes))
	}
	if htmlCost(extract.MaxDocumentBytes) < 4*extract.MaxHTMLDecoded {
		t.Fatal("an HTML file at its limit is not charged its decoded text")
	}
	// Archives: the bytes, the directory, the part being read, which a
	// small archive can expand to the whole budget of, and what is made
	// from it.
	part := int64(extract.MaxArchiveXMLBytes)
	if got := archiveCost(allow); got != 2*allow+min(allow/46+1, extract.MaxArchiveEntries)*zipEntryBytes {
		t.Fatalf("archiveCost %d", got)
	}
	if got := archiveCost(1 << 40); got != 2*extract.MaxZipDirectoryBytes+extract.MaxArchiveEntries*zipEntryBytes {
		t.Fatalf("archiveCost of a large archive %d", got)
	}
	if got := ix.readCost(extract.File{Kind: extract.KindDOCX, Size: size}); got != 2*allow+archiveCost(allow)+part+part+xmlTokenReserve+docxReserve+chunkReserve {
		t.Fatalf("docx cost %d", got)
	}
	if got := ix.readCost(extract.File{Kind: extract.KindEPUB, Size: size}); got != 2*allow+archiveCost(allow)+part+htmlCost(part)+part+xmlTokenReserve+epubReserve+chunkReserve {
		t.Fatalf("epub cost %d", got)
	}
	// Each kind is read up to its own limit, and charged at least that.
	for kind, limit := range map[extract.Kind]int64{
		extract.KindText: extract.MaxDocumentBytes, extract.KindHTML: extract.MaxDocumentBytes,
		extract.KindDOCX: extract.MaxDOCXBytes, extract.KindEPUB: extract.MaxEPUBBytes,
	} {
		f := extract.File{Kind: kind, Size: 1 << 40}
		if got := ix.readAllow(f); got != limit || readLimit(kind) != limit {
			t.Errorf("%s: allow %d, limit %d, want %d", kind, got, readLimit(kind), limit)
		}
		if c := ix.readCost(f); c < 2*limit {
			t.Errorf("%s at its limit costs %d, less than its bytes twice", kind, c)
		}
		small := extract.File{Kind: kind, Size: 0}
		if c := ix.readCost(small); c <= ix.readAllow(small) {
			t.Errorf("an empty %s file costs %d", kind, c)
		}
	}
	// A plain text file shares the budget like a Markdown file.
	if c := ix.readCost(extract.File{Kind: extract.KindText, Size: extract.MaxDocumentBytes}); 2*c > readBudget {
		t.Fatalf("a text file at its limit costs %d, more than half the budget", c)
	}
	for _, kind := range []extract.Kind{extract.KindHTML, extract.KindDOCX, extract.KindEPUB} {
		t.Logf("a small %s file costs %d MiB", kind, ix.readCost(extract.File{Kind: kind, Size: size})>>20)
	}
}

// A file is read into one buffer of its size. One that holds more than its
// size is read into a second buffer of the limit, and one that holds more
// than the limit is too large.
func TestReadSized(t *testing.T) {
	const limit = 100
	for _, c := range []struct {
		holds, size int
		want        error
		buffer      int // the capacity of the result
	}{
		{0, 0, nil, 1}, {5, 5, nil, 6}, {3, 5, nil, 6}, {0, 5, nil, 6}, {limit, limit, nil, limit + 1},
		// More than the size: a file being appended to, or a file system
		// that reports a size that is too small, such as zero.
		{6, 5, nil, limit + 1}, {40, 0, nil, limit + 1}, {limit, 5, nil, limit + 1},
		{limit + 1, 5, ErrTooLarge, 0}, {limit + 1, limit, ErrTooLarge, 0}, {1 << 20, 0, ErrTooLarge, 0},
	} {
		content := strings.Repeat("abcdefg", c.holds/7+1)[:c.holds]
		data, err := readSized(strings.NewReader(content), int64(c.size), limit)
		if err != c.want {
			t.Fatalf("holds %d, size %d: err %v, want %v", c.holds, c.size, err, c.want)
		}
		if err == nil && (string(data) != content || cap(data) != c.buffer) {
			t.Fatalf("holds %d, size %d: %d bytes in a buffer of %d, want %d", c.holds, c.size, len(data), cap(data), c.buffer)
		}
	}
	// A reader that fails is an error, not a short file.
	boom := errors.New("read failed")
	if _, err := readSized(iotest.ErrReader(boom), 5, limit); err != boom {
		t.Fatalf("err %v", err)
	}
	if _, err := readSized(io.MultiReader(strings.NewReader("123456"), iotest.ErrReader(boom)), 5, limit); err != boom {
		t.Fatalf("err after the size: %v", err)
	}
	// A file on disk is read in a buffer of its size.
	dir := t.TempDir()
	write(t, dir, "n.md", note(1))
	ix := newIndexer(t, dir)
	data, info, err := ReadFile(ix.Root, "n.md", MaxMarkdownBytes)
	if err != nil || string(data) != note(1) || info.Size() != int64(len(note(1))) || cap(data) != len(note(1))+1 {
		t.Fatalf("ReadFile: %v, %d bytes in a buffer of %d", err, len(data), cap(data))
	}
}

// The limits that keep one file's records bounded are reported as problems,
// with the limit in the reason, and the rest of the folder is indexed.
func TestRecordLimitsAreReported(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "good.md", note(1))
	write(t, dir, "blocks.md", note(2)+strings.Repeat("```\n```\n", MaxCodeBlocksPerFile+1))
	write(t, dir, "at-limit.md", note(3)+strings.Repeat("```go\n```\n", MaxCodeBlocksPerFile))
	write(t, dir, "pages.pdf", "%PDF-1.4 stand-in")
	ix := newIndexer(t, dir)
	ix.PDF = extract.PDFExtractor{Program: printer(t, fmt.Sprintf(`awk 'BEGIN { for (i = 0; i <= %d; i++) printf "words on a page\f" }'`, extract.MaxPDFPages))}
	sum := mustRun(t, ix)
	pm := problemMap(sum)
	if p := pm["blocks.md"]; p.Status != StatusTooLarge || !strings.Contains(p.Reason, "more code blocks than the limit of 50000") {
		t.Errorf("blocks.md: %+v", p)
	}
	if p := pm["pages.pdf"]; p.Status != StatusTooLarge || !strings.Contains(p.Reason, "more pages than the limit of 100000") {
		t.Errorf("pages.pdf: %+v", p)
	}
	if len(sum.Problems) != 2 || sum.Files != 2 {
		t.Fatalf("summary %+v", sum)
	}
	if got := paths(t, ix.Store, `"note"`); len(got) != 2 {
		t.Fatalf("found %v", got)
	}
}

// craftedHeadings is a file of many one-line sections under two long
// headings, within the chunk limit: every section carries a heading path of
// about head bytes.
func craftedHeadings(title string, sections int) string {
	var b strings.Builder
	b.WriteString("# " + title + "\n## " + title + "\n")
	for range sections {
		b.WriteString("### x\nab\n")
	}
	return b.String()
}

// retained is the live heap a read leaves behind, measured with the result
// still held.
func retained(t *testing.T, ix *Indexer, f extract.File) (fileResult, int64) {
	t.Helper()
	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	res, err := ix.read(context.Background(), f, ix.readAllow(f), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	runtime.KeepAlive(res)
	return res, int64(after.HeapAlloc) - int64(before.HeapAlloc)
}

// Spec: indexing memory is bounded. A file of many small sections under long
// headings holds no more than its charge; one whose headings would repeat
// past the per-file limit is refused while it is read, before its chunks
// exist.
func TestCraftedHeadingsStayWithinTheCharge(t *testing.T) {
	dir := t.TempDir()
	// Within the limit: about 49,000 paths of about 200 bytes.
	write(t, dir, "within.md", craftedHeadings(strings.Repeat("a", 100), 49_000))
	// Past it: paths of about 1,600 bytes, about 78 MB in all, from a file
	// under 500 KB.
	write(t, dir, "past.md", craftedHeadings(strings.Repeat("\U0001F600", 199), 49_000))
	ix := newIndexer(t, dir)
	found, err := extract.Walk(context.Background(), ix.Root)
	if err != nil || len(found) != 2 {
		t.Fatal(found, err)
	}
	for _, f := range found {
		res, held := retained(t, ix, f)
		cost := ix.readCost(f)
		t.Logf("%s: %d bytes, %d chunks, holds %d bytes, charged %d", f.Rel, f.Size, len(res.chunks), held, cost)
		if held > cost {
			t.Errorf("%s holds %d bytes, more than its charge of %d", f.Rel, held, cost)
		}
		switch f.Rel {
		case "within.md":
			if res.rec.Status != StatusOK || len(res.chunks) < 49_000 {
				t.Errorf("within.md: %+v, %d chunks", res.rec, len(res.chunks))
			}
		case "past.md":
			if res.rec.Status != StatusTooLarge || !strings.Contains(res.rec.Reason, "16 MiB") || res.chunks != nil {
				t.Errorf("past.md: %+v", res.rec)
			}
		}
	}
	// A note with ordinary headings is far from the limit.
	sections, _ := extract.ParseMarkdownLimit(longNote(1)+"\n## Floor\n\nText.\n", -1)
	if n := headingBytes(sections); n == 0 || n > 100 {
		t.Fatalf("headingBytes = %d", n)
	}
}
