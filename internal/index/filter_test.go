package index

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sort"
	"testing"
	"time"

	"idxr/internal/llm/llmtest"
	"idxr/internal/vec"
)

// filterCorpus is a folder of notes that all mention pricing, in several
// folders, under several headings, changed on several days. One of them is
// recorded as a PDF, which a folder of Markdown cannot otherwise hold
// without pdftotext.
func filterCorpus(t *testing.T, emb Embedder) *Store {
	t.Helper()
	dir := t.TempDir()
	files := map[string]struct {
		text string
		day  int // in January 2026, UTC
	}{
		"projects/alpha/plan.md":     {"# Plan\n\n## Pricing\n\nThe pricing floor for alpha is ten dollars a month.\n", 5},
		"projects/alpha/deep/x.md":   {"# Deep\n\n## Notes\n\nA pricing note deep inside alpha, about the tiers.\n", 10},
		"projects/alpha-old/plan.md": {"# Old plan\n\n## Pricing\n\nThe old pricing for alpha was five dollars.\n", 15},
		"projects/beta/notes.md":     {"# Beta\n\n## Release\n\nBeta pricing waits for the release of the new tiers.\n", 20},
		"Projects/alpha/caps.md":     {"# Caps\n\n## Pricing\n\nPricing written under a folder with a capital letter.\n", 25},
		"ñotes/café/menu.md":         {"# Menu\n\n## PRICING\n\nThe café pricing is on the board by the door.\n", 28},
		"report.md":                  {"# Report\n\n## Summary\n\nThe pricing report for the year, as a document.\n", 30},
	}
	for rel, f := range files {
		write(t, dir, rel, f.text)
		at := time.Date(2026, 1, f.day, 12, 0, 0, 0, time.UTC)
		if err := os.Chtimes(filepath.Join(dir, rel), at, at); err != nil {
			t.Fatal(err)
		}
	}
	ix := newIndexer(t, dir)
	if emb != nil {
		ix.Embedder = emb
	}
	mustRun(t, ix)
	if _, err := ix.Store.db.Exec(`UPDATE files SET kind = 'pdf' WHERE path = 'report.md'`); err != nil {
		t.Fatal(err)
	}
	return ix.Store
}

func filteredPaths(t *testing.T, s *Store, match string, f Filter) []string {
	t.Helper()
	hits, err := s.SearchKeywordFiltered(context.Background(), match, 50, f)
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	var out []string
	for _, h := range hits {
		if !seen[h.Path] {
			seen[h.Path] = true
			out = append(out, h.Path)
		}
	}
	sort.Strings(out)
	return out
}

func jan(day int) time.Time { return time.Date(2026, 1, day, 0, 0, 0, 0, time.UTC) }

