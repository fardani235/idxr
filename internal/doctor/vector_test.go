package doctor

import (
	"context"
	"strings"
	"testing"
	"time"

	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
)

// vector-search-at-scale 4.1: the index check names the vector index a
// question would use and the memory it needs, and for the approximate index
// its lists, its probes, and when and how long it was built. It reads the
// index and writes nothing.
func TestIndexCheckNamesTheVectorIndex(t *testing.T) {
	srv := llmtest.NewServer(llmtest.ChatModel("qwen-test", 10), llmtest.EmbedModel("nomic-embed-text:latest"))
	defer srv.Close()

	// Keyword search: no embeddings, so nothing is said about vectors.
	b := newBench(t)
	b.build(b.configure(nil))
	if c := want(t, b.run(), CheckIndex, OK, "2 files, 2 passages", ""); strings.Contains(c.Detail, "vector") {
		t.Fatalf("an index without embeddings: %q", c.Detail)
	}

	b = newBench(t)
	cfg := b.configure(hybrid(srv))
	b.build(cfg)
	want(t, b.run(), CheckIndex, OK, "2 files, 2 passages, english tokenizer; vector index: exact scan in memory, about 544 bytes of memory a question", "")

	t.Cleanup(index.SetVectorLimitsForTest(index.VectorLimits{MemoryMax: 1, ExactMax: 1000}))
	c := want(t, b.run(), CheckIndex, OK, "; vector index: exact scan from disk, about ", "")
	if strings.Contains(c.Detail, "approximate") {
		t.Fatalf("below the second size: %q", c.Detail)
	}

	// Above the second size without an approximate index: the exact scan
	// answers, and the detail says what the next run does.
	t.Cleanup(index.SetVectorLimitsForTest(index.VectorLimits{MemoryMax: 1, ExactMax: 1}))
	want(t, b.run(), CheckIndex, OK,
		"; vector index: exact scan from disk, about "+index.FormatBytes(int64(1024*llmtest.Dims*index.DefaultVectorLimits().Workers))+
			" of memory a question; the approximate index is missing or out of date, and the next idxr index builds it", "")

	// The next run builds it, and the doctor names it.
	b.build(cfg)
	before := tree(t, b.base)
	opts := b.options()
	opts.Now = func() time.Time { return time.Now().Add(3 * time.Hour) }
	c = want(t, Run(context.Background(), opts), CheckIndex, OK,
		"; vector index: approximate (ivf), 2 lists, 2 probes, about ", "")
	if !strings.Contains(c.Detail, " of memory a question, built 3 hours ago in ") {
		t.Fatalf("the build is not described: %q", c.Detail)
	}
	if after := tree(t, b.base); after != before {
		t.Fatalf("the doctor changed something:\n%s\n---\n%s", before, after)
	}

	// A build time the file cannot be believed about is not shown as an age.
	opts.Now = func() time.Time { return time.Now().Add(-time.Hour) }
	want(t, Run(context.Background(), opts), CheckIndex, OK, "built at an unknown time", "")
}

func TestAge(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Second:               "at an unknown time",
		200 * 365 * 24 * time.Hour: "at an unknown time",
		0:                          "less than a minute ago",
		59 * time.Second:           "less than a minute ago",
		time.Minute:                "1 minute ago",
		59 * time.Minute:           "59 minutes ago",
		time.Hour:                  "1 hour ago",
		47 * time.Hour:             "47 hours ago",
		48 * time.Hour:             "2 days ago",
		400 * 24 * time.Hour:       "400 days ago",
	} {
		if got := age(d); got != want {
			t.Errorf("%s: %q, want %q", d, got, want)
		}
	}
	for d, want := range map[time.Duration]string{
		1500 * time.Microsecond: "2ms", 1234 * time.Millisecond: "1.2s", 61500 * time.Millisecond: "1m2s",
	} {
		if got := roundDuration(d); got != want {
			t.Errorf("%s: %q, want %q", d, got, want)
		}
	}
}
