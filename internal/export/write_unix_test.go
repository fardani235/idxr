//go:build unix

package export

import (
	"errors"
	"os"
	"path/filepath"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// The folder rule is held against the directory that is opened, not its
// name: while a name on the way flips between a directory and a link into
// the folder, no write lands inside the folder and no directory is made
// there.
func TestWriteOutsideHoldsWhileAParentIsSwapped(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(base, "notes")
	inside := filepath.Join(folder, "sub")
	shared := filepath.Join(base, "shared")
	harmless := filepath.Join(base, "harmless")
	for _, d := range []string{inside, shared, harmless} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	// The attacker owns shared/idxr and swaps it: a link to a harmless
	// directory, then a link into the folder, over and over.
	name := filepath.Join(shared, "idxr")
	if err := os.Symlink(harmless, name); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	done := make(chan struct{})
	go func() {
		defer close(done)
		for i := 0; !stop.Load(); i++ {
			target := harmless
			if i%2 == 1 {
				target = inside
			}
			tmp := name + ".new"
			os.Remove(tmp)
			if os.Symlink(target, tmp) == nil {
				os.Rename(tmp, name)
			}
		}
	}()
	defer func() { stop.Store(true); <-done }()

	deadline := time.Now().Add(3 * time.Second)
	wrote, refused := 0, 0
	for i := 0; time.Now().Before(deadline); i++ {
		for _, path := range []string{
			filepath.Join(name, "out.md"),              // the swapped name is the directory
			filepath.Join(name, "new", "deep", "o.md"), // directories are made below it
		} {
			err := WriteOutside(path, []byte("answer"), i%2 == 0, folder)
			switch {
			case err == nil:
				wrote++
			case errors.Is(err, ErrInsideFolder):
				refused++
			}
		}
	}
	stop.Store(true)
	<-done
	if wrote == 0 || refused == 0 {
		t.Fatalf("the race was not exercised both ways: %d written, %d refused", wrote, refused)
	}
	var found []string
	filepath.WalkDir(folder, func(path string, d os.DirEntry, err error) error {
		if path != folder && path != inside {
			found = append(found, path)
		}
		return nil
	})
	if len(found) != 0 {
		t.Fatalf("after %d writes and %d refusals, the folder holds %v", wrote, refused, found)
	}
}

func TestWriteOutsideRefusesTheFolderByAnyName(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(base, "notes")
	if err := os.MkdirAll(filepath.Join(folder, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(base, "out")
	if err := os.Mkdir(out, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(folder, filepath.Join(out, "link")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(folder, "sub"), filepath.Join(out, "sublink")); err != nil {
		t.Fatal(err)
	}
	before := names(t, folder)
	for _, path := range []string{
		filepath.Join(folder, "a.md"),
		filepath.Join(folder, "sub", "a.md"),
		filepath.Join(folder, "new", "deeper", "a.md"),
		filepath.Join(out, "link", "a.md"),
		filepath.Join(out, "link", "new", "a.md"),
		filepath.Join(out, "sublink", "a.md"),
		filepath.Join(out, "..", "notes", "a.md"),
	} {
		for _, force := range []bool{false, true} {
			if err := WriteOutside(path, []byte("x"), force, folder); !errors.Is(err, ErrInsideFolder) {
				t.Errorf("%s (force %v): got %v", path, force, err)
			}
		}
	}
	if after := names(t, folder); len(after) != len(before) || len(names(t, filepath.Join(folder, "sub"))) != 0 {
		t.Fatalf("the folder holds %v", after)
	}
	// Beside the folder, and above it, is outside it.
	for _, path := range []string{filepath.Join(out, "a.md"), filepath.Join(base, "notes-2", "a.md"), filepath.Join(base, "a.md")} {
		if err := WriteOutside(path, []byte("x"), false, folder); err != nil {
			t.Errorf("%s: %v", path, err)
		}
	}
	// A folder that is gone cannot be checked against, and nothing is
	// written on a guess.
	if err := WriteOutside(filepath.Join(out, "b.md"), []byte("x"), false, filepath.Join(base, "gone")); err == nil {
		t.Error("wrote with a folder that cannot be read")
	}
}

// A pipe or a device at the destination is not replaced, even with force.
func TestWriteRefusesWhatIsNotAFile(t *testing.T) {
	dir := t.TempDir()
	pipe := filepath.Join(dir, "pipe")
	if err := syscall.Mkfifo(pipe, 0o600); err != nil {
		t.Skip("no named pipes here")
	}
	for _, force := range []bool{false, true} {
		if err := Write(pipe, []byte("x"), force); err == nil {
			t.Fatalf("force %v: a pipe was written", force)
		}
	}
	if info, err := os.Lstat(pipe); err != nil || info.Mode()&os.ModeNamedPipe == 0 {
		t.Fatalf("the pipe was replaced: %v", err)
	}
	if got := names(t, dir); len(got) != 1 {
		t.Fatalf("directory holds %v", got)
	}
}
