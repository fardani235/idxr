package egress

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

var fixed = time.Date(2026, 12, 11, 10, 30, 15, 123456789, time.FixedZone("x", 3600))

func testLog(t *testing.T, dir, workspace string) *Log {
	t.Helper()
	l := New(dir, workspace)
	l.now = func() time.Time { return fixed }
	return l
}

func readLines(t *testing.T, path string) []map[string]any {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var out []map[string]any
	for _, line := range bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n")) {
		var m map[string]any
		if err := json.Unmarshal(line, &m); err != nil {
			t.Fatalf("line %q: %v", line, err)
		}
		out = append(out, m)
	}
	return out
}

// Task 1.1: the fields, the line form, and no text of the request.
func TestRecordWritesOneLineWithoutText(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	l := testLog(t, dir, "notes")
	const question = "what is the password hunter2 for the vault"
	l.View("https://api.example.com/v1").Record(KindChat, "gpt-x", 3, 1200, question)
	l.View("https://api.example.com/v1").Record(KindEmbed, "embed-x", 32, 9000, "")

	data, err := os.ReadFile(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "hunter2") || strings.Contains(string(data), "password") {
		t.Fatalf("the question leaked: %s", data)
	}
	if n := bytes.Count(data, []byte("\n")); n != 2 || !bytes.HasSuffix(data, []byte("\n")) {
		t.Fatalf("want two lines, got %q", data)
	}
	lines := readLines(t, Path(dir))
	want := map[string]any{
		"time": "2026-12-11T09:30:15Z", "workspace": "notes", "endpoint": "https://api.example.com/v1",
		"model": "gpt-x", "kind": "chat", "passages": float64(3), "tokens": float64(1200),
		"question_sha256": HashQuestion(question),
	}
	if !reflect.DeepEqual(lines[0], want) {
		t.Fatalf("chat line\n got %v\nwant %v", lines[0], want)
	}
	if _, ok := lines[1]["question_sha256"]; ok || lines[1]["kind"] != "embed" || lines[1]["passages"] != float64(32) {
		t.Fatalf("embed line %v", lines[1])
	}
}

func TestHashQuestionIsSHA256(t *testing.T) {
	// sha256("abc")
	if got := HashQuestion("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatal(got)
	}
	if HashQuestion("") != "" {
		t.Fatal("an empty question has no hash")
	}
}

// Task 1.1: the directory is created 0700, the file 0600, and a file that
// existed with a wider mode is made private on the next write.
func TestModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix modes")
	}
	dir := filepath.Join(t.TempDir(), "state")
	l := testLog(t, dir, "")
	l.View("https://e").Record(KindChat, "m", 1, 1, "q")
	for path, want := range map[string]os.FileMode{dir: 0o700, Path(dir): 0o600, filepath.Join(dir, LockName): 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Fatalf("%s: mode %o, want %o", path, got, want)
		}
	}
	if err := os.Chmod(Path(dir), 0o644); err != nil {
		t.Fatal(err)
	}
	l.View("https://e").Record(KindChat, "m", 1, 1, "q")
	info, err := os.Stat(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	if got := info.Mode().Perm(); got != 0o600 {
		t.Fatalf("a wider file kept mode %o", got)
	}
}

// Task 1.2: at the cap the file is renamed to .1, the old .1 is replaced, and
// the current file never passes the cap.
func TestRotation(t *testing.T) {
	dir := t.TempDir()
	l := testLog(t, dir, "")
	v := l.View("https://e")
	v.Record(KindEmbed, "m", 1, 1, "")
	info, err := os.Stat(Path(dir))
	if err != nil {
		t.Fatal(err)
	}
	lineLen := info.Size()
	l.maxBytes = 3 * lineLen // three lines fit
	if err := os.WriteFile(filepath.Join(dir, PreviousName), []byte("old\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for i := 2; i <= 7; i++ {
		v.Record(KindEmbed, "m", i, 1, "")
		if info, err := os.Stat(Path(dir)); err != nil || info.Size() > l.maxBytes {
			t.Fatalf("after %d lines: %v %v", i, info.Size(), err)
		}
	}
	cur, prev := readLines(t, Path(dir)), readLines(t, filepath.Join(dir, PreviousName))
	if len(cur) != 1 || cur[0]["passages"] != float64(7) {
		t.Fatalf("current %v", cur)
	}
	if len(prev) != 3 || prev[0]["passages"] != float64(4) || prev[2]["passages"] != float64(6) {
		t.Fatalf("previous %v", prev)
	}
	if MaxBytes != 1<<20 {
		t.Fatal("the cap is 1 MiB")
	}
}

// Task 1.4: a write that fails is dropped and does not panic or block.
func TestWriteFailureIsNoOp(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no Unix modes")
	}
	if os.Geteuid() == 0 {
		t.Skip("root writes anywhere")
	}
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	l := testLog(t, filepath.Join(dir, "state"), "")
	l.View("https://e").Record(KindChat, "m", 1, 1, "q")
	l2 := testLog(t, dir, "")
	l2.View("https://e").Record(KindChat, "m", 1, 1, "q")
	if l.failed != 1 || l2.failed != 1 {
		t.Fatalf("failures %d %d", l.failed, l2.failed)
	}
	if _, err := os.Stat(Path(dir)); !os.IsNotExist(err) {
		t.Fatal("a line was written to a read-only directory")
	}
}

