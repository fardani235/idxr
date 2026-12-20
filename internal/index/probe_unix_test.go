//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package index

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// local-api-mcp 1.5: the probe tells the write lock from the open lock,
// does not report a lock of this process as another's, and creates nothing.
func TestProbeLocks(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "entry")
	file := filepath.Join(dir, indexFileName)

	// No directory, no lock, and none is made.
	if got := ProbeLocks(file); got != LockNone {
		t.Fatalf("a missing directory: %q", got)
	}
	if _, err := os.Lstat(dir); !os.IsNotExist(err) {
		t.Fatal("the probe created the directory")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if got := ProbeLocks(file); got != LockNone {
		t.Fatalf("no lock file: %q", got)
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 0 {
		t.Fatalf("the probe created %v", entries)
	}

	// A lock this process holds, through the functions a run takes its
	// locks with, is not another process's.
	unlockOpen, err := lockOpen(file)
	if err != nil {
		t.Fatal(err)
	}
	if got := ProbeLocks(file); got != LockNone {
		t.Fatalf("this process's open lock: %q", got)
	}
	unlockWrite, err := lockWrite(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	if got := ProbeLocks(file); got != LockNone {
		t.Fatalf("this process's write lock: %q", got)
	}
	unlockWrite()
	unlockOpen()
	unlockOpen() // releasing twice is safe
	if heldHere(filepath.Join(dir, openLockName)) || heldHere(filepath.Join(dir, writeLockName)) {
		t.Fatal("a released lock is still recorded")
	}

	// A lock held through another open file is what another process's lock
	// is to this one: lockFile is not the registry's.
	before := snapshot(t, dir)
	other, err := lockFile(context.Background(), filepath.Join(dir, openLockName))
	if err != nil {
		t.Fatal(err)
	}
	if got := ProbeLocks(file); got != LockOpen {
		t.Fatalf("another holder's open lock: %q", got)
	}
	otherWrite, err := lockFile(context.Background(), filepath.Join(dir, writeLockName))
	if err != nil {
		t.Fatal(err)
	}
	// The write lock comes first when both are held.
	if got := ProbeLocks(file); got != LockWrite {
		t.Fatalf("another holder's write lock: %q", got)
	}
	other()
	if got := ProbeLocks(file); got != LockWrite {
		t.Fatalf("another holder's write lock alone: %q", got)
	}
	otherWrite()
	if got := ProbeLocks(file); got != LockNone {
		t.Fatalf("after release: %q", got)
	}
	if after := snapshot(t, dir); !reflect.DeepEqual(after, before) {
		t.Fatalf("the probe changed the directory:\n%v\n%v", before, after)
	}

	// A lock file that is not a regular file is not a lock.
	os.Remove(filepath.Join(dir, writeLockName))
	if err := os.Mkdir(filepath.Join(dir, writeLockName), 0o700); err != nil {
		t.Fatal(err)
	}
	if got := ProbeLocks(file); got != LockNone {
		t.Fatalf("a directory as a lock: %q", got)
	}
}

// A lock of this process that is acquired and released while the probe runs
// is never reported as another process's.
func TestProbeLocksIgnoresOwnTransientLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "entry")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(dir, indexFileName)
	stop := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		lock := filepath.Join(dir, openLockName)
		for {
			unlock, err := lockFileTracked(context.Background(), lock)
			if err != nil {
				return
			}
			unlock()
			select {
			case <-stop:
				return
			default:
			}
		}
	}()
	for i := 0; i < 2000; i++ {
		if got := ProbeLocks(file); got != LockNone {
			close(stop)
			<-done
			t.Fatalf("own transient lock was reported as %q", got)
		}
	}
	close(stop)
	<-done
}

// A run holds the write lock for as long as it writes; the probe sees that
// as this process's, and sees nothing once the run is over.
func TestProbeLocksDuringARun(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.md", "# A\n\nnote\n")
	ix := newIndexer(t, dir)
	file := ix.Store.Path()
	seen := false
	ix.OnProgress = func(Progress) {
		seen = true
		if got := ProbeLocks(file); got != LockNone {
			t.Errorf("during this process's run: %q", got)
		}
		if !heldHere(filepath.Join(filepath.Dir(file), writeLockName)) {
			t.Error("the run's write lock is not recorded")
		}
	}
	mustRun(t, ix)
	if !seen {
		t.Fatal("the run reported no progress")
	}
	if got := ProbeLocks(file); got != LockNone {
		t.Fatalf("after the run: %q", got)
	}
}
