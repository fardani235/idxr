package index

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"sort"
	"strings"
	"testing"
	"time"

	"idxr/internal/extract"
	"idxr/internal/settings"
)

const fixtures = "../../testdata/notes"

// copyFixtures copies the fixture folder so a test can change it.
func copyFixtures(t *testing.T) string {
	t.Helper()
	dst := t.TempDir()
	if err := os.CopyFS(dst, os.DirFS(fixtures)); err != nil {
		t.Fatal(err)
	}
	return dst
}

func newIndexer(t *testing.T, folder string) *Indexer {
	t.Helper()
	rootPath, err := ResolveRoot(folder)
	if err != nil {
		t.Fatal(err)
	}
	_, file := Location(t.TempDir(), rootPath)
	return indexerAt(t, rootPath, file)
}

func indexerAt(t *testing.T, rootPath, file string) *Indexer {
	t.Helper()
	store, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { store.Close() })
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { root.Close() })
	// OCR is pinned unavailable, so the fixtures read the same on a machine
	// with tesseract; the OCR tests opt in with fake programs.
	return &Indexer{Store: store, Root: root, RootPath: rootPath, Settings: settings.Default(), OCR: extract.NoOCR()}
}

func mustRun(t *testing.T, ix *Indexer) Summary {
	t.Helper()
	sum, err := ix.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if err := ix.Store.integrity(); err != nil {
		t.Fatalf("full-text index is out of step with chunks: %v", err)
	}
	return sum
}

