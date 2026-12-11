//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package egress

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A named pipe at the log path does not make the reader wait.
func TestLastPipe(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(Path(dir), 0o600); err != nil {
		t.Skip(err)
	}
	done := make(chan error, 1)
	go func() { _, err := Last(dir); done <- err }()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a pipe read as a log")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the reader waited on a pipe")
	}
	// The writer refuses it too.
	l := testLog(t, dir, "")
	l.View("e").Record(KindChat, "m", 1, 1, "q")
	if l.failed != 1 {
		t.Fatal("a line was written to a pipe")
	}
}

// A log with a second hard link is not written or made private through it.
func TestRefusesHardLink(t *testing.T) {
	dir := t.TempDir()
	other := filepath.Join(dir, "other")
	if err := os.WriteFile(other, []byte("keep\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(other, Path(dir)); err != nil {
		t.Skip(err)
	}
	l := testLog(t, dir, "")
	l.View("e").Record(KindChat, "m", 1, 1, "q")
	data, _ := os.ReadFile(other)
	info, _ := os.Stat(other)
	if string(data) != "keep\n" || info.Mode().Perm() != 0o644 || l.failed != 1 {
		t.Fatalf("written through a hard link: %q %o", data, info.Mode().Perm())
	}
}