// query-filters 2.1: the predicate for each field, their alternatives and
// combination, and the full-text match alongside.
func TestKeywordFilter(t *testing.T) {
	s := filterCorpus(t, nil)
	all := []string{"Projects/alpha/caps.md", "projects/alpha-old/plan.md", "projects/alpha/deep/x.md", "projects/alpha/plan.md",
		"projects/beta/notes.md", "report.md", "ñotes/café/menu.md"}
	cases := []struct {
		name string
		f    Filter
		want []string
	}{
		{"none", Filter{}, all},
		{"folder at a slash boundary", Filter{Folders: []string{"projects/alpha"}},
			[]string{"projects/alpha/deep/x.md", "projects/alpha/plan.md"}},
		{"folder is case-sensitive", Filter{Folders: []string{"projects"}},
			[]string{"projects/alpha-old/plan.md", "projects/alpha/deep/x.md", "projects/alpha/plan.md", "projects/beta/notes.md"}},
		{"a folder that is a file", Filter{Folders: []string{"report.md"}}, []string{"report.md"}},
		{"a partial name is no folder", Filter{Folders: []string{"projects/alp"}}, nil},
		{"non-ascii folder", Filter{Folders: []string{"ñotes/café"}}, []string{"ñotes/café/menu.md"}},
		{"repeated folders", Filter{Folders: []string{"projects/beta", "ñotes"}},
			[]string{"projects/beta/notes.md", "ñotes/café/menu.md"}},
		{"kind", Filter{Kinds: []string{"pdf"}}, []string{"report.md"}},
		{"both kinds", Filter{Kinds: []string{"markdown", "pdf"}}, all},
		{"heading without case", Filter{Headings: []string{"pricing"}},
			[]string{"Projects/alpha/caps.md", "projects/alpha-old/plan.md", "projects/alpha/plan.md", "ñotes/café/menu.md"}},
		{"heading part of the path", Filter{Headings: []string{"old plan"}}, []string{"projects/alpha-old/plan.md"}},
		{"repeated headings", Filter{Headings: []string{"release", "summary"}}, []string{"projects/beta/notes.md", "report.md"}},
		{"after", Filter{After: jan(25)}, []string{"Projects/alpha/caps.md", "report.md", "ñotes/café/menu.md"}},
		{"before", Filter{Before: jan(10)}, []string{"projects/alpha/plan.md"}},
		{"after is inclusive", Filter{After: time.Date(2026, 1, 20, 12, 0, 0, 0, time.UTC)}, []string{"Projects/alpha/caps.md", "projects/beta/notes.md", "report.md", "ñotes/café/menu.md"}},
		{"before is exclusive", Filter{Before: time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)}, nil},
		{"a range", Filter{After: jan(6), Before: jan(21)},
			[]string{"projects/alpha-old/plan.md", "projects/alpha/deep/x.md", "projects/beta/notes.md"}},
		{"fields combine", Filter{Folders: []string{"projects"}, Headings: []string{"pricing"}, After: jan(6)},
			[]string{"projects/alpha-old/plan.md"}},
		{"a bound far in the past", Filter{After: time.Date(1, 1, 1, 0, 0, 0, 0, time.UTC)}, all},
		{"a bound far in the future", Filter{Before: time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)}, all},
		{"a range before 1678", Filter{Before: time.Date(1000, 1, 1, 0, 0, 0, 0, time.UTC)}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := filteredPaths(t, s, `"pricing"`, c.f); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %q\nwant %q", got, c.want)
			}
		})
	}
	// The full-text match still applies under a filter.
	if got := filteredPaths(t, s, `"tiers"`, Filter{Folders: []string{"projects/alpha"}}); !reflect.DeepEqual(got, []string{"projects/alpha/deep/x.md"}) {
		t.Errorf("tiers in alpha: %q", got)
	}
	// An unfiltered search is the one it was.
	plain, err := s.SearchKeyword(context.Background(), `"pricing"`, 50)
	if err != nil {
		t.Fatal(err)
	}
	empty, err := s.SearchKeywordFiltered(context.Background(), `"pricing"`, 50, Filter{})
	if err != nil || !reflect.DeepEqual(plain, empty) {
		t.Fatalf("an empty filter changed the search: %v", err)
	}
}

// A value is a bound parameter and a literal: no SQL, no LIKE or GLOB
// wildcard, and no full-text syntax in it has any effect.
func TestFilterValuesAreLiterals(t *testing.T) {
	s := filterCorpus(t, nil)
	for _, f := range []Filter{
		{Folders: []string{"x' OR 1=1 --"}},
		{Folders: []string{"projects%"}},
		{Folders: []string{"projects/*"}},
		{Folders: []string{"_rojects"}},
		{Kinds: []string{"markdown' OR '1'='1"}},
		{Headings: []string{"%"}},
		{Headings: []string{"') OR 1=1 --"}},
		{Headings: []string{"pricing\x00"}},
	} {
		if got := filteredPaths(t, s, `"pricing"`, f); len(got) != 0 {
			t.Errorf("%+v matched %q", f, got)
		}
	}
	// The tables are untouched.
	if got := filteredPaths(t, s, `"pricing"`, Filter{}); len(got) != 7 {
		t.Fatalf("after the literals: %q", got)
	}
}