func write(t *testing.T, dir, rel, content string) {
	t.Helper()
	p := filepath.Join(dir, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func note(i int) string {
	return fmt.Sprintf("# Note %d\n\nThis is note number %d with enough letters to pass the minimum text rule.\n", i, i)
}

func paths(t *testing.T, s *Store, match string) []string {
	t.Helper()
	hits, err := s.SearchKeyword(context.Background(), match, 20)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, h := range hits {
		out = append(out, h.Path)
	}
	return out
}

func problemMap(sum Summary) map[string]Problem {
	m := map[string]Problem{}
	for _, p := range sum.Problems {
		m[p.Path] = p
	}
	return m
}

// Tasks 2.3 to 2.7 and the corpus-indexing scenarios, on the fixture folder.
func TestIndexFixtureFolder(t *testing.T) {
	if _, err := extract.FindPdftotext(); err != nil {
		t.Skip("pdftotext is not installed")
	}
	ix := newIndexer(t, fixtures)
	sum := mustRun(t, ix)
	if sum.Total != 6 || sum.Indexed != 6 || sum.Files != 4 {
		t.Fatalf("summary %+v", sum)
	}

	// Unsupported and hidden files are neither indexed nor reported.
	for _, p := range sum.Problems {
		if strings.Contains(p.Path, "zip") || strings.Contains(p.Path, "hidden") || strings.Contains(p.Path, "txt") {
			t.Fatalf("unsupported file reported: %+v", p)
		}
	}
	// Task 2.5: both no-text files are reported with a reason and no chunks.
	pm := problemMap(sum)
	if p := pm["scan.pdf"]; p.Status != StatusNoText || !strings.Contains(p.Reason, "no text layer") {
		t.Fatalf("scan.pdf: %+v", p)
	}
	if p := pm["tiny.md"]; p.Status != StatusNoText || !strings.Contains(p.Reason, "too little text") {
		t.Fatalf("tiny.md: %+v", p)
	}
	if len(sum.Problems) != 2 {
		t.Fatalf("problems %+v", sum.Problems)
	}
	var n int
	ix.Store.db.QueryRow(`SELECT count(*) FROM chunks WHERE path IN ('scan.pdf', 'tiny.md')`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d chunks from files without text", n)
	}
	if got := paths(t, ix.Store, `"zeppelin"`); !reflect.DeepEqual(got, []string{"paper.pdf"}) {
		t.Fatalf("hidden note must not be searchable: %v", got)
	}

	// The PDF chunk reports its page.
	hits, _ := ix.Store.SearchKeyword(context.Background(), `"fusion constant"`, 5)
	if len(hits) != 1 || hits[0].Page != 2 || hits[0].Kind != "pdf" || hits[0].Pages != 3 {
		t.Fatalf("pdf hit %+v", hits)
	}
	// The Markdown chunk reports heading path, code language and lines.
	hits, _ = ix.Store.SearchKeyword(context.Background(), `"healthz"`, 5)
	if len(hits) != 1 {
		t.Fatalf("hits %+v", hits)
	}
	h := hits[0]
	if h.HeadingPath != "Deploy checklist / Health check" || h.CodeLangs != "go" || h.FirstLine != 5 || h.LastLine != 15 {
		t.Fatalf("markdown hit %+v", h)
	}
	if !strings.Contains(h.Text, "func healthz(w http.ResponseWriter, r *http.Request) {\n\tw.WriteHeader(http.StatusOK)\n\tfmt.Fprintln(w, \"ok\")\n}\n") {
		t.Fatalf("code block changed: %q", h.Text)
	}

	// Task 2.7: every stored locator reproduces the stored text from disk.
	rows, err := ix.Store.db.Query(`SELECT c.path, f.kind, c.text, c.first_line, c.last_line, c.page, c.char_start, c.char_end, f.content_hash FROM chunks c JOIN files f ON f.id = c.file_id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	checked := 0
	for rows.Next() {
		var path, kind, text, hash string
		var first, last, page, cs, ce int
		if err := rows.Scan(&path, &kind, &text, &first, &last, &page, &cs, &ce, &hash); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(fixtures, path))
		if err != nil {
			t.Fatal(err)
		}
		if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != hash {
			t.Fatalf("%s: stored hash differs from the file", path)
		}
		source := string(data)
		if kind == "pdf" {
			if page < 1 || first != 0 {
				t.Fatalf("%s: pdf chunk has page %d first line %d", path, page, first)
			}
			source, err = extract.PDFExtractor{}.Page(context.Background(), data, page)
			if err != nil {
				t.Fatal(err)
			}
		} else {
			lines := strings.SplitAfter(source, "\n")
			if got := strings.Join(lines[first-1:last], ""); got != text {
				t.Fatalf("%s: lines %d-%d do not reproduce the chunk", path, first, last)
			}
		}
		runes := []rune(source)
		if got := string(runes[cs:ce]); got != text {
			t.Fatalf("%s: characters %d-%d do not reproduce the chunk", path, cs, ce)
		}
		checked++
	}
	if checked != sum.Chunks || checked < 10 {
		t.Fatalf("checked %d chunks of %d", checked, sum.Chunks)
	}
}

// Task 2.4: without pdftotext every PDF is unreadable and Markdown indexes.
func TestMissingPdftotextKeepsMarkdown(t *testing.T) {
	dir := copyFixtures(t)
	ix := newIndexer(t, dir)
	t.Setenv("PATH", t.TempDir())
	sum := mustRun(t, ix)
	pm := problemMap(sum)
	for _, pdf := range []string{"paper.pdf", "scan.pdf"} {
		if p := pm[pdf]; p.Status != StatusUnreadable || !strings.Contains(p.Reason, "pdftotext") {
			t.Fatalf("%s: %+v", pdf, p)
		}
	}
	if sum.Files != 3 || len(paths(t, ix.Store, `"pricing"`)) == 0 {
		t.Fatalf("markdown was not indexed: %+v", sum)
	}
}

// An unreadable file is retried on the next run, so installing pdftotext
// later repairs the index without touching the file.
func TestUnreadableFileIsRetried(t *testing.T) {
	if _, err := extract.FindPdftotext(); err != nil {
		t.Skip("pdftotext is not installed")
	}
	dir := copyFixtures(t)
	ix := newIndexer(t, dir)
	realPath := os.Getenv("PATH")
	t.Setenv("PATH", t.TempDir())
	mustRun(t, ix)
	t.Setenv("PATH", realPath)
	sum := mustRun(t, ix)
	if sum.Indexed != 2 || sum.Unchanged != 4 {
		t.Fatalf("second run %+v", sum)
	}
	if got := paths(t, ix.Store, `"zeppelin"`); len(got) != 1 {
		t.Fatalf("pdf not indexed after retry: %v", got)
	}
}

// Task 1.4: the defaults are written into the index metadata.
func TestSettingsAreRecordedInMeta(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.md", note(1))
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	want := map[string]string{
		MetaSchemaVersion:    SchemaVersion,
		MetaChunkMaxChars:    "1500",
		MetaChunkOverlap:     "200",
		MetaMinPageChars:     "40",
		MetaMinFileLetters:   "40",
		MetaChunkFingerprint: settings.Default().ChunkFingerprint(),
		MetaRootPath:         ix.RootPath,
	}
	for k, v := range want {
		if got, _ := ix.Store.Meta(k); got != v {
			t.Errorf("meta %s = %q, want %q", k, got, v)
		}
	}
}

func fileSum(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(data))
}

// Task 3.1: reopening writes nothing; a version mismatch is detected.
func TestOpenExistingWritesNothingAndDetectsVersion(t *testing.T) {
	file := filepath.Join(t.TempDir(), "sub", "index.sqlite")
	s, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	s.SetMeta("probe", "1")
	s.Close()
	info, _ := os.Stat(file)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("index file mode %v, want 0600", info.Mode().Perm())
	}
	dinfo, _ := os.Stat(filepath.Dir(file))
	if dinfo.Mode().Perm() != 0o700 {
		t.Fatalf("index directory mode %v, want 0700", dinfo.Mode().Perm())
	}

	before := fileSum(t, file)
	for i := 0; i < 2; i++ {
		s, err := Open(file)
		if err != nil {
			t.Fatal(err)
		}
		if v, _ := s.Meta("probe"); v != "1" {
			t.Fatal("metadata lost")
		}
		if err := s.SetMeta("probe", "1"); err != nil { // same value: no write
			t.Fatal(err)
		}
		s.Close()
		if after := fileSum(t, file); after != before {
			t.Fatalf("open %d changed the index file", i+1)
		}
	}

	s, _ = Open(file)
	if _, err := s.db.Exec(`UPDATE meta SET value = '0' WHERE key = ?`, MetaSchemaVersion); err != nil {
		t.Fatal(err)
	}
	s.Close()
	_, err = Open(file)
	var se *SchemaError
	if !errors.As(err, &se) || se.Found != "0" {
		t.Fatalf("version mismatch not detected: %v", err)
	}
	s, rebuilt, err := OpenUpgrade(context.Background(), file)
	if err != nil || rebuilt == "" {
		t.Fatalf("rebuild: %q %v", rebuilt, err)
	}
	if v, _ := s.Meta(MetaSchemaVersion); v != SchemaVersion {
		t.Fatalf("rebuilt version %q", v)
	}
	if v, _ := s.Meta("probe"); v != "" {
		t.Fatal("rebuild kept old data")
	}
	s.Close()

	// A file that is not an index is reported, not silently overwritten.
	junk := filepath.Join(t.TempDir(), "index.sqlite")
	os.WriteFile(junk, []byte("this is not a database, it is someone's file"), 0o600)
	if _, err := Open(junk); !errors.As(err, &se) {
		t.Fatalf("junk file: %v", err)
	}
}

// A database without tables is initialized only when the file is new or
// empty. A non-empty one is not an index, and Open leaves it alone.
func TestOpenDoesNotFillANonEmptyDatabaseWithoutTables(t *testing.T) {
	file := filepath.Join(t.TempDir(), "index.sqlite")
	db, err := sql.Open("sqlite", "file:"+filepath.ToSlash(file))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`CREATE TABLE other(x)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`DROP TABLE other`); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}
	sum := fileSum(t, file)
	var schema *SchemaError
	if _, err := Open(file); !errors.As(err, &schema) || schema.Found != "" {
		t.Fatalf("got %v", err)
	}
	if fileSum(t, file) != sum {
		t.Fatal("Open filled a database that held no idxr tables")
	}
}

// Task 3.2: a failing insert leaves no partial rows for that file.
func TestFileWriteIsTransactional(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "a.md", note(1))
	write(t, dir, "b.md", "# B\n\nFirst section of b with plenty of letters to index.\n\n# Boom\n\nThis section holds the word EXPLODE which the trigger rejects.\n")
	write(t, dir, "c.md", note(3))
	ix := newIndexer(t, dir)
	if _, err := ix.Store.db.Exec(`CREATE TRIGGER fail BEFORE INSERT ON chunks WHEN new.text LIKE '%EXPLODE%'
		BEGIN SELECT RAISE(ABORT, 'injected failure'); END`); err != nil {
		t.Fatal(err)
	}
	_, err := ix.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "injected failure") || !strings.Contains(err.Error(), "b.md") {
		t.Fatalf("err = %v", err)
	}
	var files, chunks, fts int
	ix.Store.db.QueryRow(`SELECT count(*) FROM files WHERE path = 'b.md'`).Scan(&files)
	ix.Store.db.QueryRow(`SELECT count(*) FROM chunks WHERE path = 'b.md'`).Scan(&chunks)
	ix.Store.db.QueryRow(`SELECT count(*) FROM chunks_fts WHERE chunks_fts MATCH '"first"'`).Scan(&fts)
	if files != 0 || chunks != 0 || fts != 0 {
		t.Fatalf("partial rows for b.md: files=%d chunks=%d fts=%d", files, chunks, fts)
	}
	if got := paths(t, ix.Store, `"note"`); !reflect.DeepEqual(got, []string{"a.md"}) {
		t.Fatalf("the file written before the failure is gone: %v", got)
	}
	if err := ix.Store.integrity(); err != nil {
		t.Fatal(err)
	}
}