// A nil log and a nil view record nothing; no state directory means no log.
func TestNilIsNoOp(t *testing.T) {
	if New("", "w") != nil || New("  ", "w") != nil {
		t.Fatal("no directory, no log")
	}
	var l *Log
	l.View("x").Record(KindChat, "m", 1, 1, "q")
	var v *View
	v.Record(KindChat, "m", 1, 1, "q")
}

// A symbolic link or a named pipe at the log path is never written through.
func TestRefusesLinkAndPipe(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix files")
	}
	dir := t.TempDir()
	target := filepath.Join(t.TempDir(), "target")
	if err := os.WriteFile(target, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, Path(dir)); err != nil {
		t.Fatal(err)
	}
	l := testLog(t, dir, "")
	l.View("https://e").Record(KindChat, "m", 1, 1, "q")
	if data, _ := os.ReadFile(target); len(data) != 0 || l.failed != 1 {
		t.Fatalf("written through a link: %q", data)
	}
	if info, _ := os.Stat(target); info.Mode().Perm() != 0o644 {
		t.Fatal("the link target's mode was changed")
	}
	if _, err := Last(dir); err == nil {
		t.Fatal("the reader followed a link")
	}
}

// Long configuration values are bounded, so a line stays readable.
func TestFieldsAreBounded(t *testing.T) {
	dir := t.TempDir()
	l := testLog(t, dir, strings.Repeat("w", 5000))
	l.View(strings.Repeat("é", 5000)).Record(KindChat, strings.Repeat("\x00", 5000), 1, 1, "q")
	tl, err := Last(dir)
	if err != nil || len(tl.Entries) != 1 || tl.Damaged != 0 {
		t.Fatalf("%+v %v", tl, err)
	}
	e := tl.Entries[0]
	if len(e.Workspace) != maxFieldBytes || len(e.Endpoint) > maxFieldBytes || len(e.Model) != maxFieldBytes {
		t.Fatalf("%d %d %d", len(e.Workspace), len(e.Endpoint), len(e.Model))
	}
}

// Two logs over one directory, as two processes, never interleave a line.
func TestConcurrentWriters(t *testing.T) {
	if !advisoryLock {
		t.Skip("no advisory lock across logs on this platform")
	}
	dir := t.TempDir()
	a, b := testLog(t, dir, "a"), testLog(t, dir, "b")
	a.maxBytes, b.maxBytes = 4096, 4096
	var wg sync.WaitGroup
	for _, l := range []*Log{a, b} {
		wg.Add(1)
		go func(l *Log) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				l.View("https://e").Record(KindChat, "m", i, i, fmt.Sprint(i))
			}
		}(l)
	}
	wg.Wait()
	for _, name := range []string{FileName, PreviousName} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		for _, line := range bytes.Split(bytes.TrimSuffix(data, []byte("\n")), []byte("\n")) {
			if _, ok := parse(line); !ok {
				t.Fatalf("damaged line %q", line)
			}
		}
	}
	if a.failed+b.failed != 0 {
		t.Fatalf("failures %d %d", a.failed, b.failed)
	}
}

// An invalid byte early in a long value is replaced, not a reason to cut
// the value there.
func TestBoundKeepsALongInvalidValue(t *testing.T) {
	got := bound("a\xffb" + strings.Repeat("c", 500))
	if len(got) > maxFieldBytes || len(got) < maxFieldBytes-3 || !strings.HasPrefix(got, "a\uFFFDb") {
		t.Fatalf("%d %q", len(got), got[:8])
	}
}
