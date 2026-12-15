package index

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"idxr/internal/llm/llmtest"
)

// corpus-contents 1.2: a file filter is the whole path, case for case.
// Repeated values are alternatives, and it combines with the other fields.
func TestFileFilter(t *testing.T) {
	s := filterCorpus(t, nil)
	cases := []struct {
		name string
		f    Filter
		want []string
	}{
		{"an exact path", Filter{Files: []string{"projects/alpha/plan.md"}}, []string{"projects/alpha/plan.md"}},
		{"a prefix is another path", Filter{Files: []string{"projects/alpha/plan"}}, nil},
		{"a folder is not a file", Filter{Files: []string{"projects/alpha"}}, nil},
		{"a longer path is another path", Filter{Files: []string{"projects/alpha/plan.md.bak"}}, nil},
		{"another case is another path", Filter{Files: []string{"Projects/Alpha/Plan.md"}}, nil},
		{"the case of the stored path", Filter{Files: []string{"Projects/alpha/caps.md"}}, []string{"Projects/alpha/caps.md"}},
		{"a root file", Filter{Files: []string{"report.md"}}, []string{"report.md"}},
		{"a non-ascii path", Filter{Files: []string{"ñotes/café/menu.md"}}, []string{"ñotes/café/menu.md"}},
		{"two alternatives", Filter{Files: []string{"projects/beta/notes.md", "report.md"}},
			[]string{"projects/beta/notes.md", "report.md"}},
		{"one of two is unknown", Filter{Files: []string{"nowhere.md", "report.md"}}, []string{"report.md"}},
		{"file and heading", Filter{Files: []string{"projects/alpha/plan.md"}, Headings: []string{"pricing"}},
			[]string{"projects/alpha/plan.md"}},
		{"file and a heading it does not have", Filter{Files: []string{"projects/alpha/plan.md"}, Headings: []string{"release"}}, nil},
		{"file and its folder", Filter{Files: []string{"projects/alpha/plan.md"}, Folders: []string{"projects"}},
			[]string{"projects/alpha/plan.md"}},
		{"file outside the folder", Filter{Files: []string{"projects/alpha/plan.md"}, Folders: []string{"projects/beta"}}, nil},
		{"file and kind", Filter{Files: []string{"report.md", "projects/alpha/plan.md"}, Kinds: []string{"pdf"}}, []string{"report.md"}},
		{"file and a date", Filter{Files: []string{"projects/alpha/plan.md"}, After: jan(6)}, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if got := filteredPaths(t, s, `"pricing"`, c.f); !reflect.DeepEqual(got, c.want) {
				t.Errorf("got %q\nwant %q", got, c.want)
			}
		})
	}
	if (Filter{Files: []string{"a"}}).Empty() {
		t.Fatal("a file filter is empty")
	}
	// A value is a literal: SQL, a wildcard, and a NUL do nothing.
	for _, v := range []string{"x' OR 1=1 --", "%", "projects/alpha/%", "*", "report.md' --", "report.md\x00", "report_md", ""} {
		if got := filteredPaths(t, s, `"pricing"`, Filter{Files: []string{v}}); len(got) != 0 {
			t.Errorf("%q matched %q", v, got)
		}
	}
	if got := filteredPaths(t, s, `"pricing"`, Filter{}); len(got) != 7 {
		t.Fatalf("after the literals: %q", got)
	}
}