// Task 3.3: the second run's work count and the final chunk count.
func TestIncrementalUpdate(t *testing.T) {
	dir := t.TempDir()
	for i := 1; i <= 5; i++ {
		write(t, dir, fmt.Sprintf("n%d.md", i), note(i))
	}
	ix := newIndexer(t, dir)
	first := mustRun(t, ix)
	if first.Indexed != 5 || first.Chunks != 5 {
		t.Fatalf("first run %+v", first)
	}

	again := mustRun(t, ix)
	if again.Indexed != 0 || again.Unchanged != 5 || again.Removed != 0 || again.Chunks != 5 {
		t.Fatalf("run with no changes did work: %+v", again)
	}

	// Change one (two sections now), touch one without changing content,
	// delete one, add one.
	write(t, dir, "n1.md", note(1)+"\n# Extra\n\nA second section with the word kumquat and more letters.\n")
	future := time.Now().Add(time.Hour)
	os.Chtimes(filepath.Join(dir, "n2.md"), future, future)
	os.Remove(filepath.Join(dir, "n3.md"))
	write(t, dir, "n6.md", note(6))

	second := mustRun(t, ix)
	if second.Indexed != 3 || second.Unchanged != 2 || second.Removed != 1 {
		t.Fatalf("second run %+v", second)
	}
	if second.Chunks != 6 || second.Files != 5 {
		t.Fatalf("final counts %+v", second)
	}
	if got := paths(t, ix.Store, `"kumquat"`); !reflect.DeepEqual(got, []string{"n1.md"}) {
		t.Fatalf("changed file not re-indexed: %v", got)
	}
	// Deleted file leaves no citations.
	var n int
	ix.Store.db.QueryRow(`SELECT count(*) FROM chunks WHERE path = 'n3.md'`).Scan(&n)
	if n != 0 || len(paths(t, ix.Store, `"number 3"`)) != 0 {
		t.Fatal("chunks of the deleted file remain")
	}
}

