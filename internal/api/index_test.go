package api_test

import (
	"context"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"idxr/internal/api"
	"idxr/internal/api/apitest"
	"idxr/internal/config"
	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// waitDone waits for a run to end and returns its document.
func waitDone(t *testing.T, sub *api.Subscription) api.IndexDoneDocument {
	t.Helper()
	select {
	case <-sub.Done():
	case <-time.After(60 * time.Second):
		t.Fatal("the index run did not end")
	}
	return sub.Result()
}

// until waits for cond.
func until(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(30 * time.Second)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(2 * time.Millisecond)
	}
}

const indexKeys = "cancelled command embedding error files folder index_bytes indexed keyword_rebuilt maintained passages problems " +
	"rebuilt removed tokenizer total unchanged vector_build_ms vector_bytes vector_index vector_index_bytes version warning"

// local-api-mcp 5.1, 5.2: a run is started, followed, and reported; the
// status is read without opening the index.
func TestIndexRun(t *testing.T) {
	d := apitest.New(t)
	d.Configure(nil)
	svc := d.Service()
	file := d.IndexFile(d.Notes)

	// Before any run: no index.
	_, fail := svc.IndexStatus(api.WorkspaceRequest{})
	wantCode(t, "status with no index", fail, api.CodeNoIndex)
	_, fail = svc.IndexEvents(api.WorkspaceRequest{})
	wantCode(t, "events with no run", fail, api.CodeNotFound)
	_, fail = svc.CancelIndex(api.WorkspaceRequest{})
	wantCode(t, "cancel with no run", fail, api.CodeNotFound)

	before := time.Now().Add(-time.Second)
	started, sub, fail := svc.StartIndex(bg, api.WorkspaceRequest{}, true)
	if fail != nil || started.Workspace != "default" || !strings.HasSuffix(started.Started, "Z") {
		t.Fatalf("start: %+v %v", started, fail)
	}
	at, err := time.Parse(time.RFC3339, started.Started)
	if err != nil || at.Before(before.Truncate(time.Second)) || at.After(time.Now().Add(time.Second)) {
		t.Fatalf("started %q: %v", started.Started, err)
	}
	doc := waitDone(t, sub)
	// The steps were kept for the subscriber: the first is the files phase.
	select {
	case p := <-sub.Progress():
		if p.Phase != "files" {
			t.Fatalf("the first step: %+v", p)
		}
	default:
		t.Fatal("the subscriber of the run got no step")
	}
	sub.Close()
	if doc.Workspace != "default" || doc.Version != 1 || doc.Command != "index" || doc.Folder != d.Notes || doc.Files != 2 ||
		doc.Passages == 0 || doc.Indexed != 2 || doc.Cancelled || doc.Error != "" || doc.IndexBytes == 0 || doc.Problems == nil ||
		doc.VectorIndex != "none" || doc.Tokenizer == "" || doc.Embedding != nil {
		t.Fatalf("done: %s", text(t, doc))
	}
	if got := keys(t, doc); got != indexKeys+" workspace" && got != strings.Replace(indexKeys, "warning", "warning workspace", 1) {
		t.Fatalf("done keys: %s", got)
	}

	// After the run: the time it completed, and no run.
	st, fail := svc.IndexStatus(api.WorkspaceRequest{})
	if fail != nil || st.Workspace != "default" || st.Active || st.Phase != "" || st.OtherProcess != "" || st.Plan != nil {
		t.Fatalf("status: %+v %v", st, fail)
	}
	last, err := time.Parse(time.RFC3339, st.LastIndexedAt)
	if err != nil || !strings.HasSuffix(st.LastIndexedAt, "Z") || last.Before(at.Add(-time.Second)) {
		t.Fatalf("last indexed %q, started %q: %v", st.LastIndexedAt, started.Started, err)
	}
	if got := keys(t, st); got != "active done last_indexed_at other_process path phase plan total workspace" {
		t.Fatalf("status keys: %s", got)
	}
	if text(t, st) != `{"workspace":"default","last_indexed_at":"`+st.LastIndexedAt+`","active":false,"phase":"","done":0,"total":0,"path":"","plan":null,"other_process":""}` {
		t.Fatalf("status document: %s", text(t, st))
	}
	_, fail = svc.IndexEvents(api.WorkspaceRequest{})
	wantCode(t, "events after the run", fail, api.CodeNotFound)

	// The status does not open the index: a file that is not a database at
	// all is still an index file to it, and nothing is written.
	if err := os.WriteFile(file, []byte("not a database"), 0o600); err != nil {
		t.Fatal(err)
	}
	unchanged(t, "a status read", func() {
		if st, fail := svc.IndexStatus(api.WorkspaceRequest{}); fail != nil || st.LastIndexedAt == "" {
			t.Fatalf("status of a file that is not a database: %+v %v", st, fail)
		}
	}, d.Cache)
}

