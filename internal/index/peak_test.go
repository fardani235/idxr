package index

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"runtime/metrics"
	"strings"
	"sync"
	"testing"
	"time"

	"idxr/internal/extract"
)

// peakLive runs fn and returns the most live heap a collection found while
// it ran, above what was live before. The collector is set to run almost
// without pause, so a table that lives for a few milliseconds is seen; the
// result is what was reachable, not what was allocated.
//
// counted, when not nil, says whether a moment counts. A collection is only
// used when it started after counted last turned true, so memory that died
// just before does not count.
func peakLive(t *testing.T, fn func(), counted func() bool) int64 {
	t.Helper()
	defer debug.SetGCPercent(debug.SetGCPercent(1))
	samples := []metrics.Sample{{Name: "/gc/heap/live:bytes"}, {Name: "/gc/cycles/total:gc-cycles"}}
	read := func() (live int64, cycle uint64) {
		metrics.Read(samples)
		return int64(samples[0].Value.Uint64()), samples[1].Value.Uint64()
	}
	runtime.GC()
	runtime.GC()
	base, _ := read()

	var peak int64
	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		was := false
		var from uint64 // the first cycle that counts
		for {
			live, cycle := read()
			now := counted == nil || counted()
			if now && !was {
				// A cycle in progress started before; skip it and the next.
				from = cycle + 2
				if counted == nil {
					from = 0
				}
			}
			was = now
			if now && cycle >= from && live > peak {
				peak = live
			}
			select {
			case <-stop:
				return
			default:
				time.Sleep(20 * time.Microsecond)
			}
		}
	})
	fn()
	close(stop)
	wg.Wait()
	return peak - base
}

// readPeak reads one file as a reader of the pool does and returns the result
// and the most the read held. For a PDF the time inside the PDF slot is left
// out: the slots bound that, not the budget.
func readPeak(t *testing.T, ix *Indexer, rel string) (fileResult, int64, int64) {
	t.Helper()
	found, err := extract.Walk(context.Background(), ix.Root)
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range found {
		if f.Rel != rel {
			continue
		}
		gate := make(chan struct{}, 1)
		var counted func() bool
		if f.Kind == extract.KindPDF {
			counted = func() bool { return len(gate) == 0 }
		}
		var res fileResult
		peak := peakLive(t, func() {
			if res, err = ix.read(context.Background(), f, ix.readAllow(f), gate, nil); err != nil {
				t.Fatal(err)
			}
		}, counted)
		return res, peak, ix.readCost(f)
	}
	t.Fatalf("%s is not in the folder", rel)
	return fileResult{}, 0, 0
}

