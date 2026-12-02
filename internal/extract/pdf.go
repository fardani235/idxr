package extract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"idxr/internal/safetext"
)

// PdftotextName is the external program that extracts PDF text.
const PdftotextName = "pdftotext"

// ErrNoPdftotext is returned when the pdftotext program is not installed.
var ErrNoPdftotext = errors.New(PdftotextName + " not found: install poppler to read PDF files")

// Limits on one pdftotext run. A PDF is untrusted input: a crafted file can
// make the extractor loop or emit unbounded output, so both are bounded.
const (
	DefaultPDFTimeout   = 2 * time.Minute
	DefaultPDFMaxOutput = 64 << 20
)

// PDFExtractor runs pdftotext. The zero value looks the program up on PATH at
// each call.
type PDFExtractor struct {
	// Program is the path of the pdftotext binary. Empty means look it up.
	Program   string
	Timeout   time.Duration
	MaxOutput int64
}

// FindPdftotext resolves the program on PATH. exec.LookPath refuses a match
// in the current directory, so a file named pdftotext inside a notes folder
// is never run.
func FindPdftotext() (string, error) {
	p, err := exec.LookPath(PdftotextName)
	if err != nil {
		return "", ErrNoPdftotext
	}
	return p, nil
}

// Pages extracts the text of every page. The result has one string per page
// in order; a page without a text layer is an empty or blank string.
func (e PDFExtractor) Pages(ctx context.Context, data []byte) ([]string, error) {
	out, err := e.run(ctx, data, 0)
	if err != nil {
		return nil, err
	}
	pages := strings.Split(out, "\f")
	// pdftotext ends every page, including the last, with a form feed.
	if n := len(pages); n > 0 && pages[n-1] == "" {
		pages = pages[:n-1]
	}
	return pages, nil
}

// Page extracts the text of one page, numbered from 1.
func (e PDFExtractor) Page(ctx context.Context, data []byte, page int) (string, error) {
	if page < 1 {
		return "", fmt.Errorf("invalid page number %d", page)
	}
	out, err := e.run(ctx, data, page)
	if err != nil {
		return "", err
	}
	if i := strings.IndexByte(out, '\f'); i >= 0 {
		out = out[:i]
	}
	return out, nil
}

func (e PDFExtractor) run(ctx context.Context, data []byte, page int) (string, error) {
	program := e.Program
	if program == "" {
		p, err := FindPdftotext()
		if err != nil {
			return "", err
		}
		program = p
	}
	timeout := e.Timeout
	if timeout <= 0 {
		timeout = DefaultPDFTimeout
	}
	maxOut := e.MaxOutput
	if maxOut <= 0 {
		maxOut = DefaultPDFMaxOutput
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	// The document goes in on standard input and the text comes out on
	// standard output, so no file name reaches the command line and no
	// temporary file is written. Arguments are fixed; no shell is involved.
	args := []string{"-layout", "-enc", "UTF-8"}
	if page > 0 {
		n := strconv.Itoa(page)
		args = append(args, "-f", n, "-l", n)
	}
	args = append(args, "-", "-")
	cmd := exec.CommandContext(ctx, program, args...)
	cmd.Env = []string{"LC_ALL=C.UTF-8"}
	cmd.Stdin = bytes.NewReader(data)
	var stderr limitedBuffer
	stderr.max = 4 << 10
	cmd.Stderr = &stderr
	cmd.WaitDelay = 2 * time.Second
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return "", err
	}
	if err := cmd.Start(); err != nil {
		if errors.Is(err, exec.ErrNotFound) {
			return "", ErrNoPdftotext
		}
		return "", fmt.Errorf("%s could not start: %w", PdftotextName, err)
	}
	limitMemory(cmd.Process.Pid)
	out, readErr := io.ReadAll(io.LimitReader(stdout, maxOut+1))
	tooLarge := int64(len(out)) > maxOut
	if tooLarge {
		cancel()
	}
	waitErr := cmd.Wait()
	switch {
	case tooLarge:
		return "", fmt.Errorf("%s produced more than %d MiB of text", PdftotextName, maxOut>>20)
	case ctx.Err() == context.DeadlineExceeded:
		return "", fmt.Errorf("%s did not finish within %s", PdftotextName, timeout)
	case ctx.Err() != nil:
		return "", ctx.Err()
	case readErr != nil:
		return "", fmt.Errorf("%s output could not be read: %w", PdftotextName, readErr)
	case waitErr != nil:
		msg := firstLine(stderr.String())
		if msg == "" {
			msg = waitErr.Error()
		}
		return "", fmt.Errorf("%s failed: %s", PdftotextName, msg)
	}
	text := strings.ToValidUTF8(string(out), "�")
	return strings.ReplaceAll(text, "\x00", ""), nil
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	return safetext.Truncate(safetext.Line(s), 200)
}

// limitedBuffer keeps the first max bytes written to it and discards the rest.
type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	if room := b.max - b.buf.Len(); room > 0 {
		if len(p) > room {
			b.buf.Write(p[:room])
		} else {
			b.buf.Write(p)
		}
	}
	return len(p), nil
}

func (b *limitedBuffer) String() string { return b.buf.String() }
