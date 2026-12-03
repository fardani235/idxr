package index

import (
	"context"
	"errors"
	"fmt"
	"os"
	"reflect"
	"strings"
	"sync"
	"testing"

	"idxr/internal/llm"
	"idxr/internal/llm/llmtest"
)

// The retry waits are not slept in this package's tests.
func TestMain(m *testing.M) {
	llm.StubRetryWaits()
	os.Exit(m.Run())
}

// notesIndexer indexes a folder of n one-passage notes, with embeddings from
// the fake service.
func notesIndexer(t *testing.T, n int) (*Indexer, *llmtest.Server) {
	t.Helper()
	dir := t.TempDir()
	for i := 0; i < n; i++ {
		write(t, dir, fmt.Sprintf("note-%03d.md", i), note(i))
	}
	srv := llmtest.NewServer(llmtest.EmbedModel("nomic-embed-text:latest"))
	t.Cleanup(srv.Close)
	local, err := llm.NewLocal(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	ix := newIndexer(t, dir)
	ix.Embedder = local.Embedder("nomic-embed-text")
	return ix, srv
}

// Task 4.1: a batch of 32 that is too large is halved, the same passages are
// sent again, and the rest of the run keeps the smaller size.
func TestEmbedBatchIsHalvedOnTooLarge(t *testing.T) {
	ix, srv := notesIndexer(t, 70)
	srv.MaxEmbedBatch = 16
	sum := mustRun(t, ix)
	if sum.EmbedError != "" || sum.Embedded != 70 || sum.Chunks != 70 {
		t.Fatalf("%+v", sum)
	}
	if got, want := srv.EmbedBatches(), []int{32, 16, 16, 16, 16, 6}; !reflect.DeepEqual(got, want) {
		t.Fatalf("batches %v, want %v", got, want)
	}
	if c := countRows(t, ix.Store); c.Vectors != 70 {
		t.Fatalf("%+v", c)
	}

	// The passages of the rejected batch are the ones sent again, in order.
	var inputs []string
	for _, r := range srv.Requests() {
		inputs = append(inputs, r.Body)
	}
	if !strings.Contains(inputs[0], "note number 0 ") || !strings.Contains(inputs[1], "note number 0 ") ||
		!strings.Contains(inputs[0], "note number 31 ") || strings.Contains(inputs[1], "note number 16 ") ||
		!strings.Contains(inputs[2], "note number 16 ") {
		t.Fatal("the rejected passages were not fetched again from the start")
	}

	// The limit is per run: a new run starts at the maximum again.
	if maxEmbedBatch != 32 {
		t.Fatal("the largest batch is 32")
	}
}

// The batch shrinks as far as it must, never grows back, and a short last
// batch is halved from its own size.
func TestEmbedBatchShrinksToFit(t *testing.T) {
	ix, srv := notesIndexer(t, 40)
	srv.MaxEmbedBatch = 3
	sum := mustRun(t, ix)
	if sum.EmbedError != "" || sum.Embedded != 40 {
		t.Fatalf("%+v", sum)
	}
	got := srv.EmbedBatches()
	if want := []int{32, 16, 8, 4, 2}; !reflect.DeepEqual(got[:5], want) {
		t.Fatalf("batches %v", got)
	}
	total := 0
	for _, n := range got[4:] {
		if n > 2 {
			t.Fatalf("the batch grew back: %v", got)
		}
		total += n
	}
	if total != 40 {
		t.Fatalf("%d passages embedded in %v", total, got)
	}

	ix, srv = notesIndexer(t, 5)
	srv.MaxEmbedBatch = 2
	if sum := mustRun(t, ix); sum.EmbedError != "" || sum.Embedded != 5 {
		t.Fatalf("%+v", sum)
	}
	if got, want := srv.EmbedBatches(), []int{5, 2, 2, 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("batches %v, want %v", got, want)
	}
}

// Task 4.1: one passage that is too large ends embedding, with the address
// named once, and the run completes with keyword search.
func TestOnePassageTooLargeEndsEmbedding(t *testing.T) {
	ix, srv := notesIndexer(t, 40)
	srv.MaxEmbedBatch = -1
	sum := mustRun(t, ix)
	if got, want := srv.EmbedBatches(), []int{32, 16, 8, 4, 2, 1}; !reflect.DeepEqual(got, want) {
		t.Fatalf("batches %v, want %v", got, want)
	}
	if strings.Count(sum.EmbedError, srv.URL) != 1 || !strings.Contains(sum.EmbedError, "HTTP 413") || strings.Contains(sum.EmbedError, "attempts") {
		t.Fatalf("%q", sum.EmbedError)
	}
	if sum.Embedded != 0 || sum.Files != 40 || sum.Chunks != 40 || sum.Cancelled {
		t.Fatalf("%+v", sum)
	}
	if c := countRows(t, ix.Store); c.Vectors != 0 || c.Chunks != 40 || c.FTS != 40 {
		t.Fatalf("%+v", c)
	}

	// The backend is fixed: the next run embeds everything, from 32 again.
	srv.Set(func(s *llmtest.Server) { s.MaxEmbedBatch = 0 })
	if sum = mustRun(t, ix); sum.EmbedError != "" || sum.Embedded != 40 {
		t.Fatalf("%+v", sum)
	}
	if got := srv.EmbedBatches(); !reflect.DeepEqual(got[6:], []int{32, 8}) {
		t.Fatalf("batches %v", got)
	}
}

// countingEmbedder answers with what answer returns and counts the batches.
type countingEmbedder struct {
	llmtest.Embedder
	mu      sync.Mutex
	batches []int
	answer  func(call int, texts []string) ([][]float32, error)
}

func (e *countingEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.batches = append(e.batches, len(texts))
	return e.answer(len(e.batches), texts)
}

func embedAll(texts []string) [][]float32 {
	out := make([][]float32, len(texts))
	for i, t := range texts {
		out[i] = llmtest.Embed(t)
	}
	return out
}

// Task 4.1: a wrong count and a wrong dimension are not size problems. They
// end embedding at once and the batch is not halved. So does any failure
// that is not classified as too large.
func TestOnlyTooLargeShrinksTheBatch(t *testing.T) {
	cases := map[string]struct {
		answer func(call int, texts []string) ([][]float32, error)
		calls  []int
		reason string
	}{
		"a wrong count": {
			answer: func(_ int, texts []string) ([][]float32, error) { return embedAll(texts[1:]), nil },
			calls:  []int{32}, reason: "31 embeddings for 32 texts",
		},
		"a wrong dimension": {
			answer: func(call int, texts []string) ([][]float32, error) {
				out := embedAll(texts)
				if call == 2 {
					out[0] = out[0][:8]
				}
				return out, nil
			},
			calls: []int{32, 8}, reason: "",
		},
		"a permanent failure": {
			answer: func(int, []string) ([][]float32, error) {
				return nil, &llm.Error{Class: llm.Permanent, Status: 400, Err: errors.New("the backend answered HTTP 400: request too large")}
			},
			calls: []int{32}, reason: "HTTP 400",
		},
		"a transient failure": {
			answer: func(int, []string) ([][]float32, error) {
				return nil, &llm.Error{Class: llm.Transient, Status: 500, Attempts: 4, Err: errors.New("the backend answered HTTP 500")}
			},
			calls: []int{32}, reason: "after 4 attempts: the backend answered HTTP 500",
		},
		"an unclassified failure": {
			answer: func(int, []string) ([][]float32, error) { return nil, errors.New("payload too large") },
			calls:  []int{32}, reason: "payload too large",
		},
		"too large, wrapped": {
			answer: func(call int, texts []string) ([][]float32, error) {
				if len(texts) > 10 {
					return nil, fmt.Errorf("embedding: %w", &llm.Error{Class: llm.TooLarge, Status: 413, Err: errors.New("too large")})
				}
				return embedAll(texts), nil
			},
			calls: []int{32, 16, 8, 8, 8, 8, 8}, reason: "",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			for i := 0; i < 40; i++ {
				write(t, dir, fmt.Sprintf("note-%03d.md", i), note(i))
			}
			ix := newIndexer(t, dir)
			emb := &countingEmbedder{answer: c.answer}
			ix.Embedder = emb
			sum := mustRun(t, ix)
			if !reflect.DeepEqual(emb.batches, c.calls) {
				t.Fatalf("batches %v, want %v", emb.batches, c.calls)
			}
			if name == "too large, wrapped" {
				if sum.EmbedError != "" || sum.Embedded != 40 {
					t.Fatalf("%+v", sum)
				}
				return
			}
			if sum.EmbedError == "" || !strings.Contains(sum.EmbedError, c.reason) || strings.Count(sum.EmbedError, "http://fake.invalid") != 1 {
				t.Fatalf("%q", sum.EmbedError)
			}
			if sum.Chunks != 40 {
				t.Fatalf("%+v", sum)
			}
		})
	}
}