// A changed chunk setting rebuilds every file and says so.
func TestChunkSettingChangeRebuilds(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "long.md", "# Long\n\n"+strings.Repeat("A sentence of filler text for the long section. ", 80))
	ix := newIndexer(t, dir)
	first := mustRun(t, ix)
	ix.Settings.ChunkMaxChars, ix.Settings.ChunkOverlap = 600, 100
	second := mustRun(t, ix)
	if second.Rebuilt == "" || second.Indexed != 1 || second.Chunks <= first.Chunks {
		t.Fatalf("first %+v second %+v", first, second)
	}
	if v, _ := ix.Store.Meta(MetaChunkMaxChars); v != "600" {
		t.Fatalf("meta not updated: %q", v)
	}
	ix.Settings.ChunkOverlap = 5000
	if _, err := ix.Run(context.Background()); err == nil {
		t.Fatal("invalid settings accepted")
	}
}

// Tasks 3.4 and 3.6: progress is monotonic and ends at the total; a run
// cancelled part way leaves the previous index answering queries.
func TestProgressAndInterruption(t *testing.T) {
	dir := t.TempDir()
	for i := 1; i <= 20; i++ {
		write(t, dir, fmt.Sprintf("n%02d.md", i), note(i))
	}
	ix := newIndexer(t, dir)
	var seen []Progress
	ix.OnProgress = func(p Progress) { seen = append(seen, p) }
	sum := mustRun(t, ix)
	if len(seen) != 21 || seen[0].Done != 0 {
		t.Fatalf("got %d progress events", len(seen))
	}
	for i, p := range seen {
		if p.Total != 20 || p.Phase != "files" {
			t.Fatalf("event %d: %+v", i, p)
		}
		if i > 0 && p.Done != seen[i-1].Done+1 {
			t.Fatalf("progress not monotonic at %d: %d after %d", i, p.Done, seen[i-1].Done)
		}
	}
	if last := seen[len(seen)-1]; last.Done != 20 || sum.Total != 20 {
		t.Fatalf("progress ended at %d", last.Done)
	}

	// Change every file, then cancel after five are re-read.
	for i := 1; i <= 20; i++ {
		write(t, dir, fmt.Sprintf("n%02d.md", i), note(i)+"\nSecond version mentions quokka.\n")
	}
	ctx, cancel := context.WithCancel(context.Background())
	ix.OnProgress = func(p Progress) {
		if p.Done == 5 {
			cancel()
		}
	}
	sum, err := ix.Run(ctx)
	if !errors.Is(err, context.Canceled) || !sum.Cancelled {
		t.Fatalf("err = %v, summary %+v", err, sum)
	}
	if sum.Indexed != 5 || sum.Chunks != 20 {
		t.Fatalf("cancelled run %+v", sum)
	}
	if err := ix.Store.integrity(); err != nil {
		t.Fatal(err)
	}
	// The previous index still answers: all twenty notes are found, five in
	// their new version.
	if got := paths(t, ix.Store, `"note"`); len(got) != 20 {
		t.Fatalf("query after cancel found %d notes", len(got))
	}
	if got := paths(t, ix.Store, `"quokka"`); len(got) != 5 {
		t.Fatalf("%d files were updated before the cancel, want 5", len(got))
	}
	// The next run finishes the job.
	ix.OnProgress = nil
	sum = mustRun(t, ix)
	if sum.Indexed != 15 || len(paths(t, ix.Store, `"quokka"`)) != 20 {
		t.Fatalf("resume %+v", sum)
	}
}

