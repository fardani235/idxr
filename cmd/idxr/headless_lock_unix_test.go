//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package main

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"idxr/internal/index"
)

// An interruption while a run waits for another writer exits with the signal
// status, and the outdated index is not removed under the writer.
func TestIndexInterruptedWhileOpening(t *testing.T) {
	d := newDesk(t)
	d.configure(nil)
	wantStatus(t, d.run("index", "--quiet"), exitOK)

	// Make the next open need a rebuild.
	cacheBase, err := index.CacheBase(d.cache)
	if err != nil {
		t.Fatal(err)
	}
	_, file := index.Location(cacheBase, d.notes)
	s, err := index.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta(index.MetaSchemaVersion, "0"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	// Hold the write lock the way a running index command would.
	lock, err := os.OpenFile(filepath.Join(filepath.Dir(file), "write.lock"), os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		lock.Close()
		t.Fatal(err)
	}
	defer func() {
		syscall.Flock(int(lock.Fd()), syscall.LOCK_UN)
		lock.Close()
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	r := d.runWith(invocation{ctx: ctx, signal: int(syscall.SIGINT)}, "index", "--json")
	wantStatus(t, r, 130)
	doc, _ := document(t, r.stdout)
	if doc["cancelled"] != true || doc["error"] == "" {
		t.Fatalf("%v", doc)
	}
	// The outdated index was not removed while it was waiting.
	info, err := os.Stat(file)
	if err != nil || info.Size() == 0 {
		t.Fatalf("the index was removed while a writer held it: %v %v", info, err)
	}
}
