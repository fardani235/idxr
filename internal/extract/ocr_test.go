package extract

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeOCR writes fake pdftoppm and tesseract programs into a directory of
// their own, outside any indexed folder, and returns an extractor that runs
// them. render and recognize are shell script bodies.
func fakeOCR(t *testing.T, render, recognize string) (OCRExtractor, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake OCR programs are shell scripts")
	}
	dir := t.TempDir()
	write := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	return OCRExtractor{
		Pdftoppm:  write("pdftoppm", render),
		Tesseract: write("tesseract", recognize),
		Version:   func(context.Context, string) (string, error) { return "5.3.0", nil },
	}, dir
}

func prepare(t *testing.T, e OCRExtractor) *OCREngine {
	t.Helper()
	g, err := e.Prepare()
	if err != nil {
		t.Fatal(err)
	}
	return g
}

// tsv builds tesseract TSV output from word rows: each row is the line
// number, the confidence, and the word.
func tsv(rows ...string) string {
	var b strings.Builder
	b.WriteString(tsvHeader + "\n")
	b.WriteString("1\t1\t0\t0\t0\t0\t0\t0\t100\t100\t-1\t\n")
	for i, r := range rows {
		f := strings.SplitN(r, " ", 3)
		fmt.Fprintf(&b, "5\t1\t1\t1\t%s\t%d\t0\t0\t10\t10\t%s\t%s\n", f[0], i+1, f[1], f[2])
	}
	return b.String()
}

// pageRender is a renderer that reads the whole PDF and writes the page
// number it was asked for as the "image".
const pageRender = `cat > /dev/null; printf 'IMG%s' "$4"`