type entry struct {
	Mode  fs.FileMode
	Size  int64
	MTime int64
}

func snapshot(t *testing.T, dir string) map[string]entry {
	t.Helper()
	out := map[string]entry{}
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		out[rel] = entry{info.Mode(), info.Size(), info.ModTime().UnixNano()}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// Task 3.5: the index lives under the cache directory, keyed by the folder
// path, and the folder is identical before and after.
func TestIndexedFolderIsUntouched(t *testing.T) {
	// The folder name has a space, which a hex hash cannot contain, so a
	// match in the cache path is the folder name and not a coincidental
	// substring of the hash.
	dir := filepath.Join(t.TempDir(), "fixture notes")
	if err := os.CopyFS(dir, os.DirFS(fixtures)); err != nil {
		t.Fatal(err)
	}
	cache := t.TempDir()
	rootPath, err := ResolveRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	idxDir, file := Location(cache, rootPath)
	if !Inside(cache, file) || Inside(rootPath, file) {
		t.Fatalf("index file %s is not under the cache directory", file)
	}
	otherDir, _ := Location(cache, rootPath+"-other")
	if otherDir == idxDir {
		t.Fatal("two folders share an index directory")
	}
	if again, _ := Location(cache, rootPath); again != idxDir {
		t.Fatal("location is not stable")
	}
	if strings.Contains(idxDir, filepath.Base(rootPath)) {
		t.Fatal("folder name appears in the cache path")
	}

	before := snapshot(t, dir)
	ix := indexerAt(t, rootPath, file)
	mustRun(t, ix)
	mustRun(t, ix)
	ix.Store.Close()
	after := snapshot(t, dir)
	if !reflect.DeepEqual(before, after) {
		var diff []string
		for k, v := range after {
			if before[k] != v {
				diff = append(diff, k)
			}
		}
		sort.Strings(diff)
		t.Fatalf("the indexed folder changed: %v", diff)
	}
	if entries, _ := os.ReadDir(idxDir); len(entries) == 0 {
		t.Fatal("no index was written to the cache directory")
	}
}

func TestCheckOutsideAndResolveRoot(t *testing.T) {
	root := t.TempDir()
	real, _ := ResolveRoot(root)
	if err := CheckOutside(real, filepath.Join(real, ".cache", "idxr")); err == nil {
		t.Fatal("a cache directory inside the folder was accepted")
	}
	if err := CheckOutside(real, t.TempDir(), ""); err != nil {
		t.Fatal(err)
	}
	// A cache reached through a symbolic link that points into the folder.
	link := filepath.Join(t.TempDir(), "cache-link")
	if err := os.Symlink(real, link); err == nil {
		if err := CheckOutside(real, filepath.Join(link, "idxr")); err == nil {
			t.Fatal("a linked cache directory inside the folder was accepted")
		}
	}
	if Inside("/a/b", "/a/bc") || !Inside("/a/b", "/a/b/c") || !Inside("/a/b", "/a/b") || Inside("/a/b", "/a") {
		t.Fatal("Inside is wrong")
	}
	file := filepath.Join(root, "f.md")
	os.WriteFile(file, []byte("x"), 0o644)
	if _, err := ResolveRoot(file); err == nil {
		t.Fatal("a file was accepted as a folder")
	}
	if _, err := ResolveRoot(filepath.Join(root, "missing")); err == nil {
		t.Fatal("a missing folder was accepted")
	}
	if _, err := ResolveRoot("  "); err == nil {
		t.Fatal("an empty folder was accepted")
	}
}

// Reads go through the folder root: a path that escapes it is refused even
// if it reaches the index, and so is a link that points out of the folder.
func TestReadFileCannotEscapeFolder(t *testing.T) {
	dir := t.TempDir()
	outside := t.TempDir()
	write(t, outside, "secret.md", "top secret")
	write(t, dir, "ok.md", "fine")
	os.Symlink(filepath.Join(outside, "secret.md"), filepath.Join(dir, "link.md"))
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	rel, _ := filepath.Rel(dir, filepath.Join(outside, "secret.md"))
	for _, p := range []string{rel, "../" + filepath.Base(outside) + "/secret.md", filepath.Join(outside, "secret.md"), "link.md", "/etc/passwd", "sub/../../x"} {
		if data, _, err := ReadFile(root, p, 1<<20); err == nil {
			t.Fatalf("read %q outside the folder: %q", p, data)
		}
	}
	if data, _, err := ReadFile(root, "ok.md", 1<<20); err != nil || string(data) != "fine" {
		t.Fatalf("ok.md: %q %v", data, err)
	}
	if _, _, err := ReadFile(root, "ok.md", 2); !errors.Is(err, ErrTooLarge) {
		t.Fatalf("limit not applied: %v", err)
	}
}

func TestUnusableMarkdownIsReported(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "binary.md", "# Title with enough letters to pass the minimum\x00\x01\x02 and more letters here")
	write(t, dir, "latin1.md", "# Caf\xe9 notes with enough letters to pass the minimum text rule easily")
	write(t, dir, "good.md", note(1))
	ix := newIndexer(t, dir)
	sum := mustRun(t, ix)
	pm := problemMap(sum)
	for _, p := range []string{"binary.md", "latin1.md"} {
		if pm[p].Status != StatusUnreadable || pm[p].Reason != "not UTF-8 text" {
			t.Fatalf("%s: %+v", p, pm[p])
		}
	}
	if sum.Files != 1 {
		t.Fatalf("%+v", sum)
	}
}

