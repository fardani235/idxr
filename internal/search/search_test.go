package search

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/index"
	"idxr/internal/llm/llmtest"
	"idxr/internal/settings"
	"idxr/internal/vecindex"
)

type corpus struct {
	dir   string
	store *index.Store
	ix    *index.Indexer
}

func newCorpus(t testing.TB, files map[string]string) *corpus {
	t.Helper()
	dir := t.TempDir()
	c := &corpus{dir: dir}
	for rel, content := range files {
		c.write(t, rel, content)
	}
	rootPath, err := index.ResolveRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, file := index.Location(t.TempDir(), rootPath)
	c.store, err = index.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.store.Close() })
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	c.ix = &index.Indexer{Store: c.store, Root: root, RootPath: rootPath, Settings: settings.Default()}
	return c
}

func (c *corpus) write(t testing.TB, rel, content string) {
	t.Helper()
	p := filepath.Join(c.dir, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func (c *corpus) index(t *testing.T) index.Summary {
	t.Helper()
	sum, err := c.ix.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return sum
}

func hitPaths(r Result) []string {
	var out []string
	for _, h := range r.Hits {
		out = append(out, h.Path)
	}
	return out
}

var notes = map[string]string{
	"pricing.md":  "# Pricing\n\nWe decided on usage tiers with a floor. Every account pays a minimum of twenty dollars a month.\n",
	"deploy.md":   "# Deploy\n\nRollback is a redeploy of the previous image tag. The word pricing appears once here.\n",
	"garden.md":   "# Garden\n\nTomatoes need six hours of sun and regular watering through the summer months.\n",
	"syntax.md":   "# Syntax\n\nNotes that mention AND, OR, NOT and NEAR as plain words, plus text:colon and star* forms.\n",
	"recipes.md":  "# Recipes\n\nSourdough needs a long cold ferment overnight. Usage of a floor of rye flour helps tiers rise.\n",
	"invoices.md": "# Invoices\n\nWhat we charge each customer is the money owed for the month, as billed by finance.\n",
}

// Task 4.1: a single term, a quoted phrase, a mixed query, and no match.
func TestBuildMatch(t *testing.T) {
	cases := []struct {
		in, want string
		ok       bool
	}{
		{"pricing", `"pricing"`, true},
		{`"usage tiers"`, `"usage tiers"`, true},
		{`"usage tiers" floor pricing`, `"usage tiers" OR "floor" OR "pricing"`, true},
		{"what did I decide about pricing in Q3", `"decide" OR "pricing" OR "Q3"`, true},
		{"Pricing pricing PRICING", `"Pricing"`, true},
		{"what is the", `"what" OR "is" OR "the"`, true},
		{`"the who" band`, `"the who" OR "band"`, true},
		{`unbalanced "quote here`, `"unbalanced" OR "quote" OR "here"`, true},
		{"", "", false},
		{`  "" ?!* -- `, "", false},
		// Query syntax typed by the user arrives as plain words.
		{`pricing AND NOT floor`, `"pricing" OR "floor"`, true},
		{`text:pricing* NEAR(a b) ^x {col}: -y`, `"text" OR "pricing" OR "NEAR" OR "b" OR "x" OR "col" OR "y"`, true},
		{`a"b""c`, `"b" OR "c"`, true},
		{"naïve café", `"naïve" OR "café"`, true},
	}
	for _, c := range cases {
		got, ok := BuildMatch(c.in)
		if got != c.want || ok != c.ok {
			t.Errorf("BuildMatch(%q) = %q, %v; want %q, %v", c.in, got, ok, c.want, c.ok)
		}
	}
	long, ok := BuildMatch(strings.Repeat("word", 5000) + " " + strings.Repeat("x y z ", 5000))
	if !ok || len(long) > maxTerms*(maxTermLen+8) {
		t.Fatalf("long query not bounded: %d bytes", len(long))
	}
}

func TestKeywordSearch(t *testing.T) {
	c := newCorpus(t, notes)
	c.index(t)
	e := &Engine{Store: c.store, Options: DefaultOptions()}
	ctx := context.Background()

	// Single term: the note about pricing outranks the note that mentions
	// it once in passing.
	r, err := e.Search(ctx, "pricing")
	if err != nil {
		t.Fatal(err)
	}
	if got := hitPaths(r); len(got) != 2 || got[0] != "pricing.md" || got[1] != "deploy.md" {
		t.Fatalf("single term: %v", got)
	}
	if r.Mode != ModeKeyword || !r.Hits[0].InKeyword || r.Hits[0].InVector {
		t.Fatalf("mode %v hit %+v", r.Mode, r.Hits[0])
	}

	// Quoted phrase: the words must be adjacent and in order. recipes.md
	// holds both words apart, so it does not match.
	r, _ = e.Search(ctx, `"usage tiers"`)
	if got := hitPaths(r); len(got) != 1 || got[0] != "pricing.md" {
		t.Fatalf("phrase: %v", got)
	}
	r, _ = e.Search(ctx, `"tiers usage"`)
	if len(r.Hits) != 0 {
		t.Fatalf("reversed phrase matched: %v", hitPaths(r))
	}

	// Mixed: phrase and term both contribute.
	r, _ = e.Search(ctx, `"usage tiers" tomatoes`)
	got := hitPaths(r)
	if len(got) != 2 || !contains(got, "pricing.md") || !contains(got, "garden.md") {
		t.Fatalf("mixed: %v", got)
	}

	// Task 4.5: no match returns nothing, not the closest chunk.
	for _, q := range []string{"xylophone quasar", "zzzz", "", "?!"} {
		r, err = e.Search(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		if len(r.Hits) != 0 {
			t.Fatalf("nonsense query %q returned %v", q, hitPaths(r))
		}
	}

	// Hostile input is data: none of these may fail or act as an operator.
	for _, q := range []string{
		`pricing NOT floor`, `"`, `""`, `"""`, `a" OR "b`, `text: pricing`, `pricing*`, `NEAR(pricing floor, 2)`,
		`'; DROP TABLE chunks; --`, `{text path}: pricing`, "pricing\x00floor", `^pricing`, `(((`, `"unterminated`,
		`- pricing`, `pricing AND`, `OR`, `*`, `\`,
	} {
		if _, err := e.Search(ctx, q); err != nil {
			t.Fatalf("query %q failed: %v", q, err)
		}
	}
	r, _ = e.Search(ctx, `pricing NOT floor`)
	if !contains(hitPaths(r), "pricing.md") {
		t.Fatalf("NOT acted as an operator: %v", hitPaths(r))
	}
	if _, chunks, _ := c.store.Counts(); chunks != len(notes) {
		t.Fatalf("chunk count changed to %d", chunks)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Task 4.4: reciprocal rank fusion.
func TestFuse(t *testing.T) {
	h := func(id int64) index.Hit { return index.Hit{ChunkID: id} }
	keyword := []index.Hit{h(1), h(2), h(3)}
	vector := []index.Hit{h(4), h(2), h(5)}
	got := Fuse(keyword, vector, 60)
	if len(got) != 5 {
		t.Fatalf("got %d results", len(got))
	}
	// Chunk 2 is second in both lists and still outranks both list leaders.
	if got[0].ChunkID != 2 || !got[0].InKeyword || !got[0].InVector {
		t.Fatalf("first = %+v", got[0])
	}
	want := 2.0 / 62
	if d := got[0].Score - want; d > 1e-12 || d < -1e-12 {
		t.Fatalf("score %g, want %g", got[0].Score, want)
	}
	// A chunk only in the vector list still appears.
	found := false
	for _, g := range got {
		if g.ChunkID == 5 {
			found = g.InVector && !g.InKeyword
		}
	}
	if !found {
		t.Fatal("vector-only chunk missing")
	}
	// Equal scores keep keyword order first: stable and deterministic.
	if got[1].ChunkID != 1 || got[2].ChunkID != 4 {
		t.Fatalf("order %v %v", got[1].ChunkID, got[2].ChunkID)
	}
	if len(Fuse(nil, nil, 60)) != 0 {
		t.Fatal("empty input produced results")
	}
}

// Hybrid: an exact term in one note and a paraphrase in another both appear.
func TestHybridFindsExactAndParaphrase(t *testing.T) {
	c := newCorpus(t, notes)
	emb := &llmtest.Embedder{Name: "nomic-embed-text"}
	c.ix.Embedder = emb
	sum := c.index(t)
	if sum.Embedded != len(notes) || sum.EmbedError != "" {
		t.Fatalf("summary %+v", sum)
	}
	// Scenario: the index metadata names the model.
	if m, _ := c.store.Meta(index.MetaEmbeddingModel); m != "nomic-embed-text" {
		t.Fatalf("recorded model %q", m)
	}
	if d, _ := c.store.Meta(index.MetaEmbeddingDims); d != fmt.Sprint(llmtest.Dims) {
		t.Fatalf("recorded dims %q", d)
	}

	e := &Engine{Store: c.store, Embedder: emb, Options: DefaultOptions()}
	// "sourdough" is an exact term in recipes.md; "what does it cost" is a
	// paraphrase of pricing.md and invoices.md, which share no word with it.
	r, err := e.Search(context.Background(), "sourdough and what does it cost")
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeHybrid || r.Notice != "" {
		t.Fatalf("mode %v notice %q", r.Mode, r.Notice)
	}
	got := hitPaths(r)
	if !contains(got, "recipes.md") || !contains(got, "pricing.md") || !contains(got, "invoices.md") {
		t.Fatalf("merged list %v", got)
	}
	for _, h := range r.Hits {
		switch h.Path {
		case "invoices.md":
			if h.InKeyword || !h.InVector {
				t.Fatalf("invoices.md should be a vector-only match: %+v", h)
			}
		case "garden.md":
			t.Fatal("an unrelated note cleared the relevance floor")
		}
	}

	// Task 4.5 for vectors: a query with no shared term and no shared
	// meaning returns nothing, not the nearest vector.
	r, _ = e.Search(context.Background(), "xylophone quasar nebula")
	if len(r.Hits) != 0 {
		t.Fatalf("nonsense query returned %v", hitPaths(r))
	}

	// Unchanged files are not re-embedded on the next run.
	calls, _ := emb.Counts()
	sum = c.index(t)
	if after, _ := emb.Counts(); after != calls || sum.Embedded != 0 {
		t.Fatalf("second run embedded again: %d calls, %+v", after-calls, sum)
	}
}

// Task 4.3: a model change makes meaning-based search unavailable and the
// message names the recorded model; re-indexing re-embeds.
func TestEmbeddingModelChange(t *testing.T) {
	c := newCorpus(t, notes)
	old := &llmtest.Embedder{Name: "nomic-embed-text"}
	c.ix.Embedder = old
	c.index(t)

	changed := &llmtest.Embedder{Name: "mxbai-embed-large"}
	usable, why, err := VectorState(c.store, changed)
	if err != nil || usable {
		t.Fatalf("usable=%v err=%v", usable, err)
	}
	if !strings.Contains(why, "nomic-embed-text") || !strings.Contains(why, "mxbai-embed-large") || !strings.Contains(why, "unavailable") {
		t.Fatalf("message %q", why)
	}
	e := &Engine{Store: c.store, Embedder: changed, Options: DefaultOptions()}
	r, err := e.Search(context.Background(), "what does it cost")
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeKeyword || r.Notice != why {
		t.Fatalf("mode %v notice %q", r.Mode, r.Notice)
	}
	if calls, _ := changed.Counts(); calls != 0 {
		t.Fatal("the new model was queried against the old vectors")
	}
	// The notice is given once.
	r, _ = e.Search(context.Background(), "pricing")
	if r.Notice != "" || len(r.Hits) == 0 {
		t.Fatalf("second search: notice %q hits %d", r.Notice, len(r.Hits))
	}

	// Re-index with the new model: every chunk is re-embedded.
	c.ix.Embedder = changed
	sum := c.index(t)
	if sum.Embedded != len(notes) {
		t.Fatalf("re-embed %+v", sum)
	}
	if m, _ := c.store.Meta(index.MetaEmbeddingModel); m != "mxbai-embed-large" {
		t.Fatalf("recorded model %q", m)
	}
	e.Invalidate()
	r, _ = e.Search(context.Background(), "what does it cost")
	if r.Mode != ModeHybrid || !contains(hitPaths(r), "invoices.md") {
		t.Fatalf("after re-embed: mode %v hits %v", r.Mode, hitPaths(r))
	}

	// The same model name on another backend is a different model.
	other := &llmtest.Embedder{Name: "mxbai-embed-large", Kind: "remote"}
	if usable, _, _ := VectorState(c.store, other); usable {
		t.Fatal("vectors from another backend were accepted")
	}
}

// Task 5.4: the backend fails part way through indexing; the run completes,
// reports the address once, and search degrades to keyword.
func TestEmbeddingFailureDegradesToKeyword(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < 80; i++ {
		files[fmt.Sprintf("n%02d.md", i)] = fmt.Sprintf("# Note %d\n\nPricing note number %d with enough letters to be indexed.\n", i, i)
	}
	c := newCorpus(t, files)
	emb := &llmtest.Embedder{Addr: "http://127.0.0.1:11434", FailAfter: 1}
	c.ix.Embedder = emb
	sum, err := c.ix.Run(context.Background())
	if err != nil {
		t.Fatalf("the run must complete: %v", err)
	}
	if sum.Chunks != 80 || sum.Embedded != 32 {
		t.Fatalf("summary %+v", sum)
	}
	if strings.Count(sum.EmbedError, "http://127.0.0.1:11434") != 1 || !strings.Contains(sum.EmbedError, "connection refused") {
		t.Fatalf("embed error %q", sum.EmbedError)
	}
	if calls, _ := emb.Counts(); calls != 2 {
		t.Fatalf("backend called %d times after failing; want one failed call", calls)
	}

	// At question time the dead backend is reported once and then left alone.
	e := &Engine{Store: c.store, Embedder: emb, Options: DefaultOptions()}
	var notices []string
	for i := 0; i < 3; i++ {
		r, err := e.Search(context.Background(), "pricing")
		if err != nil {
			t.Fatal(err)
		}
		if r.Mode != ModeKeyword || len(r.Hits) == 0 {
			t.Fatalf("search %d: mode %v, %d hits", i, r.Mode, len(r.Hits))
		}
		if r.Notice != "" {
			notices = append(notices, r.Notice)
		}
	}
	if len(notices) != 1 || !strings.Contains(notices[0], "http://127.0.0.1:11434") {
		t.Fatalf("notices %q", notices)
	}
	if calls, _ := emb.Counts(); calls != 3 {
		t.Fatalf("backend called %d times; want no retries after the failure", calls)
	}
}

// A backend that returns malformed vectors is treated as a failure.
type badEmbedder struct {
	llmtest.Embedder
	out func(n int) [][]float32
}

func (b *badEmbedder) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return b.out(len(texts)), nil
}

func TestMalformedEmbeddingsAreRejected(t *testing.T) {
	nan := float32(0)
	nan = nan / nan
	for name, out := range map[string]func(n int) [][]float32{
		"wrong count": func(n int) [][]float32 { return make([][]float32, n-1) },
		"empty":       func(n int) [][]float32 { return make([][]float32, n) },
		"ragged": func(n int) [][]float32 {
			v := make([][]float32, n)
			for i := range v {
				v[i] = make([]float32, 3+i%2)
			}
			return v
		},
		"nan": func(n int) [][]float32 {
			v := make([][]float32, n)
			for i := range v {
				v[i] = []float32{1, nan}
			}
			return v
		},
		"huge": func(n int) [][]float32 {
			v := make([][]float32, n)
			for i := range v {
				v[i] = make([]float32, 100000)
			}
			return v
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newCorpus(t, notes)
			c.ix.Embedder = &badEmbedder{out: out}
			sum := c.index(t)
			if sum.EmbedError == "" || sum.Embedded != 0 {
				t.Fatalf("summary %+v", sum)
			}
			if st, _ := c.store.Embedding(); st.Vectors != 0 {
				t.Fatalf("%d malformed vectors stored", st.Vectors)
			}
		})
	}
}

// vector-search-at-scale 2.2, 3.2: hybrid search gives the same hits whether
// the vectors are scanned in memory, scanned from disk, or found through the
// approximate index, and the engine opens the index that fits the corpus
// again after Invalidate.
func TestHybridIsTheSameThroughEveryIndex(t *testing.T) {
	c := newCorpus(t, notes)
	emb := &llmtest.Embedder{Name: "nomic-embed-text"}
	c.ix.Embedder = emb
	c.index(t)
	e := &Engine{Store: c.store, Embedder: emb, Options: DefaultOptions()}
	questions := []string{"sourdough and what does it cost", "how do we roll back a release", "what is the minimum we charge", "zeppelin"}
	search := func() [][]Hit {
		t.Helper()
		var out [][]Hit
		for _, q := range questions {
			r, err := e.Search(context.Background(), q)
			if err != nil || r.Mode != ModeHybrid || r.Notice != "" {
				t.Fatalf("%q: mode %v, notice %q, %v", q, r.Mode, r.Notice, err)
			}
			out = append(out, r.Hits)
		}
		return out
	}
	if e.VectorIndex() != "" {
		t.Fatal("the index was opened before a question")
	}
	want := search()
	if e.VectorIndex() != vecindex.Memory {
		t.Fatalf("a small corpus uses %q", e.VectorIndex())
	}

	// The engine keeps the index it opened until it is told the index changed.
	t.Cleanup(index.SetVectorLimitsForTest(index.VectorLimits{MemoryMax: 1, ExactMax: 1000, Page: 2}))
	if search(); e.VectorIndex() != vecindex.Memory {
		t.Fatal("the index was opened again without Invalidate")
	}
	e.Invalidate()
	if e.VectorIndex() != "" {
		t.Fatal("Invalidate kept the index")
	}
	if got := search(); e.VectorIndex() != vecindex.Exact || !reflect.DeepEqual(got, want) {
		t.Fatalf("the scan from disk (%s) differs:\n%v\n%v", e.VectorIndex(), got, want)
	}

	// Above the second size the next run builds the approximate index.
	t.Cleanup(index.SetVectorLimitsForTest(index.VectorLimits{MemoryMax: 1, ExactMax: 2}))
	e.Invalidate()
	if search(); e.VectorIndex() != vecindex.Exact {
		t.Fatalf("without an approximate index: %q", e.VectorIndex())
	}
	if sum := c.index(t); sum.VectorIndex != index.VectorKindIVF || sum.VectorBuild <= 0 {
		t.Fatalf("the run built nothing: %+v", sum)
	}
	e.Invalidate()
	if got := search(); e.VectorIndex() != vecindex.IVF || !reflect.DeepEqual(got, want) {
		t.Fatalf("the approximate index (%s) differs:\n%v\n%v", e.VectorIndex(), got, want)
	}
}

// vector-search-at-scale 2.2: a vector index that cannot be opened, or
// cannot be read, turns meaning-based search off for the run with one
// notice, as a failing backend does. Keyword search still answers.
func TestFailingVectorIndexDegradesToKeyword(t *testing.T) {
	for name, limits := range map[string]index.VectorLimits{
		"the open fails":    {},                             // memory: the vectors are loaded by the open
		"the ranking fails": {MemoryMax: 1, ExactMax: 1000}, // disk: they are read by the query
	} {
		t.Run(name, func(t *testing.T) {
			t.Cleanup(index.SetVectorLimitsForTest(limits))
			c := newCorpus(t, notes)
			emb := &llmtest.Embedder{Name: "nomic-embed-text", Addr: "http://127.0.0.1:11434"}
			c.ix.Embedder = emb
			c.index(t)
			e := &Engine{Store: c.store, Embedder: emb, Options: DefaultOptions()}
			if r, err := e.Search(context.Background(), "what does it cost"); err != nil || r.Mode != ModeHybrid {
				t.Fatalf("before: %v %v", r.Mode, err)
			}
			e.Invalidate()

			// The vectors can be counted and no longer read.
			db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(c.store.Path()))
			if err != nil {
				t.Fatal(err)
			}
			defer db.Close()
			if _, err := db.Exec(`ALTER TABLE vectors RENAME COLUMN blob TO gone`); err != nil {
				t.Fatal(err)
			}

			r, err := e.Search(context.Background(), "sourdough and what does it cost")
			if err != nil {
				t.Fatalf("the failure was returned, not reported: %v", err)
			}
			if r.Mode != ModeKeyword || !contains(hitPaths(r), "recipes.md") {
				t.Fatalf("mode %v, hits %v", r.Mode, hitPaths(r))
			}
			if !strings.HasPrefix(r.Notice, "The vector index failed (") ||
				!strings.HasSuffix(r.Notice, "). Using keyword search for the rest of this run.") || strings.ContainsAny(r.Notice, "\n\x1b") {
				t.Fatalf("notice %q", r.Notice)
			}
			// Later questions do not try again, and are not told again.
			calls, _ := emb.Counts()
			r, err = e.Search(context.Background(), "sourdough")
			if after, _ := emb.Counts(); err != nil || r.Notice != "" || r.Mode != ModeKeyword || after != calls {
				t.Fatalf("second question: notice %q, mode %v, %d embedding calls, %v", r.Notice, r.Mode, after-calls, err)
			}
			// An interrupted question is an interruption, not a failed index.
			if _, err := db.Exec(`ALTER TABLE vectors RENAME COLUMN gone TO blob`); err != nil {
				t.Fatal(err)
			}
			e.Invalidate()
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			if _, err := e.Search(ctx, "sourdough"); !errors.Is(err, context.Canceled) {
				t.Fatalf("a cancelled question: %v", err)
			}
			if r, err := e.Search(context.Background(), "what does it cost"); err != nil || r.Mode != ModeHybrid || r.Notice != "" {
				t.Fatalf("after the index was repaired: %v %q %v", r.Mode, r.Notice, err)
			}
		})
	}
}
