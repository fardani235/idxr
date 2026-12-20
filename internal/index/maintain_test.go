package index

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"idxr/internal/llm/llmtest"
)

// longNote is a note that splits into several passages.
func longNote(i int) string {
	return fmt.Sprintf("# Note %d\n\n", i) +
		strings.Repeat(fmt.Sprintf("Sentence about harbour number %d and its lighthouse keeper. ", i), 60)
}

// manyNotes writes n notes into a new folder and returns an indexer for it
// with a fake embedder.
func manyNotes(t *testing.T, n int, content func(int) string) (*Indexer, string) {
	t.Helper()
	dir := t.TempDir()
	for i := 0; i < n; i++ {
		write(t, dir, fmt.Sprintf("n%04d.md", i), content(i))
	}
	ix := newIndexer(t, dir)
	ix.Embedder = &llmtest.Embedder{}
	return ix, dir
}

func fileSize(t *testing.T, path string) int64 {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	return info.Size()
}

func quickCheck(t *testing.T, s *Store) {
	t.Helper()
	if problem, err := s.QuickCheck(context.Background()); err != nil || problem != "" {
		t.Fatalf("the index is not sound: %q %v", problem, err)
	}
	if err := s.integrity(); err != nil {
		t.Fatalf("the full-text index is out of step: %v", err)
	}
}

