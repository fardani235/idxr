package search

import (
	"context"
	"fmt"
	"math"
	"reflect"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"
)

// scripted is an embedding backend whose vectors are written by the test: a
// text gets the vector of the first key it contains, and the zero direction
// otherwise. It records what it was asked to embed.
type scripted struct {
	name    string
	vectors map[string][]float32
	mu      sync.Mutex
	docs    []string
}

func (s *scripted) Model() string   { return s.name }
func (s *scripted) Backend() string { return "scripted" }
func (s *scripted) Address() string { return "http://scripted.invalid" }

func (s *scripted) lookup(text string) []float32 {
	best := ""
	for key := range s.vectors {
		if strings.Contains(text, key) && len(key) > len(best) {
			best = key
		}
	}
	if best == "" {
		// A direction nothing else has.
		v := make([]float32, scriptedDims)
		v[scriptedDims-1] = 1
		return v
	}
	return s.vectors[best]
}

func (s *scripted) Embed(_ context.Context, texts []string) ([][]float32, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([][]float32, len(texts))
	for i, t := range texts {
		s.docs = append(s.docs, t)
		out[i] = s.lookup(t)
	}
	return out, nil
}

const scriptedDims = 8

// axis is the unit vector of dimension i.
func axis(i int) []float32 {
	v := make([]float32, scriptedDims)
	v[i] = 1
	return v
}

// toward is a unit vector whose cosine to axis(i) is cos[i]; the rest of its
// length is on a dimension no passage uses.
func toward(cos ...float64) []float32 {
	v := make([]float32, scriptedDims)
	rest := 1.0
	for i, c := range cos {
		v[i] = float32(c)
		rest -= c * c
	}
	if rest < 0 {
		panic("toward: the cosines are longer than a unit vector")
	}
	v[scriptedDims-2] = float32(math.Sqrt(rest))
	return v
}

// floorNotes are three notes that share no word with the question below, at
// cosines 0.55, 0.45, and 0.35 to it.
var floorNotes = map[string]string{
	"near.md":   "# Near\n\nThe heron waits beside the river until dusk falls quietly.\n",
	"middle.md": "# Middle\n\nA lantern swings above the harbour gate every evening.\n",
	"far.md":    "# Far\n\nGranite steps climb toward the orchard behind the mill.\n",
}

const floorQuestion = "zzyzx quillon"

func floorVectors() map[string][]float32 {
	return map[string][]float32{
		"heron": axis(0), "lantern": axis(1), "Granite": axis(2),
		floorQuestion: toward(0.55, 0.45, 0.35),
	}
}

// floorEngine indexes the notes with a scripted model of the given name.
func floorEngine(t *testing.T, model string, opts Options) (*corpus, *Engine, *scripted) {
	t.Helper()
	c := newCorpus(t, floorNotes)
	emb := &scripted{name: model, vectors: floorVectors()}
	c.ix.Embedder = emb
	if sum := c.index(t); sum.Embedded != len(floorNotes) || sum.EmbedError != "" {
		t.Fatalf("summary %+v", sum)
	}
	return c, &Engine{Store: c.store, Embedder: emb, Options: opts}, emb
}

func sortedPaths(hits []Hit) string {
	var out []string
	for _, h := range hits {
		out = append(out, h.Path)
	}
	return strings.Join(out, " ")
}