// The exact vector scan and the load by id see the file filter as the
// keyword search does.
func TestFileFilterInTheVectorScan(t *testing.T) {
	s := filterCorpus(t, &llmtest.Embedder{})
	ctx := context.Background()
	q := llmtest.Embed("what does it cost")
	defer SetVectorLimitsForTest(VectorLimits{Page: 2})()
	for name, f := range map[string]Filter{
		"one file":         {Files: []string{"projects/alpha/plan.md"}},
		"two files":        {Files: []string{"projects/alpha/plan.md", "report.md"}},
		"file and heading": {Files: []string{"projects/alpha/plan.md"}, Headings: []string{"pricing"}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := s.ScoreFilteredVectors(ctx, f, q, 60, -1)
			if err != nil {
				t.Fatal(err)
			}
			want := reference(t, s, f, q, 60, -1)
			if !reflect.DeepEqual(got, want) || len(got) == 0 {
				t.Fatalf("got  %v\nwant %v", got, want)
			}
			ids := make([]int64, len(got))
			for i, sc := range got {
				ids[i] = sc.ID
			}
			hits, err := s.HitsByIDFiltered(ctx, ids, f)
			if err != nil || len(hits) != len(ids) {
				t.Fatalf("%d hits of %d, %v", len(hits), len(ids), err)
			}
			allowed := map[string]bool{}
			for _, p := range f.Files {
				allowed[p] = true
			}
			for _, h := range hits {
				if !allowed[h.Path] {
					t.Fatalf("%s is not a filtered file", h.Path)
				}
			}
		})
	}
	for _, f := range []Filter{{Files: []string{"projects/alpha/plan"}}, {Files: []string{"PROJECTS/ALPHA/PLAN.MD"}}} {
		got, err := s.ScoreFilteredVectors(ctx, f, q, 10, -1)
		if err != nil || got != nil {
			t.Fatalf("%+v: %v, %v", f, got, err)
		}
	}
	// A passage of another file is not loaded under the filter.
	other := matching(t, s, Filter{Files: []string{"report.md"}})
	var ids []int64
	for id := range other {
		ids = append(ids, id)
	}
	hits, err := s.HitsByIDFiltered(ctx, ids, Filter{Files: []string{"projects/alpha/plan.md"}})
	if err != nil || len(hits) != 0 {
		t.Fatalf("%v, %v", hits, err)
	}
}