// Task 1.1: fixed arguments, the PDF on standard input, the image on the
// recognizer's standard input, and no file named or written.
func TestOCRFixedArgumentsAndStreams(t *testing.T) {
	logs := t.TempDir()
	e, _ := fakeOCR(t,
		`printf '%s\n' "$@" > `+logs+`/render.args; cat > `+logs+`/render.in; printf 'IMAGE-BYTES'`,
		`printf '%s\n' "$@" > `+logs+`/ocr.args; cat > `+logs+`/ocr.in; env > `+logs+`/ocr.env; printf '%s' '`+tsv("1 90 hello", "1 80 world")+`'`)
	cwd, _ := os.Getwd()
	before, _ := os.ReadDir(cwd)
	pdf := []byte("%PDF-1.4 fake document bytes")
	got, err := prepare(t, e).Page(context.Background(), pdf, 7)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "hello world" || got.Confidence != 85 {
		t.Fatalf("page = %+v", got)
	}
	read := func(name string) string {
		b, err := os.ReadFile(filepath.Join(logs, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}
	if a := read("render.args"); a != "-r\n300\n-f\n7\n-l\n7\n-png\n-singlefile\n-\n" {
		t.Fatalf("renderer arguments: %q", a)
	}
	if a := read("ocr.args"); a != "stdin\nstdout\n-l\neng\n--psm\n6\ntsv\n" {
		t.Fatalf("recognizer arguments: %q", a)
	}
	if read("render.in") != string(pdf) {
		t.Fatal("the PDF did not arrive on the renderer's standard input")
	}
	if read("ocr.in") != "IMAGE-BYTES" {
		t.Fatal("the image did not arrive on the recognizer's standard input")
	}
	env := read("ocr.env")
	if !strings.Contains(env, "LC_ALL=C") || strings.Contains(env, "HOME=") {
		t.Fatalf("the recognizer environment is not the fixed one: %q", env)
	}
	after, _ := os.ReadDir(cwd)
	if len(before) != len(after) {
		t.Fatal("OCR wrote a file in the current directory")
	}
}

// Task 1.1: the page asked for is the page rendered.
func TestOCRPageSelection(t *testing.T) {
	e, _ := fakeOCR(t, pageRender,
		`img=$(cat); printf '%s' "`+tsvHeader+`"; printf '\n5\t1\t1\t1\t1\t1\t0\t0\t1\t1\t95\tpage-%s\n' "$img"`)
	g := prepare(t, e)
	for _, n := range []int{1, 3, 100} {
		got, err := g.Page(context.Background(), []byte("pdf"), n)
		if err != nil {
			t.Fatal(err)
		}
		if want := "page-IMG" + strconv.Itoa(n); got.Text != want {
			t.Fatalf("page %d: %q, want %q", n, got.Text, want)
		}
	}
	if _, err := g.Page(context.Background(), []byte("pdf"), 0); err == nil {
		t.Fatal("page 0 was accepted")
	}
}

// Task 1.1: TSV text and confidence.
func TestParseTSV(t *testing.T) {
	cases := []struct {
		name string
		in   string
		text string
		conf float64
		bad  bool
	}{
		{name: "lines", in: tsv("1 90 The", "1 70 quick", "2 80 fox"), text: "The quick\nfox", conf: 80},
		{name: "blank words and layout rows are ignored", in: tsv("1 90 one", "1 10  ", "1 -1 ghost", "2 50 two"), text: "one\ntwo", conf: 70},
		{name: "header only is an empty page", in: tsvHeader + "\n", text: "", conf: 0},
		{name: "no words is an empty page", in: tsv(), text: "", conf: 0},
		{name: "crlf", in: strings.ReplaceAll(tsv("1 60 ok"), "\n", "\r\n"), text: "ok", conf: 60},
		{name: "tesseract 4 integer confidence", in: tsv("1 96 ok"), text: "ok", conf: 96},
		{name: "empty output", in: "", bad: true},
		{name: "no header", in: "5\t1\t1\t1\t1\t1\t0\t0\t1\t1\t90\tword\n", bad: true},
		{name: "another header", in: "level\tpage\n", bad: true},
		{name: "short row", in: tsvHeader + "\n5\t1\t1\n", bad: true},
		{name: "extra column", in: tsvHeader + "\n5\t1\t1\t1\t1\t1\t0\t0\t1\t1\t90\tword\textra\n", bad: true},
		{name: "bad number", in: tsvHeader + "\n5\tx\t1\t1\t1\t1\t0\t0\t1\t1\t90\tword\n", bad: true},
		{name: "bad confidence", in: tsvHeader + "\n5\t1\t1\t1\t1\t1\t0\t0\t1\t1\tNaN\tword\n", bad: true},
		{name: "confidence above 100", in: tsvHeader + "\n5\t1\t1\t1\t1\t1\t0\t0\t1\t1\t101\tword\n", bad: true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseTSV([]byte(c.in), DefaultOCRMaxText)
			if c.bad {
				if err == nil {
					t.Fatalf("accepted: %+v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.Text != c.text || got.Confidence != c.conf {
				t.Fatalf("got %q %v, want %q %v", got.Text, got.Confidence, c.text, c.conf)
			}
		})
	}
}

// Task 1.1: invalid UTF-8 and NUL characters are cleaned, and the text bound
// holds.
func TestParseTSVCleansText(t *testing.T) {
	got, err := parseTSV([]byte(tsv("1 90 a\xffb", "1 90 c\x00d")), DefaultOCRMaxText)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "a�b cd" {
		t.Fatalf("text = %q", got.Text)
	}
	if _, err := parseTSV([]byte(tsv("1 90 "+strings.Repeat("w", 100))), 50); err == nil {
		t.Fatal("text over the bound was accepted")
	}
}

// Task 1.1: the confidence boundary is 60.
func TestOCRConfidenceBoundary(t *testing.T) {
	for conf, want := range map[float64]bool{60: true, 59: false, 59.99: false, 100: true, 0: false} {
		if got := (OCRPage{Confidence: conf}).Confident(); got != want {
			t.Errorf("confidence %v: confident = %v", conf, got)
		}
	}
	if got := (OCRPage{Confidence: 59.99}).ConfidenceText(); got != "59" {
		t.Fatalf("59.99 is named %q", got)
	}
}

// Task 1.1: the version parser and the engine identity.
func TestTesseractVersionAndIdentity(t *testing.T) {
	for in, want := range map[string]string{
		"tesseract 5.3.0\n leptonica-1.82.0\n":        "5.3.0",
		"tesseract 4.1.1\r\n":                         "4.1.1",
		"tesseract v5.0.0-alpha.20210811\n":           "5.0.0-alpha.20210811",
		"tesseract 5.3.0 ; rm -rf /\n":                "",
		"tesseract \x1b[31m5\n":                       "",
		"TESSERACT 5\n":                               "",
		"tesseract " + strings.Repeat("9", 40) + "\n": "",
		"":                             "",
		"something\ntesseract 5.3.4\n": "5.3.4",
	} {
		if got := ParseTesseractVersion(in); got != want {
			t.Errorf("ParseTesseractVersion(%q) = %q, want %q", in, got, want)
		}
	}
	if got := ParsePdftoppmVersion("pdftoppm version 24.02.0\nCopyright\n"); got != "24.02.0" {
		t.Errorf("pdftoppm version = %q", got)
	}

	base := defaultOCRParams
	if got := base.identity("5.3.0"); got != "dpi=300;raster=png;tesseract=5.3.0;lang=eng;psm=6;fmt=tsv" {
		t.Fatalf("identity = %q", got)
	}
	if got := base.identity(""); !strings.Contains(got, "tesseract=unknown") {
		t.Fatalf("identity without a version = %q", got)
	}
	seen := map[string]bool{base.identity("5.3.0"): true}
	for _, change := range []func(*ocrParams){
		func(p *ocrParams) { p.DPI = 200 },
		func(p *ocrParams) { p.Raster = "tiff" },
		func(p *ocrParams) { p.Lang = "deu" },
		func(p *ocrParams) { p.PSM = 3 },
		func(p *ocrParams) { p.Format = "hocr" },
	} {
		p := base
		change(&p)
		id := p.identity("5.3.0")
		if seen[id] {
			t.Fatalf("identity %q did not change", id)
		}
		seen[id] = true
	}
	if seen[base.identity("5.3.1")] {
		t.Fatal("identity did not change with the version")
	}

	// A failed or malformed probe gives "unknown" and still recognizes.
	for _, probe := range []func(context.Context, string) (string, error){
		func(context.Context, string) (string, error) { return "", errors.New("no") },
		func(context.Context, string) (string, error) { return "5.3.0; evil", nil },
		func(context.Context, string) (string, error) { return "", nil },
	} {
		e, _ := fakeOCR(t, pageRender, `cat > /dev/null; printf '%s' '`+tsv("1 90 ok")+`'`)
		e.Version = probe
		g := prepare(t, e)
		if id := g.Identity(); !strings.Contains(id, "tesseract=unknown") {
			t.Fatalf("identity = %q", id)
		}
		if _, err := g.Page(context.Background(), []byte("pdf"), 1); err != nil {
			t.Fatal(err)
		}
	}
}

// Task 1.1: the real version probe runs the program with a fixed argument
// and keeps only a valid version.
func TestTesseractVersionProbe(t *testing.T) {
	e, dir := fakeOCR(t, "", `printf 'tesseract 5.3.0\n leptonica\n'; [ "$1" = "--version" ] && [ $# -eq 1 ]`)
	v, err := TesseractVersion(context.Background(), e.Tesseract)
	if err != nil || v != "5.3.0" {
		t.Fatalf("version %q, %v", v, err)
	}
	flood := filepath.Join(dir, "flood")
	os.WriteFile(flood, []byte("#!/bin/sh\nhead -c 100000 /dev/zero | tr '\\0' x\n"), 0o755)
	if v, _ := TesseractVersion(context.Background(), flood); v != "" {
		t.Fatalf("a flood gave version %q", v)
	}
	if _, err := TesseractVersion(context.Background(), filepath.Join(dir, "absent")); err == nil {
		t.Fatal("a missing program gave no error")
	}
	// A version that was printed counts, also when the program then hangs,
	// and what the program started does not outlive the probe.
	marker := filepath.Join(dir, "child-survived")
	wrapper := filepath.Join(dir, "wrapper")
	body := "#!/bin/sh\nprintf 'tesseract 5.3.0\\n'\n(sleep 1; touch '" + marker + "') &\nsleep 30\n"
	if err := os.WriteFile(wrapper, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
	brief, stop := context.WithTimeout(context.Background(), 300*time.Millisecond)
	v, err = TesseractVersion(brief, wrapper)
	stop()
	if err != nil || v != "5.3.0" {
		t.Fatalf("version then hang: %q %v", v, err)
	}
	time.Sleep(1300 * time.Millisecond)
	if _, err := os.Stat(marker); err == nil {
		t.Fatal("a child of the version probe outlived it")
	}
}

// Task 1.1: a missing program is named.
func TestOCRMissingPrograms(t *testing.T) {
	only := func(have ...string) OCRExtractor {
		return OCRExtractor{Find: func(name string) (string, error) {
			if slices.Contains(have, name) {
				return "/usr/bin/" + name, nil
			}
			return "", exec.ErrNotFound
		}}
	}
	for _, c := range []struct {
		have []string
		want string
	}{
		{[]string{PdftoppmName}, "tesseract is not installed"},
		{[]string{TesseractName}, "pdftoppm is not installed"},
		{nil, "tesseract and pdftoppm are not installed"},
	} {
		_, err := only(c.have...).Prepare()
		var un *OCRUnavailableError
		if !errors.As(err, &un) || err.Error() != c.want {
			t.Fatalf("have %v: %v, want %q", c.have, err, c.want)
		}
	}
	if _, err := NoOCR().Prepare(); err == nil {
		t.Fatal("NoOCR found the programs")
	}
	// A relative result, as from a program in the current directory, is not
	// a program found.
	rel := OCRExtractor{Find: func(name string) (string, error) { return "./" + name, nil }}
	if _, err := rel.Prepare(); err == nil {
		t.Fatal("a relative program path was accepted")
	}
	if g, err := only(TesseractName, PdftoppmName).Prepare(); err != nil || g == nil {
		t.Fatalf("both present: %v", err)
	}
	// A program that disappears after Prepare is named when it is run.
	g, err := (OCRExtractor{Tesseract: "/nonexistent/tesseract", Pdftoppm: "/nonexistent/pdftoppm"}).Prepare()
	if err != nil {
		t.Fatal(err)
	}
	_, err = g.Page(context.Background(), []byte("pdf"), 1)
	var un *OCRUnavailableError
	if !errors.As(err, &un) || !strings.Contains(err.Error(), "pdftoppm") {
		t.Fatalf("vanished renderer: %v", err)
	}
}

// Task 1.1: a failure names the program and never quotes recognized text.
func TestOCRErrorsDoNotQuoteText(t *testing.T) {
	const secret = "SECRET-RECOGNIZED-WORDS"
	e, _ := fakeOCR(t, pageRender,
		`cat > /dev/null; printf '%s' '`+tsv("1 90 "+secret)+`'; printf 'tesseract: could not read\nsecond line\n' >&2; exit 1`)
	_, err := prepare(t, e).Page(context.Background(), []byte("pdf"), 1)
	if err == nil || strings.Contains(err.Error(), secret) {
		t.Fatalf("error %v", err)
	}
	if err.Error() != "tesseract failed: tesseract: could not read" {
		t.Fatalf("error %q", err)
	}
	// Without error output the exit status is named.
	e, _ = fakeOCR(t, `cat > /dev/null; exit 3`, `cat > /dev/null; printf '%s' '`+tsv("1 90 "+secret)+`'`)
	_, err = prepare(t, e).Page(context.Background(), []byte("pdf"), 1)
	if err == nil || !strings.HasPrefix(err.Error(), "pdftoppm failed: exit status 3") || strings.Contains(err.Error(), secret) {
		t.Fatalf("error %v", err)
	}
	// Output that is not TSV is a failure that quotes nothing.
	e, _ = fakeOCR(t, pageRender, `cat > /dev/null; printf '%s' '`+secret+`'`)
	_, err = prepare(t, e).Page(context.Background(), []byte("pdf"), 1)
	if !errors.Is(err, errBadTSV) || strings.Contains(err.Error(), secret) {
		t.Fatalf("error %v", err)
	}
	// A long error line is bounded.
	e, _ = fakeOCR(t, pageRender, `cat > /dev/null; head -c 10000 /dev/zero | tr '\0' e >&2; exit 1`)
	_, err = prepare(t, e).Page(context.Background(), []byte("pdf"), 1)
	if err == nil || len(err.Error()) > 300 {
		t.Fatalf("error of %d bytes", len(err.Error()))
	}
}

// Task 1.2: both processes run under the address-space limit on Linux, and
// the limit is in place before the PDF reaches the renderer.
func TestOCRMemoryLimit(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("the address-space limit is applied on Linux")
	}
	logs := t.TempDir()
	const limit = 1536 << 20
	limits := `grep 'Max address space' /proc/$$/limits`
	e, _ := fakeOCR(t,
		`cat > /dev/null; `+limits+` > `+logs+`/render; printf IMG`,
		`cat > /dev/null; `+limits+` > `+logs+`/ocr; printf '%s' '`+tsv("1 90 ok")+`'`)
	e.MemoryLimit = limit
	if _, err := prepare(t, e).Page(context.Background(), []byte("pdf"), 1); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"render", "ocr"} {
		b, err := os.ReadFile(filepath.Join(logs, name))
		if err != nil {
			t.Fatal(err)
		}
		if f := strings.Fields(string(b)); len(f) < 5 || f[3] != strconv.Itoa(limit) || f[4] != strconv.Itoa(limit) {
			t.Fatalf("%s limits: %q", name, b)
		}
	}
	// The default is the fixed OCR limit.
	if g := prepare(t, OCRExtractor{Tesseract: "/x/tesseract", Pdftoppm: "/x/pdftoppm"}); g.memory != OCRMemoryLimit {
		t.Fatalf("default limit %d", g.memory)
	}
}

// Task 1.2: the real renderer with a fake recognizer, when poppler is here:
// the page of a real PDF reaches the recognizer as a PNG image.
func TestOCRRealRenderer(t *testing.T) {
	ppm, err := exec.LookPath(PdftoppmName)
	if err != nil {
		t.Skip("pdftoppm is not installed")
	}
	// Only poppler's renderer: a stand-in on PATH renders no PNG.
	probe := exec.Command(ppm, defaultOCRParams.renderArgs(1)...)
	probe.Stdin = bytes.NewReader(readFixture(t, "paper.pdf"))
	if out, err := probe.Output(); err != nil || !bytes.HasPrefix(out, []byte("\x89PNG")) {
		t.Skip("the pdftoppm on PATH does not render PNG images")
	}
	e, _ := fakeOCR(t, "", `od -c | sed -n 1p | grep -q 'P   N   G' && printf '%s' '`+tsv("1 90 rendered")+`'`)
	e.Pdftoppm = ppm
	got, err := prepare(t, e).Page(context.Background(), readFixture(t, "paper.pdf"), 2)
	if err != nil {
		t.Fatal(err)
	}
	if got.Text != "rendered" {
		t.Fatalf("page %+v", got)
	}
	// A page past the end is a renderer failure.
	if _, err := prepare(t, e).Page(context.Background(), readFixture(t, "paper.pdf"), 99); err == nil || !strings.HasPrefix(err.Error(), "pdftoppm failed") {
		t.Fatalf("page 99: %v", err)
	}
}
