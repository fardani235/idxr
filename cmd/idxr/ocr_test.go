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
	if runtime.GOOS == "windows" {
		t.Skip("the fake OCR programs are shell scripts")
	}
	if _, err := extract.FindPdftotext(); err != nil {
		t.Skip("pdftotext is not installed")
	}
	d := newDesk(t)
	tools := t.TempDir()
	calls := filepath.Join(tools, "calls")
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
		Pdftoppm:  script("pdftoppm", `cat > /dev/null; printf IMG`),
		Tesseract: script("tesseract", `cat > /dev/null; echo x >> `+calls+`; cat `+tsvFile),
		Version:   func(context.Context, string) (string, error) { return "5.3.0", nil },
	}
	count := func() int {
		b, _ := os.ReadFile(calls)
		return strings.Count(string(b), "x")
	}
	return d, count
}

// Task 3.3: a scanned PDF is indexed through OCR and cited; --no-index uses
// the cached pages without running OCR.
func TestCommandsIndexAndCiteAnOCRPage(t *testing.T) {
	d, calls := ocrDesk(t, "91")
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10))
	defer srv.Close()
	d.configure(localChat(srv))

	r := d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["files"] != 3.0 || len(doc["problems"].([]any)) != 0 || calls() != 1 {
		t.Fatalf("index document %s (OCR calls %d)", r.stdout, calls())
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