// conversation-aware-retrieval 1.3: the floor a question is scored with is
// the one of the model that produced the vectors in the index.
func TestTheFloorFollowsTheModelOfTheIndex(t *testing.T) {
	for _, c := range []struct {
		model string
		opts  Options
		want  string
		floor float32
		from  FloorSource
	}{
		// A known model: its calibrated floor.
		{"nomic-embed-text", DefaultOptions(), "near.md", 0.50, FloorFromTable},
		// An unknown model: the default admits the passage at 0.45 that the
		// known model's 0.50 refuses.
		{"embed-x", DefaultOptions(), "near.md middle.md", 0.40, FloorFromDefault},
		// The setting, whatever the model: above and below the table.
		{"nomic-embed-text", Options{TopK: 6, Candidates: 60, MinCosine: 0.34, RRFK: 60}, "near.md middle.md far.md", 0.34, FloorFromSetting},
		{"embed-x", Options{TopK: 6, Candidates: 60, MinCosine: 0.50, RRFK: 60}, "near.md", 0.50, FloorFromSetting},
		// Nothing reaches the floor: nothing is returned, not the nearest.
		{"embed-x", Options{TopK: 6, Candidates: 60, MinCosine: 0.60, RRFK: 60}, "", 0.60, FloorFromSetting},
	} {
		_, e, _ := floorEngine(t, c.model, c.opts)
		r, err := e.Search(context.Background(), floorQuestion)
		if err != nil {
			t.Fatal(err)
		}
		if r.Mode != ModeHybrid || r.Notice != "" {
			t.Fatalf("%s: mode %v, notice %q", c.model, r.Mode, r.Notice)
		}
		if got := sortedPaths(r.Hits); got != c.want {
			t.Errorf("%s with floor option %v: hits %q, want %q", c.model, c.opts.MinCosine, got, c.want)
		}
		for _, h := range r.Hits {
			if h.InKeyword || !h.InVector {
				t.Errorf("%s: %s was not found by meaning alone: %+v", c.model, h.Path, h)
			}
		}
		floor, model, from, err := e.Floor()
		if err != nil || floor != c.floor || model != c.model || from != c.from {
			t.Errorf("%s: Floor() = %v, %q, %s, %v; want %v, %s", c.model, floor, model, from, err, c.floor, c.from)
		}
		// A filtered question scans the matching vectors exactly, with the
		// same floor.
		f, err := e.Search(context.Background(), "kind:md "+floorQuestion)
		if err != nil {
			t.Fatal(err)
		}
		if got := sortedPaths(f.Hits); got != c.want {
			t.Errorf("%s, filtered: hits %q, want %q", c.model, got, c.want)
		}
	}
}

// The qwen3 embedding models are searched with their own floor, under both
// of their names.
func TestTheFloorOfQwen3(t *testing.T) {
	for _, model := range []string{"qwen3-embedding:8b", "qwen/qwen3-embedding-8b", "Qwen/Qwen3-Embedding-0.6B"} {
		_, e, _ := floorEngine(t, model, DefaultOptions())
		r, err := e.Search(context.Background(), floorQuestion)
		if err != nil {
			t.Fatal(err)
		}
		var want []string
		for _, n := range []struct {
			path string
			cos  float32
		}{{"near.md", 0.55}, {"middle.md", 0.45}, {"far.md", 0.35}} {
			if n.cos >= floorQwen3 {
				want = append(want, n.path)
			}
		}
		if got := sortedPaths(r.Hits); got != strings.Join(want, " ") {
			t.Errorf("%s: hits %q, want %v at the floor %v", model, got, want, floorQwen3)
		}
		if floor, _, from, _ := e.Floor(); floor != floorQwen3 || from != FloorFromTable {
			t.Errorf("%s: floor %v from %s", model, floor, from)
		}
	}
}

