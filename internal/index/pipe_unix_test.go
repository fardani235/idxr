//go:build unix

package index

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// A named pipe where a note is expected does not hang the read.
func TestReadFileDoesNotBlockOnPipe(t *testing.T) {
	dir := t.TempDir()
	if err := syscall.Mkfifo(filepath.Join(dir, "pipe.md"), 0o644); err != nil {
		t.Skipf("cannot create a named pipe: %v", err)
	}
	write(t, dir, "good.md", note(1))
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	done := make(chan error, 1)
	go func() {
		_, _, err := ReadFile(root, "pipe.md", 1<<20)
		done <- err
	}()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("a named pipe was read as a note")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("reading a named pipe blocked")
	}
	// The walk never lists it, and the run finishes.
	ix := newIndexer(t, dir)
	sum := mustRun(t, ix)
	if sum.Total != 1 || sum.Files != 1 {
		t.Fatalf("summary %+v", sum)
	}
}
