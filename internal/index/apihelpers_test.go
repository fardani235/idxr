package index

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"idxr/internal/llm/llmtest"
	"idxr/internal/settings"
)

func ptr[T any](v T) *T { return &v }

// local-api-mcp 1.5: one stored passage is found by its path and the locator
// fields given, and only when exactly one matches.
func TestPassageLookup(t *testing.T) {
	dir := t.TempDir()
	// Two files with the same lines, so a line range alone is not enough
	// when the path is the same, and the path tells the files apart.
	write(t, dir, "a.md", "# Alpha\n\nThe floor is twenty dollars a month for every account.\n\n# Beta\n\nThe ceiling is ninety dollars a month for every account.\n")
	write(t, dir, "b.md", "# Alpha\n\nAnother note about the floor, long enough to be indexed as a passage.\n")
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	s := ix.Store
	ctx := context.Background()

	all, err := s.SearchKeyword(ctx, `"floor" OR "ceiling"`, 10)
	if err != nil || len(all) != 3 {
		t.Fatalf("fixture: %d hits, %v", len(all), err)
	}
	for _, want := range all {
		// Every locator field of a hit, sent back, names that hit.
		got, err := s.Passage(ctx, PassageLocator{Path: want.Path, Kind: ptr(want.Kind), Heading: ptr(want.HeadingPath),
			FirstLine: ptr(want.FirstLine), LastLine: ptr(want.LastLine), Page: ptr(want.Page),
			CharStart: ptr(want.CharStart), CharEnd: ptr(want.CharEnd)})
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatalf("exact lookup of %s %s: %+v, %v", want.Path, want.Locator(), got, err)
		}
	}

	// One field can be enough.
	if got, err := s.Passage(ctx, PassageLocator{Path: "a.md", Heading: ptr("Beta")}); err != nil || !strings.Contains(got.Text, "ceiling") {
		t.Fatalf("by heading: %+v, %v", got, err)
	}
	// A field that matches two passages of the file is ambiguous.
	if _, err := s.Passage(ctx, PassageLocator{Path: "a.md", Kind: ptr("markdown")}); !errors.Is(err, ErrAmbiguousPassage) {
		t.Fatalf("two passages of one kind: %v", err)
	}
	// So is the path alone.
	if _, err := s.Passage(ctx, PassageLocator{Path: "a.md"}); !errors.Is(err, ErrAmbiguousPassage) {
		t.Fatalf("the path alone: %v", err)
	}
	// A field that is given must be equal: no passage, not the nearest one.
	for name, l := range map[string]PassageLocator{
		"another file":    {Path: "c.md", Heading: ptr("Alpha")},
		"another heading": {Path: "a.md", Heading: ptr("Gamma")},
		"another line":    {Path: "a.md", Heading: ptr("Beta"), FirstLine: ptr(999)},
		"another kind":    {Path: "a.md", Heading: ptr("Beta"), Kind: ptr("pdf")},
		"a path prefix":   {Path: "a", Heading: ptr("Beta")},
		"a like pattern":  {Path: "%", Heading: ptr("Beta")},
		"heading case":    {Path: "a.md", Heading: ptr("beta")},
	} {
		if _, err := s.Passage(ctx, l); !errors.Is(err, ErrNoPassage) {
			t.Errorf("%s: %v", name, err)
		}
	}
	// A value is a parameter, never part of the query.
	if _, err := s.Passage(ctx, PassageLocator{Path: `a.md' OR '1'='1`, Heading: ptr(`x" OR 1=1 --`)}); !errors.Is(err, ErrNoPassage) {
		t.Fatalf("a value with quotes: %v", err)
	}
	if n := (PassageLocator{Path: "a.md"}).Fields(); n != 0 {
		t.Fatalf("fields of a path alone: %d", n)
	}
	if n := (PassageLocator{Path: "a.md", Page: ptr(0), Heading: ptr("")}).Fields(); n != 2 {
		t.Fatalf("fields: %d", n)
	}
}

// The lookup works on a read-only store and writes nothing, and the schema
// is the one a build without the lookup made.
func TestPassageLookupReadsOnly(t *testing.T) {
	file := builtIndex(t)
	dir := filepath.Dir(file)
	sum, before := fileSum(t, file), snapshot(t, dir)
	s, err := OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	if v, err := s.Meta(MetaSchemaVersion); err != nil || v != SchemaVersion {
		t.Fatalf("schema version %q: %v", v, err)
	}
	if _, err := s.Passage(context.Background(), PassageLocator{Path: "pricing.md"}); !errors.Is(err, ErrAmbiguousPassage) && err != nil {
		t.Fatalf("lookup: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := s.Passage(ctx, PassageLocator{Path: "pricing.md"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled lookup: %v", err)
	}
	s.Close()
	if fileSum(t, file) != sum || !reflect.DeepEqual(snapshot(t, dir), before) {
		t.Fatal("the lookup changed the index or its directory")
	}
}

