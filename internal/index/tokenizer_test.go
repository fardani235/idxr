package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"idxr/internal/extract"
	"idxr/internal/llm/llmtest"
	"idxr/internal/settings"
	"idxr/internal/tokenizer"
)

// language-aware-search. The notes of these tests: one in English, one in
// Indonesian.
const (
	englishNote    = "# Decisions\n\nWe decided to keep the pricing floor after a long discussion with the whole team.\n"
	indonesianNote = "# Harga\n\nKami menaikkan harga langganan bulan ini setelah diskusi panjang dengan seluruh tim.\n"
)

func tokenizerFolder(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	write(t, dir, "decisions.md", englishNote)
	write(t, dir, "harga.md", indonesianNote)
	return dir
}

func withTokenizer(ix *Indexer, typ tokenizer.Type) *Indexer {
	ix.Settings.Tokenizer = typ
	return ix
}

func recordedTokenizer(t *testing.T, s *Store) tokenizer.Type {
	t.Helper()
	typ, err := s.KeywordTokenizer()
	if err != nil {
		t.Fatal(err)
	}
	return typ
}

// ftsDefinition is the full-text table as SQLite recorded it.
func ftsDefinition(t *testing.T, s *Store) string {
	t.Helper()
	var def string
	if err := s.db.QueryRow(`SELECT sql FROM sqlite_master WHERE name = 'chunks_fts'`).Scan(&def); err != nil {
		t.Fatal(err)
	}
	return def
}

