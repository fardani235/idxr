//go:build unix

package conversation

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestOpenCreatesAPrivateStore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes are not kept on Windows")
	}
	// A permissive umask: the modes are the store's, not the umask's.
	old := syscall.Umask(0)
	defer syscall.Umask(old)
	s, dir := open1(t)
	for path, want := range map[string]os.FileMode{dir: 0o700, filepath.Dir(dir): 0o700, Path(dir): 0o600} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != want {
			t.Errorf("%s has mode %o, want %o", path, got, want)
		}
	}
	save(t, s, "", "/notes", prose("q", "a"), at)
	// The log and its index are private too.
	for _, suffix := range []string{"-wal", "-shm"} {
		info, err := os.Stat(Path(dir) + suffix)
		if err != nil {
			t.Fatal(err)
		}
		if got := info.Mode().Perm(); got != 0o600 {
			t.Errorf("%s has mode %o", info.Name(), got)
		}
	}
}

// The store is never opened through a link or anything else that is not a
// file: a link planted at its path cannot aim the writes at another file.
func TestThePathMustBeARegularFile(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs symbolic links and named pipes")
	}
	t.Run("link", func(t *testing.T) {
		dir := t.TempDir()
		target := filepath.Join(t.TempDir(), "elsewhere.db")
		if err := os.Symlink(target, Path(dir)); err != nil {
			t.Fatal(err)
		}
		for _, opener := range []func(string) (*Store, error){Open, OpenExisting} {
			if st, err := opener(dir); err == nil {
				st.Close()
				t.Fatal("opened through a link")
			}
		}
		if _, err := os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("the link's target was created")
		}
	})
	t.Run("link to a store", func(t *testing.T) {
		real, realDir := open1(t)
		save(t, real, "", "/notes", prose("q", "a"), at)
		dir := t.TempDir()
		if err := os.Symlink(Path(realDir), Path(dir)); err != nil {
			t.Fatal(err)
		}
		if st, err := Open(dir); err == nil || !strings.Contains(err.Error(), "not a regular file") {
			if st != nil {
				st.Close()
			}
			t.Fatalf("error %v", err)
		}
	})
	t.Run("pipe", func(t *testing.T) {
		dir := t.TempDir()
		if err := syscall.Mkfifo(Path(dir), 0o600); err != nil {
			t.Skip(err)
		}
		done := make(chan error, 1)
		go func() {
			st, err := Open(dir)
			if st != nil {
				st.Close()
			}
			done <- err
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("a pipe was opened as the store")
			}
		case <-time.After(10 * time.Second):
			t.Fatal("opening a pipe did not return")
		}
	})
	t.Run("directory", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(Path(dir), 0o700); err != nil {
			t.Fatal(err)
		}
		if st, err := Open(dir); err == nil {
			st.Close()
			t.Fatal("a directory was opened as the store")
		}
	})
}

// A store in a directory that cannot be written can still be read: a restored
// backup or a read-only mount is opened immutable.
func TestOpenAStoreInAReadOnlyDirectory(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("modes are not kept on Windows")
	}
	if os.Geteuid() == 0 {
		t.Skip("root can write a read-only directory")
	}
	s, dir := open1(t)
	save(t, s, "", "/notes", prose("q", "a"), time.Now())
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	ro, err := OpenExisting(dir)
	if err != nil {
		t.Fatalf("a read-only store: %v", err)
	}
	defer ro.Close()
	list, err := ro.List(ctx, "/notes")
	if err != nil || len(list) != 1 {
		t.Fatalf("%v, %d sessions", err, len(list))
	}
}