// local-api-mcp 1.5: the time of the last completed run is kept beside the
// index. A run that fails or is cancelled, and a rebuild that discards the
// index, leave the time of the last run that completed.
func TestLastIndexed(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.md", "# A\n\nfirst note\n")
	rootPath, err := ResolveRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	_, file := Location(t.TempDir(), rootPath)
	ix := indexerAt(t, rootPath, file)

	// An index that exists and was never run has no time.
	if at, ok := LastIndexed(file); ok {
		t.Fatalf("a time before any run: %v", at)
	}
	before := time.Now().Add(-time.Second)
	mustRun(t, ix)
	first, ok := LastIndexed(file)
	if !ok || first.Before(before) || first.After(time.Now().Add(time.Second)) || first.Location() != time.UTC {
		t.Fatalf("after a run: %v %v", first, ok)
	}
	if info, err := os.Lstat(LastIndexedPath(file)); err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		t.Fatalf("the record: %v %v", info, err)
	}
	// No temporary file is left behind.
	entries, _ := os.ReadDir(filepath.Dir(file))
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".last-indexed") {
			t.Fatalf("left %s behind", e.Name())
		}
	}
	// The schema is untouched: the time is not in the index.
	if v, _ := ix.Store.Meta("last_indexed"); v != "" {
		t.Fatal("the time was written into the index")
	}

	// A cancelled run keeps the time.
	write(t, dir, "b.md", "# B\n\nsecond note\n")
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if sum, err := ix.Run(ctx); err == nil || !sum.Cancelled {
		t.Fatalf("a cancelled run: %+v %v", sum, err)
	}
	if at, ok := LastIndexed(file); !ok || !at.Equal(first) {
		t.Fatalf("after a cancelled run: %v %v, want %v", at, ok, first)
	}

	// A failed run keeps the time.
	ix.Settings.ChunkMaxChars = -1
	if _, err := ix.Run(context.Background()); err == nil {
		t.Fatal("a run with invalid settings succeeded")
	}
	if at, ok := LastIndexed(file); !ok || !at.Equal(first) {
		t.Fatalf("after a failed run: %v %v, want %v", at, ok, first)
	}
	ix.Store.Close()

	// A rebuild that discards the index keeps the time: the record is not
	// part of the index.
	setVersion(t, file, "0")
	s, rebuilt, err := OpenUpgrade(context.Background(), file)
	if err != nil || rebuilt == "" {
		t.Fatalf("rebuild: %q %v", rebuilt, err)
	}
	defer s.Close()
	if at, ok := LastIndexed(file); !ok || !at.Equal(first) {
		t.Fatalf("after a destructive rebuild: %v %v, want %v", at, ok, first)
	}

	// The next completed run moves it.
	time.Sleep(5 * time.Millisecond)
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	ix2 := &Indexer{Store: s, Root: root, RootPath: rootPath, Settings: settings.Default(), OCR: ix.OCR}
	mustRun(t, ix2)
	if at, ok := LastIndexed(file); !ok || !at.After(first) {
		t.Fatalf("after the next run: %v %v, not after %v", at, ok, first)
	}
}

