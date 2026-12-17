//go:build unix

package extract

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// pidFile is where a fake program writes the ids of itself and its child.
func pidsFrom(t *testing.T, path string) []int {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("the fake program wrote no pid: %v", err)
	}
	var pids []int
	for _, f := range strings.Fields(string(b)) {
		n, err := strconv.Atoi(f)
		if err != nil {
			t.Fatal(err)
		}
		pids = append(pids, n)
	}
	return pids
}

// assertGone waits a moment for processes to be reaped by their new parent
// and fails when any still exists.
func assertGone(t *testing.T, pids []int) {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for _, pid := range pids {
		for {
			err := syscall.Kill(pid, 0)
			if errors.Is(err, syscall.ESRCH) {
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("process %d outlived the OCR call", pid)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// Task 1.2: timeout, floods, cancellation, a stalled renderer, and a program
// that forks: every case stops both programs and leaves nothing running.
func TestOCRBoundsLeaveNoProcess(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("process groups")
	}
	pids := filepath.Join(t.TempDir(), "pids")
	record := `echo $$ >> ` + pids + `; `
	forkChild := `sleep 30 & echo $! >> ` + pids + `; `
	cases := []struct {
		name      string
		render    string
		recognize string
		cancel    bool
		want      string
	}{
		{name: "recognizer timeout", render: record + pageRender, recognize: record + forkChild + `cat > /dev/null; sleep 30`, want: "did not finish within"},
		{name: "stalled renderer holding the pipe", render: record + forkChild + `sleep 30`, recognize: record + `cat > /dev/null; printf '%s' '` + tsv("1 90 ok") + `'`, want: "did not finish within"},
		{name: "renderer never reads", render: record + `exec sleep 30`, recognize: record + `cat > /dev/null`, want: "did not finish within"},
		{name: "TSV flood", render: record + pageRender, recognize: record + forkChild + `cat > /dev/null; printf '%s\n' "` + tsvHeader + `"; while :; do printf '5\t1\t1\t1\t1\t1\t0\t0\t1\t1\t90\tflood\n'; done`, want: "more than 1024 bytes of output"},
		{name: "text flood", render: record + pageRender, recognize: record + `cat > /dev/null; printf '%s\n' "` + tsvHeader + `"; i=0; while [ $i -lt 40 ]; do printf '5\t1\t1\t1\t1\t1\t0\t0\t1\t1\t90\tfloodfloodfloodflood\n'; i=$((i+1)); done`, want: "more than 200 bytes of text"},
		{name: "cancelled", render: record + pageRender, recognize: record + forkChild + `cat > /dev/null; sleep 30`, cancel: true, want: context.Canceled.Error()},
		{name: "forked child left after success", render: record + pageRender, recognize: record + `sleep 30 > /dev/null 2>&1 & echo $! >> ` + pids + `; cat > /dev/null; printf '%s' '` + tsv("1 90 ok") + `'`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			os.Remove(pids)
			e, _ := fakeOCR(t, c.render, c.recognize)
			e.Timeout = 1500 * time.Millisecond
			e.MaxTSV = 1024
			e.MaxText = 200
			if c.name == "TSV flood" {
				e.MaxText = DefaultOCRMaxText
			}
			if c.name == "text flood" {
				e.MaxTSV = DefaultOCRMaxTSV
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			if c.cancel {
				time.AfterFunc(300*time.Millisecond, cancel)
			}
			start := time.Now()
			_, err := prepare(t, e).Page(ctx, []byte(strings.Repeat("pdf", 1<<16)), 1)
			if took := time.Since(start); took > 8*time.Second {
				t.Fatalf("took %s", took)
			}
			switch {
			case c.want == "" && err != nil:
				t.Fatal(err)
			case c.want != "" && (err == nil || !strings.Contains(err.Error(), c.want)):
				t.Fatalf("error %v, want %q", err, c.want)
			}
			if c.cancel && !errors.Is(err, context.Canceled) {
				t.Fatalf("cancel gave %v", err)
			}
			if runtime.GOOS == "linux" || c.want != "" {
				assertGone(t, pidsFrom(t, pids))
			}
		})
	}
}

// ocr-language, task 2.1: tesseract without the data of its language fails
// before it reads the image, and the renderer is then ended by the broken
// pipe. The page's failure names tesseract and what it said, not the
// renderer the failure took with it.
func TestOCRMissingLanguagePackEndsTheRenderer(t *testing.T) {
	// exec makes dd the renderer itself, so the signal ends the program the
	// engine waits for and not a child of a shell.
	e, _ := fakeOCR(t,
		`cat > /dev/null; sleep 0.3; exec dd if=/dev/zero bs=65536 count=64 2>/dev/null`,
		`printf "Error opening data file /usr/share/tessdata/%s.traineddata\nFailed loading language '%s'\n" "$4" "$4" >&2; exit 1`)
	e.Language = "ind"
	_, err := prepare(t, e).Page(context.Background(), []byte("pdf"), 2)
	if err == nil || err.Error() != "tesseract failed: the data of the language ind is not installed" {
		t.Fatalf("error %v", err)
	}
	// A recognizer that fails before it reads the image for another reason
	// is named too, with what it said.
	e, _ = fakeOCR(t,
		`cat > /dev/null; sleep 0.3; exec dd if=/dev/zero bs=65536 count=64 2>/dev/null`,
		`echo 'tesseract: cannot start' >&2; exit 1`)
	if _, err := prepare(t, e).Page(context.Background(), []byte("pdf"), 2); err == nil || err.Error() != "tesseract failed: tesseract: cannot start" {
		t.Fatalf("error %v", err)
	}

	// A renderer ended by the pipe while the recognizer succeeded is still
	// the renderer's failure, and one that failed on its own stays named
	// when the recognizer then fails too.
	e, _ = fakeOCR(t,
		`cat > /dev/null; sleep 0.3; exec dd if=/dev/zero bs=65536 count=64 2>/dev/null`,
		`printf '%s' '`+tsv("1 90 ok")+`'`)
	if _, err := prepare(t, e).Page(context.Background(), []byte("pdf"), 1); err == nil || !strings.HasPrefix(err.Error(), "pdftoppm failed: ") {
		t.Fatalf("error %v", err)
	}
	e, _ = fakeOCR(t,
		`cat > /dev/null; echo 'Syntax Error: not a PDF' >&2; exit 1`,
		`cat > /dev/null; echo 'Error in pixReadStream: nothing to read' >&2; exit 1`)
	if _, err := prepare(t, e).Page(context.Background(), []byte("pdf"), 1); err == nil || err.Error() != "pdftoppm failed: Syntax Error: not a PDF" {
		t.Fatalf("error %v", err)
	}
}
