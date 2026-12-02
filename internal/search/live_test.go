package search_test

import (
	"context"
	"os"
	"testing"

	"idxr/internal/index"
	"idxr/internal/llm"
	"idxr/internal/search"
	"idxr/internal/settings"
	"idxr/internal/vec"
)

// TestLiveEmbeddings indexes the fixture notes with a real local embedding
// model and checks the relevance floor against it: paraphrases of a note
// must clear the floor, and questions about nothing in the corpus must not.
// It is opt-in: set IDXR_LIVE_OLLAMA=1, with an embedding model installed.
func TestLiveEmbeddings(t *testing.T) {
	if os.Getenv("IDXR_LIVE_OLLAMA") != "1" {
		t.Skip("set IDXR_LIVE_OLLAMA=1 to test against a running Ollama service")
	}
	ctx := context.Background()
	local, err := llm.NewLocal("")
	if err != nil {
		t.Fatal(err)
	}
	models, err := local.Models(ctx)
	if err != nil {
		t.Fatalf("the service did not answer: %v", err)
	}
	name, ok := llm.PickEmbedding(models, settings.DefaultEmbeddingModel)
	if !ok {
		t.Skip("no embedding model installed; run: ollama pull " + settings.DefaultEmbeddingModel)
	}
	emb := local.Embedder(name)

	rootPath, err := index.ResolveRoot("../../testdata/notes")
	if err != nil {
		t.Fatal(err)
	}
	_, file := index.Location(t.TempDir(), rootPath)
	store, err := index.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ix := &index.Indexer{Store: store, Root: root, RootPath: rootPath, Settings: settings.Default(), Embedder: emb}
	sum, err := ix.Run(ctx)
	if err != nil || sum.EmbedError != "" {
		t.Fatalf("index: %v %s", err, sum.EmbedError)
	}
	st, _ := store.Embedding()
	t.Logf("model %s, %d dimensions, %d of %d chunks embedded", st.Model, st.Dims, st.Vectors, st.Chunks)
	if st.Vectors != st.Chunks || st.Vectors == 0 {
		t.Fatalf("embedding state %+v", st)
	}

	set, err := store.Vectors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	floor := search.DefaultOptions().MinCosine
	best := func(q string) (float32, string) {
		vs, err := emb.Embed(ctx, []string{q})
		if err != nil {
			t.Fatal(err)
		}
		top, err := set.TopK(ctx, vs[0], 3, -1)
		if err != nil || len(top) == 0 {
			t.Fatalf("scan: %v", err)
		}
		hits, _ := store.HitsByID(ctx, []int64{top[0].ID})
		t.Logf("%.3f %.3f %.3f  %-28s  %q", top[0].Score, top[1].Score, top[2].Score, hits[0].Path, q)
		return top[0].Score, hits[0].Path
	}
	_ = vec.MaxDims

	// Paraphrases: no important word in common with the passage they mean.
	for q, want := range map[string]string{
		"how much money does every customer have to pay at least":   "pricing.md",
		"what happens when a release goes wrong and we must revert": "projects/deploy.md",
		"combining two result lists into one ordering":              "paper.pdf",
		"who should we ask about a yearly rebate":                   "",
	} {
		score, path := best(q)
		if score < floor {
			t.Errorf("paraphrase %q scores %.3f, below the floor %.2f", q, score, floor)
		}
		if want != "" && path != want {
			t.Errorf("paraphrase %q found %s, want %s", q, path, want)
		}
	}
	// Unrelated questions must stay below the floor.
	for _, q := range []string{
		"recipe for chocolate cake with hazelnuts",
		"who won the football world cup in 1998",
		"symptoms of a vitamin D deficiency",
		"xylophone quasar nebula",
	} {
		if score, _ := best(q); score >= floor {
			t.Errorf("unrelated question %q scores %.3f, at or above the floor %.2f", q, score, floor)
		}
	}
}