// An index from another model is not scored at all: the vector path is off,
// so no floor, of either model, is applied to vectors the configured model
// did not produce. This is the state of a --no-index run after the model was
// changed.
func TestNoFloorIsAppliedToAnotherModelsVectors(t *testing.T) {
	c, _, _ := floorEngine(t, "nomic-embed-text", DefaultOptions())
	// The configured model is now one with a lower floor. Its vectors for
	// the question would clear that floor against the old index.
	other := &scripted{name: "qwen3-embedding:8b", vectors: floorVectors()}
	e := &Engine{Store: c.store, Embedder: other, Options: DefaultOptions()}
	r, err := e.Search(context.Background(), floorQuestion)
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Hits) != 0 || len(r.Candidates) != 0 || r.Mode != ModeKeyword {
		t.Fatalf("the other model's vectors were scored: mode %v, hits %q", r.Mode, sortedPaths(r.Hits))
	}
	if !strings.Contains(r.Notice, "the index was embedded with nomic-embed-text") || !strings.Contains(r.Notice, "qwen3-embedding:8b") {
		t.Fatalf("notice %q", r.Notice)
	}
	if len(other.docs) != 0 {
		t.Fatalf("the question was embedded for vectors that cannot be compared: %v", other.docs)
	}
	// The floor reported is the one of the vectors that exist.
	if floor, model, from, _ := e.Floor(); floor != 0.50 || model != "nomic-embed-text" || from != FloorFromTable {
		t.Fatalf("Floor() = %v, %q, %s", floor, model, from)
	}
	// The same holds with a filter.
	if f, err := e.Search(context.Background(), "kind:md "+floorQuestion); err != nil || len(f.Hits) != 0 {
		t.Fatalf("filtered: %v, %q", err, sortedPaths(f.Hits))
	}
}

// Before the first indexing run the floor is the configured model's, and a
// keyword engine has none to name.
func TestFloorWithoutAnIndex(t *testing.T) {
	c := newCorpus(t, floorNotes)
	e := &Engine{Store: c.store, Embedder: &scripted{name: "nomic-embed-text"}, Options: DefaultOptions()}
	if floor, model, from, err := e.Floor(); err != nil || floor != 0.50 || model != "nomic-embed-text" || from != FloorFromTable {
		t.Fatalf("Floor() = %v, %q, %s, %v", floor, model, from, err)
	}
	e = &Engine{Store: c.store, Options: DefaultOptions()}
	if floor, model, from, err := e.Floor(); err != nil || floor != DefaultFloor || model != "" || from != FloorFromDefault {
		t.Fatalf("keyword: Floor() = %v, %q, %s, %v", floor, model, from, err)
	}
	// The zero Options are the defaults, as they are for a search.
	e = &Engine{Store: c.store, Embedder: &scripted{name: "nomic-embed-text"}}
	if floor, _, _, _ := e.Floor(); floor != 0.50 {
		t.Fatalf("zero options: %v", floor)
	}
	// A floor set without a TopK is not replaced by the defaults.
	e = &Engine{Store: c.store, Embedder: &scripted{name: "nomic-embed-text"}, Options: Options{MinCosine: 0.35}}
	if floor, _, from, _ := e.Floor(); floor != 0.35 || from != FloorFromSetting {
		t.Fatalf("a floor without a TopK: %v, %s", floor, from)
	}
	// A keyword-only engine names no floor, even over an indexed store.
	_, indexed, _ := floorEngine(t, "nomic-embed-text", DefaultOptions())
	e = &Engine{Store: indexed.Store, Options: DefaultOptions()}
	if floor, model, from, _ := e.Floor(); floor != DefaultFloor || model != "" || from != FloorFromDefault {
		t.Fatalf("keyword over an index: %v, %q, %s", floor, model, from)
	}
}

// The text embedded for a question is bounded, at a character boundary, and
// keeps its start: the current question.
func TestTheEmbeddedQueryIsBounded(t *testing.T) {
	_, e, emb := floorEngine(t, "embed-x", DefaultOptions())
	docs := len(emb.docs)
	long := floorQuestion + " " + strings.Repeat("日本語 ", 4000)
	if _, err := e.Search(context.Background(), long); err != nil {
		t.Fatal(err)
	}
	sent := emb.docs[docs:]
	if len(sent) != 1 {
		t.Fatalf("%d texts embedded", len(sent))
	}
	if n := utf8.RuneCountInString(sent[0]); n != MaxQueryRunes || !utf8.ValidString(sent[0]) || !strings.HasPrefix(sent[0], floorQuestion) {
		t.Fatalf("the embedded query has %d characters, valid %v", n, utf8.ValidString(sent[0]))
	}
	for _, c := range []struct {
		in   string
		n    int
		want string
	}{{"", 3, ""}, {"ab", 3, "ab"}, {"abc", 3, "abc"}, {"abcd", 3, "abc"}, {"日本語の", 3, "日本語"}, {"a\xff\xfeb", 3, "a\xff\xfe"}, {"abc", 0, ""}} {
		if got := cutRunes(c.in, c.n); got != c.want {
			t.Errorf("cutRunes(%q, %d) = %q, want %q", c.in, c.n, got, c.want)
		}
	}
}

