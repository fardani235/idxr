package index

import (
	"context"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"idxr/internal/llm/llmtest"
	"idxr/internal/vec"
)

// These tests cover the vector-search-at-scale change in this package:
// schema version 2, the build of the approximate index, how it is kept
// fresh, and which vector index is chosen and reported.

// syntheticStore is an index with n vectors of dims values around a few
// hundred directions, added without a folder.
func syntheticStore(t testing.TB, n, dims int) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	fillSynthetic(t, s, n, dims, 1)
	return s
}

func fillSynthetic(t testing.TB, s *Store, n, dims int, seed uint64) []int64 {
	t.Helper()
	rng := rand.New(rand.NewPCG(seed, 99))
	centres := make([][]float32, 40)
	for c := range centres {
		centres[c] = make([]float32, dims)
		for j := range centres[c] {
			centres[c][j] = float32(rng.NormFloat64())
		}
	}
	ids, err := FillVectorsForTest(s, "synthetic", "test", dims, n, func(i int, v []float32) {
		c := centres[rng.IntN(len(centres))]
		for j := range v {
			v[j] = c[j] + 0.5*float32(rng.NormFloat64())
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	return ids
}

func vectorState(t testing.TB, s *Store) (VectorIndexState, EmbeddingState) {
	t.Helper()
	state, err := s.VectorIndexState(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	st, err := s.Embedding()
	if err != nil {
		t.Fatal(err)
	}
	return state, st
}

// mapCounts returns the vectors in a list, the lists, and the sum of the
// counts the lists record.
func mapCounts(t testing.TB, s *Store) (mapped, lists, recorded int) {
	t.Helper()
	err := s.db.QueryRow(`SELECT (SELECT count(*) FROM vector_map), (SELECT count(*) FROM vector_lists),
		(SELECT coalesce(sum(count), 0) FROM vector_lists)`).Scan(&mapped, &lists, &recorded)
	if err != nil {
		t.Fatal(err)
	}
	return
}

// 1.1: an index a version 1 build wrote, with chunks and vectors, is
// upgraded in place by the three steps this build ships. Nothing is read or
// embedded again, and an index of version 5 is refused.
func TestVersion1IndexUpgradesInPlace(t *testing.T) {
	file := embeddedIndex(t) // a version 1 index: no vector index tables
	before, version := countsOf(t, file)
	if version != "1" || before.Vectors == 0 || before.Vectors != before.Chunks {
		t.Fatalf("fixture: %+v at version %q", before, version)
	}

	// A run that may not write refuses it, and says an upgrade is next.
	var schema *SchemaError
	if _, err := OpenReadOnly(file); !errors.As(err, &schema) || schema.Plan == nil ||
		schema.Plan.Destructive || len(schema.Plan.Steps) != 3 || schema.Plan.To != 4 {
		t.Fatalf("read-only open of a version 1 index: %v", err)
	}

	s, rebuilt, err := OpenUpgrade(context.Background(), file)
	if err != nil || rebuilt != "" {
		t.Fatalf("upgrade: rebuilt %q, %v", rebuilt, err)
	}
	if v, _ := s.Meta(MetaSchemaVersion); v != "4" || SchemaVersion != "4" {
		t.Fatalf("version after the upgrade: %q", v)
	}
	// The second step records what a version 1 index was built with.
	if v, _ := s.Meta(MetaSearchTokenizer); v != "english" {
		t.Fatalf("recorded tokenizer after the upgrade: %q", v)
	}
	if after := countRows(t, s); after != before {
		t.Fatalf("rows changed: before %+v after %+v", before, after)
	}
	for _, table := range []string{"vector_lists", "vector_map", "vector_map_list", "vectors_dims"} {
		if !hasTable(t, s, table) {
			t.Fatalf("%s is missing after the upgrade", table)
		}
	}
	if mapped, lists, _ := mapCounts(t, s); mapped != 0 || lists != 0 {
		t.Fatalf("the upgrade filled the approximate index: %d %d", mapped, lists)
	}
	if err := s.integrity(); err != nil {
		t.Fatal(err)
	}
	// The third step gives every passage its section.
	checkSections(t, s)
	if v, _ := s.Meta(MetaConfirmedEgress); v != "confirmed-here" {
		t.Fatalf("the egress confirmation was lost: %q", v)
	}
	// The upgraded schema is the one a new index gets.
	fresh, err := Open(filepath.Join(t.TempDir(), "new.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if got, want := schemaOf(t, s), schemaOf(t, fresh); got != want {
		t.Fatalf("the upgraded schema differs from a new one:\n%s\n---\n%s", got, want)
	}
	if got, want := sectionSchemaOf(t, s), sectionSchemaOf(t, fresh); got != want {
		t.Fatalf("the upgraded sections differ from a new index's:\n%s\n---\n%s", got, want)
	}
	rootPath, _ := s.Meta(MetaRootPath)
	s.Close()

	// The next run reads nothing again and embeds nothing again.
	ix := indexerAt(t, rootPath, file)
	embedder := &llmtest.Embedder{}
	ix.Embedder = embedder
	sum := mustRun(t, ix)
	if calls, _ := embedder.Counts(); calls != 0 || sum.Embedded != 0 || sum.Indexed != 0 || sum.Rebuilt != "" {
		t.Fatalf("the run after the upgrade: %d embedding calls, %+v", calls, sum)
	}
	if after := countRows(t, ix.Store); after != before {
		t.Fatalf("rows changed by the run: before %+v after %+v", before, after)
	}
	if sum.VectorIndex != VectorKindMemory || sum.VectorBuild != 0 {
		t.Fatalf("vector index after the upgrade: %+v", sum)
	}
	ix.Store.Close()

	// Version 5 is a newer build's: refused and untouched.
	setVersion(t, file, "5")
	state := fileSum(t, file)
	var newer *NewerSchemaError
	if s, _, err := OpenUpgrade(context.Background(), file); !errors.As(err, &newer) || s != nil || newer.Build != 4 {
		t.Fatalf("a version 5 index: %v", err)
	}
	if fileSum(t, file) != state {
		t.Fatal("the newer index was changed")
	}
}

func schemaOf(t *testing.T, s *Store) string {
	t.Helper()
	rows, err := s.db.Query(`SELECT name || ': ' || coalesce(sql, '') FROM sqlite_master
		WHERE name LIKE 'vector%' ORDER BY name`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			t.Fatal(err)
		}
		out = append(out, strings.Join(strings.Fields(line), " "))
	}
	return strings.Join(out, "\n")
}

// 3.1: a build maps every vector, records the lists and the counts, and
// writes the state last.
func TestBuildVectorIndex(t *testing.T) {
	const n, dims = 6000, 32
	s := syntheticStore(t, n, dims)
	ctx := context.Background()
	if state, st := vectorState(t, s); state.State != "" || state.Valid(st) {
		t.Fatalf("an index without a build: %+v", state)
	}

	var steps []int
	built, err := s.BuildVectorIndex(ctx, 3, func(done, total int) {
		if total != n {
			t.Errorf("progress total %d", total)
		}
		steps = append(steps, done)
	})
	if err != nil {
		t.Fatal(err)
	}
	wantLists := 78 // ceil(sqrt(6000))
	if built.Lists != wantLists || built.Vectors != n || built.Took <= 0 {
		t.Fatalf("built = %+v", built)
	}
	if len(steps) < 2 || steps[0] != 0 || steps[len(steps)-1] != n {
		t.Fatalf("progress = %v", steps)
	}
	state, st := vectorState(t, s)
	if !state.Valid(st) || state.State != "complete" || state.Model != "synthetic" || state.Backend != "test" ||
		state.Dims != dims || state.Count != n || state.Lists != wantLists || state.Probes != VectorProbes ||
		state.Assigned != 0 || state.TookNS <= 0 || time.Since(time.Unix(0, state.BuiltNS)) > time.Minute {
		t.Fatalf("state = %+v", state)
	}
	mapped, lists, recorded := mapCounts(t, s)
	if mapped != n || lists != wantLists || recorded != n {
		t.Fatalf("%d mapped, %d lists, %d recorded", mapped, lists, recorded)
	}
	var unmapped, orphans int
	if err := s.db.QueryRow(`SELECT
		(SELECT count(*) FROM vectors v WHERE NOT EXISTS (SELECT 1 FROM vector_map m WHERE m.chunk_id = v.chunk_id)),
		(SELECT count(*) FROM vector_map m WHERE NOT EXISTS (SELECT 1 FROM vector_lists l WHERE l.list_id = m.list_id))`).Scan(&unmapped, &orphans); err != nil {
		t.Fatal(err)
	}
	if unmapped != 0 || orphans != 0 {
		t.Fatalf("%d vectors without a list, %d map rows without one", unmapped, orphans)
	}
	loaded, err := s.VectorLists(ctx, dims)
	if err != nil || len(loaded) != wantLists {
		t.Fatalf("%d lists, %v", len(loaded), err)
	}
	// Each vector is in the list of its nearest stored centroid.
	unit := make([]float32, wantLists*dims)
	for c, l := range loaded {
		if l.ID != int64(c+1) || len(l.Centroid) != dims {
			t.Fatalf("list %d: id %d, %d values", c, l.ID, len(l.Centroid))
		}
		vec.UnitCentroid(unit[c*dims:(c+1)*dims], l.Centroid)
	}
	var page VectorPage
	all := AllVectors()
	if err := s.ReadVectors(ctx, &all, 500, dims, &page); err != nil || page.Len() != 500 {
		t.Fatalf("page of %d, %v", page.Len(), err)
	}
	buf := make([]float32, dims)
	for i, id := range page.IDs {
		var list int
		if err := s.db.QueryRow(`SELECT list_id FROM vector_map WHERE chunk_id = ?`, id).Scan(&list); err != nil {
			t.Fatal(err)
		}
		if want := vec.Nearest(unit, dims, page.Row(i), buf) + 1; list != want {
			t.Fatalf("chunk %d is in list %d, the nearest is %d", id, list, want)
		}
	}
	// A list is read through the map, in pages, in chunk id order.
	var seen int
	for _, l := range loaded {
		r := AllVectors()
		last := int64(-1)
		for !r.Done() {
			if err := s.ReadVectorList(ctx, l.ID, &r, 7, dims, &page); err != nil {
				t.Fatal(err)
			}
			for _, id := range page.IDs {
				if id <= last {
					t.Fatalf("list %d is out of order", l.ID)
				}
				last = id
			}
			seen += page.Len()
		}
	}
	if seen != n {
		t.Fatalf("the lists hold %d vectors", seen)
	}

	// A second build replaces the first and gives the same lists.
	if _, err := s.BuildVectorIndex(ctx, 1, nil); err != nil {
		t.Fatal(err)
	}
	if mapped, lists, recorded := mapCounts(t, s); mapped != n || lists != wantLists || recorded != n {
		t.Fatalf("after a rebuild: %d mapped, %d lists, %d recorded", mapped, lists, recorded)
	}
	again, err := s.VectorLists(ctx, dims)
	if err != nil || string(again[5].Centroid) != string(loaded[5].Centroid) {
		t.Fatalf("a build is not repeatable (%v)", err)
	}
}

func TestVectorListCount(t *testing.T) {
	for n, want := range map[int]int{0: 64, 1: 64, 4096: 64, 4097: 65, 20_000: 142, 250_001: 501, 1_000_000: 1000, 16_777_216: 4096, 1 << 30: 4096} {
		if got := VectorListCount(n); got != want {
			t.Errorf("%d vectors: %d lists, want %d", n, got, want)
		}
	}
}

// 3.1: a build that is cancelled, or fails, leaves the state at building,
// which is not a valid index; the next build starts over.
func TestInterruptedBuildIsNotAnIndex(t *testing.T) {
	const n, dims = 12_000, 16
	s := syntheticStore(t, n, dims)
	if _, err := s.BuildVectorIndex(context.Background(), 2, nil); err != nil {
		t.Fatal(err)
	}
	limits := VectorLimits{MemoryMax: 100, ExactMax: 1000}
	plan := func() VectorPlan {
		t.Helper()
		_, st := vectorState(t, s)
		p, err := s.PlanVectors(context.Background(), st, limits)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	if p := plan(); p.Kind != VectorKindIVF {
		t.Fatalf("after a build: %+v", p)
	}

	// Cancelled after the first transaction of assignments.
	ctx, cancel := context.WithCancel(context.Background())
	_, err := s.BuildVectorIndex(ctx, 2, func(done, total int) {
		if done > 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled build: %v", err)
	}
	state, st := vectorState(t, s)
	mapped, _, _ := mapCounts(t, s)
	if state.State != "building" || state.Valid(st) || state.Built() || mapped == 0 || mapped >= n {
		t.Fatalf("after a cancelled build: %+v, %d mapped", state, mapped)
	}
	if p := plan(); p.Kind != VectorKindExact {
		t.Fatalf("a partial index was chosen: %+v", p)
	}

	// A build that fails part way: the map cannot be written.
	if _, err := s.db.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON vector_map BEGIN SELECT RAISE(ABORT, 'injected'); END`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.BuildVectorIndex(context.Background(), 2, nil); err == nil || !strings.Contains(err.Error(), "injected") {
		t.Fatalf("a failing build: %v", err)
	}
	if state, st := vectorState(t, s); state.State != "building" || state.Valid(st) {
		t.Fatalf("after a failed build: %+v", state)
	}
	if _, err := s.db.Exec(`DROP TRIGGER refuse`); err != nil {
		t.Fatal(err)
	}

	if _, err := s.BuildVectorIndex(context.Background(), 2, nil); err != nil {
		t.Fatal(err)
	}
	if mapped, _, recorded := mapCounts(t, s); mapped != n || recorded != n || plan().Kind != VectorKindIVF {
		t.Fatalf("the build after the interrupted ones: %d mapped", mapped)
	}
}

// A read-only index is never built.
func TestBuildRefusesAReadOnlyIndex(t *testing.T) {
	s := syntheticStore(t, 200, 8)
	path := s.path
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	ro, err := OpenReadOnly(path)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if _, err := ro.BuildVectorIndex(context.Background(), 1, nil); err == nil {
		t.Fatal("a read-only index was built")
	}
	if _, err := ro.AssignVectors(context.Background(), VectorIndexState{}, 1, nil); err == nil {
		t.Fatal("a read-only index was assigned to")
	}
	if _, err := FillVectorsForTest(ro, "m", "b", 8, 1, func(int, []float32) {}); err == nil {
		t.Fatal("a read-only index was filled")
	}
}

// 3.3, 4.1: what makes the approximate index valid, on the record alone.
func TestVectorIndexValidity(t *testing.T) {
	st := EmbeddingState{Model: "m", Backend: "b", Dims: 64, Vectors: 1000, Chunks: 1000}
	good := VectorIndexState{State: "complete", Model: "m", Backend: "b", Dims: 64, Count: 1000, Lists: 64, Probes: 16}
	if !good.Valid(st) {
		t.Fatal("a complete index for these vectors is not valid")
	}
	for name, change := range map[string]func(*VectorIndexState){
		"still building":        func(v *VectorIndexState) { v.State = "building" },
		"no state":              func(v *VectorIndexState) { v.State = "" },
		"another state":         func(v *VectorIndexState) { v.State = "Complete" },
		"another model":         func(v *VectorIndexState) { v.Model = "m2" },
		"another backend":       func(v *VectorIndexState) { v.Backend = "b2" },
		"other dimensions":      func(v *VectorIndexState) { v.Dims = 32 },
		"fewer vectors covered": func(v *VectorIndexState) { v.Count = 999 },
		"more vectors covered":  func(v *VectorIndexState) { v.Count = 1001 },
		"no lists":              func(v *VectorIndexState) { v.Lists = 0 },
		"too many lists":        func(v *VectorIndexState) { v.Lists = 4097 },
		"an unreadable count":   func(v *VectorIndexState) { v.Count = -1 },
		"an unreadable drift":   func(v *VectorIndexState) { v.Assigned = -1 },
		"more drift than count": func(v *VectorIndexState) { v.Assigned = 1001 },
	} {
		v := good
		change(&v)
		if v.Valid(st) {
			t.Errorf("%s: valid", name)
		}
	}
	// The record is read from a file: only plain numbers count.
	for _, bad := range []string{"", "-1", "+1", " 1", "1 ", "1e3", "0x10", "99999999999999999999", "2147483648", "١"} {
		if got := metaInt(bad); got != -1 {
			t.Errorf("metaInt(%q) = %d", bad, got)
		}
	}
	if metaInt("0") != 0 || metaInt("2147483647") != 1<<31-1 || metaInt64("9223372036854775807") != 1<<63-1 {
		t.Error("a plain number was not read")
	}
}

// 4.1: the vector index is chosen by the two sizes and the validity of the
// approximate index, and the estimate is the stated one.
func TestPlanVectors(t *testing.T) {
	const n, dims = 3000, 16
	s := syntheticStore(t, n, dims)
	ctx := context.Background()
	_, st := vectorState(t, s)
	plan := func(l VectorLimits) VectorPlan {
		t.Helper()
		p, err := s.PlanVectors(ctx, st, l)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	l := VectorLimits{MemoryMax: n, ExactMax: 2 * n, Page: 100, Probes: 4, Workers: 3}
	if p := plan(l); p.Kind != VectorKindMemory || p.Bytes != n*(dims+16) || p.Vectors != n || p.Lists != 0 {
		t.Fatalf("at the first size: %+v", p)
	}
	if p := plan(VectorLimits{}); p.Kind != VectorKindMemory {
		t.Fatalf("with the defaults: %+v", p)
	}
	l.MemoryMax = n - 1
	if p := plan(l); p.Kind != VectorKindExact || p.Bytes != 100*dims*3 {
		t.Fatalf("above the first size: %+v", p)
	}
	l.ExactMax = n
	if p := plan(l); p.Kind != VectorKindExact {
		t.Fatalf("at the second size: %+v", p)
	}
	l.ExactMax = n - 1
	if p := plan(l); p.Kind != VectorKindExact || p.Lists != 0 || !p.Built.IsZero() {
		t.Fatalf("above the second size without an approximate index: %+v", p)
	}
	if _, err := s.BuildVectorIndex(ctx, 2, nil); err != nil {
		t.Fatal(err)
	}
	p := plan(l)
	lists := int64(64)
	if p.Kind != VectorKindIVF || p.Lists != 64 || p.Probes != 4 || p.Took <= 0 || p.Built.IsZero() ||
		p.Bytes != (lists+4*((n+lists-1)/lists))*dims+100*dims*3 {
		t.Fatalf("above the second size with one: %+v", p)
	}
	// It is not used at or below the second size, and it is not deleted.
	l.ExactMax = n
	if p := plan(l); p.Kind != VectorKindExact {
		t.Fatalf("an approximate index was used below the second size: %+v", p)
	}
	if mapped, _, _ := mapCounts(t, s); mapped != n {
		t.Fatal("the unused approximate index was deleted")
	}
	l.ExactMax = n - 1

	// Stale in each way: the exact scan is chosen.
	for name, kv := range map[string][2]string{
		"model":      {MetaEmbeddingModel, "another"},
		"backend":    {MetaEmbeddingBackend, "another"},
		"state":      {MetaVectorIndexState, "building"},
		"count":      {MetaVectorIndexCount, "2999"},
		"lists":      {MetaVectorIndexLists, "0"},
		"dimensions": {MetaVectorIndexDims, "8"},
	} {
		old, _ := s.Meta(kv[0])
		if err := s.SetMeta(kv[0], kv[1]); err != nil {
			t.Fatal(err)
		}
		_, st = vectorState(t, s)
		if p := plan(l); p.Kind != VectorKindExact {
			t.Errorf("stale by %s: %+v", name, p)
		}
		if err := s.SetMeta(kv[0], old); err != nil {
			t.Fatal(err)
		}
	}
	_, st = vectorState(t, s)
	if p := plan(l); p.Kind != VectorKindIVF {
		t.Fatalf("restored: %+v", p)
	}

	// No vectors, or no usable size: none.
	for _, st := range []EmbeddingState{{}, {Dims: 16}, {Vectors: 5}, {Vectors: 5, Dims: vec.MaxDims + 1}, {Vectors: -3, Dims: 16}} {
		if p, err := s.PlanVectors(ctx, st, l); err != nil || p.Kind != VectorKindNone || p.Bytes != 0 || p.Vectors < 0 {
			t.Errorf("%+v: %+v %v", st, p, err)
		}
	}
}

// The page reads refuse sizes that make no sense and skip rows that cannot
// be compared, whatever the file holds.
func TestVectorPagesAreBounded(t *testing.T) {
	const n, dims = 50, 8
	s := syntheticStore(t, n, dims)
	ctx := context.Background()
	var page VectorPage
	for _, bad := range [][2]int{{0, dims}, {-1, dims}, {1 << 17, dims}, {10, 0}, {10, -4}, {10, vec.MaxDims + 1}} {
		r := AllVectors()
		if err := s.ReadVectors(ctx, &r, bad[0], bad[1], &page); err == nil {
			t.Errorf("limit %d, dims %d: accepted", bad[0], bad[1])
		}
		if err := s.ReadVectorList(ctx, 1, &r, bad[0], bad[1], &page); err == nil {
			t.Errorf("list: limit %d, dims %d: accepted", bad[0], bad[1])
		}
	}
	if _, err := s.VectorLists(ctx, 0); err == nil {
		t.Error("lists of no dimensions")
	}
	// Rows a build never writes: another size, a blob shorter than it says,
	// and text where a blob belongs. The foreign keys are off to plant them.
	if _, err := s.db.Exec(`UPDATE vectors SET dims = 4, blob = x'01020304' WHERE chunk_id = 3`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE vectors SET blob = x'0102' WHERE chunk_id = 4`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE vectors SET blob = 'ééééé' WHERE chunk_id = 5`); err != nil {
		t.Fatal(err)
	}
	var ids []int64
	r := AllVectors()
	for !r.Done() {
		if err := s.ReadVectors(ctx, &r, 7, dims, &page); err != nil {
			t.Fatal(err)
		}
		if len(page.Data) != page.Len()*dims {
			t.Fatalf("a page of %d vectors holds %d bytes", page.Len(), len(page.Data))
		}
		ids = append(ids, page.IDs...)
	}
	if len(ids) != n-3 {
		t.Fatalf("%d vectors read, 3 of %d cannot be compared", len(ids), n)
	}
	for _, id := range ids {
		if id >= 3 && id <= 5 {
			t.Fatalf("chunk %d was read", id)
		}
	}
	set, err := s.Vectors(ctx)
	if err != nil || set.Len() != len(ids) {
		t.Fatalf("the set in memory holds %d, the pages %d (%v)", set.Len(), len(ids), err)
	}
	// The build skips them as well, and still completes.
	built, err := s.BuildVectorIndex(ctx, 2, nil)
	if err != nil || built.Vectors != n-3 {
		t.Fatalf("built %+v, %v", built, err)
	}
	// A list table from somewhere else: a centroid of another size, or more
	// lists than a build makes, is refused, not loaded.
	if _, err := s.db.Exec(`UPDATE vector_lists SET centroid = x'00' WHERE list_id = 2`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.VectorLists(ctx, dims); err == nil {
		t.Fatal("a centroid of the wrong size was loaded")
	}
	if _, err := s.db.Exec(`DELETE FROM vector_lists`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 4097)
		INSERT INTO vector_lists(list_id, centroid, scale) SELECT i, zeroblob(8), 1 FROM n`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.VectorLists(ctx, dims); err == nil || !strings.Contains(err.Error(), "more lists") {
		t.Fatalf("4097 lists: %v", err)
	}
}

// ivfIndexer is an indexer over a folder of one-passage notes that builds
// the approximate index above exactMax vectors.
func ivfIndexer(t *testing.T, notes, exactMax int) (*Indexer, string, *llmtest.Embedder) {
	t.Helper()
	ix, dir := manyNotes(t, notes, func(i int) string { return note(i) })
	e := &llmtest.Embedder{}
	ix.Embedder = e
	ix.VectorLimits = VectorLimits{MemoryMax: exactMax / 2, ExactMax: exactMax}
	return ix, dir, e
}

func addNotes(t *testing.T, dir string, from, to int) {
	t.Helper()
	for i := from; i < to; i++ {
		write(t, dir, fmt.Sprintf("more/m%04d.md", i), note(1000+i))
	}
}

// 3.3: the approximate index is built above the second size, new vectors
// are assigned, a large drift rebuilds it, a change of model discards it,
// and it is never built at or below that size.
func TestIndexerKeepsTheVectorIndexFresh(t *testing.T) {
	ix, dir, embedder := ivfIndexer(t, 120, 100)
	var phases []Progress
	ix.OnProgress = func(p Progress) {
		if p.Phase == "ivf" {
			phases = append(phases, p)
		}
	}

	// Above the size: built, and reported.
	first := mustRun(t, ix)
	state, st := vectorState(t, ix.Store)
	if first.VectorIndex != VectorKindIVF || first.VectorBuild <= 0 || first.VectorLists != 64 || first.VectorIndexBytes <= 0 ||
		first.VectorAssigned != 0 || first.Warning != "" {
		t.Fatalf("first run: %+v", first)
	}
	if !state.Valid(st) || st.Vectors != first.Chunks || state.Count != st.Vectors || state.Model != embedder.Model() ||
		state.Backend != embedder.Backend() || state.Dims != llmtest.Dims {
		t.Fatalf("state after the first run: %+v, %+v", state, st)
	}
	if len(phases) < 2 || phases[0].Done != 0 || phases[len(phases)-1].Done != st.Vectors || phases[len(phases)-1].Total != st.Vectors {
		t.Fatalf("progress: %+v", phases)
	}
	builtAt := state.BuiltNS

	// Nothing new: nothing is done, and the index stays valid.
	phases = nil
	same := mustRun(t, ix)
	if same.VectorIndex != VectorKindIVF || same.VectorBuild != 0 || same.VectorAssigned != 0 || len(phases) != 0 {
		t.Fatalf("an unchanged run: %+v, progress %+v", same, phases)
	}

	// A few new passages, under 20 percent: assigned to their nearest lists.
	addNotes(t, dir, 0, 10)
	few := mustRun(t, ix)
	state, st = vectorState(t, ix.Store)
	mapped, _, recorded := mapCounts(t, ix.Store)
	if few.Embedded != 10 || few.VectorAssigned != 10 || few.VectorBuild != 0 || few.VectorIndex != VectorKindIVF {
		t.Fatalf("a small run: %+v", few)
	}
	if !state.Valid(st) || state.BuiltNS != builtAt || state.Assigned != 10 || state.Count != st.Vectors ||
		mapped != st.Vectors || recorded != st.Vectors {
		t.Fatalf("state after a small run: %+v, %d mapped, %d recorded of %d", state, mapped, recorded, st.Vectors)
	}

	// The drift adds up across runs: 10 + 17 of 147 is still under a fifth,
	// 10 + 17 + 8 of 155 is over it, though no run added a fifth by itself.
	addNotes(t, dir, 10, 27)
	if sum := mustRun(t, ix); sum.VectorAssigned != 17 || sum.VectorBuild != 0 {
		t.Fatalf("a second small run: %+v", sum)
	}
	addNotes(t, dir, 27, 35)
	drift := mustRun(t, ix)
	state, st = vectorState(t, ix.Store)
	mapped, _, _ = mapCounts(t, ix.Store)
	if drift.VectorBuild <= 0 || drift.VectorAssigned != 0 || !state.Valid(st) || state.Assigned != 0 ||
		state.BuiltNS == builtAt || mapped != st.Vectors {
		t.Fatalf("after the drift passed a fifth: %+v, %+v", drift, state)
	}
	builtAt = state.BuiltNS

	// A removed file: its vectors leave the lists, and the index is brought
	// back in step without a build.
	if err := os.RemoveAll(filepath.Join(dir, "more")); err != nil {
		t.Fatal(err)
	}
	gone := mustRun(t, ix)
	state, st = vectorState(t, ix.Store)
	mapped, _, recorded = mapCounts(t, ix.Store)
	if gone.Removed != 35 || gone.VectorBuild != 0 || gone.VectorIndex != VectorKindIVF || !state.Valid(st) ||
		state.BuiltNS != builtAt || mapped != st.Vectors || recorded != st.Vectors || st.Vectors != 120 {
		t.Fatalf("after removing files: %+v, %+v, %d mapped", gone, state, mapped)
	}

	// A keyword-only run removes vectors and may not touch the lists: the
	// index is behind, so it is not used.
	if err := os.Remove(filepath.Join(dir, "n0000.md")); err != nil {
		t.Fatal(err)
	}
	ix.Embedder = nil
	keyword := mustRun(t, ix)
	if state, st := vectorState(t, ix.Store); state.Valid(st) || keyword.VectorIndex != VectorKindExact || keyword.VectorBuild != 0 {
		t.Fatalf("a keyword-only run: %+v, %+v", keyword, state)
	}
	ix.Embedder = embedder
	if sum := mustRun(t, ix); sum.VectorIndex != VectorKindIVF || sum.VectorBuild != 0 {
		t.Fatalf("the run after it: %+v", sum)
	}

	// Another model: the vectors and the index built from them are
	// discarded together, before anything is embedded again.
	failing := &llmtest.Embedder{Name: "another-model", FailAfter: -1}
	ix.Embedder = failing
	failed := mustRun(t, ix)
	state, st = vectorState(t, ix.Store)
	mapped, lists, _ := mapCounts(t, ix.Store)
	if failed.EmbedError == "" || st.Vectors != 0 || mapped != 0 || lists != 0 || state.State != "" || state.Valid(st) ||
		failed.VectorIndex != VectorKindNone || failed.VectorIndexBytes != 0 {
		t.Fatalf("after a model change that embedded nothing: %+v, %+v, %d mapped, %d lists", failed, state, mapped, lists)
	}
	other := &llmtest.Embedder{Name: "another-model"}
	ix.Embedder = other
	changed := mustRun(t, ix)
	state, st = vectorState(t, ix.Store)
	if changed.Embedded != changed.Chunks || changed.VectorBuild <= 0 || !state.Valid(st) || state.Model != "another-model" {
		t.Fatalf("after re-embedding with another model: %+v, %+v", changed, state)
	}

	// At or below the size nothing is built; what is there is left, unused.
	ix.VectorLimits = VectorLimits{MemoryMax: 10, ExactMax: 1000}
	small := mustRun(t, ix)
	mapped, _, _ = mapCounts(t, ix.Store)
	if small.VectorIndex != VectorKindExact || small.VectorBuild != 0 || mapped != st.Vectors {
		t.Fatalf("below the size: %+v, %d mapped", small, mapped)
	}
	ix.VectorLimits = VectorLimits{MemoryMax: 1000, ExactMax: 2000}
	if sum := mustRun(t, ix); sum.VectorIndex != VectorKindMemory || sum.VectorIndexBytes != int64(st.Vectors)*(llmtest.Dims+16) {
		t.Fatalf("a small corpus: %+v", sum)
	}
}

// 3.3: a build that fails is a warning, the run completes, and the exact
// scan is what a query uses. A build that is interrupted ends the run as
// cancelled, with the files it indexed kept.
func TestFailedBuildIsAWarning(t *testing.T) {
	ix, _, _ := ivfIndexer(t, 60, 40)
	if _, err := ix.Store.db.Exec(`CREATE TRIGGER refuse BEFORE INSERT ON vector_map BEGIN SELECT RAISE(ABORT, 'injected'); END`); err != nil {
		t.Fatal(err)
	}
	sum := mustRun(t, ix)
	if !strings.Contains(sum.Warning, "the approximate vector index could not be built") || !strings.Contains(sum.Warning, "injected") ||
		sum.VectorIndex != VectorKindExact || sum.VectorBuild != 0 || sum.Embedded != sum.Chunks || sum.Cancelled {
		t.Fatalf("a failed build: %+v", sum)
	}
	if state, st := vectorState(t, ix.Store); state.Valid(st) || state.State != "building" {
		t.Fatalf("state after a failed build: %+v", state)
	}
	if _, err := ix.Store.db.Exec(`DROP TRIGGER refuse`); err != nil {
		t.Fatal(err)
	}

	// Interrupted while it builds.
	ctx, cancel := context.WithCancel(context.Background())
	ix.OnProgress = func(p Progress) {
		if p.Phase == "ivf" {
			cancel()
		}
	}
	sum, err := ix.Run(ctx)
	if !errors.Is(err, context.Canceled) || !sum.Cancelled || sum.VectorIndex != VectorKindExact || sum.Files != 60 {
		t.Fatalf("an interrupted build: %+v, %v", sum, err)
	}
	if state, st := vectorState(t, ix.Store); state.Valid(st) {
		t.Fatalf("state after an interrupted build: %+v", state)
	}
	ix.OnProgress = nil
	if sum := mustRun(t, ix); sum.VectorIndex != VectorKindIVF || sum.VectorBuild <= 0 || sum.Warning != "" {
		t.Fatalf("the run after: %+v", sum)
	}

	// Lists that cannot take new vectors are replaced by a build.
	if _, err := ix.Store.db.Exec(`DELETE FROM vector_lists WHERE list_id = 1`); err != nil {
		t.Fatal(err)
	}
	if err := ix.Store.SetMeta(MetaVectorIndexCount, "59"); err != nil {
		t.Fatal(err)
	}
	if sum := mustRun(t, ix); sum.VectorBuild <= 0 || sum.VectorIndex != VectorKindIVF {
		t.Fatalf("after damaged lists: %+v", sum)
	}
}

// A chunk-setting change that keeps the chunk count rebuilds every file. The
// record of the approximate index goes with the vectors: the rebuilt corpus
// must not look covered while no vector is in a list yet.
func TestChunkSettingsInvalidateTheVectorIndex(t *testing.T) {
	ix, _, _ := ivfIndexer(t, 120, 100)
	if first := mustRun(t, ix); first.VectorIndex != VectorKindIVF {
		t.Fatalf("first run: %+v", first)
	}
	state, st := vectorState(t, ix.Store)
	if !state.Valid(st) {
		t.Fatalf("after the first run: %+v", state)
	}

	ix.Settings.MinPageChars++ // a new fingerprint, the same chunks
	var (
		atBuild bool
		valid   bool
		mapped  int
	)
	ix.OnProgress = func(p Progress) {
		if p.Phase != "ivf" || atBuild {
			return
		}
		atBuild = true
		s, err := ix.Store.VectorIndexState(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		es, err := ix.Store.Embedding()
		if err != nil {
			t.Fatal(err)
		}
		mapped, _, _ = mapCounts(t, ix.Store)
		valid = s.Valid(es)
	}
	second := mustRun(t, ix)
	if !atBuild || valid || mapped != 0 {
		t.Fatalf("at the build: valid %v, %d mapped", valid, mapped)
	}
	if second.VectorIndex != VectorKindIVF || second.VectorBuild <= 0 {
		t.Fatalf("the run after: %+v", second)
	}
	if state, st := vectorState(t, ix.Store); !state.Valid(st) {
		t.Fatalf("after the rebuild: %+v", state)
	}
}

// A run that removes every note drops the record of the approximate index. A
// restored folder reaches the old count, and must build a new index instead of
// reusing a record whose lists hold nothing.
func TestEmptyFolderDropsTheVectorIndex(t *testing.T) {
	ix, dir, _ := ivfIndexer(t, 120, 100)
	if first := mustRun(t, ix); first.VectorIndex != VectorKindIVF {
		t.Fatalf("first run: %+v", first)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if err := os.Remove(filepath.Join(dir, e.Name())); err != nil {
			t.Fatal(err)
		}
	}
	empty := mustRun(t, ix)
	state, st := vectorState(t, ix.Store)
	mapped, lists, _ := mapCounts(t, ix.Store)
	if state.State != "" || state.Valid(st) || mapped != 0 || lists != 0 || empty.VectorIndex != VectorKindNone {
		t.Fatalf("after the empty run: %+v, %d mapped, %d lists, %+v", state, mapped, lists, empty)
	}

	// The same notes come back: the count matches the old record, but the
	// record is gone and the build starts from nothing.
	for i := 0; i < 120; i++ {
		write(t, dir, fmt.Sprintf("n%04d.md", i), note(i))
	}
	var atBuild, valid bool
	ix.OnProgress = func(p Progress) {
		if p.Phase != "ivf" || atBuild {
			return
		}
		atBuild = true
		s, err := ix.Store.VectorIndexState(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		es, err := ix.Store.Embedding()
		if err != nil {
			t.Fatal(err)
		}
		valid = s.Valid(es)
	}
	restored := mustRun(t, ix)
	if !atBuild || valid {
		t.Fatalf("the restored folder reused the old record: at build %v, valid %v", atBuild, valid)
	}
	state, st = vectorState(t, ix.Store)
	if restored.VectorIndex != VectorKindIVF || restored.VectorBuild <= 0 || !state.Valid(st) || state.Count != st.Vectors {
		t.Fatalf("after restoring: %+v, %+v", restored, state)
	}
}

// A build that stops before the assignment starts leaves the state building,
// not the complete record of the index it was replacing.
func TestCancelledBuildBeforeAssignmentIsNotValid(t *testing.T) {
	const n, dims = 12_000, 16
	s := syntheticStore(t, n, dims)
	ctx := context.Background()
	if _, err := s.BuildVectorIndex(ctx, 2, nil); err != nil {
		t.Fatal(err)
	}
	buildCtx, cancel := context.WithCancel(ctx)
	_, err := s.BuildVectorIndex(buildCtx, 2, func(done, total int) {
		if done == 0 {
			cancel()
		}
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("a build cancelled before the assignment: %v", err)
	}
	state, st := vectorState(t, s)
	if state.State != "building" || state.Valid(st) {
		t.Fatalf("state after the cancel: %+v", state)
	}
	if p, err := s.PlanVectors(ctx, st, VectorLimits{MemoryMax: 100, ExactMax: 1000}); err != nil || p.Kind != VectorKindExact {
		t.Fatalf("plan: %+v, %v", p, err)
	}
}
