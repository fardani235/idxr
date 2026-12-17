package main

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"idxr/internal/extract"
)

// pathWithoutOCR is a PATH that finds every program this machine's PATH
// finds, except the two OCR programs. Tests that run the built binary use it
// so what they record about a scanned PDF is the same whether or not this
// machine has tesseract installed; the OCR tests use fake programs instead.
func pathWithoutOCR(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return os.Getenv("PATH")
	}
	tools := filepath.Join(t.TempDir(), "path")
	if err := os.Mkdir(tools, 0o755); err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{extract.TesseractName: true, extract.PdftoppmName: true}
	for _, dir := range filepath.SplitList(os.Getenv("PATH")) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if seen[e.Name()] {
				continue
			}
			seen[e.Name()] = true
			if err := os.Symlink(filepath.Join(dir, e.Name()), filepath.Join(tools, e.Name())); err != nil {
				t.Fatal(err)
			}
		}
	}
	return tools
}

func TestPathWithoutOCR(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links")
	}
	tools := pathWithoutOCR(t)
	for _, name := range []string{extract.TesseractName, extract.PdftoppmName} {
		if _, err := os.Lstat(filepath.Join(tools, name)); err == nil {
			t.Fatalf("%s is on the PATH", name)
		}
	}
	if _, err := extract.FindPdftotext(); err == nil {
		if _, err := os.Lstat(filepath.Join(tools, extract.PdftotextName)); err != nil {
			t.Fatal("pdftotext is not on the PATH")
		}
	}
}