func triggerCount(t *testing.T, s *Store) int {
	t.Helper()
	var n int
	if err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'trigger' AND name IN ('chunks_ai', 'chunks_ad')`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// Task 2.1: the table definition comes from the tokenizer, and only from one
// of the three.
func TestFTSSchemaPerTokenizer(t *testing.T) {
	for _, typ := range tokenizer.All() {
		ddl, err := ftsSchema(typ)
		if err != nil || !strings.Contains(ddl, "tokenize='"+typ.SQL()+"'") {
			t.Fatalf("%s: %v\n%s", typ, err, ddl)
		}
		if strings.Count(ddl, "'"+typ.SQL()+"'") != 1 || strings.Count(ddl, "CREATE TRIGGER") != 2 {
			t.Fatalf("%s: %s", typ, ddl)
		}
	}
	for _, bad := range []tokenizer.Type{"", "klingon", "porter", "english'); DROP TABLE chunks; --", "trigram case_sensitive 1"} {
		if ddl, err := ftsSchema(bad); err == nil || ddl != "" {
			t.Fatalf("%q produced a definition: %q", bad, ddl)
		}
	}
}

// Task 2.1: a new index starts with the English table and records it; each
// tokenizer gives its own table after the first run, and matches as it should.
func TestNewIndexWithEachTokenizer(t *testing.T) {
	fresh, err := Open(filepath.Join(t.TempDir(), "index.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer fresh.Close()
	if v, _ := fresh.Meta(MetaSearchTokenizer); v != "english" || recordedTokenizer(t, fresh) != tokenizer.English {
		t.Fatalf("a new index records %q", v)
	}
	if def := ftsDefinition(t, fresh); !strings.Contains(def, "tokenize='porter unicode61 remove_diacritics 2'") {
		t.Fatalf("a new index: %s", def)
	}
	if v, _ := fresh.Meta(MetaSchemaVersion); v != "4" || triggerCount(t, fresh) != 2 {
		t.Fatalf("version %q, %d triggers", v, triggerCount(t, fresh))
	}

	cases := []struct {
		typ     tokenizer.Type
		rebuilt bool
		// match expression -> number of notes it finds
		finds map[string]int
	}{
		{tokenizer.English, false, map[string]int{
			`"decide"`: 1, `"harga"`: 1, `"arga"`: 0, `"menaikkan"`: 1, `"DECIDED"`: 1,
		}},
		{tokenizer.Unicode, true, map[string]int{
			`"decide"`: 0, `"decided"`: 1, `"harga"`: 1, `"arga"`: 0, `"HARGA"`: 1,
		}},
		{tokenizer.Trigram, true, map[string]int{
			`"decide"`: 1, `"arga"`: 1, `"ARGA"`: 1, `"naikk"`: 1, `"ar"`: 0, `"xyzzy"`: 0, `"harga langganan"`: 1,
		}},
	}
	for _, c := range cases {
		t.Run(c.typ.String(), func(t *testing.T) {
			ix := withTokenizer(newIndexer(t, tokenizerFolder(t)), c.typ)
			sum := mustRun(t, ix)
			if sum.Tokenizer != c.typ.String() || sum.KeywordRebuilt != c.rebuilt || sum.Rebuilt != "" {
				t.Fatalf("summary: tokenizer %q, keyword rebuilt %v, rebuilt %q", sum.Tokenizer, sum.KeywordRebuilt, sum.Rebuilt)
			}
			if sum.Indexed != 2 || sum.Chunks == 0 {
				t.Fatalf("%+v", sum)
			}
			if got := recordedTokenizer(t, ix.Store); got != c.typ {
				t.Fatalf("recorded %q", got)
			}
			if def := ftsDefinition(t, ix.Store); !strings.Contains(def, "tokenize='"+c.typ.SQL()+"'") {
				t.Fatalf("definition: %s", def)
			}
			for match, want := range c.finds {
				if got := paths(t, ix.Store, match); len(got) != want {
					t.Errorf("%s found %v, want %d", match, got, want)
				}
			}
			// A second run has nothing to do.
			again := mustRun(t, ix)
			if again.KeywordRebuilt || again.Indexed != 0 || again.Tokenizer != c.typ.String() {
				t.Fatalf("second run: %+v", again)
			}
		})
	}
}

// Task 2.1: an index without the record is an English one; a record that is
// not a tokenizer is an error that names it, safely.
func TestKeywordTokenizerRecord(t *testing.T) {
	ix := newIndexer(t, tokenizerFolder(t))
	mustRun(t, ix)
	s := ix.Store
	if _, err := s.db.Exec(`DELETE FROM meta WHERE key = ?`, MetaSearchTokenizer); err != nil {
		t.Fatal(err)
	}
	if got, err := s.KeywordTokenizer(); err != nil || got != tokenizer.English {
		t.Fatalf("no record: %q, %v", got, err)
	}

	for _, bad := range []string{"", "Trigram", "icu", "x\x1b]0;owned\x07\ny", strings.Repeat("z", 10000), "english' OR 1=1 --"} {
		if err := s.SetMeta(MetaSearchTokenizer, bad); err != nil {
			t.Fatal(err)
		}
		got, err := s.KeywordTokenizer()
		var te *TokenizerError
		if !errors.As(err, &te) || got != "" || te.Path != s.Path() {
			t.Fatalf("%q: %q, %v", bad, got, err)
		}
		msg := err.Error()
		if !strings.Contains(msg, "keyword tokenizer") || !strings.Contains(msg, tokenizer.Names) ||
			strings.ContainsAny(msg, "\x1b\x07\n") || len(msg) > len(s.Path())+300 {
			t.Fatalf("%q: message %q", bad, msg)
		}
	}

	// A read that fails is not a tokenizer error.
	closed, err := Open(filepath.Join(t.TempDir(), "closed.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	closed.Close()
	var te *TokenizerError
	if got, err := closed.KeywordTokenizer(); err == nil || errors.As(err, &te) || got != "" {
		t.Fatalf("closed store: %q, %v", got, err)
	}
}

// An indexing run repairs a record that is not a tokenizer: it rebuilds the
// table for the configured one.
func TestRunRepairsAnUnknownRecordedTokenizer(t *testing.T) {
	ix := newIndexer(t, tokenizerFolder(t))
	first := mustRun(t, ix)
	if err := ix.Store.SetMeta(MetaSearchTokenizer, "klingon"); err != nil {
		t.Fatal(err)
	}
	sum := mustRun(t, ix)
	if !sum.KeywordRebuilt || sum.Indexed != 0 || sum.Chunks != first.Chunks {
		t.Fatalf("%+v", sum)
	}
	if got := recordedTokenizer(t, ix.Store); got != tokenizer.English {
		t.Fatalf("recorded %q", got)
	}
	if got := paths(t, ix.Store, `"decide"`); len(got) != 1 {
		t.Fatalf("after the repair: %v", got)
	}
}

// A damaged or partly restored file can lose the full-text table while the
// record still matches the configuration. The run notices and rebuilds it.
func TestRunRepairsAMissingKeywordTable(t *testing.T) {
	ix := newIndexer(t, tokenizerFolder(t))
	first := mustRun(t, ix)
	s := ix.Store
	if _, err := s.db.Exec(`DROP TABLE chunks_fts`); err != nil {
		t.Fatal(err)
	}
	if present, err := s.HasKeywordTable(); err != nil || present {
		t.Fatalf("table present %v, %v", present, err)
	}
	if _, err := s.SearchKeyword(context.Background(), `"harga"`, 10); err == nil {
		t.Fatal("a keyword search without the table succeeded")
	}

	sum := mustRun(t, ix)
	if !sum.KeywordRebuilt || sum.Indexed != 0 || sum.Chunks != first.Chunks || sum.Tokenizer != "english" {
		t.Fatalf("%+v", sum)
	}
	if present, err := s.HasKeywordTable(); err != nil || !present {
		t.Fatalf("table present %v, %v", present, err)
	}
	if triggerCount(t, s) != 2 {
		t.Fatalf("%d triggers", triggerCount(t, s))
	}
	if got := paths(t, s, `"harga"`); len(got) != 1 {
		t.Fatalf("after the repair: %v", got)
	}
	if next := mustRun(t, ix); next.KeywordRebuilt || next.Indexed != 0 {
		t.Fatalf("a second run rebuilt again: %+v", next)
	}
}

// makeVersion2 turns an index this build wrote into the one a version 2 build
// wrote: the same rows and tables, without the tokenizer record and without
// the sections.
func makeVersion2(t *testing.T, s *Store) {
	t.Helper()
	dropSections(t, s)
	for _, q := range []string{
		`DELETE FROM meta WHERE key = 'search_tokenizer'`,
		`UPDATE meta SET value = '2' WHERE key = 'schema_version'`,
	} {
		if _, err := s.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
}

// Task 2.2: a version 2 index is upgraded in place by the shipped steps, 3
// and 4. It keeps its files, passages, and vectors, records english, gives
// every passage its section, and the next run reads and embeds nothing.
func TestVersion2IndexUpgradesInPlace(t *testing.T) {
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
	makeVersion2(t, ix.Store)
	before := countRows(t, ix.Store)
	definition := ftsDefinition(t, ix.Store)
	ix.Store.Close()
	if before.Chunks == 0 || before.Vectors != before.Chunks || before.FTS != before.Chunks {
		t.Fatalf("fixture: %+v", before)
	}

	// A run that may not write refuses it, changes nothing, and says an
	// upgrade in place is next.
	sum := fileSum(t, file)
	var schema *SchemaError
	if _, err := Open(file); !errors.As(err, &schema) || schema.Found != "2" {
		t.Fatalf("Open: %v", err)
	}
	if _, err := OpenReadOnly(file); !errors.As(err, &schema) || schema.Plan == nil || schema.Plan.Destructive ||
		len(schema.Plan.Steps) != 2 || schema.Plan.From != 2 || schema.Plan.To != 4 {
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
	if v, _ := s.Meta(MetaSearchTokenizer); v != "english" || recordedTokenizer(t, s) != tokenizer.English {
		t.Fatalf("recorded tokenizer %q", v)
	}
	checkSections(t, s)
	if after := countRows(t, s); after != before {
		t.Fatalf("rows changed: before %+v after %+v", before, after)
	}
	if got := ftsDefinition(t, s); got != definition {
		t.Fatalf("the step changed the table definition:\n%s\n%s", definition, got)
	}
	if err := s.integrity(); err != nil {
		t.Fatal(err)
	}
	if got := paths(t, s, `"rollback"`); len(got) == 0 {
		t.Fatal("the full-text index does not answer after the upgrade")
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
}

// Task 2.3: the rebuild refills the table from the stored passages, and the
// triggers keep it in step afterwards.
func TestRebuildKeywordRefillsAndTriggersFire(t *testing.T) {
	dir := tokenizerFolder(t)
	ix := newIndexer(t, dir)
	mustRun(t, ix)
	s := ix.Store
	before := countRows(t, s)

	for _, typ := range []tokenizer.Type{tokenizer.Trigram, tokenizer.Unicode, tokenizer.English, tokenizer.Trigram} {
		if err := s.RebuildKeyword(context.Background(), typ); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		if got := recordedTokenizer(t, s); got != typ {
			t.Fatalf("recorded %q, want %q", got, typ)
		}
		if after := countRows(t, s); after != before {
			t.Fatalf("%s: rows %+v, want %+v", typ, after, before)
		}
		if err := s.integrity(); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
		if triggerCount(t, s) != 2 {
			t.Fatalf("%s: %d triggers", typ, triggerCount(t, s))
		}
		if got := paths(t, s, `"harga"`); len(got) != 1 {
			t.Fatalf("%s: harga found %v", typ, got)
		}
	}
	if got := paths(t, s, `"arga"`); len(got) != 1 {
		t.Fatalf("substring after the rebuild: %v", got)
	}

	// The insert trigger: a new file is searchable with the new tokenizer.
	write(t, dir, "baru.md", "# Catatan\n\nPembayaran tertunda karena sistem penagihan sedang diperbaiki minggu ini.\n")
	ix.Settings.Tokenizer = tokenizer.Trigram
	sum := mustRun(t, ix)
	if sum.Indexed != 1 || sum.KeywordRebuilt {
		t.Fatalf("%+v", sum)
	}
	if got := paths(t, s, `"nagih"`); len(got) != 1 || got[0] != "baru.md" {
		t.Fatalf("insert trigger: %v", got)
	}
	// The delete trigger: a removed file leaves the keyword index.
	if err := os.Remove(filepath.Join(dir, "baru.md")); err != nil {
		t.Fatal(err)
	}
	if sum := mustRun(t, ix); sum.Removed != 1 {
		t.Fatalf("%+v", sum)
	}
	if got := paths(t, s, `"nagih"`); len(got) != 0 {
		t.Fatalf("delete trigger: %v", got)
	}
}

// Task 2.3: a tokenizer that is not one is refused before anything changes,
// and so is a read-only index.
func TestRebuildKeywordRefusals(t *testing.T) {
	ix := newIndexer(t, tokenizerFolder(t))
	mustRun(t, ix)
	s := ix.Store
	definition := ftsDefinition(t, s)
	for _, bad := range []tokenizer.Type{"", "klingon", "trigram', content='files"} {
		if err := s.RebuildKeyword(context.Background(), bad); err == nil {
			t.Fatalf("%q was accepted", bad)
		}
	}
	if ftsDefinition(t, s) != definition || recordedTokenizer(t, s) != tokenizer.English {
		t.Fatal("a refused rebuild changed the index")
	}
	// A cancelled context changes nothing either.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := s.RebuildKeyword(ctx, tokenizer.Trigram); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	if ftsDefinition(t, s) != definition || recordedTokenizer(t, s) != tokenizer.English {
		t.Fatal("a cancelled rebuild changed the index")
	}
	file := s.Path()
	s.Close()
	checkpoint(t, file)
	ro, err := OpenReadOnly(file)
	if err != nil {
		t.Fatal(err)
	}
	defer ro.Close()
	if err := ro.RebuildKeyword(context.Background(), tokenizer.Trigram); err == nil {
		t.Fatal("a read-only index was rebuilt")
	}
	if got := recordedTokenizer(t, ro); got != tokenizer.English {
		t.Fatalf("read-only: %q", got)
	}
}

// checkpoint folds the write-ahead log into the index file, so a read-only
// open accepts it.
func checkpoint(t *testing.T, file string) {
	t.Helper()
	s, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`); err != nil {
		t.Fatal(err)
	}
	s.Close()
}