// Task 3.1: Maintain optimises, analyses, compacts only when pages are free,
// and measures the index after it.
func TestMaintain(t *testing.T) {
	ix, _ := manyNotes(t, 40, longNote)
	sum := mustRun(t, ix)
	if sum.Maintained {
		t.Fatalf("a run of 40 files was maintained: %+v", sum)
	}
	s := ix.Store
	ctx := context.Background()

	// A compact index: tidied, not rewritten.
	m, err := s.Maintain(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var vectors, dims int64
	s.db.QueryRow(`SELECT count(*), max(dims) FROM vectors`).Scan(&vectors, &dims)
	if m.Vacuumed || vectors == 0 || m.VectorBytes != vectors*dims {
		t.Fatalf("maintenance of a compact index: %+v (%d vectors of %d)", m, vectors, dims)
	}
	if size := fileSize(t, s.path); m.IndexBytes != size {
		t.Fatalf("index size %d, the file is %d", m.IndexBytes, size)
	}
	var stats int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_stat1`).Scan(&stats); err != nil || stats == 0 {
		t.Fatalf("the index was not analysed: %d %v", stats, err)
	}
	// The optimisation leaves the full-text index in one segment.
	var segids int
	if err := s.db.QueryRow(`SELECT count(DISTINCT segid) FROM chunks_fts_idx`).Scan(&segids); err != nil || segids != 1 {
		t.Fatalf("the full-text index has %d segments after optimisation (%v)", segids, err)
	}
	if ib, vb, err := s.Sizes(ctx); err != nil || ib != m.IndexBytes || vb != m.VectorBytes {
		t.Fatalf("Sizes: %d %d %v, Maintain said %+v", ib, vb, err, m)
	}

	// Most of the rows deleted: pages are free, and the index is compacted.
	before := m.IndexBytes
	if _, err := s.db.Exec(`DELETE FROM chunks WHERE file_id IN (SELECT id FROM files WHERE path > 'n0004.md')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM files WHERE path > 'n0004.md'`); err != nil {
		t.Fatal(err)
	}
	m, err = s.Maintain(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if !m.Vacuumed || m.IndexBytes >= before/2 {
		t.Fatalf("not compacted: %+v, was %d bytes", m, before)
	}
	if size := fileSize(t, s.path); m.IndexBytes != size {
		t.Fatalf("index size %d, the file is %d after compaction", m.IndexBytes, size)
	}
	var free int
	if s.db.QueryRow(`PRAGMA freelist_count`).Scan(&free); free != 0 {
		t.Fatalf("%d free pages after compaction", free)
	}
	s.db.QueryRow(`SELECT count(*) FROM vectors`).Scan(&vectors)
	if m.VectorBytes != vectors*dims || vectors == 0 {
		t.Fatalf("vector size %d for %d vectors", m.VectorBytes, vectors)
	}

	// Everything still answers.
	quickCheck(t, s)
	if got := paths(t, s, `"lighthouse"`); len(got) == 0 {
		t.Fatal("the full-text index does not answer after maintenance")
	}
	if got := paths(t, s, `"harbour" AND "3"`); len(got) == 0 || got[0] != "n0003.md" {
		t.Fatalf("keyword search after maintenance: %v", got)
	}
	if set, err := s.Vectors(ctx); err != nil || int64(set.Len()) != vectors {
		t.Fatalf("vectors after maintenance: %v", err)
	}
	// And the index is still one a run can write.
	again := mustRun(t, ix)
	if again.Indexed != 35 || again.Embedded == 0 {
		t.Fatalf("the run after maintenance: %+v", again)
	}
	quickCheck(t, s)
}

// Maintenance never writes through a read-only open.
func TestMaintainRefusesAReadOnlyIndex(t *testing.T) {
	file := builtIndex(t)
	sum := fileSum(t, file)
	s, err := OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Maintain(context.Background()); err == nil {
		t.Fatal("a read-only index was maintained")
	}
	if ib, _, err := s.Sizes(context.Background()); err != nil || ib != fileSize(t, file) {
		t.Fatalf("Sizes on a read-only index: %d %v", ib, err)
	}
	if fileSum(t, file) != sum {
		t.Fatal("the read-only index was changed")
	}
}

// Task 3.2: a large run is maintained, a small one is not, and a run that
// removes many files compacts the index and reports the size after it.
func TestRunMaintainsAfterALargeChange(t *testing.T) {
	const n = 230
	ix, dir := manyNotes(t, n, longNote)
	first := mustRun(t, ix)
	if !first.Maintained || first.IndexBytes == 0 || first.VectorBytes == 0 || first.Warning != "" {
		t.Fatalf("a run of %d files: %+v", n, first)
	}
	if size := fileSize(t, ix.Store.path); first.IndexBytes != size {
		t.Fatalf("reported %d bytes, the file is %d", first.IndexBytes, size)
	}

	// One note changed among many unchanged ones: no maintenance, no sizes.
	write(t, dir, "n0000.md", longNote(0)+"\nOne more line about tides.\n")
	small := mustRun(t, ix)
	if small.Indexed != 1 || small.Unchanged != n-1 {
		t.Fatalf("the small run: %+v", small)
	}
	if small.Maintained || small.Vacuumed || small.IndexBytes != 0 || small.VectorBytes != 0 {
		t.Fatalf("a run of one file was maintained: %+v", small)
	}

	// Just under the threshold, counting read and removed files together.
	for i := 0; i < MaintainFiles-1; i++ {
		if i%2 == 0 {
			write(t, dir, fmt.Sprintf("n%04d.md", i), longNote(i)+"\nChanged.\n")
		} else if err := os.Remove(fmt.Sprintf("%s/n%04d.md", dir, i)); err != nil {
			t.Fatal(err)
		}
	}
	under := mustRun(t, ix)
	if under.Indexed+under.Removed != MaintainFiles-1 || under.Maintained {
		t.Fatalf("a run one file under the threshold: %+v", under)
	}
	left := n - (MaintainFiles-1)/2

	// Remove nearly everything: the freed pages are given back.
	before := fileSize(t, ix.Store.path)
	removed := 0
	for i := 0; i < n-3; i++ {
		if err := os.Remove(fmt.Sprintf("%s/n%04d.md", dir, i)); err == nil {
			removed++
		}
	}
	gone := mustRun(t, ix)
	if gone.Removed != removed || removed < MaintainFiles || removed != left-3 {
		t.Fatalf("the removal run: %+v, removed %d of %d", gone, removed, left)
	}
	if !gone.Maintained || !gone.Vacuumed {
		t.Fatalf("the removal run did not compact: %+v", gone)
	}
	size := fileSize(t, ix.Store.path)
	if gone.IndexBytes != size || size >= before/2 {
		t.Fatalf("reported %d bytes, the file is %d, it was %d", gone.IndexBytes, size, before)
	}
	if gone.Files != 3 || gone.VectorBytes == 0 || gone.VectorBytes >= first.VectorBytes {
		t.Fatalf("after the removal: %+v", gone)
	}
	quickCheck(t, ix.Store)
	if got := paths(t, ix.Store, `"lighthouse"`); len(got) == 0 {
		t.Fatal("the index does not answer after compaction")
	}
}

// A cancel that arrives during maintenance marks the run cancelled and keeps
// the previous completed-run time.
func TestCancelledMaintainKeepsLastIndexed(t *testing.T) {
	ix, dir := manyNotes(t, MaintainFiles, longNote)
	first := mustRun(t, ix)
	if !first.Maintained {
		t.Fatalf("the fixture run was not maintained: %+v", first)
	}
	file := ix.Store.Path()
	at, ok := LastIndexed(file)
	if !ok {
		t.Fatal("the first run recorded no last-indexed time")
	}
	time.Sleep(5 * time.Millisecond)
	for i := 0; i < MaintainFiles; i++ {
		write(t, dir, fmt.Sprintf("n%04d.md", i), longNote(i)+"\nChanged before the cancelled run.\n")
	}
	ctx, cancel := context.WithCancel(context.Background())
	ix.OnProgress = func(p Progress) {
		if p.Phase == "maintain" {
			cancel()
		}
	}
	sum, err := ix.Run(ctx)
	if !sum.Cancelled || !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled maintenance run: cancelled %v, err %v, sum %+v", sum.Cancelled, err, sum)
	}
	if got, ok := LastIndexed(file); !ok || !got.Equal(at) {
		t.Fatalf("a cancelled run moved last-indexed from %v to %v", at, got)
	}
}

// Task 3.2: a change of the chunk settings rebuilds, and a rebuild is
// maintained however small the folder is.
func TestSettingsRebuildIsMaintained(t *testing.T) {
	ix, _ := manyNotes(t, 12, longNote)
	ix.Settings.ChunkMaxChars, ix.Settings.ChunkOverlap = 300, 50
	first := mustRun(t, ix)
	if first.Maintained || first.Rebuilt != "" {
		t.Fatalf("the first run: %+v", first)
	}
	// Larger passages: far fewer rows, so the rebuild leaves free pages.
	ix.Settings.ChunkMaxChars, ix.Settings.ChunkOverlap = 4000, 200
	second := mustRun(t, ix)
	if second.Rebuilt != "the chunk settings changed" || second.Chunks >= first.Chunks {
		t.Fatalf("the rebuild: %+v", second)
	}
	if !second.Maintained || !second.Vacuumed {
		t.Fatalf("the rebuild was not maintained and compacted: %+v", second)
	}
	if size := fileSize(t, ix.Store.path); second.IndexBytes != size || second.VectorBytes == 0 {
		t.Fatalf("reported %+v, the file is %d", second, size)
	}
	if second.Embedded != second.Chunks {
		t.Fatalf("a rebuild embeds every passage again: %+v", second)
	}
	quickCheck(t, ix.Store)

	// The run after it is an ordinary small one.
	third := mustRun(t, ix)
	if third.Rebuilt != "" || third.Maintained || third.Embedded != 0 {
		t.Fatalf("the run after the rebuild: %+v", third)
	}
}

// Tasks 2.1 and 3.2: the reason an index was discarded reaches the summary,
// and that run is maintained.
func TestRebuildReasonReachesTheSummary(t *testing.T) {
	ix, _ := manyNotes(t, 3, note)
	ix.RebuildReason = "this build has no upgrade from schema version 0 to 1"
	sum := mustRun(t, ix)
	if sum.Rebuilt != ix.RebuildReason || !sum.Maintained || sum.IndexBytes == 0 || sum.Embedded != sum.Chunks {
		t.Fatalf("summary: %+v", sum)
	}

	// The reason is reported for a run that was cancelled before it began,
	// and such a run is not maintained.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sum, err := ix.Run(ctx)
	if err == nil || !sum.Cancelled || sum.Rebuilt != ix.RebuildReason || sum.Maintained {
		t.Fatalf("cancelled: %+v %v", sum, err)
	}
}

// Task 3.2: maintenance that fails is a warning. The run is complete and the
// index is correct without it.
func TestFailedMaintenanceIsAWarning(t *testing.T) {
	ix, _ := manyNotes(t, 3, note)
	mustRun(t, ix)

	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sum := Summary{Rebuilt: "the chunk settings changed", Warning: "an earlier note"}
	ix.maintain(ctx, &sum)
	if sum.Maintained || sum.IndexBytes != 0 || !strings.Contains(sum.Warning, "an earlier note; ") ||
		!strings.Contains(sum.Warning, "was not tidied") || !strings.Contains(sum.Warning, "interrupted") {
		t.Fatalf("summary: %+v", sum)
	}

	// A maintenance step that fails is a warning; the run is complete and the
	// index is correct without it.
	ix.Store.maintainErr = errors.New("a test")
	ix.RebuildReason = "a test"
	sum, err := ix.Run(context.Background())
	if err != nil || sum.Maintained || !strings.Contains(sum.Warning, "was not tidied") || sum.Files != 3 {
		t.Fatalf("summary: %+v %v", sum, err)
	}
	if strings.ContainsAny(sum.Warning, "\n\x1b") {
		t.Fatalf("the warning is not one clean line: %q", sum.Warning)
	}
}

func TestFormatBytes(t *testing.T) {
	for n, want := range map[int64]string{
		0: "0 bytes", 1023: "1023 bytes", 1024: "1.0 KiB", 12_897_484: "12.3 MiB", 3 << 30: "3.0 GiB",
	} {
		if got := FormatBytes(n); got != want {
			t.Errorf("FormatBytes(%d) = %q, want %q", n, got, want)
		}
	}
}
