//go:build linux || darwin || freebsd || netbsd || openbsd || dragonfly

package api_test

import (
	"os"
	"path/filepath"
	"syscall"
	"testing"

	"idxr/internal/api"
)

// hold takes a lock file through an open file of its own, which is what
// another process's lock is to this one.
func hold(t *testing.T, path string) (release func()) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		t.Fatalf("lock %s: %v", path, err)
	}
	return func() { f.Close() }
}

// local-api-mcp 5.2: the status names the lock another process holds, and a
// cancel does not reach a run this server does not own.
func TestStatusReportsAnotherProcess(t *testing.T) {
	d, svc := indexed(t, nil)
	dir := filepath.Dir(d.IndexFile(d.Notes))
	status := func() api.IndexStatusDocument {
		t.Helper()
		st, fail := svc.IndexStatus(api.WorkspaceRequest{})
		if fail != nil {
			t.Fatal(fail)
		}
		return st
	}
	if st := status(); st.OtherProcess != "" || st.Active {
		t.Fatalf("before: %+v", st)
	}
	completed := status().LastIndexedAt

	open := hold(t, filepath.Join(dir, "open.lock"))
	if st := status(); st.OtherProcess != "open" || st.Active {
		t.Fatalf("another process's open lock: %+v", st)
	}
	write := hold(t, filepath.Join(dir, "write.lock"))
	if st := status(); st.OtherProcess != "write" || st.Active || st.LastIndexedAt != completed {
		t.Fatalf("another process's write lock: %+v", st)
	}
	open()
	if st := status(); st.OtherProcess != "write" {
		t.Fatalf("the write lock alone: %+v", st)
	}
	// The other process's run is not this server's to cancel or to follow.
	_, fail := svc.CancelIndex(api.WorkspaceRequest{})
	wantCode(t, "cancel of another process's run", fail, api.CodeNotFound)
	_, fail = svc.IndexEvents(api.WorkspaceRequest{})
	wantCode(t, "events of another process's run", fail, api.CodeNotFound)
	if st := status(); st.OtherProcess != "write" {
		t.Fatalf("the cancel reached the other process's lock: %+v", st)
	}
	// Local reads go on while it writes.
	if _, _, fail := svc.Citation(bg, api.CitationRequest{Path: "pricing.md", Heading: ptr("Pricing")}); fail != nil {
		t.Fatalf("citation while another process holds the write lock: %v", fail)
	}
	write()
	if st := status(); st.OtherProcess != "" {
		t.Fatalf("after: %+v", st)
	}
}