// Task 2.3: a rebuild that fails at any step leaves the old table, the old
// triggers, and the old record, and the next question works.
func TestRebuildKeywordRollsBack(t *testing.T) {
	for _, step := range []string{"drop", "create", "fill", "record"} {
		t.Run(step, func(t *testing.T) {
			ix := newIndexer(t, tokenizerFolder(t))
			mustRun(t, ix)
			s := ix.Store
			before, definition := countRows(t, s), ftsDefinition(t, s)

			boom := errors.New("boom at " + step)
			s.rebuildStep = func(at string) error {
				if at == step {
					return boom
				}
				return nil
			}
			err := s.RebuildKeyword(context.Background(), tokenizer.Trigram)
			if !errors.Is(err, boom) || !strings.Contains(err.Error(), "rebuild the keyword index") {
				t.Fatalf("err = %v", err)
			}
			if got := recordedTokenizer(t, s); got != tokenizer.English {
				t.Fatalf("recorded %q after a failed rebuild", got)
			}
			if got := ftsDefinition(t, s); got != definition || triggerCount(t, s) != 2 {
				t.Fatalf("definition after a failed rebuild: %s", got)
			}
			if after := countRows(t, s); after != before {
				t.Fatalf("rows %+v, want %+v", after, before)
			}
			if err := s.integrity(); err != nil {
				t.Fatal(err)
			}
			// English rules still answer: the stem matches, a substring does not.
			if got := paths(t, s, `"decide"`); len(got) != 1 {
				t.Fatalf("stem after a failed rebuild: %v", got)
			}
			if got := paths(t, s, `"arga"`); len(got) != 0 {
				t.Fatalf("substring after a failed rebuild: %v", got)
			}

			// The indexing run reports the failure and the index stays usable;
			// the run after it, with the seam gone, rebuilds.
			ix.Settings.Tokenizer = tokenizer.Trigram
			sum, err := ix.Run(context.Background())
			if !errors.Is(err, boom) || sum.KeywordRebuilt || sum.Tokenizer != "trigram" || sum.Cancelled {
				t.Fatalf("run: %+v, %v", sum, err)
			}
			if sum.Chunks != before.Chunks {
				t.Fatalf("the failed run reports %d passages, want %d", sum.Chunks, before.Chunks)
			}
			s.rebuildStep = nil
			if sum := mustRun(t, ix); !sum.KeywordRebuilt || recordedTokenizer(t, s) != tokenizer.Trigram {
				t.Fatalf("the next run: %+v", sum)
			}
		})
	}
}

