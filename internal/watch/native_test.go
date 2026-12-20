//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly || windows

package watch

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The native backend on a real temporary tree.

func waitChange(t *testing.T, w *Watcher, what string) {
	t.Helper()
	select {
	case <-w.Changes():
	case <-time.After(10 * time.Second):
		t.Fatalf("%s: no change was reported", what)
	}
}

// quiet waits for events to settle and reports whether a change came.
func quiet(w *Watcher) bool {
	select {
	case <-w.Changes():
		return false
	case <-time.After(300 * time.Millisecond):
		return true
	}
}

// settle drops changes still on their way.
func settle(w *Watcher) {
	for !quiet(w) {
	}
}

func write(t *testing.T, path, text string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(text), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestNativeWatcher(t *testing.T) {
	root := folder(t, "a.md", "sub/b.md", ".hidden/")
	w, err := Start(root)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	settle(w)

	write(t, filepath.Join(root, "a.md"), "# changed\n")
	waitChange(t, w, "a note written")
	settle(w)

	write(t, filepath.Join(root, "sub", "b.md"), "# changed in a subdirectory\n")
	waitChange(t, w, "a note in a subdirectory written")
	settle(w)

	write(t, filepath.Join(root, ".scratch.md"), "x")
	write(t, filepath.Join(root, ".hidden", "x.md"), "x")
	write(t, filepath.Join(root, "notes.csv"), "x")
	if !quiet(w) {
		t.Fatal("a hidden or unsupported file was reported")
	}

	// A new directory is watched: a file written in it later is seen.
	if err := os.Mkdir(filepath.Join(root, "new"), 0o755); err != nil {
		t.Fatal(err)
	}
	waitChange(t, w, "a directory created")
	settle(w)
	write(t, filepath.Join(root, "new", "c.md"), "# new\n")
	waitChange(t, w, "a note in a new directory")
	settle(w)

	// A renamed directory is watched under its new name.
	if err := os.Rename(filepath.Join(root, "new"), filepath.Join(root, "renamed")); err != nil {
		t.Fatal(err)
	}
	waitChange(t, w, "a directory renamed")
	settle(w)
	write(t, filepath.Join(root, "renamed", "c.md"), "# renamed\n")
	waitChange(t, w, "a note in a renamed directory")
	settle(w)

	if err := os.Remove(filepath.Join(root, "renamed", "c.md")); err != nil {
		t.Fatal(err)
	}
	waitChange(t, w, "a note removed")
	settle(w)
	if err := os.RemoveAll(filepath.Join(root, "renamed")); err != nil {
		t.Fatal(err)
	}
	waitChange(t, w, "a directory removed")
	settle(w)

	// A link is not followed: writing through it to a folder outside is not
	// seen, and the link itself is not a change.
	outside := folder(t, "x.md")
	if err := os.Symlink(outside, filepath.Join(root, "link")); err == nil {
		if !quiet(w) {
			t.Fatal("a link was reported")
		}
		write(t, filepath.Join(outside, "x.md"), "# outside\n")
		if !quiet(w) {
			t.Fatal("a write behind a link was reported")
		}
	}

	if ws := warnings(w); len(ws) != 0 {
		t.Fatalf("warnings: %v", ws)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
}
