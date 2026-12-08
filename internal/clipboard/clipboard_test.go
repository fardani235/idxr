package clipboard

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

var stamp = time.Date(2026, 12, 8, 9, 5, 7, 0, time.Local)

// bin is a directory of fake clipboard commands that is the whole PATH, so
// no real helper of this machine is found.
type bin struct {
	t   *testing.T
	dir string
	log string
}

func newBin(t *testing.T) *bin {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("the fake commands are shell scripts")
	}
	base := t.TempDir()
	b := &bin{t: t, dir: filepath.Join(base, "bin"), log: filepath.Join(base, "log")}
	if err := os.Mkdir(b.dir, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", b.dir)
	return b
}

// add installs a fake command. It records its name, its arguments, and its
// standard input, then runs body.
func (b *bin) add(name, body string) {
	b.t.Helper()
	script := "#!/bin/sh\n" +
		"{ printf '%s' \"${0##*/}\"; for a in \"$@\"; do printf ' %s' \"$a\"; done; printf '\\n'; /bin/cat; printf '\\n--\\n'; } >> '" + b.log + "'\n" +
		body + "\n"
	if err := os.WriteFile(filepath.Join(b.dir, name), []byte(script), 0o755); err != nil {
		b.t.Fatal(err)
	}
}

func (b *bin) calls() string {
	data, _ := os.ReadFile(b.log)
	return string(data)
}

func TestEachHelperIsUsed(t *testing.T) {
	for name, argv := range map[string]string{
		"wl-copy":  "wl-copy",
		"xclip":    "xclip -selection clipboard -silent",
		"xsel":     "xsel --clipboard --input",
		"pbcopy":   "pbcopy",
		"clip.exe": "clip.exe",
	} {
		t.Run(name, func(t *testing.T) {
			b := newBin(t)
			b.add(name, "exit 0")
			dir := filepath.Join(t.TempDir(), "state")
			res, err := Copy(context.Background(), "`a.md`, line 1\n> text\n", dir, stamp)
			if err != nil || res.Method != name || res.Path != "" {
				t.Fatalf("got %+v, %v", res, err)
			}
			if want := argv + "\n`a.md`, line 1\n> text\n\n--\n"; b.calls() != want {
				t.Fatalf("the helper saw %q, want %q", b.calls(), want)
			}
			// A copy that worked writes no file and creates no directory.
			if _, err := os.Lstat(dir); err == nil {
				t.Fatal("the fallback directory was created")
			}
		})
	}
}

func TestHelpersAreTriedInOrder(t *testing.T) {
	b := newBin(t)
	for _, h := range helpers {
		b.add(h.name, "exit 0")
	}
	res, err := Copy(context.Background(), "x", t.TempDir(), stamp)
	if err != nil || res.Method != "wl-copy" {
		t.Fatalf("got %+v, %v", res, err)
	}
	if n := strings.Count(b.calls(), "--\n"); n != 1 {
		t.Fatalf("%d helpers ran:\n%s", n, b.calls())
	}
}

func TestAFailingHelperFallsThroughToTheNext(t *testing.T) {
	b := newBin(t)
	b.add("wl-copy", "exit 1")
	b.add("xclip", "exit 3")
	b.add("xsel", "exit 0")
	res, err := Copy(context.Background(), "x", t.TempDir(), stamp)
	if err != nil || res.Method != "xsel" {
		t.Fatalf("got %+v, %v", res, err)
	}
	if got := b.calls(); !strings.Contains(got, "wl-copy\n") || !strings.Contains(got, "xclip -selection clipboard -silent\n") {
		t.Fatalf("calls:\n%s", got)
	}
}

func TestNoHelperWritesAPrivateFile(t *testing.T) {
	newBin(t)
	dir := filepath.Join(t.TempDir(), "state", "idxr", "citations")
	text := "`a.md`, line 1\n> text\n"
	res, err := Copy(context.Background(), text, dir, stamp)
	if err != nil {
		t.Fatal(err)
	}
	want := filepath.Join(dir, "citation-20261208-090507.md")
	if res.Method != File || res.Path != want {
		t.Fatalf("got %+v", res)
	}
	if got, _ := os.ReadFile(want); string(got) != text {
		t.Fatalf("file holds %q", got)
	}
	if info, _ := os.Stat(want); info.Mode().Perm() != 0o600 {
		t.Errorf("file mode %o", info.Mode().Perm())
	}
	if info, _ := os.Stat(dir); info.Mode().Perm()&0o077 != 0 {
		t.Errorf("directory mode %o", info.Mode().Perm())
	}

	// A second copy in the same second is a second file.
	res2, err := Copy(context.Background(), "other", dir, stamp)
	if err != nil || res2.Path != filepath.Join(dir, "citation-20261208-090507-2.md") {
		t.Fatalf("got %+v, %v", res2, err)
	}
	if got, _ := os.ReadFile(want); string(got) != text {
		t.Fatal("the first file was replaced")
	}
}

func TestAFailingHelperFallsBackToTheFile(t *testing.T) {
	b := newBin(t)
	b.add("xclip", "exit 1")
	dir := t.TempDir()
	res, err := Copy(context.Background(), "x", dir, stamp)
	if err != nil || res.Method != File || res.Path == "" {
		t.Fatalf("got %+v, %v", res, err)
	}
}

// No success is reported when nothing took the text.
func TestBothFailing(t *testing.T) {
	b := newBin(t)
	b.add("pbcopy", "exit 1")
	file := filepath.Join(t.TempDir(), "file")
	if err := os.WriteFile(file, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{filepath.Join(file, "below"), ""} {
		res, err := Copy(context.Background(), "x", dir, stamp)
		if err == nil || res != (Result{}) {
			t.Fatalf("dir %q: got %+v, %v", dir, res, err)
		}
	}
}

// A helper that never exits is given up on, and one that leaves a child
// holding its output cannot keep the call open.
func TestASlowHelperIsStopped(t *testing.T) {
	b := newBin(t)
	b.add("wl-copy", "exec /bin/sleep 60")
	b.add("xclip", "/bin/sleep 60 &\nexit 0")
	start := time.Now()
	res, err := Copy(context.Background(), "x", t.TempDir(), stamp)
	if err != nil || res.Method != "xclip" {
		t.Fatalf("got %+v, %v", res, err)
	}
	if took := time.Since(start); took > helperTimeout+helperDelay+3*time.Second {
		t.Fatalf("the copy took %s", took)
	}
}

func TestACancelledCopyReportsNoSuccess(t *testing.T) {
	b := newBin(t)
	b.add("wl-copy", "exec /bin/sleep 60")
	ctx, cancel := context.WithCancel(context.Background())
	time.AfterFunc(100*time.Millisecond, cancel)
	dir := t.TempDir()
	res, err := Copy(ctx, "x", dir, stamp)
	if err == nil || res != (Result{}) {
		t.Fatalf("got %+v, %v", res, err)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatal("a cancelled copy wrote a file")
	}
}

// A helper in the current directory is not run because PATH names ".".
func TestAHelperInTheCurrentDirectoryIsNotRun(t *testing.T) {
	b := newBin(t)
	b.add("wl-copy", "exit 0")
	t.Chdir(b.dir)
	t.Setenv("PATH", ".")
	res, err := Copy(context.Background(), "x", t.TempDir(), stamp)
	if err != nil || res.Method != File {
		t.Fatalf("got %+v, %v", res, err)
	}
	if b.calls() != "" {
		t.Fatalf("a helper found through a relative PATH ran:\n%s", b.calls())
	}
}