// Task 5.1: an embedding failure that was retried says how often, with the
// address once; a failure that passed leaves no warning.
func TestEmbeddingRetriesInTheSummary(t *testing.T) {
	ix, srv := notesIndexer(t, 40)

	// Two failures, then the service recovers: nothing is reported.
	srv.Fail("/api/embed", 2, 500, "")
	sum := mustRun(t, ix)
	if sum.EmbedError != "" || sum.Warning != "" || sum.Embedded != 40 {
		t.Fatalf("%+v", sum)
	}
	if got, want := srv.EmbedBatches(), []int{32, 32, 32, 8}; !reflect.DeepEqual(got, want) {
		t.Fatalf("batches %v, want %v", got, want)
	}

	// The service stays down: one final failure for the run.
	ix, srv = notesIndexer(t, 40)
	srv.Fail("/api/embed", -1, 503, "")
	sum = mustRun(t, ix)
	want := "embedding backend " + srv.URL + " failed: after 4 attempts: the backend answered HTTP 503: injected failure 503"
	if sum.EmbedError != want {
		t.Fatalf("%q\nwant %q", sum.EmbedError, want)
	}
	if got := srv.Count("/api/embed"); got != 4 || sum.Embedded != 0 || sum.Chunks != 40 {
		t.Fatalf("%d requests, %+v", got, sum)
	}

	// A server delay that is too long is named, and nothing is waited for.
	ix, srv = notesIndexer(t, 3)
	srv.Fail("/api/embed", -1, 429, "600")
	sum = mustRun(t, ix)
	if srv.Count("/api/embed") != 1 || !strings.Contains(sum.EmbedError, "the server asked to wait 600 seconds") {
		t.Fatalf("%d requests: %q", srv.Count("/api/embed"), sum.EmbedError)
	}
}

// A cancel while a batch is being shrunk stops the run as a cancellation,
// not as an embedding failure.
func TestCancelDuringShrink(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 40; i++ {
		write(t, dir, fmt.Sprintf("note-%03d.md", i), note(i))
	}
	ix := newIndexer(t, dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	emb := &countingEmbedder{}
	emb.answer = func(call int, texts []string) ([][]float32, error) {
		if call == 3 {
			cancel()
			return nil, context.Canceled
		}
		return nil, &llm.Error{Class: llm.TooLarge, Status: 413, Err: errors.New("too large")}
	}
	ix.Embedder = emb
	sum, err := ix.Run(ctx)
	if !errors.Is(err, context.Canceled) || !sum.Cancelled || sum.EmbedError != "" || !reflect.DeepEqual(emb.batches, []int{32, 16, 8}) {
		t.Fatalf("%v %+v after %v", err, sum, emb.batches)
	}
}
