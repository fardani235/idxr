//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"idxr/internal/index"
)

// holdWriteLock takes the index's write lock the way another running index
// command would, and returns the release.
func (d *desk) holdWriteLock() (release func()) {
	d.t.Helper()
	cacheBase, err := index.CacheBase(d.cache)
	if err != nil {
		d.t.Fatal(err)
	}
	_, file := index.Location(cacheBase, d.notes)
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(file), "write.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		d.t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		d.t.Fatal(err)
	}
	released := false
	release = func() {
		if !released {
			released = true
			syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
			lock.Close()
		}
	}
	d.t.Cleanup(release)
	return release
}

// A triggered run waits for another writer and then runs.
func TestWatchRunWaitsForTheWriteLock(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	src, _ := watching(t, time.Hour)
	w := d.startWatch(int(syscall.SIGINT), "watch")
	w.waitFor("idxr: Indexed ", 1)

	release := d.holdWriteLock()
	d.write(d.notes, "bread.md", "# Bread\n\nSourdough needs a long cold ferment overnight in the fridge.\n")
	src.change()
	time.Sleep(400 * time.Millisecond)
	if n := strings.Count(w.stderr.String(), "idxr: Indexed "); n != 1 {
		t.Fatalf("the run did not wait for the lock:\n%s", w.stderr)
	}
	release()
	w.waitFor("3 files with text", 1)
	wantStatus(t, w.stop(), 130)
}

// A signal while a run waits for the lock stops the wait, and the run writes
// nothing.
func TestWatchStoppedWhileWaitingForTheLock(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	src, _ := watching(t, time.Hour)
	w := d.startWatch(int(syscall.SIGTERM), "watch", "--json")
	w.waitFor("idxr: Indexed ", 1)

	d.holdWriteLock()
	d.write(d.notes, "bread.md", "# Bread\n\nSourdough needs a long cold ferment overnight in the fridge.\n")
	src.change()
	time.Sleep(300 * time.Millisecond)
	r := w.stop()
	wantStatus(t, r, 143)
	list := events(t, r.stdout)
	if got := eventNames(list); !reflect.DeepEqual(got, []string{"ready", "run", "run", "stopped"}) {
		t.Fatalf("events %v", got)
	}
	if list[2]["cancelled"] != true || list[2]["error"] == "" || list[2]["indexed"] != 0.0 {
		t.Fatalf("run %v", list[2])
	}
	// The new note was not indexed.
	r = d.run("ask", "--json", "--no-index", "sourdough ferment")
	if strings.Contains(r.stdout, "bread.md") {
		t.Fatalf("the cancelled run wrote: %s", r.stdout)
	}
}
