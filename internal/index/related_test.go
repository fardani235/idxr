package index

import (
	"context"
	"errors"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"idxr/internal/llm/llmtest"
	"idxr/internal/tokenizer"
	"idxr/internal/vec"
)

// outside are the chunk ids of every passage that is not in the file at
// path, the reference the reads outside a file are checked against.
func outside(t *testing.T, s *Store, path string) map[int64]bool {
	t.Helper()
	rows, err := s.db.Query(`SELECT id FROM chunks WHERE path <> ?`, path)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out[id] = true
	}
	return out
}

// storedQuery is the stored vector of a passage as a query.
func storedQuery(t *testing.T, s *Store, id int64) []float32 {
	t.Helper()
	var blob []byte
	if err := s.db.QueryRow(`SELECT blob FROM vectors WHERE chunk_id = ?`, id).Scan(&blob); err != nil {
		t.Fatal(err)
	}
	q := make([]float32, len(blob))
	for i, b := range blob {
		q[i] = float32(int8(b))
	}
	return q
}

func chunkOf(t *testing.T, s *Store, path string) int64 {
	t.Helper()
	var id int64
	if err := s.db.QueryRow(`SELECT min(id) FROM chunks WHERE path = ?`, path).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return id
}

// related-notes 1.1: the scan outside a file scores every vector but the
// file's, agrees with the exact scan in memory, and leaves the file out
// before the limit, so its passages take no place.
func TestRelatedScoreVectorsOutsideFile(t *testing.T) {
	emb := &llmtest.Embedder{}
	s := filterCorpus(t, emb)
	ctx := context.Background()
	const cited = "projects/alpha/plan.md"
	src := chunkOf(t, s, cited)
	q := storedQuery(t, s, src)

	// The reference: the exact scan in memory over the same passages.
	all, err := s.Vectors(ctx)
	if err != nil {
		t.Fatal(err)
	}
	keep := outside(t, s, cited)
	set := &vec.Set{Dims: all.Dims}
	for i, id := range all.IDs {
		if keep[id] {
			set.Add(id, append([]int8(nil), all.Data[i*all.Dims:(i+1)*all.Dims]...), 1)
		}
	}
	for _, c := range []struct {
		k   int
		min float32
	}{{60, -1}, {3, -1}, {1, -1}, {60, 0.3}, {60, 0.99}} {
		want, err := set.TopK(ctx, q, c.k, c.min)
		if err != nil {
			t.Fatal(err)
		}
		got, err := s.ScoreVectorsOutsideFile(ctx, cited, q, c.k, c.min)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(got, want) {
			t.Fatalf("k %d, min %v:\n got %v\nwant %v", c.k, c.min, got, want)
		}
		for _, sc := range got {
			if !keep[sc.ID] {
				t.Fatalf("the cited file's passage %d was scored", sc.ID)
			}
		}
	}
	// The cited passage is the nearest to itself; with one place to give,
	// the place goes to another file.
	one, err := s.ScoreVectorsOutsideFile(ctx, cited, q, 1, -1)
	if err != nil || len(one) != 1 || one[0].ID == src {
		t.Fatalf("k 1: %v %v", one, err)
	}

	// The scan reads a page at a time and gives the same list.
	want, err := s.ScoreVectorsOutsideFile(ctx, cited, q, 60, -1)
	if err != nil {
		t.Fatal(err)
	}
	restore := SetVectorLimitsForTest(VectorLimits{Page: 2})
	paged, err := s.ScoreVectorsOutsideFile(ctx, cited, q, 60, -1)
	restore()
	if err != nil || !reflect.DeepEqual(paged, want) || len(want) != len(keep) {
		t.Fatalf("paged %v, whole %v (%d passages outside), %v", paged, want, len(keep), err)
	}

	// Equal scores are in chunk id order.
	ids := slices.Sorted(func(yield func(int64) bool) {
		for id := range keep {
			if !yield(id) {
				return
			}
		}
	})
	if _, err := s.db.Exec(`UPDATE vectors SET blob = (SELECT blob FROM vectors WHERE chunk_id = ?1), scale = (SELECT scale FROM vectors WHERE chunk_id = ?1)
		WHERE chunk_id IN (?2, ?3)`, src, ids[1], ids[3]); err != nil {
		t.Fatal(err)
	}
	tied, err := s.ScoreVectorsOutsideFile(ctx, cited, q, 60, -1)
	if err != nil || len(tied) < 2 || tied[0].ID != ids[1] || tied[1].ID != ids[3] || tied[0].Score != tied[1].Score {
		t.Fatalf("ties: %v (ids %v), %v", tied, ids, err)
	}

	// What cannot be scanned.
	if got, err := s.ScoreVectorsOutsideFile(ctx, cited, q, 0, -1); err != nil || got != nil {
		t.Fatalf("k 0: %v %v", got, err)
	}
	if _, err := s.ScoreVectorsOutsideFile(ctx, "", q, 60, -1); err == nil {
		t.Fatal("a scan without a file ran")
	}
	if _, err := s.ScoreVectorsOutsideFile(ctx, cited, q[:3], 60, -1); err == nil {
		t.Fatal("a query of another size was scored")
	}
	if got, err := s.ScoreVectorsOutsideFile(ctx, cited, make([]float32, len(q)), 60, -1); err != nil || got != nil {
		t.Fatalf("a query with no direction: %v %v", got, err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.ScoreVectorsOutsideFile(cancelled, cited, q, 60, -1); !errors.Is(err, context.Canceled) {
		t.Fatalf("a cancelled scan: %v", err)
	}
	// A path that is no file of the index leaves nothing out.
	every, err := s.ScoreVectorsOutsideFile(ctx, "nowhere.md", q, 60, -1)
	if total := len(outside(t, s, "")); err != nil || len(every) != total || total <= len(keep) {
		t.Fatalf("outside a file that is not there: %d of %d, %v", len(every), total, err)
	}
}

// related-notes 1.1: the keyword search outside a file leaves the file out
// before the limit, and builds its expression for the recorded tokenizer.
func TestRelatedSearchKeywordOutsideFile(t *testing.T) {
	s := filterCorpus(t, nil)
	ctx := context.Background()
	const cited = "projects/alpha/plan.md"
	build := func(typ tokenizer.Type) (string, bool) {
		if typ != tokenizer.English {
			t.Fatalf("built for %q, the index records english", typ)
		}
		return `"pricing"`, true
	}
	whole, err := s.SearchKeywordFor(ctx, 50, build)
	if err != nil {
		t.Fatal(err)
	}
	var want []int64
	for _, h := range whole {
		if h.Path != cited {
			want = append(want, h.ChunkID)
		}
	}
	if len(want) >= len(whole) || len(want) < 5 {
		t.Fatalf("fixture: %d of %d hits outside the cited file", len(want), len(whole))
	}
	ids := func(hits []Hit) []int64 {
		var out []int64
		for _, h := range hits {
			if h.Path == cited {
				t.Fatalf("the cited file was found: %+v", h)
			}
			if h.Text == "" || h.Kind == "" {
				t.Fatalf("a hit without its fields: %+v", h)
			}
			out = append(out, h.ChunkID)
		}
		return out
	}
	got, err := s.SearchKeywordForOutsideFile(ctx, 50, cited, build)
	if err != nil || !reflect.DeepEqual(ids(got), want) {
		t.Fatalf("got %v, want %v, %v", ids(got), want, err)
	}
	// The limit counts the other files' passages only.
	for limit := 1; limit <= len(want); limit++ {
		got, err := s.SearchKeywordForOutsideFile(ctx, limit, cited, build)
		if err != nil || !reflect.DeepEqual(ids(got), want[:limit]) {
			t.Fatalf("limit %d: got %v, want %v, %v", limit, ids(got), want[:limit], err)
		}
	}
	// No searchable word, no limit, and no file.
	if got, err := s.SearchKeywordForOutsideFile(ctx, 50, cited, func(tokenizer.Type) (string, bool) { return "", false }); err != nil || got != nil {
		t.Fatalf("nothing to search for: %v %v", got, err)
	}
	if got, err := s.SearchKeywordForOutsideFile(ctx, 0, cited, build); err != nil || got != nil {
		t.Fatalf("limit 0: %v %v", got, err)
	}
	if _, err := s.SearchKeywordForOutsideFile(ctx, 50, "", build); err == nil {
		t.Fatal("a search without a file ran")
	}
	// The recorded tokenizer is the one the expression is built for.
	if err := s.RebuildKeyword(ctx, tokenizer.Trigram); err != nil {
		t.Fatal(err)
	}
	var built tokenizer.Type
	if _, err := s.SearchKeywordForOutsideFile(ctx, 50, cited, func(typ tokenizer.Type) (string, bool) {
		built = typ
		return `"pricing"`, true
	}); err != nil || built != tokenizer.Trigram {
		t.Fatalf("built for %q, %v", built, err)
	}
}

// related-notes 1.1: the path of the cited file is a value, never query
// text, and is compared byte for byte.
func TestRelatedOutsideFileValuesAreLiterals(t *testing.T) {
	s := filterCorpus(t, nil)
	ctx := context.Background()
	build := func(tokenizer.Type) (string, bool) { return `"pricing"`, true }
	whole, err := s.SearchKeywordFor(ctx, 50, build)
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{`x' OR '1'='1`, `%`, `projects/%`, `*`, `projects/alpha/PLAN.md`, `projects/alpha`,
		`'; DROP TABLE chunks; --`, "projects/alpha/plan.md\x00", strings.Repeat("a", 5000)} {
		got, err := s.SearchKeywordForOutsideFile(ctx, 50, path, build)
		if err != nil || len(got) != len(whole) {
			t.Fatalf("outside %q: %d of %d hits, %v", path, len(got), len(whole), err)
		}
		var all []int64
		for _, h := range whole {
			all = append(all, h.ChunkID)
		}
		hits, err := s.HitsByIDOutsideFile(ctx, all, path)
		if err != nil || len(hits) != len(whole) {
			t.Fatalf("load outside %q: %d of %d, %v", path, len(hits), len(whole), err)
		}
	}
	if _, chunks, err := s.Counts(); err != nil || chunks == 0 {
		t.Fatalf("the passages are gone: %d %v", chunks, err)
	}
}

// related-notes 1.1: a load outside a file keeps the order asked for and
// skips the file's passages and the ids that are not there.
func TestRelatedHitsByIDOutsideFile(t *testing.T) {
	s := filterCorpus(t, nil)
	ctx := context.Background()
	const cited = "projects/alpha/plan.md"
	var ids []int64
	for id := range outside(t, s, "") {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	slices.Reverse(ids)
	hits, err := s.HitsByIDOutsideFile(ctx, append([]int64{987654321}, ids...), cited)
	if err != nil {
		t.Fatal(err)
	}
	keep := outside(t, s, cited)
	var want []int64
	for _, id := range ids {
		if keep[id] {
			want = append(want, id)
		}
	}
	var got []int64
	for _, h := range hits {
		got = append(got, h.ChunkID)
	}
	if !reflect.DeepEqual(got, want) || len(want) == 0 || len(want) >= len(ids) {
		t.Fatalf("got %v, want %v", got, want)
	}
	if hits, err := s.HitsByIDOutsideFile(ctx, nil, cited); err != nil || hits != nil {
		t.Fatalf("no ids: %v %v", hits, err)
	}
	if _, err := s.HitsByIDOutsideFile(ctx, ids, ""); err == nil {
		t.Fatal("a load without a file ran")
	}
}

// related-notes 1.1: the reads outside a file write nothing, through an
// index opened read-only.
func TestRelatedOutsideFileReadsOnly(t *testing.T) {
	file := builtIndex(t)
	dir := filepath.Dir(file)
	sum, before := fileSum(t, file), snapshot(t, dir)
	s, err := OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	hits, err := s.SearchKeywordForOutsideFile(ctx, 60, "pricing.md", func(tokenizer.Type) (string, bool) { return `"tomatoes" OR "pricing"`, true })
	if err != nil {
		t.Fatal(err)
	}
	var ids []int64
	for _, h := range hits {
		if h.Path == "pricing.md" {
			t.Fatalf("the cited file was found: %+v", h)
		}
		ids = append(ids, h.ChunkID)
	}
	if _, err := s.HitsByIDOutsideFile(ctx, ids, "pricing.md"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.ScoreVectorsOutsideFile(ctx, "pricing.md", []float32{1, 2, 3}, 60, 0); err != nil {
		t.Fatalf("a scan of an index without vectors: %v", err)
	}
	s.Close()
	if fileSum(t, file) != sum || !reflect.DeepEqual(snapshot(t, dir), before) {
		t.Fatal("the reads changed the index or its directory")
	}
}