// A PDF with some pages that have no text layer is indexed for the pages
// that do, and the summary names the pages that do not. No chunk comes from
// an empty page.
func TestPartlyScannedPDF(t *testing.T) {
	dir := t.TempDir()
	write(t, dir, "mixed.pdf", "%PDF-1.4 stand-in; the fake extractor ignores it")
	fake := filepath.Join(t.TempDir(), "pdftotext")
	script := "#!/bin/sh\ncat > /dev/null\n" +
		`printf 'Page one has a full paragraph of real text about quokkas.\f  \n\fPage three also has plenty of real text about wombats.\f\f'` + "\n"
	if err := os.WriteFile(fake, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	ix := newIndexer(t, dir)
	ix.PDF = extract.PDFExtractor{Program: fake}
	sum := mustRun(t, ix)
	if sum.Files != 1 || sum.Chunks != 2 {
		t.Fatalf("summary %+v", sum)
	}
	p := problemMap(sum)["mixed.pdf"]
	if p.Status != StatusOK || p.Reason != "2 of 4 pages have no text layer (pages 2, 4); OCR is unavailable: tesseract and pdftoppm are not installed" {
		t.Fatalf("problem %+v", p)
	}
	hits, _ := ix.Store.SearchKeyword(context.Background(), `"wombats"`, 5)
	if len(hits) != 1 || hits[0].Page != 3 || hits[0].Pages != 4 {
		t.Fatalf("hits %+v", hits)
	}
	var n int
	ix.Store.db.QueryRow(`SELECT count(*) FROM chunks WHERE page IN (2, 4)`).Scan(&n)
	if n != 0 {
		t.Fatalf("%d chunks from pages without text", n)
	}
	if got := pageList([]int{1, 2, 3, 4, 5, 6, 7, 8, 9, 10}); got != "pages 1, 2, 3, 4, 5, 6, 7, 8, and 2 more" {
		t.Fatalf("pageList = %q", got)
	}
	if got := pageList([]int{7}); got != "page 7" {
		t.Fatalf("pageList = %q", got)
	}
}

// One file cannot multiply itself into the index: a heading as long as the
// file is not copied into every chunk, and a file made of nothing but tiny
// sections is refused instead of producing millions of rows.
func TestOneFileCannotBloatTheIndex(t *testing.T) {
	dir := t.TempDir()
	// A 1 MiB heading line followed by 1 MiB of words: about 800 chunks, each
	// of which used to carry the whole heading.
	heading := "# " + strings.Repeat("a", 1<<20) + "\n\n"
	body := strings.Repeat("some words in a long section. ", (1<<20)/30)
	write(t, dir, "amplify.md", heading+body)
	// A file of nothing but headings.
	write(t, dir, "sections.md", strings.Repeat("# h\n", 300000))
	write(t, dir, "good.md", note(1))

	ix := newIndexer(t, dir)
	start := time.Now()
	sum := mustRun(t, ix)
	if d := time.Since(start); d > 60*time.Second {
		t.Fatalf("indexing took %s", d)
	}
	pm := problemMap(sum)
	if p := pm["sections.md"]; p.Status != StatusTooLarge || !strings.Contains(p.Reason, "more than the limit of 50000") {
		t.Fatalf("sections.md: %+v", p)
	}
	if _, bad := pm["amplify.md"]; bad {
		t.Fatalf("amplify.md was not indexed: %+v", pm["amplify.md"])
	}
	ix.Store.Close()
	info, err := os.Stat(ix.Store.Path())
	if err != nil {
		t.Fatal(err)
	}
	source := int64(len(heading) + len(body))
	t.Logf("source %d bytes, index %d bytes (x%.1f), %d chunks", source, info.Size(), float64(info.Size())/float64(source), sum.Chunks)
	if info.Size() > 6*source {
		t.Fatalf("a %d byte file produced a %d byte index", source, info.Size())
	}
}

// chunkLimitAllocBound is the most a run over the crafted file below may
// allocate in total. It is fixed, not a multiple of the file size: the file
// is refused once the parser has seen one heading more than the chunk limit.
// Measured: 17 MiB. Building every chunk first, as the indexer once did,
// allocated 1257 MiB for this 2 MiB file.
const chunkLimitAllocBound = 32 << 20

// A file of minimal headings is refused while it is read. The parser stops
// one heading past the limit, so what the run allocates follows the limit and
// not the number of headings in the file.
func TestChunkLimitIsEnforcedWhileReading(t *testing.T) {
	const size = 2 << 20
	// 40 letters, so the file passes the no-text check and reaches the parser.
	src := strings.Repeat("abcd", 10) + "\n"
	src += strings.Repeat("#\n", (size-len(src))/2)
	src += strings.Repeat("\n", size-len(src))
	if len(src) != size || strings.Count(src, "#\n") <= 20*MaxChunksPerFile {
		t.Fatalf("fixture is %d bytes with %d headings", len(src), strings.Count(src, "#\n"))
	}
	dir := t.TempDir()
	write(t, dir, "headings.md", src)
	write(t, dir, "good.md", note(1))
	ix := newIndexer(t, dir)

	var before, after runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&before)
	sum := mustRun(t, ix)
	runtime.ReadMemStats(&after)

	p, ok := problemMap(sum)["headings.md"]
	if !ok || p.Status != StatusTooLarge || !strings.Contains(p.Reason, "more than the limit of 50000") {
		t.Fatalf("headings.md: %+v", p)
	}
	if _, bad := problemMap(sum)["good.md"]; bad || sum.Files != 1 {
		t.Fatalf("the other file was not indexed: %+v", sum)
	}
	alloc := after.TotalAlloc - before.TotalAlloc
	t.Logf("run allocated %.1f MiB for a %d MiB file", float64(alloc)/(1<<20), size>>20)
	if alloc > chunkLimitAllocBound {
		t.Fatalf("run allocated %d bytes, the bound is %d", alloc, chunkLimitAllocBound)
	}
}

