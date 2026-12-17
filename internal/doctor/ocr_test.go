package doctor

import (
	"context"
	"errors"
	"strings"
	"testing"
)

// Task 4.1: the ocr check follows pdftotext, is ok with both programs and
// their versions, and is a warning, never a failure, otherwise.
func TestOCRCheck(t *testing.T) {
	b := newBench(t)
	b.configure(nil)
	r := b.run()
	if got := strings.Join(names(r), ","); !strings.Contains(got, CheckPdftotext+","+CheckOCR+","+CheckIndex) {
		t.Fatalf("order: %s", got)
	}
	want(t, r, CheckOCR, OK, "/usr/bin/tesseract, version 5.3.0; /usr/bin/pdftoppm, version 24.02.0", "")

	notFound := func() (string, error) { return "", errors.New("not found") }
	noRun := func(context.Context, string) (string, error) {
		t.Error("a missing program was run")
		return "", nil
	}
	steady := b.probes
	for _, c := range []struct {
		name, detail, hint string
		set                func(*Probes)
	}{
		{"tesseract missing", "tesseract is not installed; scanned PDF pages are not OCRed", "install tesseract (the package is often named tesseract-ocr)",
			func(p *Probes) { p.FindTesseract, p.TesseractVersion = notFound, noRun }},
		{"pdftoppm missing", "pdftoppm is not installed; scanned PDF pages are not OCRed", "install poppler (the package is often named poppler-utils)",
			func(p *Probes) { p.FindPdftoppm, p.PdftoppmVersion = notFound, noRun }},
		{"both missing", "tesseract and pdftoppm are not installed; scanned PDF pages are not OCRed", "install tesseract (the package is often named tesseract-ocr) and poppler",
			func(p *Probes) {
				p.FindTesseract, p.TesseractVersion = notFound, noRun
				p.FindPdftoppm, p.PdftoppmVersion = notFound, noRun
			}},
		{"no version", "/usr/bin/tesseract did not report a version", "install tesseract",
			func(p *Probes) { p.TesseractVersion = func(context.Context, string) (string, error) { return "", nil } }},
		{"version failure", "/usr/bin/pdftoppm did not report a version: it did not answer in time", "install poppler",
			func(p *Probes) {
				p.PdftoppmVersion = func(context.Context, string) (string, error) { return "", errors.New("it did not answer in time") }
			}},
	} {
		t.Run(c.name, func(t *testing.T) {
			b.probes = steady
			c.set(&b.probes)
			r := b.run()
			want(t, r, CheckOCR, Warn, c.detail, c.hint)
			if !r.OK() {
				t.Fatal("missing OCR tools failed the report")
			}
		})
	}

	// The programs the commands were given are the ones examined.
	b.probes = steady
	b.probes.FindTesseract = func() (string, error) {
		t.Error("PATH was searched although the program was given")
		return "", nil
	}
	b.probes.TesseractVersion = func(_ context.Context, program string) (string, error) {
		if program != "/opt/tesseract" {
			t.Errorf("ran %q", program)
		}
		return "4.1.1", nil
	}
	opts := b.options()
	opts.OCR.Tesseract = "/opt/tesseract"
	want(t, Run(context.Background(), opts), CheckOCR, OK, "/opt/tesseract, version 4.1.1; /usr/bin/pdftoppm", "")
}