// What is beside the index is not trusted to be a time.
func TestLastIndexedIgnoresWhatIsNotATime(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "index.sqlite")
	path := LastIndexedPath(file)
	for name, content := range map[string]string{
		"empty":    "",
		"text":     "yesterday\n",
		"too long": strings.Repeat("2026-01-02T03:04:05Z", 10),
		"binary":   "\x00\x01\x02",
	} {
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		if at, ok := LastIndexed(file); ok {
			t.Errorf("%s: read as %v", name, at)
		}
	}
	os.Remove(path)
	// A link is not followed, and a directory is not a record.
	target := filepath.Join(dir, "elsewhere")
	if err := os.WriteFile(target, []byte("2026-01-02T03:04:05Z\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, path); err == nil {
		if at, ok := LastIndexed(file); ok {
			t.Errorf("a link was followed: %v", at)
		}
		os.Remove(path)
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, ok := LastIndexed(file); ok {
		t.Error("a directory was read as a time")
	}
	os.Remove(path)
	// A local time is returned in UTC.
	if err := os.WriteFile(path, []byte("2026-01-02T03:04:05+02:00\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	at, ok := LastIndexed(file)
	if !ok || at.Format(time.RFC3339) != "2026-01-02T01:04:05Z" {
		t.Fatalf("a time with an offset: %v %v", at, ok)
	}
	if err := setLastIndexed(file, time.Time{}); err == nil {
		t.Error("no time was recorded as one")
	}
}

// local-api-mcp 1.5: the estimate follows the model-change rule of a run and
// reads the rate recorded for the identity it is given.
func TestEstimateHelper(t *testing.T) {
	ix, _ := manyNotes(t, 12, note)
	embedder := &slowEmbedder{wait: time.Millisecond}
	ix.Embedder = embedder
	sum := mustRun(t, ix)
	if sum.Embedded == 0 {
		t.Fatal("the fixture embedded nothing")
	}
	s := ix.Store
	ctx := context.Background()
	same := EstimateOptions{Model: embedder.Model(), Backend: embedder.Backend()}
	st, err := s.Embedding()
	if err != nil || st.Chunks == 0 || st.Vectors != st.Chunks {
		t.Fatalf("fixture: %+v %v", st, err)
	}

	// Nothing lacks a vector, and the identity is the recorded one.
	p, err := s.Estimate(ctx, same)
	if err != nil || p.Passages != 0 || p.Tokens != 0 || p.Remote || p.CostUSD != 0 {
		t.Fatalf("an embedded index: %+v %v", p, err)
	}

	// Another model: the run would discard every vector, so every passage is
	// counted, and no rate is known for that model.
	for name, o := range map[string]EstimateOptions{
		"another model":   {Model: "other-embed", Backend: embedder.Backend()},
		"another backend": {Model: embedder.Model(), Backend: "remote api.example"},
	} {
		p, err := s.Estimate(ctx, o)
		if err != nil || p.Passages != st.Chunks || p.Tokens == 0 || p.Seconds != 0 {
			t.Errorf("%s: %+v %v, want %d passages and no time", name, p, err, st.Chunks)
		}
	}

	// A new file adds passages without a vector; with the recorded identity
	// only those are counted, and the time is from the recorded rate.
	if rate := s.embeddingRate(embedder.Model(), embedder.Backend()); rate <= 0 {
		t.Fatalf("no rate was recorded: %v", rate)
	}
	ix.Embedder = nil
	write(t, ix.RootPath, "new.md", note(999))
	mustRun(t, ix)
	p, err = s.Estimate(ctx, same)
	if err != nil || p.Passages == 0 || p.Passages >= st.Chunks || p.Seconds <= 0 {
		t.Fatalf("pending passages: %+v %v", p, err)
	}
	pending := p.Passages

	// The price applies to a remote backend only, and only when it is set.
	remote := same
	remote.Remote, remote.PricePerMillion = true, 2
	p, err = s.Estimate(ctx, remote)
	if err != nil || !p.Remote || !p.Priced() || p.PricePerMillion != 2 || p.CostUSD != float64(p.Tokens)*2/1e6 || p.Passages != pending {
		t.Fatalf("remote with a price: %+v %v", p, err)
	}
	remote.PricePerMillion = 0
	if p, err = s.Estimate(ctx, remote); err != nil || !p.Remote || p.Priced() || p.CostUSD != 0 || p.PricePerMillion != 0 {
		t.Fatalf("remote without a price: %+v %v", p, err)
	}
	local := same
	local.PricePerMillion = 2
	if p, err = s.Estimate(ctx, local); err != nil || p.Remote || p.CostUSD != 0 || p.PricePerMillion != 0 {
		t.Fatalf("local with a price: %+v %v", p, err)
	}

	// Keyword search embeds nothing.
	if p, err = s.Estimate(ctx, EstimateOptions{Remote: true, PricePerMillion: 2}); err != nil || p != (EmbedPlan{}) {
		t.Fatalf("no model: %+v %v", p, err)
	}

	// The estimate agrees with the plan of the run that follows it.
	ix.Embedder = &embedder.Embedder
	plan, err := ix.plan(ctx, ix.Embedder)
	if err != nil || plan.Passages != pending {
		t.Fatalf("the run plans %+v (%v), the estimate said %d", plan, err, pending)
	}

	// It is cancelled like any read.
	cctx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.Estimate(cctx, EstimateOptions{Model: "other", Backend: "x"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled estimate: %v", err)
	}
}

// The estimate works on a read-only store and writes nothing.
func TestEstimateHelperReadsOnly(t *testing.T) {
	file := builtIndex(t)
	dir := filepath.Dir(file)
	sum, before := fileSum(t, file), snapshot(t, dir)
	s, err := OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	e := &llmtest.Embedder{}
	p, err := s.Estimate(context.Background(), EstimateOptions{Model: e.Model(), Backend: e.Backend()})
	_, chunks, cerr := s.Counts()
	if err != nil || cerr != nil || p.Passages != chunks || chunks == 0 {
		t.Fatalf("estimate %+v (%v) of %d chunks (%v)", p, err, chunks, cerr)
	}
	s.Close()
	if fileSum(t, file) != sum || !reflect.DeepEqual(snapshot(t, dir), before) {
		t.Fatal("the estimate changed the index or its directory")
	}
}