// Task 2.3: a reader on another connection, as ask --no-index is, answers
// all through the rebuild: from the old table or from the new one, and never
// with "no such table".
func TestReaderDuringKeywordRebuild(t *testing.T) {
	dir := t.TempDir()
	for i := 0; i < 60; i++ {
		write(t, dir, fmt.Sprintf("n%03d.md", i), fmt.Sprintf("# Catatan %d\n\nHarga langganan nomor %d dinaikkan setelah diskusi panjang dengan seluruh tim penjualan.\n", i, i))
	}
	ix := newIndexer(t, dir)
	first := mustRun(t, ix)
	file := ix.Store.Path()

	// The reader is a second open of the same file, as another process is.
	reader, err := Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	var (
		stop    atomic.Bool
		queries atomic.Int64
		wg      sync.WaitGroup
		failure atomic.Value
	)
	for w := 0; w < 4; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for !stop.Load() {
				hits, err := reader.SearchKeyword(context.Background(), `"harga"`, 100)
				if err != nil {
					failure.CompareAndSwap(nil, fmt.Sprintf("query failed: %v", err))
					return
				}
				if len(hits) != first.Chunks {
					failure.CompareAndSwap(nil, fmt.Sprintf("query found %d passages, want %d", len(hits), first.Chunks))
					return
				}
				// The record and the table are seen together.
				if _, err := reader.KeywordTokenizer(); err != nil {
					failure.CompareAndSwap(nil, fmt.Sprintf("tokenizer: %v", err))
					return
				}
				queries.Add(1)
			}
		}()
	}
	// The writer holds each rebuild open for a moment after every step, so
	// readers run inside the window where the table is dropped.
	ix.Store.rebuildStep = func(string) error {
		time.Sleep(15 * time.Millisecond)
		return nil
	}
	order := []tokenizer.Type{tokenizer.Trigram, tokenizer.Unicode, tokenizer.English, tokenizer.Trigram}
	for _, typ := range order {
		if err := ix.Store.RebuildKeyword(context.Background(), typ); err != nil {
			t.Fatalf("%s: %v", typ, err)
		}
	}
	stop.Store(true)
	wg.Wait()
	if msg := failure.Load(); msg != nil {
		t.Fatal(msg)
	}
	if queries.Load() < 10 {
		t.Fatalf("only %d queries ran during the rebuilds", queries.Load())
	}
	if got := recordedTokenizer(t, reader); got != tokenizer.Trigram {
		t.Fatalf("the reader sees %q", got)
	}
	if got := paths(t, reader, `"angganan"`); len(got) == 0 {
		t.Fatal("the reader does not see the trigram table")
	}
}