// A run with a blocked embedding backend stays active, so its status, its
// events, a second start, and its cancel can be looked at.
func TestIndexRunActive(t *testing.T) {
	srv := models(t)
	d := apitest.New(t)
	_, addWork := d.AddWorkspace("work", "# Budget\n\nThe quarterly budget review is on the first Monday of the month.\n")
	d.Configure(func(c *config.Config) { apitest.HybridLocal(srv)(c); addWork(c) })
	svc := d.Service()
	srv.Set(func(s *llmtest.Server) { s.BlockEmbed = true })
	released := false
	release := func() {
		if !released {
			released = true
			close(srv.Release)
		}
	}
	defer release()

	// The request that starts the run ends at once; the run goes on.
	ctx, cancel := context.WithCancel(bg)
	started, _, fail := svc.StartIndex(ctx, api.WorkspaceRequest{}, false)
	cancel()
	if fail != nil {
		t.Fatal(fail)
	}
	until(t, "the embed phase", func() bool {
		st, fail := svc.IndexStatus(api.WorkspaceRequest{})
		return fail == nil && st.Active && st.Phase == "embed"
	})
	st, fail := svc.IndexStatus(api.WorkspaceRequest{})
	if fail != nil || !st.Active || st.Phase != "embed" || st.Total == 0 || st.Plan == nil || st.Plan.Passages != st.Total || st.Plan.Remote ||
		st.OtherProcess != "" || st.LastIndexedAt != "" || st.Workspace != "default" {
		t.Fatalf("status of an active run: %s %v", text(t, st), fail)
	}
	// The run holds the write lock; that is this server's, not another
	// process's, and a request that opens the index meanwhile is not one
	// either.
	if got := index.ProbeLocks(d.IndexFile(d.Notes)); got != index.LockNone {
		t.Fatalf("the run's own lock is reported as another process's: %q", got)
	}

	// A second start for the workspace is a conflict, and the run goes on.
	_, _, fail = svc.StartIndex(bg, api.WorkspaceRequest{}, false)
	wantCode(t, "a second start", fail, api.CodeConflict)
	if fail.Status() != 409 || fail.Details["workspace"] != "default" {
		t.Fatalf("conflict: %d %v", fail.Status(), fail.Details)
	}
	// Another workspace has its own run.
	other, otherSub, fail := svc.StartIndex(bg, api.WorkspaceRequest{Workspace: "work"}, true)
	if fail != nil || other.Workspace != "work" {
		t.Fatalf("a run of another workspace: %+v %v", other, fail)
	}

	// Events: the newest step at once. Closing the stream ends the
	// subscription and not the run.
	sub, fail := svc.IndexEvents(api.WorkspaceRequest{})
	if fail != nil || sub.Workspace() != "default" {
		t.Fatal(fail)
	}
	select {
	case p := <-sub.Progress():
		if p.Phase != "embed" || p.Plan == nil {
			t.Fatalf("the first event: %+v", p)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("a subscriber of an active run got no event")
	}
	sub.Close()
	if st, fail := svc.IndexStatus(api.WorkspaceRequest{}); fail != nil || !st.Active {
		t.Fatalf("closing the events stopped the run: %+v %v", st, fail)
	}

	// Cancel stops it. The document says so, and the time of the last
	// completed run is still none.
	sub, fail = svc.IndexEvents(api.WorkspaceRequest{})
	if fail != nil {
		t.Fatal(fail)
	}
	cancelled, fail := svc.CancelIndex(api.WorkspaceRequest{})
	if fail != nil || text(t, cancelled) != `{"workspace":"default","cancelled":true}` {
		t.Fatalf("cancel: %s %v", text(t, cancelled), fail)
	}
	doc := waitDone(t, sub)
	if !doc.Cancelled || doc.Error == "" || doc.Workspace != "default" || doc.Embedding == nil {
		t.Fatalf("the cancelled run: %s", text(t, doc))
	}
	st, fail = svc.IndexStatus(api.WorkspaceRequest{})
	if fail != nil || st.Active || st.LastIndexedAt != "" || st.Phase != "" {
		t.Fatalf("status after a cancel: %+v %v", st, fail)
	}
	_, fail = svc.CancelIndex(api.WorkspaceRequest{})
	wantCode(t, "cancel after the run ended", fail, api.CodeNotFound)
	_ = started

	// Closing the service cancels the run that is still active.
	if st, fail := svc.IndexStatus(api.WorkspaceRequest{Workspace: "work"}); fail != nil || !st.Active {
		t.Fatalf("the other run: %+v %v", st, fail)
	}
	closed := make(chan struct{})
	go func() {
		svc.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(20 * time.Second):
		t.Fatal("closing the service did not stop the run")
	}
	if doc := waitDone(t, otherSub); !doc.Cancelled {
		t.Fatalf("the run the service was closed on: %s", text(t, doc))
	}
	_, _, fail = svc.StartIndex(bg, api.WorkspaceRequest{}, false)
	wantCode(t, "a start on a closed service", fail, api.CodeInternal)

	// A new service, and the backend answers: the run completes, and the
	// next one after a failure keeps the time of this one.
	release()
	svc = d.Service()
	done := d.Index(svc, "")
	if done.Embedding == nil || done.Embedding.Passages == 0 || done.VectorIndex == "none" {
		t.Fatalf("the completed run: %s", text(t, done))
	}
	st, _ = svc.IndexStatus(api.WorkspaceRequest{})
	completed := st.LastIndexedAt
	if completed == "" {
		t.Fatal("a completed run recorded no time")
	}
	// A run that fails leaves the time as it was.
	if err := os.Chmod(d.Notes, 0o000); err != nil {
		t.Fatal(err)
	}
	_, sub2, fail := svc.StartIndex(bg, api.WorkspaceRequest{}, true)
	os.Chmod(d.Notes, 0o755)
	if fail == nil {
		failed := waitDone(t, sub2)
		if failed.Error == "" && os.Geteuid() != 0 {
			t.Fatalf("a run on an unreadable folder: %s", text(t, failed))
		}
	}
	if st, _ := svc.IndexStatus(api.WorkspaceRequest{}); os.Geteuid() != 0 && st.LastIndexedAt != completed {
		t.Fatalf("a failed run moved the time from %s to %s", completed, st.LastIndexedAt)
	}
}

// The registry holds under concurrent starts, cancels, status reads, and
// subscriptions: one run per workspace, and every run ends.
func TestIndexRegistryIsSafe(t *testing.T) {
	d := apitest.New(t)
	for i := 0; i < 40; i++ {
		d.Write(d.Notes, fmt.Sprintf("n%03d.md", i), fmt.Sprintf("# Note %d\n\nThis is note number %d about the pricing floor and the garden.\n", i, i))
	}
	d.Configure(nil)
	svc := d.Service()
	var wg sync.WaitGroup
	var mu sync.Mutex
	started, conflicts := 0, 0
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 6; j++ {
				_, sub, fail := svc.StartIndex(bg, api.WorkspaceRequest{}, true)
				mu.Lock()
				switch {
				case fail == nil:
					started++
				case fail.Code == api.CodeConflict:
					conflicts++
				default:
					t.Errorf("start: %v", fail)
				}
				mu.Unlock()
				svc.IndexStatus(api.WorkspaceRequest{})
				if events, fail := svc.IndexEvents(api.WorkspaceRequest{}); fail == nil {
					events.Close()
				}
				if i%4 == 0 {
					svc.CancelIndex(api.WorkspaceRequest{})
				}
				if sub != nil {
					<-sub.Done()
					sub.Close()
				}
			}
		}()
	}
	wg.Wait()
	if started == 0 || conflicts == 0 {
		t.Fatalf("%d runs started and %d conflicts", started, conflicts)
	}
	until(t, "the last run to end", func() bool {
		st, fail := svc.IndexStatus(api.WorkspaceRequest{})
		return fail == nil && !st.Active
	})
	// The index is whole after all of it.
	d.Index(svc, "")
	if found, _, fail := svc.Search(bg, api.SearchRequest{Question: "pricing floor"}); fail != nil || len(found.Hits) == 0 {
		t.Fatalf("search after the runs: %+v %v", found, fail)
	}
}
