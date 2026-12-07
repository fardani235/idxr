package index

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

	"idxr/internal/extract"
	"idxr/internal/llm/llmtest"
	"idxr/internal/vec"
)

// sectionRow is a stored section without its id, and the passages that name
// it, by ordinal.
type sectionRow struct {
	Path                string
	Ordinal             int
	Heading             string
	FirstLine, LastLine int
	Page                int
	CharStart, CharEnd  int
	Passages            string
}

func sectionRows(t *testing.T, s *Store) []sectionRow {
	t.Helper()
	rows, err := s.db.Query(`SELECT f.path, sec.ordinal, sec.heading_path, sec.first_line, sec.last_line, sec.page,
			sec.char_start, sec.char_end,
			(SELECT coalesce(group_concat(ordinal), '') FROM (SELECT ordinal FROM chunks WHERE section_id = sec.id ORDER BY ordinal))
		FROM chunk_sections sec JOIN files f ON f.id = sec.file_id ORDER BY f.path, sec.id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []sectionRow
	for rows.Next() {
		var r sectionRow
		if err := rows.Scan(&r.Path, &r.Ordinal, &r.Heading, &r.FirstLine, &r.LastLine, &r.Page, &r.CharStart, &r.CharEnd, &r.Passages); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// checkSections holds an index to what every index of this schema keeps:
// every passage names a section of its own file, with its heading path and
// page; every section has a passage; and a section's lines and characters are
// the union of its passages'.
func checkSections(t *testing.T, s *Store) {
	t.Helper()
	for what, query := range map[string]string{
		"passages without a section": `SELECT count(*) FROM chunks WHERE section_id IS NULL`,
		"passages that name a missing section, another file's, or one with another heading or page": `
			SELECT count(*) FROM chunks c LEFT JOIN chunk_sections sec ON sec.id = c.section_id
			WHERE c.section_id IS NOT NULL AND (sec.id IS NULL OR sec.file_id <> c.file_id
				OR sec.heading_path <> c.heading_path OR sec.page <> c.page)`,
		"sections without a passage": `SELECT count(*) FROM chunk_sections sec
			WHERE NOT EXISTS (SELECT 1 FROM chunks c WHERE c.section_id = sec.id)`,
		"sections whose range is not the union of their passages": `
			SELECT count(*) FROM chunk_sections sec JOIN (
				SELECT section_id, min(first_line) AS fl, max(last_line) AS ll, min(char_start) AS cs, max(char_end) AS ce
				FROM chunks GROUP BY section_id) u ON u.section_id = sec.id
			WHERE u.fl <> sec.first_line OR u.ll <> sec.last_line OR u.cs <> sec.char_start OR u.ce <> sec.char_end`,
		"rows that refer to missing rows": `SELECT count(*) FROM pragma_foreign_key_check`,
	} {
		var n int
		if err := s.db.QueryRow(query).Scan(&n); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if n != 0 {
			t.Fatalf("%d %s", n, what)
		}
	}
	var sections int
	if err := s.db.QueryRow(`SELECT count(*) FROM chunk_sections`).Scan(&sections); err != nil {
		t.Fatal(err)
	}
	if c := countRows(t, s); (c.Chunks > 0) != (sections > 0) {
		t.Fatalf("%d sections for %d passages", sections, c.Chunks)
	}
}

// sectionSchemaOf describes the columns and the indexes of the passage and
// section tables, however the definition was written.
func sectionSchemaOf(t *testing.T, s *Store) string {
	t.Helper()
	var out []string
	for _, query := range []string{
		`SELECT 'chunks.' || name || ' ' || type || ' ' || "notnull" || ' ' || coalesce(dflt_value, '') FROM pragma_table_info('chunks') ORDER BY name`,
		`SELECT 'chunk_sections.' || name || ' ' || type || ' ' || "notnull" || ' ' || coalesce(dflt_value, '') || ' ' || pk FROM pragma_table_info('chunk_sections') ORDER BY name`,
		`SELECT 'fk chunks.' || "from" || ' -> ' || "table" || '.' || "to" || ' ' || on_delete FROM pragma_foreign_key_list('chunks') ORDER BY 1`,
		`SELECT 'fk chunk_sections.' || "from" || ' -> ' || "table" || '.' || "to" || ' ' || on_delete FROM pragma_foreign_key_list('chunk_sections') ORDER BY 1`,
		`SELECT 'index chunks_section ' || group_concat(name) FROM pragma_index_info('chunks_section')`,
		`SELECT 'index chunk_sections_file ' || group_concat(name) FROM pragma_index_info('chunk_sections_file')`,
	} {
		rows, err := s.db.Query(query)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var line sql.NullString
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			out = append(out, line.String)
		}
		if err := rows.Close(); err != nil {
			t.Fatal(err)
		}
	}
	return strings.Join(out, "\n")
}

// vectorSum is a checksum of every stored vector.
func vectorSum(t *testing.T, s *Store) string {
	t.Helper()
	rows, err := s.db.Query(`SELECT chunk_id, dims, scale, hex(blob) FROM vectors ORDER BY chunk_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var (
			id, dims int64
			scale    float64
			blob     string
		)
		if err := rows.Scan(&id, &dims, &scale, &blob); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%d %d %g %s\n", id, dims, scale, blob)
	}
	return b.String()
}