// Task 2.4: a changed tokenizer rebuilds only the full-text table. No file is
// read, nothing is embedded, and the passages and vectors are the same rows.
func TestTokenizerChangeRebuildsOnlyTheKeywordIndex(t *testing.T) {
	dir := tokenizerFolder(t)
	ix := newIndexer(t, dir)
	embedder := &llmtest.Embedder{}
	ix.Embedder = embedder
	first := mustRun(t, ix)
	if first.Embedded == 0 || first.KeywordRebuilt || first.Tokenizer != "english" {
		t.Fatalf("first run: %+v", first)
	}
	before := countRows(t, ix.Store)
	rows := storedRows(t, ix.Store)
	calls, _ := embedder.Counts()

	// Any read of a file from here on is a failure.
	ix.readFile = func(context.Context, extract.File, int64) (fileResult, error) {
		t.Error("a file was read for a tokenizer change")
		return fileResult{}, errors.New("no file may be read")
	}
	ix.Settings.Tokenizer = tokenizer.Trigram
	sum := mustRun(t, ix)
	if !sum.KeywordRebuilt || sum.Tokenizer != "trigram" || sum.Rebuilt != "" {
		t.Fatalf("summary: %+v", sum)
	}
	if sum.Indexed != 0 || sum.Unchanged != first.Total || sum.Removed != 0 || sum.Embedded != 0 {
		t.Fatalf("the run read or embedded: %+v", sum)
	}
	if sum.Files != first.Files || sum.Chunks != first.Chunks {
		t.Fatalf("counts: %+v, first %+v", sum, first)
	}
	if after, _ := embedder.Counts(); after != calls {
		t.Fatalf("%d embedding calls for a tokenizer change", after-calls)
	}
	if after := countRows(t, ix.Store); after != before {
		t.Fatalf("rows %+v, want %+v", after, before)
	}
	if got := storedRows(t, ix.Store); got != rows {
		t.Fatal("a stored file, passage, or vector changed")
	}
	if v, _ := ix.Store.Meta(MetaSearchTokenizer); v != "trigram" {
		t.Fatalf("recorded %q", v)
	}
	if v, _ := ix.Store.Meta(MetaChunkFingerprint); v != settings.Default().ChunkFingerprint() {
		t.Fatalf("fingerprint %q", v)
	}
	if got := paths(t, ix.Store, `"arga"`); len(got) != 1 {
		t.Fatalf("substring: %v", got)
	}
	// And back, with the same guarantees.
	ix.Settings.Tokenizer = tokenizer.Unicode
	if sum := mustRun(t, ix); !sum.KeywordRebuilt || sum.Indexed != 0 || sum.Embedded != 0 || storedRows(t, ix.Store) != rows {
		t.Fatalf("second change: %+v", sum)
	}
}

