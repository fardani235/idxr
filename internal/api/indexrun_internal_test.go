package api

import (
	"testing"
	"time"

	"idxr/internal/index"
)

// local-api-mcp 5.1: a step is sent at once when the phase changes, and
// otherwise at most once every ProgressEvery; the newest step is always
// known to a status read.
func TestProgressIsBounded(t *testing.T) {
	r := &indexRun{done: make(chan struct{}), subs: map[*Subscription]struct{}{}}
	sub := r.subscribe()
	recv := func() []ProgressDocument {
		var got []ProgressDocument
		for {
			select {
			case p := <-sub.Progress():
				got = append(got, p)
			default:
				return got
			}
		}
	}
	// A burst within one phase: one event.
	for i := 1; i <= 1000; i++ {
		r.publish(index.Progress{Phase: "files", Done: i, Total: 1000, Path: "a.md"})
	}
	got := recv()
	if len(got) != 1 || got[0].Phase != "files" || got[0].Done != 1 || got[0].Path != "a.md" || got[0].Plan != nil {
		t.Fatalf("a burst sent %d events: %+v", len(got), got)
	}
	// The status still knows the newest.
	r.mu.Lock()
	last := r.last
	r.mu.Unlock()
	if last.Done != 1000 {
		t.Fatalf("the newest step is %+v", last)
	}
	// A change of phase is sent at once, with its fields.
	plan := &index.EmbedPlan{Passages: 12, Tokens: 3400, Seconds: 2, Remote: true, PricePerMillion: 5, CostUSD: 0.017}
	r.publish(index.Progress{Phase: "ocr", Done: 1, Total: 4, Path: "scan.pdf"})
	r.publish(index.Progress{Phase: "embed", Done: 0, Total: 12, Plan: plan})
	r.publish(index.Progress{Phase: "embed", Done: 6, Total: 12, Plan: plan})
	got = recv()
	if len(got) != 2 || got[0].Phase != "ocr" || got[0].Path != "scan.pdf" || got[0].Done != 1 || got[0].Total != 4 ||
		got[1].Phase != "embed" || got[1].Plan == nil || *got[1].Plan != (EmbeddingDocument{Passages: 12, Tokens: 3400, Seconds: 2, CostUSD: 0.017, PricePerMillion: 5, Remote: true}) {
		t.Fatalf("phase changes: %+v", got)
	}
	// Within a phase the next event comes once the interval has passed.
	time.Sleep(ProgressEvery + 20*time.Millisecond)
	r.publish(index.Progress{Phase: "embed", Done: 9, Total: 12, Plan: plan})
	r.publish(index.Progress{Phase: "embed", Done: 10, Total: 12, Plan: plan})
	if got = recv(); len(got) != 1 || got[0].Done != 9 {
		t.Fatalf("after the interval: %+v", got)
	}

	// A listener that joins late is given the newest step at once.
	late := r.subscribe()
	select {
	case p := <-late.Progress():
		if p.Done != 10 || p.Phase != "embed" {
			t.Fatalf("a late listener got %+v", p)
		}
	default:
		t.Fatal("a late listener got nothing")
	}
	// A listener that does not read never holds up the run: the events it
	// has no room for are dropped.
	for i := 0; i < 10*subscriberBuffer; i++ {
		phase := "files"
		if i%2 == 1 {
			phase = "ocr"
		}
		r.publish(index.Progress{Phase: phase, Done: i})
	}
	if n := len(recv()); n != subscriberBuffer {
		t.Fatalf("a full listener holds %d events", n)
	}
	// Closing a subscription ends it and nothing else.
	sub.Close()
	r.publish(index.Progress{Phase: "maintain"})
	if n := len(recv()); n != 0 {
		t.Fatalf("a closed subscription received %d events", n)
	}
	select {
	case <-late.Progress():
	default:
	}
	r.publish(index.Progress{Phase: "ivf"})
	select {
	case p := <-late.Progress():
		_ = p
	default:
		t.Fatal("the other subscription stopped receiving")
	}
}
