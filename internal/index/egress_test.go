package index

import (
	"reflect"
	"sync"
	"testing"

	"idxr/internal/egress"
)

// batchRecorder collects the embedding lines of a run.
type batchRecorder struct {
	mu    sync.Mutex
	kinds []string
	texts []int
	toks  []int
	qs    []string
	model string
}

func (r *batchRecorder) Record(kind, model string, passages, tokens int, question string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.kinds = append(r.kinds, kind)
	r.texts = append(r.texts, passages)
	r.toks = append(r.toks, tokens)
	r.qs = append(r.qs, question)
	r.model = model
}

// Task 4.1: each batch is one line before it is sent, with its text count
// and estimate and no question; a batch rejected as too large and sent again
// in pieces is one line per attempted batch.
func TestEmbedBatchesAreRecorded(t *testing.T) {
	ix, srv := notesIndexer(t, 70)
	srv.MaxEmbedBatch = 16
	rec := &batchRecorder{}
	ix.Recorder = rec
	if sum := mustRun(t, ix); sum.EmbedError != "" || sum.Embedded != 70 {
		t.Fatalf("%+v", sum)
	}
	if !reflect.DeepEqual(rec.texts, srv.EmbedBatches()) || !reflect.DeepEqual(rec.texts, []int{32, 16, 16, 16, 16, 6}) {
		t.Fatalf("recorded %v, sent %v", rec.texts, srv.EmbedBatches())
	}
	for i, k := range rec.kinds {
		if k != egress.KindEmbed || rec.qs[i] != "" || rec.toks[i] <= 0 {
			t.Fatalf("line %d: %s %q %d", i, k, rec.qs[i], rec.toks[i])
		}
	}
	if rec.model != "nomic-embed-text" {
		t.Fatalf("model %q", rec.model)
	}
	// The estimate of a batch is the sum of its texts'.
	if rec.toks[1]*2 < rec.toks[0]-rec.toks[0]/4 {
		t.Fatalf("estimates %v", rec.toks)
	}
}

// Without a recorder nothing changes.
func TestEmbedWithoutRecorder(t *testing.T) {
	ix, _ := notesIndexer(t, 3)
	if sum := mustRun(t, ix); sum.Embedded != 3 {
		t.Fatalf("%+v", sum)
	}
}