// storedRows is every stored file, passage, and vector, as text.
func storedRows(t *testing.T, s *Store) string {
	t.Helper()
	var b strings.Builder
	for _, q := range []string{
		`SELECT id || '|' || path || '|' || size || '|' || mtime_ns || '|' || content_hash || '|' || status FROM files ORDER BY id`,
		`SELECT id || '|' || file_id || '|' || ordinal || '|' || path || '|' || text || '|' || char_start || '|' || char_end FROM chunks ORDER BY id`,
		`SELECT chunk_id || '|' || dims || '|' || scale || '|' || hex(blob) FROM vectors ORDER BY chunk_id`,
	} {
		rows, err := s.db.Query(q)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var line sql.NullString
			if err := rows.Scan(&line); err != nil {
				t.Fatal(err)
			}
			b.WriteString(line.String + "\n")
		}
		if err := rows.Err(); err != nil {
			t.Fatal(err)
		}
		rows.Close()
		b.WriteString("--\n")
	}
	return b.String()
}

// Task 2.4: the chunk settings and the tokenizer change in the same run. The
// folder is read again, and into a table of the new tokenizer.
func TestChunkSettingsAndTokenizerChangeTogether(t *testing.T) {
	dir := tokenizerFolder(t)
	ix := newIndexer(t, dir)
	first := mustRun(t, ix)

	ix.Settings.ChunkMaxChars, ix.Settings.ChunkOverlap = 400, 40
	ix.Settings.Tokenizer = tokenizer.Trigram
	sum := mustRun(t, ix)
	if sum.Rebuilt != "the chunk settings changed" || !sum.KeywordRebuilt || sum.Tokenizer != "trigram" {
		t.Fatalf("summary: %+v", sum)
	}
	if sum.Indexed != first.Total || sum.Unchanged != 0 {
		t.Fatalf("the folder was not read again: %+v", sum)
	}
	if got := recordedTokenizer(t, ix.Store); got != tokenizer.Trigram {
		t.Fatalf("recorded %q", got)
	}
	if def := ftsDefinition(t, ix.Store); !strings.Contains(def, "tokenize='trigram case_sensitive 0'") {
		t.Fatalf("definition: %s", def)
	}
	if c := countRows(t, ix.Store); c.FTS != c.Chunks || c.Chunks != sum.Chunks {
		t.Fatalf("rows: %+v", c)
	}
	if got := paths(t, ix.Store, `"arga"`); len(got) != 1 {
		t.Fatalf("the new passages are not in a trigram table: %v", got)
	}

	// A destructive rebuild and a tokenizer change: the same holds.
	ix.RebuildReason = "the schema changed"
	ix.Settings.Tokenizer = tokenizer.Unicode
	sum = mustRun(t, ix)
	if sum.Rebuilt != "the schema changed" || !sum.KeywordRebuilt || recordedTokenizer(t, ix.Store) != tokenizer.Unicode {
		t.Fatalf("with a rebuild reason: %+v", sum)
	}
}

