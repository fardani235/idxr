package main

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strconv"
	"strings"
	"testing"

	"idxr/internal/extract"
	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

const ocrWords = "The quokka ledger records the annual audit of every burrow in the colony."

// ocrDesk is a desk whose commands have fake OCR programs: tesseract
// recognizes every page as ocrWords with confidence conf, and logs each call.
// The PDF is the scan fixture, which has no text layer; the real pdftotext
// reads it.
func ocrDesk(t *testing.T, conf string) (*desk, func() int) {
	t.Helper()
	d, count, _, _ := ocrDeskLang(t, conf)
	return d, count
}

// ocrDeskLang is ocrDesk with the languages tesseract was run with, one per
// call since the last time they were asked for, and the directory of its
// control files: a file missing.L there makes the language L fail as a
// missing language pack does ("/" and "+" in L are "_" in the file name).
// A call whose language is not the single argument after -l among the seven
// fixed ones fails the test.
func ocrDeskLang(t *testing.T, conf string) (*desk, func() int, func() []string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake OCR programs are shell scripts")
	}
	if _, err := extract.FindPdftotext(); err != nil {
		t.Skip("pdftotext is not installed")
	}
	d := newDesk(t)
	tools := t.TempDir()
	calls := filepath.Join(tools, "calls")
	langsFile := filepath.Join(tools, "langs")
	script := func(name, body string) string {
		p := filepath.Join(tools, name)
		if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	var tsv strings.Builder
	tsv.WriteString("level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n")
	for i, w := range strings.Fields(ocrWords) {
		tsv.WriteString("5\t1\t1\t1\t1\t" + strconv.Itoa(i+1) + "\t0\t0\t1\t1\t" + conf + "\t" + w + "\n")
	}
	tsvFile := filepath.Join(tools, "page.tsv")
	if err := os.WriteFile(tsvFile, []byte(tsv.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	d.ocr = extract.OCRExtractor{
		Pdftoppm: script("pdftoppm", `cat > /dev/null; printf IMG`),
		Tesseract: script("tesseract", `cat > /dev/null; echo x >> `+calls+`; echo "$#:$3:$4" >> `+langsFile+`
l=$(printf '%s' "$4" | tr '/+' '__')
if [ -f `+tools+`/missing.$l ]; then printf "Error opening data file /usr/share/tessdata/%s.traineddata\nFailed loading language '%s'\n" "$4" "$4" >&2; exit 1; fi
cat `+tsvFile),
		Version: func(context.Context, string) (string, error) { return "5.3.0", nil },
	}
	count := func() int {
		b, _ := os.ReadFile(calls)
		return strings.Count(string(b), "x")
	}
	langs := func() []string {
		t.Helper()
		b, _ := os.ReadFile(langsFile)
		os.Remove(langsFile)
		var out []string
		for _, line := range strings.Fields(string(b)) {
			f := strings.SplitN(line, ":", 3)
			if len(f) != 3 || f[0] != "7" || f[1] != "-l" {
				t.Fatalf("tesseract arguments %q: the language is not the single -l argument", line)
			}
			out = append(out, f[2])
		}
		return out
	}
	return d, count, langs, tools
}

// Task 3.3: a scanned PDF is indexed through OCR and cited; --no-index uses
// the cached pages without running OCR.
func TestCommandsIndexAndCiteAnOCRPage(t *testing.T) {
	d, calls, langs, _ := ocrDeskLang(t, "91")
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(localChat(srv))

	r := d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["files"] != 3.0 || len(doc["problems"].([]any)) != 0 || calls() != 1 {
		t.Fatalf("index document %s (OCR calls %d)", r.stdout, calls())
	}
	// ocr-language 2.2: without a configured language the page is recognized
	// with -l eng.
	if got := langs(); !reflect.DeepEqual(got, []string{"eng"}) {
		t.Fatalf("tesseract languages %v", got)
	}

	r = d.run("ask", "--json", "--no-index", "quokka ledger audit")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	citations := doc["citations"].([]any)
	if len(citations) != 1 {
		t.Fatalf("citations %v", citations)
	}
	c := citations[0].(map[string]any)
	if c["path"] != "scan.pdf" || c["page"] != 1.0 || c["locator"] != "page 1" || !strings.Contains(c["text"].(string), "quokka ledger") {
		t.Fatalf("citation %v", c)
	}
	if calls() != 1 {
		t.Fatalf("OCR ran again: %d calls", calls())
	}
	// An ask that brings the index up to date reads nothing again.
	r = d.run("ask", "--json", "quokka ledger audit")
	wantStatus(t, r, exitOK)
	if calls() != 1 {
		t.Fatalf("OCR ran again: %d calls", calls())
	}
}

// Task 3.3: a page OCR cannot use is a problem in the index and ask output,
// in text and JSON, with its page number and reason.
func TestCommandsReportOCRPageProblems(t *testing.T) {
	d, _ := ocrDesk(t, "30")
	d.configure(nil)
	const reason = "no text layer: page 1: OCR confidence 30 is below 60"

	r := d.run("index")
	wantStatus(t, r, exitOK)
	if !strings.Contains(r.stderr, "idxr: scan.pdf: "+reason+"\n") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	if strings.Contains(r.stderr+r.stdout, "quokka") {
		t.Fatal("recognized text was reported")
	}
	touch := filepath.Join(d.notes, "scan.pdf")
	data, _ := os.ReadFile(touch)
	os.WriteFile(touch, append(data, '\n'), 0o644)
	r = d.run("index", "--json", "--quiet")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	problems := doc["problems"].([]any)
	if len(problems) != 1 || problems[0].(map[string]any)["reason"] != reason || problems[0].(map[string]any)["status"] != "no_text" {
		t.Fatalf("problems %v", problems)
	}
	// --quiet drops progress and keeps the problem.
	if strings.Contains(r.stderr, "OCRed") || !strings.Contains(r.stderr, "scan.pdf: "+reason) {
		t.Fatalf("quiet standard error:\n%s", r.stderr)
	}

	// ask brings the index up to date and counts the problem; index lists it.
	r = d.run("ask", "quokka ledger")
	if !strings.Contains(r.stderr, "1 problem.") {
		t.Fatalf("ask standard error:\n%s", r.stderr)
	}
	if strings.Contains(r.stdout, "scan.pdf") {
		t.Fatalf("a refused page was cited:\n%s", r.stdout)
	}
}

// Task 3.3: where the answers are written does not change what OCR indexes.
func TestOCRIndexingIgnoresTheChatBackend(t *testing.T) {
	index := func(remote bool) map[string]any {
		d, calls := ocrDesk(t, "91")
		srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
		t.Cleanup(srv.Close)
		if remote {
			srv.Key = "sk-test"
			d.environ[llm.KeyEnvVar] = "sk-test"
			d.confirm(d.configure(remoteChat(srv)))
		} else {
			d.configure(localChat(srv))
		}
		r := d.run("index", "--json")
		wantStatus(t, r, exitOK)
		doc, _ := document(t, r.stdout)
		if calls() != 1 {
			t.Fatalf("remote %v: %d OCR calls", remote, calls())
		}
		return map[string]any{"files": doc["files"], "passages": doc["passages"], "problems": doc["problems"]}
	}
	if local, remote := index(false), index(true); !reflect.DeepEqual(local, remote) {
		t.Fatalf("local %v, remote %v", local, remote)
	}
}

// ocr-language 2.2 and 3.1: the commands recognize with the configured
// language, read a scanned PDF again when the language changes and not
// otherwise, report a missing language pack as a page problem, and refuse an
// invalid language before any program is run.
func TestCommandsUseTheOCRLanguage(t *testing.T) {
	d, calls, langs, tools := ocrDeskLang(t, "91")
	d.configure(nil)
	indexed := func(r result) float64 {
		t.Helper()
		wantStatus(t, r, exitOK)
		doc, _ := document(t, r.stdout)
		return doc["indexed"].(float64)
	}

	if n := indexed(d.run("index", "--json", "--quiet")); n != 3 {
		t.Fatalf("first run indexed %v files", n)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"eng"}) {
		t.Fatalf("languages %v", got)
	}

	// The file names another language: the scanned PDF, and nothing else,
	// is read again, with it.
	wantStatus(t, d.run("config", "set", "--ocr-language", "ind+eng"), exitOK)
	if n := indexed(d.run("index", "--json", "--quiet")); n != 1 {
		t.Fatalf("after the change %v files were read", n)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"ind+eng"}) {
		t.Fatalf("languages %v", got)
	}
	// The language is settled: nothing is read, by index or by ask.
	before := calls()
	if n := indexed(d.run("index", "--json", "--quiet")); n != 0 {
		t.Fatalf("an unchanged language read %v files", n)
	}
	// No chat model is configured; ask still brings the index up to date.
	if r := d.run("ask", "--json", "quokka ledger audit"); !strings.Contains(r.stdout, `"path":"scan.pdf"`) {
		t.Fatalf("ask did not find the page: %s", r.stdout)
	}
	if calls() != before {
		t.Fatalf("OCR ran again for an unchanged language")
	}

	// The variable sets it for a run.
	d.environ["IDXR_OCR_LANGUAGE"] = "script/Latin"
	if n := indexed(d.run("index", "--json", "--quiet")); n != 1 {
		t.Fatalf("with the variable %v files were read", n)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"script/Latin"}) {
		t.Fatalf("languages %v", got)
	}

	// An invalid variable stops the command before any program runs, names
	// the setting and the variable, and leaves the index as it was.
	before = calls()
	for _, bad := range []string{"--tessdata-dir", "-l", "eng+", "../../etc/passwd", "eng ind"} {
		d.environ["IDXR_OCR_LANGUAGE"] = bad
		for _, args := range [][]string{{"index"}, {"ask", "quokka ledger audit"}} {
			r := d.run(args...)
			wantStatus(t, r, exitFailure)
			// index and ask write an error as a sentence, so the setting's
			// first letter is a capital there, as for every setting.
			if !strings.Contains(r.stderr, "cr.language") || !strings.Contains(r.stderr, "IDXR_OCR_LANGUAGE") {
				t.Fatalf("%q %q: %s", bad, args, r.stderr)
			}
		}
	}
	if calls() != before {
		t.Fatal("OCR ran with an invalid language")
	}
	delete(d.environ, "IDXR_OCR_LANGUAGE")

	// A language whose pack is missing: the page is a problem with its
	// number and what tesseract said, the run completes, and the page is
	// not cited.
	if err := os.WriteFile(filepath.Join(tools, "missing.ind"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, d.run("config", "set", "--ocr-language", "ind"), exitOK)
	r := d.run("index")
	wantStatus(t, r, exitOK)
	const reason = "idxr: scan.pdf: no text layer: page 1: tesseract failed: the data of the language ind is not installed\n"
	if !strings.Contains(r.stderr, reason) {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	if strings.Contains(r.stderr+r.stdout, "quokka") || strings.Contains(r.stderr, "Failed loading") || strings.Contains(r.stderr, "traineddata") {
		t.Fatalf("the output quotes text or more than one line of the program:\n%s", r.stderr)
	}
	r = d.run("ask", "--no-index", "quokka ledger audit")
	if strings.Contains(r.stdout, "scan.pdf") {
		t.Fatalf("a page that was not recognized is cited:\n%s", r.stdout)
	}
	// The pack is installed: the next run reads the PDF again and it is
	// cited again.
	os.Remove(filepath.Join(tools, "missing.ind"))
	langs()
	if n := indexed(d.run("index", "--json", "--quiet")); n != 1 {
		t.Fatalf("after the pack is installed %v files were read", n)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"ind"}) {
		t.Fatalf("languages %v", got)
	}

	// Clearing the setting is a change back to English.
	wantStatus(t, d.run("config", "set", "--ocr-language", ""), exitOK)
	if n := indexed(d.run("index", "--json", "--quiet")); n != 1 {
		t.Fatalf("after clearing %v files were read", n)
	}
	if got := langs(); !reflect.DeepEqual(got, []string{"eng"}) {
		t.Fatalf("languages %v", got)
	}
}
