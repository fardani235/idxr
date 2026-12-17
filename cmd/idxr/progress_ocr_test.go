package main

import (
	"testing"
	"time"

	"idxr/internal/index"
)

// Task 3.2: OCR pages are progress lines naming the PDF; --quiet drops them.
func TestProgressLinesNameOCRPages(t *testing.T) {
	defer func(d time.Duration) { progressEvery = d }(progressEvery)
	progressEvery = 0
	run := []index.Progress{
		{Phase: "files", Done: 1, Total: 2, Path: "a.md"},
		{Phase: "ocr", Done: 3, Total: 12, Path: "scans/scan\x1b]0;x\a.pdf"},
		{Phase: "files", Done: 2, Total: 2, Path: "scans/scan.pdf"},
	}
	want := "idxr: read 1 of 2 files\nidxr: OCRed 3 of 12 pages of scans/scan␛]0;x.pdf\nidxr: read 2 of 2 files\n"
	if got := progressOutput(false, run...); got != want {
		t.Fatalf("got:\n%q\nwant:\n%q", got, want)
	}
	if got := progressOutput(true, run...); got != "" {
		t.Fatalf("quiet:\n%s", got)
	}
}