// Task 2.4: the summary names the configured tokenizer from the start of the
// run, also when the run ends before it reads the folder.
func TestSummaryNamesTheTokenizerOfARunThatEndsEarly(t *testing.T) {
	ix := withTokenizer(newIndexer(t, tokenizerFolder(t)), tokenizer.Unicode)
	ix.Store.Close()
	sum, err := ix.Run(context.Background())
	if err == nil || sum.Tokenizer != "unicode" || sum.KeywordRebuilt {
		t.Fatalf("closed store: %+v, %v", sum, err)
	}

	// Settings without a tokenizer fail validation, and name nothing.
	ix = newIndexer(t, tokenizerFolder(t))
	ix.Settings.Tokenizer = ""
	sum, err = ix.Run(context.Background())
	if err == nil || !strings.Contains(err.Error(), "search tokenizer") || sum.Tokenizer != "" {
		t.Fatalf("no tokenizer: %+v, %v", sum, err)
	}
	ix.Settings.Tokenizer = "klingon\x1b[2J"
	if sum, err = ix.Run(context.Background()); err == nil || sum.Tokenizer != "" {
		t.Fatalf("unknown tokenizer: %+v, %v", sum, err)
	}
	if got := recordedTokenizer(t, ix.Store); got != tokenizer.English {
		t.Fatalf("a refused run changed the record: %q", got)
	}

	// A run cancelled before it starts rebuilds nothing.
	ix.Settings.Tokenizer = tokenizer.Trigram
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	sum, err = ix.Run(ctx)
	if err == nil || sum.KeywordRebuilt || sum.Tokenizer != "trigram" || recordedTokenizer(t, ix.Store) != tokenizer.English {
		t.Fatalf("cancelled: %+v, %v", sum, err)
	}
}

