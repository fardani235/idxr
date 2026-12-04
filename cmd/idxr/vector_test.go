package main

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// vector-search-at-scale 4.1: the index document names the vector index a
// question uses, its estimated memory, and the build time of the approximate
// index; the run says the same on standard error; ask and the doctor use and
// name the same index. The sizes are lowered so a folder of a few notes
// crosses them.
func TestIndexDocumentNamesTheVectorIndex(t *testing.T) {
	d := newDesk(t)
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text"))
	defer srv.Close()
	srv.Answer = func([]llmtest.ChatMessage) []string { return []string{"Tiers with a floor [1].\n"} }
	d.configure(hybridLocal(srv))

	// A small corpus: the exact scan in memory, and no build.
	r := d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ := document(t, r.stdout)
	if doc["vector_index"] != "memory" || doc["vector_index_bytes"] != float64(2*(llmtest.Dims+16)) || doc["vector_build_ms"] != 0.0 {
		t.Fatalf("a small corpus: %v %v %v", doc["vector_index"], doc["vector_index_bytes"], doc["vector_build_ms"])
	}
	if !strings.Contains(r.stderr, "idxr: vector index: exact scan in memory, about 544 bytes of memory a question\n") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	// A run that changed nothing says nothing about it, and reports the same.
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	if doc, _ := document(t, r.stdout); doc["vector_index"] != "memory" || strings.Contains(r.stderr, "vector index") {
		t.Fatalf("an unchanged run: %v\n%s", doc["vector_index"], r.stderr)
	}

	// Above the first size: the exact scan from disk, and still no build.
	t.Cleanup(index.SetVectorLimitsForTest(index.VectorLimits{MemoryMax: 1, ExactMax: 1000, Page: 2}))
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if doc["vector_index"] != "exact" || doc["vector_index_bytes"].(float64) <= 0 || doc["vector_build_ms"] != 0.0 || doc["warning"] != "" {
		t.Fatalf("a larger corpus: %v", doc)
	}
	ask := d.run("ask", "--json", "what does it cost")
	wantStatus(t, ask, exitOK)
	fromDisk, _ := document(t, ask.stdout)
	if fromDisk["mode"] != "hybrid" || len(fromDisk["warnings"].([]any)) != 0 {
		t.Fatalf("ask with the scan from disk: %v", fromDisk)
	}

	// Above the second size: the run builds the approximate index.
	t.Cleanup(index.SetVectorLimitsForTest(index.VectorLimits{MemoryMax: 1, ExactMax: 2}))
	for i := 0; i < 70; i++ {
		d.write(d.notes, fmt.Sprintf("more-n%02d.md", i), fmt.Sprintf("# Harbour %d\n\nThe keeper of lighthouse number %d logs every ship that passes the harbour wall.\n", i, i))
	}
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if doc["vector_index"] != "ivf" || doc["vector_index_bytes"].(float64) <= 0 || doc["vector_build_ms"].(float64) < 1 || doc["warning"] != "" {
		t.Fatalf("the largest corpus: %v %v %v %q", doc["vector_index"], doc["vector_index_bytes"], doc["vector_build_ms"], doc["warning"])
	}
	if !strings.Contains(r.stderr, "idxr: vector index: approximate index of 64 lists, built in ") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
	// The same question finds the same passages through the approximate index.
	ask = d.run("ask", "--json", "what does it cost")
	wantStatus(t, ask, exitOK)
	approx, _ := document(t, ask.stdout)
	if approx["mode"] != "hybrid" || len(approx["warnings"].([]any)) != 0 || fmt.Sprint(approx["citations"]) != fmt.Sprint(fromDisk["citations"]) {
		t.Fatalf("ask with the approximate index:\n%v\n%v", approx, fromDisk)
	}
	// The doctor names it.
	doctor := d.run("doctor")
	if !strings.Contains(doctor.stdout, "vector index: approximate (ivf), 64 lists, 16 probes, about ") ||
		!strings.Contains(doctor.stdout, "built less than a minute ago in ") {
		t.Fatalf("the doctor:\n%s", doctor.stdout)
	}

	// A few more notes are added to the lists; nothing is built.
	d.write(d.notes, "more-extra.md", "# Extra\n\nOne more note about the price of lighthouse oil and what it costs.\n")
	r = d.run("index", "--json")
	wantStatus(t, r, exitOK)
	doc, _ = document(t, r.stdout)
	if doc["vector_index"] != "ivf" || doc["vector_build_ms"] != 0.0 {
		t.Fatalf("a small addition: %v %v", doc["vector_index"], doc["vector_build_ms"])
	}
	if !strings.Contains(r.stderr, "idxr: vector index: approximate index of 64 lists, 1 vector added, about ") {
		t.Fatalf("standard error:\n%s", r.stderr)
	}
}

func TestBuildMillis(t *testing.T) {
	for d, want := range map[int64]int64{0: 0, -5: 0, 1: 1, 999_999: 1, 1_000_000: 1, 1_500_000: 1, 2_000_000: 2, 61_000_000_000: 61_000} {
		if got := buildMillis(time.Duration(d)); got != want {
			t.Errorf("%d ns: %d ms, want %d", d, got, want)
		}
	}
}
