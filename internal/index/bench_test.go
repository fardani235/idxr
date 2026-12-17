package index

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"runtime/metrics"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"idxr/internal/extract"
	"idxr/internal/settings"
)

// textPDF builds a valid PDF with one page per entry, each holding lines of
// plain text in a standard font, so pdftotext has real work to do.
func textPDF(pages [][]string) []byte {
	var objs [][]byte
	// 1 catalog, 2 pages tree, 3 font; then a page and its content per page.
	n := len(pages)
	kids := make([]string, n)
	for i := range pages {
		kids[i] = fmt.Sprintf("%d 0 R", 4+2*i)
	}
	objs = append(objs,
		[]byte("<< /Type /Catalog /Pages 2 0 R >>"),
		[]byte(fmt.Sprintf("<< /Type /Pages /Count %d /Kids [%s] >>", n, strings.Join(kids, " "))),
		[]byte("<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"))
	for i, lines := range pages {
		var s bytes.Buffer
		s.WriteString("BT /F1 9 Tf 11 TL 40 800 Td\n")
		for _, l := range lines {
			fmt.Fprintf(&s, "(%s) Tj T*\n", l)
		}
		s.WriteString("ET")
		objs = append(objs,
			[]byte(fmt.Sprintf("<< /Type /Page /Parent 2 0 R /MediaBox [0 0 595 842] /Resources << /Font << /F1 3 0 R >> >> /Contents %d 0 R >>", 5+2*i)),
			[]byte(fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", s.Len(), s.Bytes())))
	}
	var out bytes.Buffer
	out.WriteString("%PDF-1.4\n")
	offsets := make([]int, len(objs))
	for i, o := range objs {
		offsets[i] = out.Len()
		fmt.Fprintf(&out, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := out.Len()
	fmt.Fprintf(&out, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, off := range offsets {
		fmt.Fprintf(&out, "%010d 00000 n \n", off)
	}
	fmt.Fprintf(&out, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return out.Bytes()
}

// benchFolder writes PDFs of many text pages and some Markdown notes.
func benchFolder(b *testing.B, pdfs, pagesPer, notes int) string {
	b.Helper()
	dir := b.TempDir()
	for p := 0; p < pdfs; p++ {
		pages := make([][]string, pagesPer)
		for i := range pages {
			lines := make([]string, 60)
			for l := range lines {
				lines[l] = fmt.Sprintf("Document %d page %d line %d tells of harbour %d and lighthouse keeper %d", p, i, l, p*l, i+l)
			}
			pages[i] = lines
		}
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("doc%03d.pdf", p)), textPDF(pages), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	for i := 0; i < notes; i++ {
		content := strings.Repeat(longNote(i)+"\n\n", 20)
		if err := os.WriteFile(filepath.Join(dir, fmt.Sprintf("note%03d.md", i)), []byte(content), 0o644); err != nil {
			b.Fatal(err)
		}
	}
	return dir
}

// peakHeap samples the live heap until stop is called and returns the most
// it saw.
func peakHeap() (stop func() uint64) {
	var peak atomic.Uint64
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		s := []metrics.Sample{{Name: "/memory/classes/heap/objects:bytes"}}
		t := time.NewTicker(time.Millisecond)
		defer t.Stop()
		for {
			metrics.Read(s)
			if v := s[0].Value.Uint64(); v > peak.Load() {
				peak.Store(v)
			}
			select {
			case <-done:
				return
			case <-t.C:
			}
		}
	})
	return func() uint64 { close(done); wg.Wait(); return peak.Load() }
}

// BenchmarkIndexPDFFolder indexes a PDF-heavy folder from scratch with one
// reader and with the default count, and reports the wall time, the peak
// live heap, and the pdftotext runs (total and most at once).
//
//	go test ./internal/index -run '^$' -bench IndexPDFFolder -benchtime 3x
func BenchmarkIndexPDFFolder(b *testing.B) {
	real, err := extract.FindPdftotext()
	if err != nil {
		b.Skip("pdftotext is not installed")
	}
	dir := benchFolder(b, 24, 40, 60)
	for _, c := range []struct{ readers, slots int }{{1, 0}, {0, 1}, {0, 0}, {0, 4}} {
		readers, slots := c.readers, c.slots
		if readers == 0 {
			readers = runtime.GOMAXPROCS(0)
		}
		if slots == 0 {
			slots = pdfSlots
		}
		b.Run(fmt.Sprintf("readers=%d/slots=%d", readers, slots), func(b *testing.B) {
			// One untimed run through a counting wrapper for the run counts.
			wrapper, log := countingWrapper(b, real)
			ix := benchIndexer(b, dir, readers, slots, wrapper)
			if _, err := ix.Run(context.Background()); err != nil {
				b.Fatal(err)
			}
			runs, most := benchCount(b, log)

			var peak uint64
			for b.Loop() {
				b.StopTimer()
				ix := benchIndexer(b, dir, readers, slots, real)
				runtime.GC()
				stop := peakHeap()
				b.StartTimer()
				sum, err := ix.Run(context.Background())
				b.StopTimer()
				peak = max(peak, stop())
				if err != nil || sum.Indexed != 84 {
					b.Fatalf("err %v, summary %+v", err, sum)
				}
				b.StartTimer()
			}
			b.ReportMetric(float64(peak)/(1<<20), "peak-heap-MiB")
			b.ReportMetric(float64(runs), "pdftotext-runs")
			b.ReportMetric(float64(most), "pdftotext-at-once")
		})
	}
}

func benchIndexer(b *testing.B, dir string, readers, slots int, program string) *Indexer {
	b.Helper()
	rootPath, err := ResolveRoot(dir)
	if err != nil {
		b.Fatal(err)
	}
	_, file := Location(b.TempDir(), rootPath)
	store, err := Open(file)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { store.Close() })
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { root.Close() })
	ix := &Indexer{Store: store, Root: root, RootPath: rootPath, Settings: settings.Default(), OCR: extract.NoOCR()}
	ix.PDF = extract.PDFExtractor{Program: program}
	ix.readers = readers
	ix.pdfSlots = slots
	return ix
}

// countingWrapper runs the real pdftotext and logs how many runs were active
// as each one started.
func countingWrapper(b *testing.B, real string) (program, log string) {
	b.Helper()
	dir := b.TempDir()
	runs := filepath.Join(dir, "runs")
	if err := os.Mkdir(runs, 0o755); err != nil {
		b.Fatal(err)
	}
	log = filepath.Join(dir, "log")
	program = filepath.Join(dir, "pdftotext")
	script := fmt.Sprintf("#!/bin/sh\n: > '%[1]s/run.'$$\nls '%[1]s' | grep -c '^run\\.' >> '%[2]s'\n'%[3]s' \"$@\"\ns=$?\nrm -f '%[1]s/run.'$$\nexit $s\n", runs, log, real)
	if err := os.WriteFile(program, []byte(script), 0o755); err != nil {
		b.Fatal(err)
	}
	return program, log
}

func benchCount(b *testing.B, log string) (runs, most int) {
	b.Helper()
	data, err := os.ReadFile(log)
	if err != nil {
		b.Fatal(err)
	}
	for _, line := range strings.Fields(string(data)) {
		var n int
		fmt.Sscan(line, &n)
		runs++
		most = max(most, n)
	}
	return runs, most
}
