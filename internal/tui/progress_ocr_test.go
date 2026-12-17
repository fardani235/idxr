package tui

import (
	"strings"
	"testing"

	"idxr/internal/index"
)

// Task 3.2: the indexing screen shows OCR page progress with the file, and
// goes back to the file count after it.
func TestIndexingScreenShowsOCRPages(t *testing.T) {
	a, events := indexingApp(100, 30)
	events <- indexProgressMsg{run: 1, p: index.Progress{Phase: "ocr", Done: 1, Total: 12, Path: "scans/report\x1b[2J.pdf"}}
	deliver(t, a)
	view := plain(a.indexingView())
	if !strings.Contains(view, "1/12 pages") || !strings.Contains(view, "Recognizing text (OCR) in scans/report") || strings.Contains(view, "\x1b[2J") {
		t.Fatalf("the view:\n%s", view)
	}
	events <- indexProgressMsg{run: 1, p: index.Progress{Phase: "files", Done: 3, Total: 4, Path: "scans/report.pdf"}}
	deliver(t, a)
	if view := plain(a.indexingView()); !strings.Contains(view, "3/4 files") || strings.Contains(view, "OCR") {
		t.Fatalf("the view after the file:\n%s", view)
	}
}