// Two runs on one index do not write at the same time: the second waits for
// the first, and gives up when it is cancelled.
func TestRunsDoNotOverlap(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no advisory file lock here")
	}
	path := filepath.Join(t.TempDir(), "cache", "index.sqlite")
	lock := filepath.Join(filepath.Dir(path), "write.lock")
	store, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	unlock, err := lockFile(context.Background(), lock)
	if err != nil {
		t.Fatal(err)
	}
	// Held: a second taker waits until its context ends.
	ctx, cancel := context.WithTimeout(context.Background(), 150*time.Millisecond)
	defer cancel()
	if _, err := lockFile(ctx, lock); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a held lock was taken: %v", err)
	}
	// Released: it is free again, and waiting takers get it.
	got := make(chan error, 1)
	go func() {
		again, err := lockFile(context.Background(), lock)
		if err == nil {
			again()
		}
		got <- err
	}()
	time.Sleep(80 * time.Millisecond)
	unlock()
	select {
	case err := <-got:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the waiting run never got the lock")
	}
	// The lock files are private, like the index.
	for _, name := range []string{"write.lock", "open.lock"} {
		if info, err := os.Stat(filepath.Join(filepath.Dir(path), name)); err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", name, info, err)
		}
	}
}

// Many openers of an index that does not exist yet all succeed.
func TestOpenTogether(t *testing.T) {
	path := filepath.Join(t.TempDir(), "cache", "index.sqlite")
	errs := make(chan error, 16)
	for i := 0; i < cap(errs); i++ {
		go func() {
			s, _, err := OpenUpgrade(context.Background(), path)
			if err == nil {
				err = s.Close()
			}
			errs <- err
		}()
	}
	for i := 0; i < cap(errs); i++ {
		if err := <-errs; err != nil {
			t.Fatal(err)
		}
	}
}