func outlineOf(t *testing.T, s *Store) []OutlineFile {
	t.Helper()
	out, err := s.Outline(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// corpus-contents 1.1: the outline is every file with its kind, status, and
// page count, and a Markdown file's sections in file order. A PDF's page
// rows are not sections, and a file with no text is still listed.
func TestOutline(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("Rollback is a redeploy of the previous image tag, and nothing else. ", 60)
	write(t, dir, "projects/alpha/plan.md", "Text before any heading, long enough to be a passage of its own.\n\n"+
		"# Plan\n\nThe plan for alpha is written here in one paragraph.\n\n## Pricing\n\n"+long+"\n\n## Empty\n\n## Decision\n\nThe decision was to ship in March.\n")
	write(t, dir, "notes/inbox.md", "# Inbox\n\nThings to read later, when there is time for them.\n")
	write(t, dir, "paper.pdf", "%PDF-1.4 stand-in; the fake extractor ignores it")
	write(t, dir, "scan.pdf", "%PDF-1.4 stand-in with no text")
	write(t, dir, "Zeta.md", "# Zeta\n\nA root file whose name starts with a capital letter.\n")
	ix := newIndexer(t, dir)
	ix.PDF = pagesPDF(t, "Page one has a full paragraph of real text about quokkas.", "  ",
		"Page three has plenty of real text about wombats too.")
	mustRun(t, ix)
	s := ix.Store
	// The fake extractor gives both PDFs the same pages; one is recorded as
	// a file that produced no text, as a scanned PDF is.
	if _, err := s.db.Exec(`DELETE FROM chunks WHERE file_id = (SELECT id FROM files WHERE path = 'scan.pdf')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`DELETE FROM chunk_sections WHERE file_id = (SELECT id FROM files WHERE path = 'scan.pdf')`); err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`UPDATE files SET status = ?, pages = 2 WHERE path = 'scan.pdf'`, StatusNoText); err != nil {
		t.Fatal(err)
	}

	got := outlineOf(t, s)
	var paths []string
	byPath := map[string]OutlineFile{}
	for _, f := range got {
		paths = append(paths, f.Path)
		byPath[f.Path] = f
	}
	if want := []string{"Zeta.md", "notes/inbox.md", "paper.pdf", "projects/alpha/plan.md", "scan.pdf"}; !reflect.DeepEqual(paths, want) {
		t.Fatalf("paths %q", paths)
	}

	plan := byPath["projects/alpha/plan.md"]
	if plan.Kind != "markdown" || plan.Status != StatusOK || plan.Pages != 0 {
		t.Fatalf("plan %+v", plan)
	}
	var headings []string
	for _, sec := range plan.Sections {
		headings = append(headings, sec.Heading)
		if sec.Page != 0 || sec.FirstLine < 1 || sec.LastLine < sec.FirstLine {
			t.Errorf("section %+v", sec)
		}
	}
	// File order, as the index stores the sections; the long section is one
	// row although it is several passages.
	if want := []string{"", "Plan", "Plan / Pricing", "Plan / Empty", "Plan / Decision"}; !reflect.DeepEqual(headings, want) {
		t.Fatalf("headings %q", headings)
	}
	for i := 1; i < len(plan.Sections); i++ {
		if plan.Sections[i].FirstLine <= plan.Sections[i-1].LastLine {
			t.Errorf("sections overlap or are out of order: %+v", plan.Sections)
		}
	}
	var passages int
	if err := s.db.QueryRow(`SELECT count(*) FROM chunks WHERE path = 'projects/alpha/plan.md'`).Scan(&passages); err != nil || passages <= len(plan.Sections) {
		t.Fatalf("%d passages for %d sections, %v", passages, len(plan.Sections), err)
	}

	paper := byPath["paper.pdf"]
	if paper.Kind != "pdf" || paper.Status != StatusOK || paper.Pages != 3 || len(paper.Sections) != 0 {
		t.Fatalf("paper %+v", paper)
	}
	// The index does hold page rows for it.
	var pageRows int
	if err := s.db.QueryRow(`SELECT count(*) FROM chunk_sections sec JOIN files f ON f.id = sec.file_id WHERE f.path = 'paper.pdf' AND sec.page > 0`).Scan(&pageRows); err != nil || pageRows == 0 {
		t.Fatalf("%d page rows, %v", pageRows, err)
	}
	scan := byPath["scan.pdf"]
	if scan.Kind != "pdf" || scan.Status != StatusNoText || scan.Pages != 2 || len(scan.Sections) != 0 {
		t.Fatalf("scan %+v", scan)
	}
	if inbox := byPath["notes/inbox.md"]; len(inbox.Sections) != 1 || inbox.Sections[0].Heading != "Inbox" {
		t.Fatalf("inbox %+v", inbox)
	}
}

// The outline of an index with no file is empty, and the query writes
// nothing: it runs on a read-only store and leaves the file as it was.
func TestOutlineReadsOnly(t *testing.T) {
	dir := t.TempDir()
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	if got := outlineOf(t, ix.Store); len(got) != 0 {
		t.Fatalf("%+v", got)
	}
	write(t, dir, "a.md", "# A\n\nA note with enough letters to pass the minimum text rule.\n")
	mustRun(t, ix)
	file := ix.Store.Path()
	if err := ix.Store.CheckpointForTest(); err != nil {
		t.Fatal(err)
	}
	if err := ix.Store.Close(); err != nil {
		t.Fatal(err)
	}
	before := dirState(t, filepath.Dir(file))
	ro, err := OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	got := outlineOf(t, ro)
	if err := ro.Close(); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Path != "a.md" || len(got[0].Sections) != 1 {
		t.Fatalf("%+v", got)
	}
	if after := dirState(t, filepath.Dir(file)); !reflect.DeepEqual(before, after) {
		t.Fatalf("the index directory changed:\n%v\n%v", before, after)
	}
}

// dirState is the name, size, and modification time of every entry of dir.
func dirState(t *testing.T, dir string) map[string][2]int64 {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	out := map[string][2]int64{}
	for _, e := range entries {
		info, err := e.Info()
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = [2]int64{info.Size(), info.ModTime().UnixNano()}
	}
	return out
}

// A row that is not what the indexer writes does not break the outline: a
// section row of a PDF without a page, a negative count, and two files that
// sort next to each other keep their own sections.
func TestOutlineOfOddRows(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.md", "# A\n\nThe first note with enough letters to pass the minimum rule.\n")
	write(t, dir, "b.md", "# B\n\nThe second note with enough letters to pass the minimum rule.\n")
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	s := ix.Store
	for _, q := range []string{
		`UPDATE files SET kind = 'pdf', pages = -4 WHERE path = 'b.md'`,
		`UPDATE chunk_sections SET first_line = -3 WHERE file_id = (SELECT id FROM files WHERE path = 'a.md')`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	got := outlineOf(t, s)
	if len(got) != 2 || got[0].Path != "a.md" || got[1].Path != "b.md" {
		t.Fatalf("%+v", got)
	}
	if len(got[0].Sections) != 1 || got[0].Sections[0].FirstLine != 0 {
		t.Fatalf("a.md %+v", got[0])
	}
	if len(got[1].Sections) != 0 || got[1].Pages != 0 {
		t.Fatalf("b.md %+v", got[1])
	}
	// A cancelled read is an error, not a short outline.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if out, err := s.Outline(ctx); err == nil {
		t.Fatalf("no error from a cancelled read: %+v", out)
	}
}