// longNotes is one file with six passages that all match a word, and two
// short files that match it once.
func candidateCorpus(t *testing.T) (*corpus, *Engine) {
	t.Helper()
	var long strings.Builder
	long.WriteString("# Handbook\n")
	for i := 1; i <= 6; i++ {
		// Earlier sections say the word more often, so they rank higher.
		fmt.Fprintf(&long, "\n## Part %d\n\n%sThis part of the handbook is number %d.\n", i, strings.Repeat("The quorum decides. ", 8-i), i)
	}
	c := newCorpus(t, map[string]string{
		"handbook.md": long.String(),
		"other.md":    "# Other\n\nA quorum is mentioned once in this other note.\n",
		"third.md":    "# Third\n\nThe third note also names the quorum, a single time.\n",
	})
	c.index(t)
	return c, &Engine{Store: c.store, Options: DefaultOptions()}
}

// conversation-aware-retrieval 4.1: the candidates are the fused order
// before the caps, so they hold the passage the file cap sets aside, and the
// sources and what was set aside are what they were.
func TestCandidatesAreTheFusedOrderBeforeTheCaps(t *testing.T) {
	_, e := candidateCorpus(t)
	r, err := e.Search(context.Background(), "quorum")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Candidates) != 8 {
		t.Fatalf("%d candidates: %q", len(r.Candidates), sortedPaths(r.Candidates))
	}
	for i := 1; i < len(r.Candidates); i++ {
		if r.Candidates[i].Score > r.Candidates[i-1].Score {
			t.Fatalf("the candidates are not in fused order at %d", i)
		}
	}
	// The caps keep three passages of the handbook and set three aside.
	perFile := map[string]int{}
	for _, h := range r.Hits {
		perFile[h.Path]++
	}
	if perFile["handbook.md"] != MaxPerFile || perFile["other.md"] != 1 || perFile["third.md"] != 1 || len(r.Hits) != 5 {
		t.Fatalf("hits %q", sortedPaths(r.Hits))
	}
	if len(r.Dropped) != 3 {
		t.Fatalf("dropped %q", sortedPaths(r.Dropped))
	}
	// Every passage the cap set aside is a candidate, in the same order.
	at := map[int64]int{}
	for i, h := range r.Candidates {
		at[h.ChunkID] = i
	}
	last := -1
	for _, h := range r.Dropped {
		i, ok := at[h.ChunkID]
		if !ok || h.Path != "handbook.md" {
			t.Fatalf("a dropped passage is not a candidate: %s lines %d", h.Path, h.FirstLine)
		}
		if i < last {
			t.Fatal("the dropped passages are not in candidate order")
		}
		last = i
	}
	// Hits and Dropped are what the caps and the diversity order give for
	// the candidates: the contract they had before there were candidates.
	kept, dropped := Cap(r.Candidates)
	if !reflect.DeepEqual(ids(dropped), ids(r.Dropped)) {
		t.Fatalf("dropped %v, want %v", ids(r.Dropped), ids(dropped))
	}
	if want := MMR(kept, nil, e.Options.TopK); !reflect.DeepEqual(ids(want), ids(r.Hits)) {
		t.Fatalf("hits %v, want %v", ids(r.Hits), ids(want))
	}
	// Changing the candidates does not change the hits: they share nothing.
	first := r.Hits[0].ChunkID
	for i := range r.Candidates {
		r.Candidates[i].ChunkID = -1
	}
	if r.Hits[0].ChunkID != first {
		t.Fatal("the candidates and the hits share memory")
	}
	if got := append(r.Candidates, Hit{}); len(got) != 9 || cap(r.Candidates) != 8 {
		t.Fatal("appending to the candidates could write past them")
	}

	// A search that finds nothing has no candidates.
	none, err := e.Search(context.Background(), "xylophone")
	if err != nil || len(none.Candidates) != 0 || len(none.Hits) != 0 {
		t.Fatalf("%v, %d candidates", err, len(none.Candidates))
	}
}