// matching are the chunk ids of the passages f matches, the reference the
// filtered scan is checked against.
func matching(t *testing.T, s *Store, f Filter) map[int64]bool {
	t.Helper()
	pred, args := f.and()
	rows, err := s.db.Query(`SELECT c.id FROM chunks c JOIN files f ON f.id = c.file_id WHERE 1`+pred, args...)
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

// reference is the in-memory exact scan over the vectors f matches.
func reference(t *testing.T, s *Store, f Filter, q []float32, k int, min float32) []vec.Scored {
	t.Helper()
	all, err := s.Vectors(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	keep := matching(t, s, f)
	set := &vec.Set{Dims: all.Dims}
	for i, id := range all.IDs {
		if keep[id] {
			row := make([]int8, all.Dims)
			for j, b := range all.Data[i*all.Dims : (i+1)*all.Dims] {
				row[j] = b
			}
			set.Add(id, row, 1)
		}
	}
	out, err := set.TopK(context.Background(), q, k, min)
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// query-filters 3.1: the filtered scan scores exactly the matching vectors,
// a page at a time, and agrees with the exact scan in memory.
func TestScoreFilteredVectors(t *testing.T) {
	emb := &llmtest.Embedder{}
	s := filterCorpus(t, emb)
	ctx := context.Background()
	q := llmtest.Embed("what does it cost")
	// Pages of two vectors, so every scan reads several.
	defer SetVectorLimitsForTest(VectorLimits{Page: 2})()

	for name, f := range map[string]Filter{
		"folder":         {Folders: []string{"projects/alpha"}},
		"broad":          {Kinds: []string{"markdown", "pdf"}},
		"kind and dates": {Kinds: []string{"markdown"}, After: jan(6), Before: jan(29)},
		"heading":        {Headings: []string{"pricing"}},
	} {
		t.Run(name, func(t *testing.T) {
			for _, k := range []int{1, 3, 60} {
				got, err := s.ScoreFilteredVectors(ctx, f, q, k, 0)
				if err != nil {
					t.Fatal(err)
				}
				want := reference(t, s, f, q, k, 0)
				if !reflect.DeepEqual(got, want) || len(got) == 0 {
					t.Fatalf("k=%d\ngot  %v\nwant %v", k, got, want)
				}
				keep := matching(t, s, f)
				for _, sc := range got {
					if !keep[sc.ID] {
						t.Fatalf("chunk %d does not match the filter", sc.ID)
					}
				}
			}
		})
	}

	t.Run("no match", func(t *testing.T) {
		got, err := s.ScoreFilteredVectors(ctx, Filter{Folders: []string{"nowhere"}}, q, 10, 0)
		if err != nil || got != nil {
			t.Fatalf("%v, %v", got, err)
		}
	})
	t.Run("below the floor", func(t *testing.T) {
		f := Filter{Kinds: []string{"markdown", "pdf"}}
		all, _ := s.ScoreFilteredVectors(ctx, f, q, 60, -1)
		if len(all) < 3 {
			t.Fatalf("%v", all)
		}
		floor := all[1].Score
		got, err := s.ScoreFilteredVectors(ctx, f, q, 60, floor)
		if err != nil {
			t.Fatal(err)
		}
		for _, sc := range got {
			if sc.Score < floor {
				t.Fatalf("%v is below %v", sc, floor)
			}
		}
		if len(got) >= len(all) {
			t.Fatalf("nothing was below the floor: %d of %d", len(got), len(all))
		}
	})
	t.Run("a query with no direction", func(t *testing.T) {
		got, err := s.ScoreFilteredVectors(ctx, Filter{Kinds: []string{"markdown"}}, make([]float32, llmtest.Dims), 10, -1)
		if err != nil || got != nil {
			t.Fatalf("%v, %v", got, err)
		}
	})
	t.Run("a query of another size", func(t *testing.T) {
		if _, err := s.ScoreFilteredVectors(ctx, Filter{Kinds: []string{"markdown"}}, q[:10], 10, -1); err == nil {
			t.Fatal("no error")
		}
	})
	t.Run("an empty filter", func(t *testing.T) {
		if _, err := s.ScoreFilteredVectors(ctx, Filter{}, q, 10, -1); err == nil {
			t.Fatal("an empty filter reached the filtered scan")
		}
	})
}

// A stored row of another size is skipped, and equal scores are ordered by
// chunk id.
func TestScoreFilteredVectorsRowsAndTies(t *testing.T) {
	emb := &llmtest.Embedder{}
	s := filterCorpus(t, emb)
	ctx := context.Background()
	f := Filter{Folders: []string{"projects"}}
	ids := slices.Sorted(func(yield func(int64) bool) {
		for id := range matching(t, s, f) {
			if !yield(id) {
				return
			}
		}
	})
	if len(ids) < 3 {
		t.Fatalf("ids %v", ids)
	}
	// Two passages with the same vector tie; the lower id ranks first.
	if _, err := s.db.Exec(`UPDATE vectors SET blob = (SELECT blob FROM vectors WHERE chunk_id = ?), scale = (SELECT scale FROM vectors WHERE chunk_id = ?) WHERE chunk_id = ?`,
		ids[0], ids[0], ids[2]); err != nil {
		t.Fatal(err)
	}
	// A row of another size is skipped, whatever the dims column says.
	if _, err := s.db.Exec(`UPDATE vectors SET dims = 3, blob = x'010203' WHERE chunk_id = ?`, ids[1]); err != nil {
		t.Fatal(err)
	}
	var stored []byte
	if err := s.db.QueryRow(`SELECT blob FROM vectors WHERE chunk_id = ?`, ids[0]).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	q := make([]float32, len(stored))
	for i, b := range stored {
		q[i] = float32(int8(b))
	}
	got, err := s.ScoreFilteredVectors(ctx, f, q, 60, -1)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) < 2 || got[0].ID != ids[0] || got[1].ID != ids[2] || got[0].Score != got[1].Score {
		t.Fatalf("ties: %v (ids %v)", got, ids)
	}
	for _, sc := range got {
		if sc.ID == ids[1] {
			t.Fatalf("the row of another size was scored: %v", got)
		}
	}
}

// HitsByIDFiltered drops a passage that does not match, so a vector hit is
// never returned under a filter it does not meet.
func TestHitsByIDFiltered(t *testing.T) {
	s := filterCorpus(t, nil)
	ctx := context.Background()
	var ids []int64
	for id := range matching(t, s, Filter{}) {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	hits, err := s.HitsByIDFiltered(ctx, ids, Filter{Folders: []string{"projects/beta"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(hits) == 0 {
		t.Fatal("nothing matched")
	}
	for _, h := range hits {
		if h.Path != "projects/beta/notes.md" {
			t.Fatalf("hit %s", h.Path)
		}
	}
	all, err := s.HitsByID(ctx, ids)
	if err != nil || len(all) != len(ids) {
		t.Fatalf("%d of %d, %v", len(all), len(ids), err)
	}
}

// A section is read for a passage only while it still belongs to the file
// and the heading the passage was found under: a section id that an index
// run gave to another file never stands in for the passage.
func TestSectionTextOf(t *testing.T) {
	s := filterCorpus(t, nil)
	ctx := context.Background()
	hits, err := s.SearchKeywordFiltered(ctx, `"pricing"`, 50, Filter{Folders: []string{"projects/alpha"}})
	if err != nil {
		t.Fatal(err)
	}
	var h Hit
	for _, x := range hits {
		if x.HasSection() {
			h = x
			break
		}
	}
	if !h.HasSection() {
		t.Fatalf("no hit with a section: %+v", hits)
	}
	want, complete, err := s.SectionText(ctx, h.SectionID, 10_000)
	if err != nil || !complete {
		t.Fatalf("%v %v", complete, err)
	}
	if got, ok, err := s.SectionTextOf(ctx, h.SectionID, h.Path, h.SectionHeading, 10_000); err != nil || !ok || got != want {
		t.Fatalf("own section: %q %v %v", got, ok, err)
	}
	for _, c := range []struct{ path, heading string }{
		{"projects/beta/notes.md", h.SectionHeading},
		{h.Path, "Another heading"},
		{"", ""},
	} {
		if got, ok, err := s.SectionTextOf(ctx, h.SectionID, c.path, c.heading, 10_000); err != nil || ok || got != "" {
			t.Fatalf("%+v: %q %v %v", c, got, ok, err)
		}
	}
	// The id now names a section of another file: the passage's file and
	// heading no longer own it.
	if _, err := s.db.Exec(`UPDATE chunk_sections SET file_id = (SELECT id FROM files WHERE path = 'projects/beta/notes.md') WHERE id = ?`, h.SectionID); err != nil {
		t.Fatal(err)
	}
	if got, ok, _ := s.SectionTextOf(ctx, h.SectionID, h.Path, h.SectionHeading, 10_000); ok || got != "" {
		t.Fatalf("a section of another file was read: %q", got)
	}
}
