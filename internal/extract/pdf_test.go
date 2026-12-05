package extract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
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

// The page list and the returned text are bounded: a document past the page
// limit is refused before the list is built, and text that grows past the
// output limit when its invalid bytes are replaced is refused too.
func TestPDFPageAndTextLimits(t *testing.T) {
	pages := func(n int) PDFExtractor {
		return PDFExtractor{Program: fakeProgram(t, fmt.Sprintf(`cat > /dev/null; awk 'BEGIN { for (i = 0; i < %d; i++) printf "p\f" }'`, n))}
	}
	got, err := pages(MaxPDFPages).Pages(context.Background(), []byte("x"))
	if err != nil || len(got) != MaxPDFPages {
		t.Fatalf("at the limit: %d pages, %v", len(got), err)
	}
	if _, err := pages(MaxPDFPages+1).Pages(context.Background(), []byte("x")); !errors.Is(err, ErrTooManyPages) {
		t.Fatalf("past the limit: %v", err)
	}
	// One page of a document past the limit can still be read.
	if text, err := pages(MaxPDFPages+1).Page(context.Background(), []byte("x"), 1); err != nil || text != "p" {
		t.Fatalf("one page: %q, %v", text, err)
	}

	// 600 KiB of output within a 1 MiB limit; each second byte is invalid and
	// becomes three bytes, so the text would be 1.2 MiB.
	grows := PDFExtractor{
		Program:   fakeProgram(t, `cat > /dev/null; head -c 307200 /dev/zero | tr '\0' 'a' | sed 's/a/a\xff/g'`),
		MaxOutput: 1 << 20,
	}
	if _, err := grows.Pages(context.Background(), []byte("x")); err == nil || !strings.Contains(err.Error(), "more than 1 MiB") {
		t.Fatalf("text that grew: %v", err)
	}
	// The same bytes within the limit are repaired and returned.
	grows.MaxOutput = 2 << 20
	got, err = grows.Pages(context.Background(), []byte("x"))
	if err != nil || len(got) != 1 || len(got[0]) != 307200*4 || !utf8.ValidString(got[0]) {
		t.Fatalf("repaired text: %d pages, %v", len(got), err)
	}
}

// cleanText gives the text the standard library gives, in one allocation of
// exactly its length, whatever the bytes.
func TestCleanText(t *testing.T) {
	reference := func(out []byte) string {
		return strings.ReplaceAll(strings.ToValidUTF8(string(out), "\uFFFD"), "\x00", "")
	}
	pieces := []string{"a", "words ", "\n", "\f", "\x00", "\xff", "\xe6\x97", "日本", "\uFFFD", "\xf0\x9f", "\U0001F600", "\xc0\x80"}
	r := rand.New(rand.NewPCG(7, 8))
	for i := range 3000 {
		var b []byte
		for range r.IntN(40) {
			b = append(b, pieces[r.IntN(len(pieces))]...)
		}
		want := reference(b)
		got, ok := cleanText(b, int64(len(want)))
		if !ok || got != want {
			t.Fatalf("case %d: %q gives %q, want %q (ok %v)", i, b, got, want, ok)
		}
		if _, ok := cleanText(b, int64(len(want))-1); ok && len(want) > 0 {
			t.Fatalf("case %d: %q was accepted one byte past the limit", i, b)
		}
	}
	// The text holds no spare capacity: a megabyte with one invalid byte at
	// the start allocates the megabyte once.
	out := append([]byte("\xff"), bytes.Repeat([]byte("word "), 200_000)...)
	var text string
	n := testing.AllocsPerRun(5, func() { text, _ = cleanText(out, 2<<20) })
	if n != 1 || len(text) != len(out)+2 {
		t.Fatalf("%v allocations for %d bytes of text", n, len(text))
	}
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	text, _ = cleanText(out, 2<<20)
	runtime.ReadMemStats(&after)
	if got := after.TotalAlloc - before.TotalAlloc; got > uint64(len(text))+16<<10 {
		t.Fatalf("%d bytes of text allocated %d bytes", len(text), got)
	}
}

// Text after the last page break is a page, and counts toward the limit.
func TestPDFPageLimitCountsTheLastPage(t *testing.T) {
	e := PDFExtractor{Program: fakeProgram(t, fmt.Sprintf(`cat > /dev/null; awk 'BEGIN { for (i = 0; i < %d; i++) printf "p\f"; printf "last" }'`, MaxPDFPages))}
	if _, err := e.Pages(context.Background(), []byte("x")); !errors.Is(err, ErrTooManyPages) {
		t.Fatalf("%d pages and text after them: %v", MaxPDFPages, err)
	}
}