// The candidates are bounded, whatever the corpus holds.
func TestCandidatesAreBounded(t *testing.T) {
	files := map[string]string{}
	for i := 0; i < MaxCandidates+15; i++ {
		files[fmt.Sprintf("n%02d.md", i)] = fmt.Sprintf("# Note %d\n\nThe quorum met for session %d and adjourned after a long evening of careful discussion.\n", i, i)
	}
	c := newCorpus(t, files)
	c.index(t)
	e := &Engine{Store: c.store, Options: DefaultOptions()}
	r, err := e.Search(context.Background(), "quorum")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Candidates) != MaxCandidates || len(r.Hits) != e.Options.TopK {
		t.Fatalf("%d candidates, %d hits", len(r.Candidates), len(r.Hits))
	}
}

func ids(hits []Hit) []int64 {
	out := make([]int64, len(hits))
	for i, h := range hits {
		out[i] = h.ChunkID
	}
	return out
}

// Select is the stage a search runs: the caps, the diversity order, and the
// cut. Given the candidates of a search it returns that search's sources.
func TestSelect(t *testing.T) {
	_, e := candidateCorpus(t)
	ctx := context.Background()
	r, err := e.Search(ctx, "quorum")
	if err != nil {
		t.Fatal(err)
	}
	for name, sel := range map[string]func(context.Context, []Hit, int) ([]Hit, []Hit, error){"package": Select, "engine": e.Select} {
		before := ids(r.Candidates)
		kept, dropped, err := sel(ctx, r.Candidates, e.Options.TopK)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(ids(kept), ids(r.Hits)) || !reflect.DeepEqual(ids(dropped), ids(r.Dropped)) {
			t.Errorf("%s: kept %v dropped %v, want %v and %v", name, ids(kept), ids(dropped), ids(r.Hits), ids(r.Dropped))
		}
		if !reflect.DeepEqual(ids(r.Candidates), before) {
			t.Errorf("%s changed its input", name)
		}
		// The cut, and a k that is not positive.
		if kept, _, _ := sel(ctx, r.Candidates, 2); len(kept) != 2 || kept[0].ChunkID != r.Hits[0].ChunkID {
			t.Errorf("%s: k=2 kept %v", name, ids(kept))
		}
		if kept, _, _ := sel(ctx, r.Candidates, 0); len(kept) != len(r.Hits) {
			t.Errorf("%s: k=0 kept %d", name, len(kept))
		}
		// Nothing in, nothing out.
		if kept, dropped, err := sel(ctx, nil, 6); err != nil || len(kept) != 0 || len(dropped) != 0 {
			t.Errorf("%s: empty input gave %v %v %v", name, kept, dropped, err)
		}
		// An ended context is the one error.
		ended, cancel := context.WithCancel(ctx)
		cancel()
		if _, _, err := sel(ended, r.Candidates, 6); err == nil {
			t.Errorf("%s: an ended context is not an error", name)
		}
	}
	// An engine without a store selects as the package function does.
	kept, _, err := (&Engine{}).Select(ctx, r.Candidates, 6)
	if err != nil || !reflect.DeepEqual(ids(kept), ids(r.Hits)) {
		t.Fatalf("%v, %v", err, ids(kept))
	}
}