// passageSum is every stored passage as a version 3 build knew it.
func passageSum(t *testing.T, s *Store) string {
	t.Helper()
	rows, err := s.db.Query(`SELECT id, file_id, ordinal, path, text, heading_path, code_langs, first_line, last_line,
		page, char_start, char_end FROM chunks ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var (
			id, file, ordinal, first, last, page, cs, ce int64
			path, text, heading, langs                   string
		)
		if err := rows.Scan(&id, &file, &ordinal, &path, &text, &heading, &langs, &first, &last, &page, &cs, &ce); err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(&b, "%d %d %d %q %q %q %q %d %d %d %d %d\n", id, file, ordinal, path, text, heading, langs, first, last, page, cs, ce)
	}
	return b.String()
}

// rerank-diversity-expansion 1.2: an index a version 3 build wrote is upgraded
// in place by the one step to version 4. Its files, passages, and vectors are
// unchanged, every passage names a section, the sections are the ones the
// chunker gives a newly indexed file, and the next run reads and embeds
// nothing.
func TestVersion3IndexUpgradesInPlace(t *testing.T) {
	if _, err := extract.FindPdftotext(); err != nil {
		t.Skip("pdftotext is not installed")
	}
	rootPath, err := ResolveRoot(copyFixtures(t))
	if err != nil {
		t.Fatal(err)
	}
	_, file := Location(t.TempDir(), rootPath)
	ix := indexerAt(t, rootPath, file)
	ix.Embedder = &llmtest.Embedder{}
	if sum := mustRun(t, ix); sum.Embedded == 0 {
		t.Fatalf("fixture: %+v", sum)
	}
	if err := ix.Store.SetMeta(MetaConfirmedEgress, "confirmed-here"); err != nil {
		t.Fatal(err)
	}
	// What the chunker stored, to compare the backfill with.
	exact := sectionRows(t, ix.Store)
	if len(exact) < 4 {
		t.Fatalf("fixture: %d sections", len(exact))
	}
	makeVersion3(t, ix.Store)
	before := countRows(t, ix.Store)
	vectors, passages := vectorSum(t, ix.Store), passageSum(t, ix.Store)
	definition := ftsDefinition(t, ix.Store)
	ix.Store.Close()
	if before.Chunks == 0 || before.Vectors != before.Chunks || before.FTS != before.Chunks {
		t.Fatalf("fixture: %+v", before)
	}

	// A run that may not write refuses it, changes nothing, and says an
	// upgrade in place is next.
	sum := fileSum(t, file)
	var schema *SchemaError
	if _, err := Open(file); !errors.As(err, &schema) || schema.Found != "3" {
		t.Fatalf("Open: %v", err)
	}
	if _, err := OpenReadOnly(file); !errors.As(err, &schema) || schema.Plan == nil || schema.Plan.Destructive ||
		len(schema.Plan.Steps) != 1 || schema.Plan.From != 3 || schema.Plan.To != 4 {
		t.Fatalf("OpenReadOnly: %v", err)
	}
	if fileSum(t, file) != sum {
		t.Fatal("a refused open changed the index")
	}

	s, rebuilt, err := OpenUpgrade(context.Background(), file)
	if err != nil || rebuilt != "" {
		t.Fatalf("upgrade: rebuilt %q, %v", rebuilt, err)
	}
	if v, _ := s.Meta(MetaSchemaVersion); v != "4" {
		t.Fatalf("version %q", v)
	}
	if after := countRows(t, s); after != before {
		t.Fatalf("rows changed: before %+v after %+v", before, after)
	}
	if vectorSum(t, s) != vectors {
		t.Fatal("the step changed a vector")
	}
	if passageSum(t, s) != passages {
		t.Fatal("the step changed a passage")
	}
	if got := ftsDefinition(t, s); got != definition {
		t.Fatalf("the step changed the table definition:\n%s\n%s", definition, got)
	}
	if err := s.integrity(); err != nil {
		t.Fatal(err)
	}
	if v, _ := s.Meta(MetaConfirmedEgress); v != "confirmed-here" {
		t.Fatalf("the egress confirmation was lost: %q", v)
	}
	checkSections(t, s)
	if got := sectionRows(t, s); !reflect.DeepEqual(got, exact) {
		t.Fatalf("the backfilled sections differ from the chunker's:\n%+v\n%+v", got, exact)
	}
	// The upgraded schema is the one a new index gets.
	fresh, err := Open(filepath.Join(t.TempDir(), "new.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if got, want := sectionSchemaOf(t, s), sectionSchemaOf(t, fresh); got != want || !strings.Contains(got, "index chunks_section section_id,ordinal") {
		t.Fatalf("the upgraded sections differ from a new index's:\n%s\n---\n%s", got, want)
	}
	// A hit carries its section, and the section reads back.
	hits, err := s.SearchKeyword(context.Background(), `"rollback"`, 5)
	if err != nil || len(hits) == 0 || !hits[0].HasSection() || hits[0].SectionHeading != hits[0].HeadingPath {
		t.Fatalf("hits after the upgrade: %+v %v", hits, err)
	}
	if text, complete, err := s.SectionText(context.Background(), hits[0].SectionID, 10_000); err != nil || !complete || !strings.Contains(text, hits[0].Text) {
		t.Fatalf("section text after the upgrade: %q %v %v", text, complete, err)
	}
	s.Close()

	next := indexerAt(t, rootPath, file)
	embedder := &llmtest.Embedder{}
	next.Embedder = embedder
	run := mustRun(t, next)
	if calls, _ := embedder.Counts(); calls != 0 || run.Embedded != 0 || run.Indexed != 0 || run.Rebuilt != "" || run.KeywordRebuilt {
		t.Fatalf("the run after the upgrade: %d embedding calls, %+v", calls, run)
	}
	if after := countRows(t, next.Store); after != before {
		t.Fatalf("rows changed by the run: %+v", after)
	}
	if vectorSum(t, next.Store) != vectors {
		t.Fatal("the run after the upgrade changed a vector")
	}
}

// The backfill starts a section where the heading path or the page changes.
// Two adjacent headings with the same path are one section to it; touching
// the file gives it the chunker's exact sections. An index without passages
// upgrades too.
func TestSectionBackfill(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "twins.md", "# Notes\n\nThe first note is about quokkas and their habits.\n\n# Notes\n\nThe second note is about wombats and their burrows.\n\n# Other\n\nA third section about numbats.\n")
	long := strings.Repeat("A long section about bilbies that runs over several passages. ", 80)
	write(t, dir, "long.md", "Opening words before any heading are a section too.\n\n# Long\n\n"+long+"\n\n## Short\n\nA short part.\n")
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	file := ix.Store.Path()
	exact := sectionRows(t, ix.Store)
	makeVersion3(t, ix.Store)
	// A passage the walk meets with an ordinal that is not unique still gets
	// one section: the order is by ordinal, then by id.
	passages := passageSum(t, ix.Store)
	ix.Store.Close()

	s, _, err := OpenUpgrade(context.Background(), file)
	if err != nil {
		t.Fatal(err)
	}
	checkSections(t, s)
	if passageSum(t, s) != passages {
		t.Fatal("the step changed a passage")
	}
	got := sectionRows(t, s)
	var twins, exactTwins, longPassages int
	for _, r := range got {
		if r.Path == "twins.md" {
			twins++
			if r.Heading == "Notes" && (r.Passages != "0,1" || r.FirstLine != 1 || r.LastLine < 5) {
				t.Fatalf("the merged section: %+v", r)
			}
		}
		if r.Path == "long.md" && r.Heading == "Long" {
			longPassages = strings.Count(r.Passages, ",") + 1
			if r.Ordinal != 2 {
				t.Fatalf("the second section of the file has ordinal %d", r.Ordinal)
			}
		}
	}
	for _, r := range exact {
		if r.Path == "twins.md" {
			exactTwins++
		}
	}
	if twins != 2 || exactTwins != 3 {
		t.Fatalf("twins.md has %d sections after the backfill and %d from the chunker", twins, exactTwins)
	}
	if longPassages < 3 {
		t.Fatalf("the long section holds %d passages", longPassages)
	}
	// The merged section still reads back whole: its two passages are
	// adjacent in the file.
	hits, err := s.SearchKeyword(context.Background(), `"wombats"`, 5)
	if err != nil || len(hits) != 1 {
		t.Fatalf("%+v %v", hits, err)
	}
	text, complete, err := s.SectionText(context.Background(), hits[0].SectionID, 10_000)
	if err != nil || !complete || !strings.Contains(text, "quokkas") || !strings.Contains(text, "wombats") {
		t.Fatalf("merged section text %q %v %v", text, complete, err)
	}
	s.Close()

	// Touching the file re-reads it, and it then has the exact sections.
	write(t, dir, "twins.md", "# Notes\n\nThe first note is about quokkas and their habits.\n\n# Notes\n\nThe second note is about wombats and their burrows!\n\n# Other\n\nA third section about numbats.\n")
	next := indexerAt(t, ix.RootPath, file)
	if sum := mustRun(t, next); sum.Indexed != 1 {
		t.Fatalf("summary %+v", sum)
	}
	checkSections(t, next.Store)
	twins = 0
	for _, r := range sectionRows(t, next.Store) {
		if r.Path == "twins.md" {
			twins++
		}
	}
	if twins != 3 {
		t.Fatalf("twins.md has %d sections after it was read again", twins)
	}

	// An index with no passage at all.
	empty := filepath.Join(t.TempDir(), "empty.sqlite")
	es, err := Open(empty)
	if err != nil {
		t.Fatal(err)
	}
	makeVersion3(t, es)
	es.Close()
	es, rebuilt, err := OpenUpgrade(context.Background(), empty)
	if err != nil || rebuilt != "" {
		t.Fatalf("an empty index: %q %v", rebuilt, err)
	}
	defer es.Close()
	checkSections(t, es)
}

// A step that is interrupted, or meets a row it cannot read, leaves the index
// at version 3 with nothing added.
func TestSectionBackfillFailsWhole(t *testing.T) {
	for name, damage := range map[string]func(t *testing.T, s *Store) context.Context{
		"interrupted": func(t *testing.T, s *Store) context.Context {
			ctx, cancel := context.WithCancel(context.Background())
			cancel()
			return ctx
		},
		"a range that is not a number": func(t *testing.T, s *Store) context.Context {
			if _, err := s.db.Exec(`UPDATE chunks SET char_start = 'here' WHERE id = (SELECT max(id) FROM chunks)`); err != nil {
				t.Fatal(err)
			}
			return context.Background()
		},
	} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			write(t, dir, "a.md", "# One\n\nA note about quokkas and their habits.\n\n# Two\n\nA note about wombats.\n")
			ix := newIndexer(t, dir)
			mustRun(t, ix)
			file := ix.Store.Path()
			makeVersion3(t, ix.Store)
			ctx := damage(t, ix.Store)
			before := countRows(t, ix.Store)
			ix.Store.Close()

			s, rebuilt, err := OpenUpgrade(ctx, file)
			if err == nil || s != nil || rebuilt != "" {
				t.Fatalf("store %v, rebuilt %q, err %v", s, rebuilt, err)
			}
			if upgrade, ok := errors.AsType[*UpgradeError](err); name != "interrupted" && (!ok || upgrade.From != 3 || upgrade.To != 4) {
				t.Fatalf("error %v", err)
			}
			st, found, err := openAny(file)
			if err != nil {
				t.Fatal(err)
			}
			defer st.Close()
			if found != "3" || hasTable(t, st, "chunk_sections") || hasTable(t, st, "chunks_section") {
				t.Fatalf("version %q, sections table %v", found, hasTable(t, st, "chunk_sections"))
			}
			if after := countRows(t, st); after != before {
				t.Fatalf("rows changed: %+v %+v", before, after)
			}
			var columns int
			if err := st.db.QueryRow(`SELECT count(*) FROM pragma_table_info('chunks') WHERE name = 'section_id'`).Scan(&columns); err != nil || columns != 0 {
				t.Fatalf("the column was kept: %d %v", columns, err)
			}
		})
	}
}

// pagesPDF is an extractor that returns the given pages, form feed separated.
func pagesPDF(t *testing.T, pages ...string) extract.PDFExtractor {
	t.Helper()
	fake := filepath.Join(t.TempDir(), "pdftotext")
	out := filepath.Join(t.TempDir(), "pages.txt")
	if err := os.WriteFile(out, []byte(strings.Join(pages, "\f")+"\f"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := "#!/bin/sh\ncat > /dev/null\ncat '" + out + "'\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return extract.PDFExtractor{Program: fake}
}

// rerank-diversity-expansion 1.3: the indexing path writes the sections. A
// Markdown file with two headings has two, each with its heading path and its
// range; a PDF has one per page with text; a file that is read again replaces
// its sections; and removing a file removes its sections and leaves the
// full-text table in step.
func TestIndexerWritesSections(t *testing.T) {
	dir := t.TempDir()
	long := strings.Repeat("Rollback is a redeploy of the previous image tag, and nothing else. ", 60)
	md := "# Deploy\n\nSteps for a production deploy.\n\n## Rollback\n\n" + long + "\n"
	write(t, dir, "deploy.md", md)
	write(t, dir, "paper.pdf", "%PDF-1.4 stand-in; the fake extractor ignores it")
	write(t, dir, "other.md", "# Garden\n\nTomatoes need six hours of sun and regular watering.\n")
	ix := newIndexer(t, dir)
	pageTwo := strings.Repeat("Page two is a long page about numbats and what they eat. ", 60)
	ix.PDF = pagesPDF(t, "Page one has a full paragraph of real text about quokkas.", pageTwo, "  ", "Page four has plenty of real text about wombats too.")
	mustRun(t, ix)
	s := ix.Store
	checkSections(t, s)

	byKey := map[string]sectionRow{}
	for _, r := range sectionRows(t, s) {
		byKey[fmt.Sprintf("%s#%d", r.Path, r.Ordinal)] = r
	}
	if len(byKey) != 6 {
		t.Fatalf("sections %+v", byKey)
	}
	// Markdown: the heading path, the lines, and the characters of each heading.
	first, second := byKey["deploy.md#1"], byKey["deploy.md#2"]
	if first.Heading != "Deploy" || first.Passages != "0" || first.FirstLine != 1 || first.Page != 0 || first.CharStart != 0 {
		t.Fatalf("first section %+v", first)
	}
	if second.Heading != "Deploy / Rollback" || strings.Count(second.Passages, ",") < 2 || second.FirstLine != 5 ||
		second.CharStart != first.CharEnd || second.CharEnd != len([]rune(md)) {
		t.Fatalf("second section %+v (the file has %d characters)", second, len([]rune(md)))
	}
	// PDF: one section per page with text, numbered by the page.
	for page, passages := range map[int]int{1: 1, 2: 3, 4: 1} {
		r, ok := byKey[fmt.Sprintf("paper.pdf#%d", page)]
		if !ok || r.Page != page || r.Heading != "" || r.CharStart != 0 || strings.Count(r.Passages, ",")+1 < passages {
			t.Fatalf("page %d: %+v", page, r)
		}
	}
	if _, ok := byKey["paper.pdf#3"]; ok {
		t.Fatal("the page without text has a section")
	}

	// A hit names its section, by the keyword query and by id.
	hits, err := s.SearchKeyword(context.Background(), `"numbats"`, 1)
	if err != nil || len(hits) != 1 {
		t.Fatalf("%+v %v", hits, err)
	}
	h := hits[0]
	if !h.HasSection() || h.SectionPage != 2 || h.SectionLocator() != "page 2" || h.SectionHeading != "" ||
		h.SectionCharStart != 0 || h.SectionCharEnd != len([]rune(pageTwo)) {
		t.Fatalf("hit %+v", h)
	}
	byID, err := s.HitsByID(context.Background(), []int64{h.ChunkID})
	if err != nil || len(byID) != 1 || byID[0] != h {
		t.Fatalf("by id %+v %v", byID, err)
	}
	hits, _ = s.SearchKeyword(context.Background(), `"redeploy"`, 1)
	if len(hits) != 1 || hits[0].SectionHeading != "Deploy / Rollback" || hits[0].SectionFirstLine != 5 ||
		hits[0].SectionLocator() != fmt.Sprintf("lines 5-%d", hits[0].SectionLastLine) ||
		hits[0].SectionCharStart != second.CharStart || hits[0].SectionCharEnd != second.CharEnd {
		t.Fatalf("markdown hit %+v", hits)
	}

	// A file that is read again replaces its sections.
	oldIDs := sectionIDs(t, s, "deploy.md")
	write(t, dir, "deploy.md", "# Deploy\n\nSteps for a production deploy.\n\n## Rollback\n\nShort now.\n\n## Health\n\nA new part about the health endpoint.\n")
	if sum := mustRun(t, ix); sum.Indexed != 1 {
		t.Fatalf("summary %+v", sum)
	}
	checkSections(t, s)
	newIDs := sectionIDs(t, s, "deploy.md")
	if len(oldIDs) != 2 || len(newIDs) != 3 {
		t.Fatalf("sections before %v, after %v", oldIDs, newIDs)
	}
	var stale int
	if err := s.db.QueryRow(`SELECT count(*) FROM chunk_sections WHERE heading_path = 'Deploy / Rollback' AND char_end > 200`).Scan(&stale); err != nil || stale != 0 {
		t.Fatalf("%d sections of the old text are left, %v", stale, err)
	}
	if got := paths(t, s, `"endpoint"`); len(got) != 1 {
		t.Fatalf("the new section is not found: %v", got)
	}
	if got := paths(t, s, `"redeploy"`); len(got) != 0 {
		t.Fatalf("the old text is still found: %v", got)
	}

	// A removed file takes its sections along, and the full-text table stays
	// in step: mustRun checks its integrity.
	for _, name := range []string{"deploy.md", "paper.pdf"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil {
			t.Fatal(err)
		}
	}
	if sum := mustRun(t, ix); sum.Removed != 2 {
		t.Fatalf("summary %+v", sum)
	}
	checkSections(t, s)
	rows := sectionRows(t, s)
	if len(rows) != 1 || rows[0].Path != "other.md" {
		t.Fatalf("sections after the removal: %+v", rows)
	}
	if c := countRows(t, s); c.Chunks != 1 || c.FTS != 1 {
		t.Fatalf("rows after the removal: %+v", c)
	}
	for _, word := range []string{`"endpoint"`, `"numbats"`} {
		if got := paths(t, s, word); len(got) != 0 {
			t.Fatalf("a removed file is still found by %s: %v", word, got)
		}
	}
	if got := paths(t, s, `"tomatoes"`); len(got) != 1 {
		t.Fatalf("the file that stayed is not found: %v", got)
	}

	// A change of the chunk settings drops every section with every passage.
	ix.Settings.ChunkMaxChars, ix.Settings.ChunkOverlap = 400, 40
	if sum := mustRun(t, ix); sum.Rebuilt == "" {
		t.Fatalf("summary %+v", sum)
	}
	checkSections(t, s)
	if rows := sectionRows(t, s); len(rows) != 1 {
		t.Fatalf("sections after the rebuild: %+v", rows)
	}
}

func sectionIDs(t *testing.T, s *Store, path string) []int64 {
	t.Helper()
	rows, err := s.db.Query(`SELECT sec.id FROM chunk_sections sec JOIN files f ON f.id = sec.file_id WHERE f.path = ? ORDER BY sec.id`, path)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		out = append(out, id)
	}
	return out
}

// rerank-diversity-expansion 1.4: a passage that names no section is still a
// hit, with no section, whether the column is NULL or names a row that is not
// there or one whose range is not a range.
func TestHitWithoutASection(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.md", "# One\n\nA note about quokkas and their habits on the island where they live.\n")
	write(t, dir, "b.md", "# Two\n\nA note about wombats and their burrows under the hill behind the house.\n")
	write(t, dir, "c.md", "# Three\n\nA note about numbats and the termites they eat through the whole day.\n")
	write(t, dir, "d.md", "# Four\n\nA note about bilbies and the burrows they dig in the sand at night.\n")
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	s := ix.Store
	for _, q := range []string{
		`UPDATE chunks SET section_id = NULL WHERE path = 'a.md'`,
		`UPDATE chunk_sections SET char_start = 9, char_end = 3 WHERE file_id = (SELECT id FROM files WHERE path = 'c.md')`,
		// A section of another file: a heading and lines that are not this
		// passage's must not be shown as its own.
		`UPDATE chunks SET section_id = (SELECT sec.id FROM chunk_sections sec JOIN files f ON f.id = sec.file_id WHERE f.path = 'b.md') WHERE path = 'd.md'`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for word, section := range map[string]bool{`"quokkas"`: false, `"wombats"`: true, `"numbats"`: false, `"bilbies"`: false} {
		hits, err := s.SearchKeyword(context.Background(), word, 5)
		if err != nil || len(hits) != 1 {
			t.Fatalf("%s: %+v %v", word, hits, err)
		}
		h := hits[0]
		if h.HasSection() != section {
			t.Fatalf("%s: section %d", word, h.SectionID)
		}
		if !section && (h.SectionLocator() != "" || h.SectionHeading != "" || h.SectionCharEnd != 0 || h.SectionFirstLine != 0) {
			t.Fatalf("%s: a hit without a section carries one: %+v", word, h)
		}
		if h.Text == "" || h.Locator() == "" {
			t.Fatalf("%s: the passage is not whole: %+v", word, h)
		}
		byID, err := s.HitsByID(context.Background(), []int64{h.ChunkID})
		if err != nil || len(byID) != 1 || byID[0] != h {
			t.Fatalf("%s by id: %+v %v", word, byID, err)
		}
		text, complete, err := s.SectionText(context.Background(), h.SectionID, 1000)
		if err != nil || complete != section || (text != "") != section {
			t.Fatalf("%s: section text %q %v %v", word, text, complete, err)
		}
	}
}

// rerank-diversity-expansion 1.4: the text of a section is the text of its
// passages in order with the overlap counted once, which is the text of the
// section in the file; the cap stops it and says so.
func TestSectionText(t *testing.T) {
	dir := t.TempDir()
	var body strings.Builder
	for i := range 90 {
		fmt.Fprintf(&body, "Line %d of the long section — naïve café text, 日本語. ", i)
	}
	md := "# Short\n\nA short section.\n\n# Long\n\n" + body.String() + "\n\n# Last\n\nThe last section.\n"
	write(t, dir, "note.md", md)
	write(t, dir, "paper.pdf", "stand-in")
	ix := newIndexer(t, dir)
	ix.Settings.ChunkMaxChars, ix.Settings.ChunkOverlap = 400, 60
	page := strings.Repeat("A page of text about quokkas that is cut into several passages. ", 30)
	ix.PDF = pagesPDF(t, page, "Another page with enough text to be indexed as one passage.")
	mustRun(t, ix)
	s := ix.Store
	ctx := context.Background()

	rows := sectionRows(t, s)
	want := map[string]string{} // heading or page -> the section's text in the source
	runes := []rune(md)
	for _, r := range rows {
		if r.Path == "note.md" {
			want[r.Heading] = string(runes[r.CharStart:r.CharEnd])
		}
	}
	if len(want) != 3 || !strings.HasPrefix(want["Long"], "# Long\n") {
		t.Fatalf("sections %q", want)
	}
	section := func(path, heading string, page int) (id int64, passages int) {
		t.Helper()
		err := s.db.QueryRow(`SELECT sec.id, (SELECT count(*) FROM chunks WHERE section_id = sec.id)
			FROM chunk_sections sec JOIN files f ON f.id = sec.file_id
			WHERE f.path = ? AND sec.heading_path = ? AND sec.page = ?`, path, heading, page).Scan(&id, &passages)
		if err != nil {
			t.Fatal(err)
		}
		return id, passages
	}

	// The reconstruction, for one passage and for many with overlap.
	for heading, text := range want {
		id, passages := section("note.md", heading, 0)
		if heading == "Long" && passages < 5 {
			t.Fatalf("the long section has %d passages", passages)
		}
		got, complete, err := s.SectionText(ctx, id, 100_000)
		if err != nil || !complete || got != text {
			t.Fatalf("%s: complete %v, err %v\n got %q\nwant %q", heading, complete, err, got, text)
		}
	}
	id, passages := section("paper.pdf", "", 1)
	if got, complete, err := s.SectionText(ctx, id, 100_000); err != nil || !complete || got != page || passages < 3 {
		t.Fatalf("pdf page: %d passages, complete %v, err %v, %d characters", passages, complete, err, len(got))
	}

	// The cap: exactly at the length is complete, one below is not, and the
	// text stops at the cap.
	long, _ := section("note.md", "Long", 0)
	n := len([]rune(want["Long"]))
	if got, complete, err := s.SectionText(ctx, long, n); err != nil || !complete || got != want["Long"] {
		t.Fatalf("at the cap: %v %v", complete, err)
	}
	for _, limit := range []int{n - 1, 2000, 401, 400, 399, 1} {
		got, complete, err := s.SectionText(ctx, long, limit)
		if err != nil || complete || got != string([]rune(want["Long"])[:limit]) {
			t.Fatalf("cap %d: complete %v, err %v, %d characters", limit, complete, err, len([]rune(got)))
		}
	}
	for _, bad := range []struct {
		id    int64
		limit int
	}{{long, 0}, {long, -1}, {0, 100}, {-5, 100}, {1 << 40, 100}} {
		if got, complete, err := s.SectionText(ctx, bad.id, bad.limit); err != nil || complete || got != "" {
			t.Fatalf("section %d, cap %d: %q %v %v", bad.id, bad.limit, got, complete, err)
		}
	}

	// The order is the passages' order, not the order of the rows.
	if _, err := s.db.Exec(`UPDATE chunks SET ordinal = ordinal + 1000 WHERE section_id = ? AND ordinal = (SELECT min(ordinal) FROM chunks WHERE section_id = ?)`, long, long); err != nil {
		t.Fatal(err)
	}
	if got, complete, _ := s.SectionText(ctx, long, 100_000); complete || got != "" {
		t.Fatalf("passages out of order joined into text: complete %v, %d characters", complete, len(got))
	}
	if _, err := s.db.Exec(`UPDATE chunks SET ordinal = ordinal - 1000 WHERE section_id = ? AND ordinal >= 1000`, long); err != nil {
		t.Fatal(err)
	}
	if got, complete, _ := s.SectionText(ctx, long, 100_000); !complete || got != want["Long"] {
		t.Fatal("the section does not read back after the order was restored")
	}

	// Passages that do not join are not joined by guessing: a missing one
	// in the middle, and a range that is not the range of its text.
	if _, err := s.db.Exec(`DELETE FROM chunks WHERE section_id = ? AND ordinal = (SELECT min(ordinal) + 2 FROM chunks WHERE section_id = ?)`, long, long); err != nil {
		t.Fatal(err)
	}
	if got, complete, err := s.SectionText(ctx, long, 100_000); err != nil || complete || got != "" {
		t.Fatalf("a gap: %d characters, %v %v", len(got), complete, err)
	}
	last, _ := section("note.md", "Last", 0)
	if _, err := s.db.Exec(`UPDATE chunks SET char_end = char_end + 7 WHERE section_id = ?`, last); err != nil {
		t.Fatal(err)
	}
	if got, complete, err := s.SectionText(ctx, last, 100_000); err != nil || complete || got != "" {
		t.Fatalf("a wrong range: %q %v %v", got, complete, err)
	}

	// A cancelled read is an error, not a short section.
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	short, _ := section("note.md", "Short", 0)
	if _, complete, err := s.SectionText(cancelled, short, 1000); err == nil || complete {
		t.Fatalf("a cancelled read: %v %v", complete, err)
	}
}

// The read of a section stops at the cap: a section of many passages costs
// what a short one does.
func TestSectionTextStopsAtTheCap(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "big.md", "# Big\n\n"+strings.Repeat("words in a very long section. ", 40_000))
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	var id int64
	var passages int
	if err := ix.Store.db.QueryRow(`SELECT section_id, count(*) FROM chunks`).Scan(&id, &passages); err != nil || passages < 500 {
		t.Fatalf("%d passages, %v", passages, err)
	}
	allocs := testing.AllocsPerRun(5, func() {
		text, complete, err := ix.Store.SectionText(context.Background(), id, 2000)
		if err != nil || complete || len([]rune(text)) != 2000 {
			t.Fatalf("%d characters, %v %v", len([]rune(text)), complete, err)
		}
	})
	// Reading every passage would take thousands of allocations.
	if allocs > 400 {
		t.Fatalf("%v allocations for a capped read of %d passages", allocs, passages)
	}
}

// rerank-diversity-expansion 2.2: VectorsByID reads the vectors asked for and
// no others, in the stored form; a passage without one is not in the set; a
// vector that cannot be compared is an error.
func TestVectorsByID(t *testing.T) {
	const dims = 16
	s, err := Open(filepath.Join(t.TempDir(), "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	ctx := context.Background()
	// An index without vectors gives an empty set.
	if set, err := s.VectorsByID(ctx, []int64{1, 2, 3}); err != nil || set.Len() != 0 {
		t.Fatalf("no vectors: %v %v", set, err)
	}
	ids := fillSynthetic(t, s, 2000, dims, 3)
	all, err := s.Vectors(ctx)
	if err != nil || all.Len() != len(ids) {
		t.Fatal(err)
	}
	row := func(set *vec.Set, id int64) ([]int8, float32) {
		for i, have := range set.IDs {
			if have == id {
				return set.Data[i*set.Dims : (i+1)*set.Dims], set.Scales[i]
			}
		}
		return nil, 0
	}

	// Asked out of order, twice, and with ids that have no vector.
	ask := []int64{ids[1500], ids[3], ids[3], 1 << 50, ids[700], -4, ids[0]}
	set, err := s.VectorsByID(ctx, ask)
	if err != nil || set.Len() != 4 || set.Dims != dims {
		t.Fatalf("set of %d, dims %d, %v", set.Len(), set.Dims, err)
	}
	for _, id := range []int64{ids[1500], ids[3], ids[700], ids[0]} {
		got, scale := row(set, id)
		want, wantScale := row(all, id)
		if got == nil || !reflect.DeepEqual(got, want) || scale != wantScale {
			t.Fatalf("vector %d differs from the stored one", id)
		}
	}
	if set, err := s.VectorsByID(ctx, nil); err != nil || set.Len() != 0 {
		t.Fatalf("no ids: %v %v", set, err)
	}
	// More ids than one statement takes are read in several.
	if set, err := s.VectorsByID(ctx, ids[:1300]); err != nil || set.Len() != 1300 {
		t.Fatalf("1300 ids: %d %v", set.Len(), err)
	}
	if _, err := s.VectorsByID(ctx, make([]int64, MaxVectorsByID+1)); err == nil {
		t.Fatal("an unbounded request was accepted")
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := s.VectorsByID(cancelled, ids[:4]); err == nil {
		t.Fatal("a cancelled read returned a set")
	}

	// A vector of another size, or one that is not a blob, cannot be compared.
	for name, damage := range map[string]string{
		"another size": `UPDATE vectors SET dims = 8, blob = zeroblob(8) WHERE chunk_id = ?`,
		"a short blob": `UPDATE vectors SET blob = zeroblob(3) WHERE chunk_id = ?`,
		"not a blob":   `UPDATE vectors SET blob = 'text of sixteen..' WHERE chunk_id = ?`,
	} {
		var keepDims int
		var keepScale float64
		var keepBlob []byte
		if err := s.db.QueryRow(`SELECT dims, scale, blob FROM vectors WHERE chunk_id = ?`, ids[9]).Scan(&keepDims, &keepScale, &keepBlob); err != nil {
			t.Fatal(err)
		}
		if _, err := s.db.Exec(damage, ids[9]); err != nil {
			t.Fatal(err)
		}
		if set, err := s.VectorsByID(ctx, []int64{ids[8], ids[9]}); err == nil {
			t.Fatalf("%s: read as a set of %d", name, set.Len())
		}
		// The others still read.
		if set, err := s.VectorsByID(ctx, []int64{ids[8], ids[10]}); err != nil || set.Len() != 2 {
			t.Fatalf("%s: the sound vectors: %v", name, err)
		}
		if _, err := s.db.Exec(`UPDATE vectors SET dims = ?, scale = ?, blob = ? WHERE chunk_id = ?`, keepDims, keepScale, keepBlob, ids[9]); err != nil {
			t.Fatal(err)
		}
	}
	if set, err := s.VectorsByID(ctx, []int64{ids[8], ids[9]}); err != nil || set.Len() != 2 {
		t.Fatalf("after the repair: %v", err)
	}
}