// A rebuild never removes the index under a run that is writing it. It waits
// for the writer, can be cancelled while waiting, and another process that
// rebuilt while it waited is honoured.
func TestRebuildWaitsForAWriter(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("no advisory file lock here")
	}
	path := filepath.Join(t.TempDir(), "cache", "index.sqlite")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.SetMeta(MetaSchemaVersion, "0"); err != nil {
		t.Fatal(err)
	}
	s.Close()

	unlock, err := lockWrite(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}

	type result struct {
		store   *Store
		rebuilt string
		err     error
	}
	done := make(chan result, 1)
	go func() {
		st, rebuilt, err := OpenUpgrade(context.Background(), path)
		done <- result{st, rebuilt, err}
	}()
	select {
	case r := <-done:
		if r.store != nil {
			r.store.Close()
		}
		t.Fatalf("the rebuild did not wait for the writer: %+v", r)
	case <-time.After(150 * time.Millisecond):
	}

	// Cancelled while waiting: the outdated index is left alone.
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if _, _, err := OpenUpgrade(ctx, path); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("a cancelled wait: %v", err)
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatalf("the index was removed while a writer held it: %v", err)
	}

	unlock()
	select {
	case r := <-done:
		if r.err != nil || r.rebuilt == "" || r.store == nil {
			t.Fatalf("rebuild: %+v", r)
		}
		r.store.Close()
	case <-time.After(10 * time.Second):
		t.Fatal("the rebuild never ran")
	}
}

// Contains is the check before a file is created: it goes by where the path
// really is.
func TestContains(t *testing.T) {
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(base, "notes")
	if err := os.MkdirAll(filepath.Join(root, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(base, "out")
	if err := os.Mkdir(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	inside := []string{
		root,
		filepath.Join(root, "a.md"),
		filepath.Join(root, "sub", "deep", "new", "a.md"),
		filepath.Join(outside, "..", "notes", "a.md"),
	}
	out := []string{
		filepath.Join(outside, "a.md"),
		filepath.Join(base, "notes-2", "a.md"),
		filepath.Join(base, "notesa.md"),
		base,
	}
	if err := os.Symlink(root, filepath.Join(outside, "link")); err == nil {
		inside = append(inside, filepath.Join(outside, "link"), filepath.Join(outside, "link", "a.md"),
			filepath.Join(outside, "link", "sub", "new", "a.md"))
		// A link inside the folder that points out of it leads out of it.
		if err := os.Symlink(outside, filepath.Join(root, "away")); err == nil {
			out = append(out, filepath.Join(root, "away", "a.md"))
		}
		// A dangling link is the link itself, wherever it points.
		os.Symlink(filepath.Join(root, "missing.md"), filepath.Join(outside, "dangling.md"))
		out = append(out, filepath.Join(outside, "dangling.md"))
	}
	for _, p := range inside {
		if !Contains(root, p) {
			t.Errorf("%s is not seen as inside %s", p, root)
		}
	}
	for _, p := range out {
		if Contains(root, p) {
			t.Errorf("%s is seen as inside %s", p, root)
		}
	}
	// A root that is gone contains nothing that exists elsewhere.
	if Contains(filepath.Join(base, "gone"), filepath.Join(outside, "a.md")) {
		t.Error("a missing root contains a path")
	}
}