// A rebuild interrupted part way, after the old table is gone inside the
// transaction, leaves the index exactly as it was, and the run reports an
// interrupt and not a failure.
func TestRebuildKeywordInterruptedMidway(t *testing.T) {
	for _, step := range []string{"drop", "create", "fill"} {
		t.Run(step, func(t *testing.T) {
			ix := newIndexer(t, tokenizerFolder(t))
			first := mustRun(t, ix)
			s := ix.Store
			before, definition := countRows(t, s), ftsDefinition(t, s)

			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			s.rebuildStep = func(at string) error {
				if at == step {
					cancel()
				}
				return nil
			}
			ix.Settings.Tokenizer = tokenizer.Trigram
			sum, err := ix.Run(ctx)
			if !errors.Is(err, context.Canceled) || !sum.Cancelled || sum.KeywordRebuilt {
				t.Fatalf("run: %+v, %v", sum, err)
			}
			if sum.Chunks != first.Chunks || sum.Tokenizer != "trigram" {
				t.Fatalf("summary: %+v", sum)
			}
			if got := recordedTokenizer(t, s); got != tokenizer.English {
				t.Fatalf("recorded %q after an interrupted rebuild", got)
			}
			if ftsDefinition(t, s) != definition || triggerCount(t, s) != 2 || countRows(t, s) != before {
				t.Fatal("an interrupted rebuild changed the index")
			}
			if err := s.integrity(); err != nil {
				t.Fatal(err)
			}
			if got := paths(t, s, `"decide"`); len(got) != 1 {
				t.Fatalf("the old index does not answer: %v", got)
			}
			// The next run finishes the job.
			s.rebuildStep = nil
			if sum := mustRun(t, ix); !sum.KeywordRebuilt || recordedTokenizer(t, s) != tokenizer.Trigram {
				t.Fatalf("the next run: %+v", sum)
			}
		})
	}
}

// The record and the table are read together: a search built for the
// recorded tokenizer never runs against a table of another one, however a
// rebuild is timed against it.
func TestSearchKeywordForSeesRecordAndTableTogether(t *testing.T) {
	ix := newIndexer(t, tokenizerFolder(t))
	mustRun(t, ix)
	reader, err := Open(ix.Store.Path())
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()

	// While the search is between reading the record and running the query,
	// another connection rebuilds for trigram and commits.
	rebuilt := false
	hits, err := reader.SearchKeywordFor(context.Background(), 10, func(typ tokenizer.Type) (string, bool) {
		if typ != tokenizer.English {
			t.Errorf("built for %q", typ)
		}
		if err := ix.Store.RebuildKeyword(context.Background(), tokenizer.Trigram); err != nil {
			t.Errorf("rebuild during a read: %v", err)
		}
		rebuilt = true
		// "decide" matches "decided" by the English stem only.
		return `"decide" OR "xq"`, true
	})
	if err != nil || !rebuilt {
		t.Fatalf("search: %v", err)
	}
	// The query ran against the English table it was built for.
	if len(hits) != 1 || hits[0].Path != "decisions.md" {
		t.Fatalf("hits: %+v", hits)
	}
	// The next search sees the new record and the new table.
	hits, err = reader.SearchKeywordFor(context.Background(), 10, func(typ tokenizer.Type) (string, bool) {
		if typ != tokenizer.Trigram {
			t.Errorf("after the rebuild, built for %q", typ)
		}
		return `"arga"`, true
	})
	if err != nil || len(hits) != 1 || hits[0].Path != "harga.md" {
		t.Fatalf("after the rebuild: %+v, %v", hits, err)
	}
	// A question without a searchable word searches nothing.
	if hits, err := reader.SearchKeywordFor(context.Background(), 10, func(tokenizer.Type) (string, bool) { return "", false }); err != nil || hits != nil {
		t.Fatalf("no expression: %+v, %v", hits, err)
	}
}
