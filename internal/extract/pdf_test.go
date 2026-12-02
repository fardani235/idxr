package extract

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func readFixture(t *testing.T, name string) []byte {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(fixtures, name))
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func needPdftotext(t *testing.T) {
	t.Helper()
	if _, err := FindPdftotext(); err != nil {
		t.Skip("pdftotext is not installed")
	}
}

// Task 2.3: page count and a known sentence on a known page.
func TestPDFPages(t *testing.T) {
	needPdftotext(t)
	pages, err := PDFExtractor{}.Pages(context.Background(), readFixture(t, "paper.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 3 {
		t.Fatalf("got %d pages, want 3", len(pages))
	}
	const sentence = "The fusion constant is sixty, which needs no score calibration."
	if !strings.Contains(pages[1], sentence) {
		t.Fatalf("page 2 lacks the known sentence: %q", pages[1])
	}
	if strings.Contains(pages[0], sentence) || strings.Contains(pages[2], sentence) {
		t.Fatal("the sentence leaked onto another page")
	}
	if !strings.Contains(pages[2], "zeppelin benchmark") {
		t.Fatalf("page 3: %q", pages[2])
	}
	one, err := PDFExtractor{}.Page(context.Background(), readFixture(t, "paper.pdf"), 2)
	if err != nil {
		t.Fatal(err)
	}
	if one != pages[1] {
		t.Fatalf("single page extraction differs:\n%q\n%q", one, pages[1])
	}
}

// Task 2.5 (extraction half): an image-only PDF yields a page with no text.
func TestPDFImageOnlyHasNoText(t *testing.T) {
	needPdftotext(t)
	pages, err := PDFExtractor{}.Pages(context.Background(), readFixture(t, "scan.pdf"))
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 1 || strings.TrimSpace(pages[0]) != "" {
		t.Fatalf("pages = %q", pages)
	}
}

// Task 2.4: with a PATH that excludes poppler the error names pdftotext.
func TestPDFMissingProgram(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	_, err := PDFExtractor{}.Pages(context.Background(), readFixture(t, "paper.pdf"))
	if !errors.Is(err, ErrNoPdftotext) {
		t.Fatalf("err = %v", err)
	}
	if !strings.Contains(err.Error(), "pdftotext") {
		t.Fatalf("message does not name the program: %v", err)
	}
}

// A program named pdftotext in the current directory must not be picked up
// when PATH contains the current directory.
func TestPDFIgnoresProgramInCurrentDirectory(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pdftotext"), []byte("#!/bin/sh\necho pwned\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Chdir(dir)
	t.Setenv("PATH", ".")
	if _, err := FindPdftotext(); !errors.Is(err, ErrNoPdftotext) {
		t.Fatalf("resolved a program from the current directory: %v", err)
	}
}

func TestPDFBrokenInput(t *testing.T) {
	needPdftotext(t)
	_, err := PDFExtractor{}.Pages(context.Background(), []byte("this is not a pdf\x1b[2J"))
	if err == nil {
		t.Fatal("garbage accepted")
	}
	if strings.ContainsAny(err.Error(), "\x1b\n") {
		t.Fatalf("error carries control characters: %q", err)
	}
}

func fakeProgram(t *testing.T, script string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "pdftotext")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+script+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

// A hostile or broken extractor is bounded in time and in output.
func TestPDFTimeoutAndOutputLimit(t *testing.T) {
	slow := PDFExtractor{Program: fakeProgram(t, "sleep 30"), Timeout: 200 * time.Millisecond}
	start := time.Now()
	_, err := slow.Pages(context.Background(), []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "did not finish") {
		t.Fatalf("err = %v", err)
	}
	if time.Since(start) > 10*time.Second {
		t.Fatal("timeout did not stop the program")
	}

	flood := PDFExtractor{Program: fakeProgram(t, "yes aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"), MaxOutput: 1 << 20}
	_, err = flood.Pages(context.Background(), []byte("x"))
	if err == nil || !strings.Contains(err.Error(), "more than") {
		t.Fatalf("err = %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(100 * time.Millisecond); cancel() }()
	_, err = PDFExtractor{Program: fakeProgram(t, "sleep 30")}.Pages(ctx, []byte("x"))
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v", err)
	}
}

// The document reaches the program on standard input with fixed arguments:
// nothing derived from the file is ever an argument.
func TestPDFArgumentsAreFixed(t *testing.T) {
	out := filepath.Join(t.TempDir(), "args")
	e := PDFExtractor{Program: fakeProgram(t, `echo "$@" > `+out+`; env > `+out+`.env; cat > /dev/null; printf 'p1\fp2\f'`)}
	pages, err := e.Pages(context.Background(), []byte("-opw secret; rm -rf /"))
	if err != nil {
		t.Fatal(err)
	}
	if len(pages) != 2 || pages[0] != "p1" || pages[1] != "p2" {
		t.Fatalf("pages = %q", pages)
	}
	args, _ := os.ReadFile(out)
	if got := strings.TrimSpace(string(args)); got != "-layout -enc UTF-8 - -" {
		t.Fatalf("arguments = %q", got)
	}
	env, _ := os.ReadFile(out + ".env")
	for _, line := range strings.Split(strings.TrimSpace(string(env)), "\n") {
		if strings.HasPrefix(line, "HOME=") || strings.HasPrefix(line, "IDXR_") || strings.Contains(line, "KEY") {
			t.Fatalf("environment leaked to the extractor: %q", line)
		}
	}
	if _, err := e.Page(context.Background(), []byte("x"), 0); err == nil {
		t.Fatal("page 0 accepted")
	}
}

// On Linux the extractor runs under a memory limit.
func TestPDFMemoryLimit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the memory limit is applied on Linux only")
	}
	// The script waits a moment so the limit is in place, then reports it.
	e := PDFExtractor{Program: fakeProgram(t, "cat > /dev/null; sleep 0.3; ulimit -v")}
	pages, err := e.Pages(context.Background(), []byte("x"))
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(strings.Join(pages, "")); got != "4194304" {
		t.Fatalf("address space limit is %q KiB, want 4194304", got)
	}
}