// printer writes a pdftotext stand-in that ignores its input and runs
// command to print the text.
func printer(t *testing.T, command string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "pdftotext")
	if err := os.WriteFile(p, []byte("#!/bin/sh\ncat > /dev/null\n"+command+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// fill repeats unit up to size bytes.
func fill(unit string, size int) string {
	return strings.Repeat(unit, size/len(unit))
}

// Spec: indexing memory is bounded. What a read holds stays within what the
// file is charged, for files built to hold the most: one section or one page
// as large as the limits allow, nothing but short lines, multi-byte text, and
// as many sections, code blocks, and pages as the limits allow. A table of
// characters or of lines, as the chunker once built, is several times the
// charge on the first three.
func TestReadStaysWithinItsCharge(t *testing.T) {
	if testing.Short() {
		t.Skip("reads files at the size limits")
	}
	const md = MaxMarkdownBytes - 16
	deep := "# a\n## b\n### c\n#### d\n##### e\n"
	markdown := map[string]struct {
		content string
		status  string
		chunks  int // at least
	}{
		"one-line.md":   {fill("word ", md), StatusOK, 10_000},
		"multi-byte.md": {fill("日本語 ", md), StatusOK, 3_000},
		"only-lines.md": {fill("a\n", md), StatusOK, 10_000},
		// As many sections as the limit allows, each with a labelled block.
		"records.md": {deep + fill("###### x\n```go\n```\n", 49_990*len("###### x\n```go\n```\n")), StatusOK, 49_990},
		"blocks.md":  {"# Code\n\n" + fill("```go\nx\n```\n", MaxCodeBlocksPerFile*len("```go\nx\n```\n")), StatusOK, 100},
		// Titles of four-byte characters: the joined path of a section is far
		// longer than the 500 characters that are kept of it.
		"long-paths.md":  {longPaths(), StatusOK, 8_000},
		"blocks-over.md": {"# Code\n\n" + note(1) + fill("```\n```\n", md-200), StatusTooLarge, 0},
	}
	dir := t.TempDir()
	for name, c := range markdown {
		write(t, dir, name, c.content)
	}
	ix := newIndexer(t, dir)
	for name, c := range markdown {
		res, peak, cost := readPeak(t, ix, name)
		t.Logf("%-15s %8d bytes, %5d chunks, held %9d of %9d charged (%.0f%%)", name, len(c.content), len(res.chunks), peak, cost, 100*float64(peak)/float64(cost))
		if res.rec.Status != c.status || len(res.chunks) < c.chunks {
			t.Errorf("%s: %+v, %d chunks", name, res.rec, len(res.chunks))
		}
		if peak > cost {
			t.Errorf("%s held %d bytes, more than its charge of %d", name, peak, cost)
		}
	}
	if p := problemOf(t, ix, "blocks-over.md"); !strings.Contains(p, "code blocks") {
		t.Errorf("blocks-over.md: %q", p)
	}

	// PDFs: the text comes from a stand-in, so its size and shape are chosen.
	words := "yes 'some words about harbours and lighthouse keepers'"
	pdfs := []struct {
		name    string
		command string
		status  string
		chunks  int
		reason  string
	}{
		// One page of 60 MiB: just under the output limit.
		{"one-page.pdf", words + " | head -c 62914560", StatusOK, 40_000, ""},
		// Short lines only.
		{"lines.pdf", "yes a | head -c 62914560", StatusOK, 40_000, ""},
		// A few invalid bytes at the start, so the text is rebuilt, and then
		// as much text as the limit allows.
		{"repaired.pdf", `awk 'BEGIN { for (i = 0; i < 40000; i++) printf "a\377" }'; ` + words + " | head -c 64000000", StatusOK, 40_000, ""},
		// As many pages as the limit allows, every second one with text, so
		// the chunks are at their limit too.
		{"pages.pdf", fmt.Sprintf(`awk 'BEGIN { for (i = 0; i < %d; i++) { if (i %% 2) printf "\f"; else printf "some words about harbours and lighthouse keepers, page %%d\f", i } }'`, extract.MaxPDFPages), StatusOK, 50_000, "50000 of 100000 pages"},
		// Nothing but page breaks, at the output limit.
		{"breaks.pdf", `head -c 62914560 /dev/zero | tr '\0' '\f'`, StatusTooLarge, 0, "pages"},
		// Invalid bytes that double when they are replaced.
		{"invalid.pdf", `head -c 31457280 /dev/zero | tr '\0' 'a' | sed 's/a/a\xff/g'`, StatusUnreadable, 0, "more than 64 MiB"},
	}
	for _, c := range pdfs {
		write(t, dir, c.name, "%PDF-1.4 stand-in")
		ix.PDF = extract.PDFExtractor{Program: printer(t, c.command)}
		res, peak, cost := readPeak(t, ix, c.name)
		t.Logf("%-15s %5d pages, %5d chunks, held %9d of %9d charged (%.0f%%)", c.name, res.rec.Pages, len(res.chunks), peak, cost, 100*float64(peak)/float64(cost))
		if res.rec.Status != c.status || len(res.chunks) < c.chunks || !strings.Contains(res.rec.Reason, c.reason) {
			t.Errorf("%s: %+v, %d chunks", c.name, res.rec, len(res.chunks))
		}
		if peak > cost {
			t.Errorf("%s held %d bytes, more than its charge of %d", c.name, peak, cost)
		}
	}
}

// longPaths is a file whose sections have heading paths of long four-byte
// titles, as many as fit under the heading limit, and then sections without
// titles up to the chunk limit.
func longPaths() string {
	title := strings.Repeat("\U0001F600", extract.MaxHeadingChars)
	var b strings.Builder
	for level := 1; level <= 5; level++ {
		b.WriteString(strings.Repeat("#", level) + " " + title + "\n")
	}
	// Each of these holds a path of 2,000 bytes and is counted as a little
	// more; 6,500 of them stay under the 16 MiB limit.
	b.WriteString(strings.Repeat("###### x\n```go\n```\n", 6_500))
	b.WriteString("#\n##\n###\n####\n#####\n")
	b.WriteString(strings.Repeat("######\n```go\n```\n", 42_000))
	return b.String()
}

// problemOf reads one file and returns the reason it is recorded with.
func problemOf(t *testing.T, ix *Indexer, rel string) string {
	t.Helper()
	res, _, _ := readPeak(t, ix, rel)
	return res.rec.Reason
}
