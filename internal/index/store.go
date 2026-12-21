// Package index stores files, chunks, the full-text index, and vectors in one
// SQLite file, and keeps it current as the folder changes.
package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io/fs"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	_ "modernc.org/sqlite" // pure-Go driver, so the binary builds without cgo

	"idxr/internal/locator"
	"idxr/internal/tokenizer"
	"idxr/internal/vec"
)

// SchemaVersion is written to meta. An index of an older version is upgraded
// in place or rebuilt, and one of a newer version is refused; see OpenUpgrade.
const SchemaVersion = "6"

// Meta keys.
const (
	MetaSchemaVersion    = "schema_version"
	MetaRootPath         = "root_path"
	MetaChunkFingerprint = "chunk_fingerprint"
	MetaChunkMaxChars    = "chunk_max_chars"
	MetaChunkOverlap     = "chunk_overlap"
	MetaMinPageChars     = "min_page_chars"
	MetaMinFileLetters   = "min_file_letters"
	MetaEmbeddingModel   = "embedding_model"
	MetaEmbeddingBackend = "embedding_backend"
	MetaEmbeddingDims    = "embedding_dims"
	MetaStale            = "stale"
	// MetaRebuildReason is why the index was discarded and created again,
	// kept until an indexing run has completed and reported it. The run that
	// rebuilds is not always the run that indexes: it can be refused, or
	// interrupted, before it reads a file.
	MetaRebuildReason = "rebuild_reason"
	// MetaConfirmedEgress records what the user agreed, in the setup screen,
	// to send off the machine and where.
	MetaConfirmedEgress = "confirmed_egress"
	// MetaSearchTokenizer is the tokenizer the full-text table was created
	// with: one of the tokenizer names. It is written in the transaction
	// that creates the table, so the two never disagree. An index without it
	// was built with the English tokenizer.
	MetaSearchTokenizer = "search_tokenizer"
)

// File statuses.
const (
	StatusOK         = "ok"
	StatusNoText     = "no_text"
	StatusUnreadable = "unreadable"
	StatusTooLarge   = "too_large"
)

// baseSchema is the stored corpus: the files, their sections, their passages,
// and the vectors. The full-text table is not part of it; see ftsSchema.
//
// A section is one heading's text of a Markdown file or one page of a PDF,
// and every passage names the one it was cut from. The table is called
// chunk_sections and the column section_id; sectionSchema adds the same two
// to an index of schema version 3, and the two definitions must agree. The
// OCR page cache and the file sketches are the definitions schema versions 5
// and 6 add, used as they are.
const baseSchema = `
CREATE TABLE meta(
  key   TEXT PRIMARY KEY,
  value TEXT NOT NULL
) WITHOUT ROWID;

CREATE TABLE files(
  id           INTEGER PRIMARY KEY,
  path         TEXT NOT NULL UNIQUE,
  kind         TEXT NOT NULL,
  size         INTEGER NOT NULL,
  mtime_ns     INTEGER NOT NULL,
  content_hash TEXT NOT NULL,
  status       TEXT NOT NULL,
  reason       TEXT NOT NULL DEFAULT '',
  pages        INTEGER NOT NULL DEFAULT 0,
  ocr          TEXT NOT NULL DEFAULT ''
);

CREATE TABLE chunk_sections(
  id           INTEGER PRIMARY KEY,
  file_id      INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  ordinal      INTEGER NOT NULL,
  heading_path TEXT NOT NULL DEFAULT '',
  first_line   INTEGER NOT NULL DEFAULT 0,
  last_line    INTEGER NOT NULL DEFAULT 0,
  page         INTEGER NOT NULL DEFAULT 0,
  char_start   INTEGER NOT NULL,
  char_end     INTEGER NOT NULL
);
CREATE INDEX chunk_sections_file ON chunk_sections(file_id, ordinal);

CREATE TABLE chunks(
  id           INTEGER PRIMARY KEY,
  file_id      INTEGER NOT NULL REFERENCES files(id) ON DELETE CASCADE,
  ordinal      INTEGER NOT NULL,
  path         TEXT NOT NULL,
  text         TEXT NOT NULL,
  heading_path TEXT NOT NULL DEFAULT '',
  code_langs   TEXT NOT NULL DEFAULT '',
  first_line   INTEGER NOT NULL DEFAULT 0,
  last_line    INTEGER NOT NULL DEFAULT 0,
  page         INTEGER NOT NULL DEFAULT 0,
  char_start   INTEGER NOT NULL,
  char_end     INTEGER NOT NULL,
  section_id   INTEGER REFERENCES chunk_sections(id) ON DELETE CASCADE
);
CREATE INDEX chunks_file ON chunks(file_id, ordinal);
CREATE INDEX chunks_section ON chunks(section_id, ordinal);

CREATE TABLE vectors(
  chunk_id INTEGER PRIMARY KEY REFERENCES chunks(id) ON DELETE CASCADE,
  dims     INTEGER NOT NULL,
  scale    REAL NOT NULL,
  blob     BLOB NOT NULL
);
` + ocrPagesSchema + fingerprintSchema

// ftsSchema is the full-text table and the two triggers that keep it in step
// with chunks, for the tokenizer t. It must run after the chunks table
// exists: the triggers are on it.
//
// The tokenizer clause is a constant chosen from t, never text from a
// setting or from the index, and a value that is not a tokenizer is refused,
// so nothing from outside the program reaches the table definition.
func ftsSchema(t tokenizer.Type) (string, error) {
	if !t.Valid() {
		_, err := tokenizer.Parse(t.String())
		return "", fmt.Errorf("keyword tokenizer %w", err)
	}
	return `
CREATE VIRTUAL TABLE chunks_fts USING fts5(
  text, path,
  content='chunks', content_rowid='id',
  tokenize='` + t.SQL() + `'
);
CREATE TRIGGER chunks_ai AFTER INSERT ON chunks BEGIN
  INSERT INTO chunks_fts(rowid, text, path) VALUES (new.id, new.text, new.path);
END;
CREATE TRIGGER chunks_ad AFTER DELETE ON chunks BEGIN
  INSERT INTO chunks_fts(chunks_fts, rowid, text, path) VALUES ('delete', old.id, old.text, old.path);
END;
`, nil
}

// vectorIndexSchema is what schema version 2 added: the approximate vector
// index, an inverted file. vector_lists holds one k-means centroid per list
// and vector_map says which list a vector is in. Both are derived from the
// vectors table and go with it: a deleted vector leaves the map, and a deleted
// list takes its part of the map along. The index on the list is also the
// order a list is read in, because it ends in the chunk id.
//
// vectors_dims is there for counting. A vector is stored inline, so counting
// the vectors walks every page of the table, close to a gigabyte at a million
// vectors of 768 dimensions; every question counts them, to know whether
// meaning-based search is usable and whether the approximate index still
// covers them. The index holds a few bytes per vector and answers instead.
const vectorIndexSchema = `
CREATE TABLE vector_lists(
  list_id  INTEGER PRIMARY KEY,
  centroid BLOB NOT NULL,
  scale    REAL NOT NULL,
  count    INTEGER NOT NULL DEFAULT 0
);
CREATE TABLE vector_map(
  chunk_id INTEGER PRIMARY KEY REFERENCES vectors(chunk_id) ON DELETE CASCADE,
  list_id  INTEGER NOT NULL REFERENCES vector_lists(list_id) ON DELETE CASCADE
);
CREATE INDEX vector_map_list ON vector_map(list_id);
CREATE INDEX vectors_dims ON vectors(dims);
`

// SchemaError reports an index file whose schema this build cannot use as it
// is: one written by another schema version, a database that is not an idxr
// index, or a file that is not a database at all.
type SchemaError struct {
	Path string
	// Found is the recorded version, "" when there is none, or "unreadable"
	// when the file is not a database.
	Found string
	// Plan is what a run that may write would do about it. OpenReadOnly sets
	// it, for the doctor; it is nil from Open.
	Plan *Plan
}

func (e *SchemaError) Error() string {
	found := e.Found
	if found == "" {
		found = "none"
	}
	return fmt.Sprintf("index %s has schema version %s, this build needs %s", e.Path, found, currentVersion())
}

// Store is an open index.
type Store struct {
	db   *sql.DB
	path string
	// ro is set by OpenReadOnly.
	ro *readOnly
	// rebuildStep is a test seam: when set, RebuildKeyword calls it after
	// each of its steps, and an error from it fails the rebuild there.
	rebuildStep func(step string) error
	// maintainErr is a test seam: when set, Maintain returns it before it
	// does any work, so a test can exercise the warning a failed tidying
	// run produces without damaging the index.
	maintainErr error
	// rateWriteErr is a test seam: when set, the embedding rate is not
	// written and this is the error, so a test can exercise the warning of a
	// rate that could not be recorded.
	rateWriteErr error
	// pendingStep is a test seam: when set, PendingText calls it after each
	// row it reads, so a test can interrupt the scan between two texts.
	pendingStep func() error
}

// Open opens the index at path, creating it with the current schema when the
// file does not exist or is empty. Opening an existing index of the current
// version writes nothing. A non-empty database with no idxr tables, and an
// index of another version, return a *SchemaError and are left untouched:
// Open never fills or upgrades a database it did not create. OpenUpgrade is
// the open for a run that may.
//
// The directory is created with mode 0700 and the file with mode 0600: the
// index holds a copy of the text of every note.
func Open(path string) (*Store, error) {
	unlock, err := lockOpen(path)
	if err != nil {
		return nil, err
	}
	defer unlock()
	return open(path)
}

// Lock names next to the index. open.lock serialises opening and recreating
// the index; write.lock is held for a whole indexing run.
const (
	openLockName  = "open.lock"
	writeLockName = "write.lock"
)

// lockOpen serialises opening an index between processes, so two runs that
// start together on a folder without an index do not both create it, and one
// does not replace an outdated index under the other. It is held only while
// the index is opened, never while it is used.
func lockOpen(path string) (unlock func(), err error) {
	dir := filepath.Dir(path)
	// The directory can be removed under a run waiting for the lock, by idxr
	// cache remove; the run then makes it again, as for a first index.
	for attempt := 0; ; attempt++ {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, fmt.Errorf("create index directory: %w", err)
		}
		unlock, err = lockFileTracked(context.Background(), filepath.Join(dir, openLockName))
		if err == nil {
			return unlock, nil
		}
		if !errors.Is(err, fs.ErrNotExist) || attempt >= 3 {
			return nil, fmt.Errorf("lock the index: %w", err)
		}
	}
}

// lockWrite takes the lock a run holds while it writes the index. It waits for
// another run until ctx ends.
func lockWrite(ctx context.Context, path string) (unlock func(), err error) {
	name := filepath.Join(filepath.Dir(path), writeLockName)
	unlock, err = lockFileTracked(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("lock the index: %w", err)
	}
	return unlock, nil
}

// open opens the index at path, creating it when the file does not exist,
// and refuses one that is not of the current schema version.
func open(path string) (*Store, error) {
	s, found, err := openAny(path)
	if err != nil {
		return nil, err
	}
	if found != currentVersion() {
		s.Close()
		return nil, &SchemaError{Path: path, Found: found}
	}
	return s, nil
}

// unreadableVersion is SchemaError.Found for a file that is not a database.
const unreadableVersion = "unreadable"

// openAny opens the index at path whatever schema version it records, and
// returns that version. It creates the file when it is missing, and the
// schema only in a new or empty file. Nothing else is written.
//
// A file SQLite cannot read as a database, a database without a meta
// table, and a non-empty database without tables return a *SchemaError. Any
// other failure to read, such as a busy database or an input error, is
// returned as it is: it says nothing about the schema, so no caller may take
// it as a reason to replace the index.
func openAny(path string) (*Store, string, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", fmt.Errorf("create index directory: %w", err)
	}
	info, err := os.Lstat(path)
	exists := err == nil
	created := false
	switch {
	case exists && !info.Mode().IsRegular():
		return nil, "", fmt.Errorf("index path %s is not a regular file", path)
	case !exists && !errors.Is(err, os.ErrNotExist):
		return nil, "", err
	case !exists:
		f, err := os.OpenFile(path, os.O_RDWR|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return nil, "", fmt.Errorf("create index file: %w", err)
		}
		f.Close()
		created = true
	}

	dsn := (&url.URL{Scheme: "file", Path: filepath.ToSlash(path)}).String() +
		"?_pragma=busy_timeout(5000)&_pragma=foreign_keys(1)&_pragma=synchronous(NORMAL)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, "", err
	}
	s := &Store{db: db, path: path}
	// The journal mode is not set when the file is opened: switching it is a
	// write, and an index of another version must be read before anything
	// is written to it. It is set once the index is known to be this
	// build's; see useWAL.
	fail := func(err error) (*Store, string, error) {
		db.Close()
		if damaged(err) {
			return nil, "", &SchemaError{Path: path, Found: unreadableVersion}
		}
		return nil, "", fmt.Errorf("read index %s: %w", path, err)
	}

	var tables, meta int
	if err := db.QueryRow(`SELECT count(*), coalesce(sum(name = 'meta'), 0) FROM sqlite_master WHERE type = 'table'`).Scan(&tables, &meta); err != nil {
		return fail(err)
	}
	if tables == 0 {
		if !created && info.Size() > 0 {
			db.Close()
			return nil, "", &SchemaError{Path: path}
		}
		s.useWAL()
		if err := s.create(); err != nil {
			db.Close()
			return nil, "", fmt.Errorf("create index schema: %w", err)
		}
		return s, currentVersion(), nil
	}
	if meta == 0 {
		db.Close()
		return nil, "", &SchemaError{Path: path}
	}
	found, err := s.Meta(MetaSchemaVersion)
	if err != nil {
		return fail(err)
	}
	if found == currentVersion() {
		s.useWAL()
	}
	return s, found, nil
}

// useWAL puts the database in write-ahead-log mode, so readers and the one
// writer do not block each other. The mode is recorded in the file: on an
// index that already has it, which is every index this tool wrote, this
// writes nothing. A failure is not an error; the index works in any mode.
func (s *Store) useWAL() {
	var mode string
	_ = s.db.QueryRow(`PRAGMA journal_mode = WAL`).Scan(&mode)
}

func (s *Store) create() error {
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// The order matters: the full-text triggers are on chunks, and the
	// approximate vector index refers to vectors. A new index always starts
	// with the English table, because Open sees no configuration; the first
	// indexing run rebuilds the table, still empty, when the setting differs.
	fts, err := ftsSchema(tokenizer.English)
	if err != nil {
		return err
	}
	for _, ddl := range []string{baseSchema, fts, vectorIndexSchema} {
		if _, err := tx.Exec(ddl); err != nil {
			return err
		}
	}
	for _, kv := range [][2]string{
		{MetaSchemaVersion, currentVersion()},
		{MetaSearchTokenizer, tokenizer.English.String()},
	} {
		if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES (?, ?)`, kv[0], kv[1]); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// TokenizerError reports an index whose recorded keyword tokenizer is not
// one this build knows. The index is not searched with guessed rules. The
// next indexing run rebuilds the keyword index for the configured tokenizer,
// which repairs the record.
type TokenizerError struct {
	Path string
	// Err is the parse failure. It quotes the recorded value shortened and
	// escaped: the value comes from a file.
	Err error
}

func (e *TokenizerError) Error() string {
	return fmt.Sprintf("index %s records a keyword tokenizer this build does not know: %v; "+
		"run idxr index to rebuild the keyword index", e.Path, e.Err)
}

func (e *TokenizerError) Unwrap() error { return e.Err }

// KeywordTokenizer is the tokenizer the full-text table was built with, as
// recorded in the index. An index that records none was built with the
// English tokenizer. A recorded value that is not a tokenizer returns a
// *TokenizerError, and a failed read is returned as it is.
func (s *Store) KeywordTokenizer() (tokenizer.Type, error) {
	return keywordTokenizer(s.db, s.path)
}

func keywordTokenizer(q interface {
	QueryRow(query string, args ...any) *sql.Row
}, path string) (tokenizer.Type, error) {
	var v string
	err := q.QueryRow(`SELECT value FROM meta WHERE key = ?`, MetaSearchTokenizer).Scan(&v)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return tokenizer.English, nil
	case err != nil:
		return "", err
	}
	t, err := tokenizer.Parse(v)
	if err != nil {
		return "", &TokenizerError{Path: path, Err: err}
	}
	return t, nil
}

// HasKeywordTable reports whether the full-text table is present. A damaged
// or partly restored file can lose it while the recorded tokenizer still
// matches the configuration, so a run checks this as well as the record.
func (s *Store) HasKeywordTable() (bool, error) {
	var n int
	err := s.db.QueryRow(`SELECT count(*) FROM sqlite_master WHERE type = 'table' AND name = 'chunks_fts'`).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// RebuildKeyword replaces the full-text table with one for the tokenizer t
// and fills it from the stored passages. No file is read and no vector is
// touched.
//
// Everything happens in one transaction: the triggers and the table are
// dropped, both are created for t, the table is filled from chunks, and t is
// recorded. A reader in another connection or process therefore sees the old
// table with the old record or the new table with the new record, never a
// missing table and never a table that disagrees with the record. A failure,
// a cancelled ctx, or a crash leaves the index as it was.
//
// The caller holds the write lock of an indexing run.
func (s *Store) RebuildKeyword(ctx context.Context, t tokenizer.Type) (err error) {
	if s.ro != nil {
		return errors.New("the index is open read-only")
	}
	ddl, err := ftsSchema(t)
	if err != nil {
		return err
	}
	if ctx == nil {
		ctx = context.Background()
	}
	fail := func(err error) error {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("rebuild the keyword index: %w", err)
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return fail(err)
	}
	defer tx.Rollback()
	steps := []struct{ name, sql string }{
		// IF EXISTS, so an index that lost a trigger or the table is
		// repaired and not refused.
		{"drop", `DROP TRIGGER IF EXISTS chunks_ai; DROP TRIGGER IF EXISTS chunks_ad; DROP TABLE IF EXISTS chunks_fts`},
		{"create", ddl},
		{"fill", `INSERT INTO chunks_fts(chunks_fts) VALUES ('rebuild')`},
	}
	for _, step := range steps {
		if _, err := tx.ExecContext(ctx, step.sql); err != nil {
			return fail(err)
		}
		if err := s.afterRebuildStep(step.name); err != nil {
			return fail(err)
		}
	}
	if err := setMeta(tx, MetaSearchTokenizer, t.String()); err != nil {
		return fail(err)
	}
	if err := s.afterRebuildStep("record"); err != nil {
		return fail(err)
	}
	if err := tx.Commit(); err != nil {
		return fail(err)
	}
	return nil
}

func (s *Store) afterRebuildStep(step string) error {
	if s.rebuildStep == nil {
		return nil
	}
	return s.rebuildStep(step)
}

// Close closes the index.
func (s *Store) Close() error { return s.db.Close() }

// Path is the index file path.
func (s *Store) Path() string { return s.path }

// Meta returns a metadata value, or "" when the key is absent.
func (s *Store) Meta(key string) (string, error) {
	var v string
	err := s.db.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	return v, err
}

// SetMeta writes a metadata value. Writing the value already stored is not a
// write to the file.
func (s *Store) SetMeta(key, value string) error {
	return setMeta(s.db, key, value)
}

type execer interface {
	Exec(query string, args ...any) (sql.Result, error)
	QueryRow(query string, args ...any) *sql.Row
}

func setMeta(e execer, key, value string) error {
	var cur string
	err := e.QueryRow(`SELECT value FROM meta WHERE key = ?`, key).Scan(&cur)
	if err == nil && cur == value {
		return nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = e.Exec(`INSERT INTO meta(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, key, value)
	return err
}

// MarkStale records that the index needs a rebuild and why. The next complete
// indexing run clears it.
func (s *Store) MarkStale(reason string) error { return s.SetMeta(MetaStale, reason) }

// Stale returns the recorded reason the index needs a rebuild, or "".
func (s *Store) Stale() (string, error) { return s.Meta(MetaStale) }

// Counts returns the number of files that produced chunks, and of chunks.
func (s *Store) Counts() (files, chunks int, err error) {
	err = s.db.QueryRow(`SELECT (SELECT count(*) FROM files WHERE status = ?), (SELECT count(*) FROM chunks)`, StatusOK).Scan(&files, &chunks)
	return
}

// FileRecord is one row of the files table.
type FileRecord struct {
	ID      int64
	Path    string
	Kind    string
	Size    int64
	MTimeNS int64
	Hash    string
	Status  string
	Reason  string
	Pages   int
	// OCR is the OCR state of a PDF: one of the OCRState constants. It is
	// "" for Markdown and for a PDF whose text could not be extracted.
	OCR string
}

// Files returns every file record keyed by relative path.
func (s *Store) Files() (map[string]FileRecord, error) {
	rows, err := s.db.Query(`SELECT id, path, kind, size, mtime_ns, content_hash, status, reason, pages, ocr FROM files`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]FileRecord{}
	for rows.Next() {
		var r FileRecord
		if err := rows.Scan(&r.ID, &r.Path, &r.Kind, &r.Size, &r.MTimeNS, &r.Hash, &r.Status, &r.Reason, &r.Pages, &r.OCR); err != nil {
			return nil, err
		}
		out[r.Path] = r
	}
	return out, rows.Err()
}

// Problem is a file that produced no chunks, or fewer than it should have,
// and the reason.
type Problem struct {
	Path   string
	Status string
	Reason string
}

// Problems lists the files to report in the indexing summary, by path.
func (s *Store) Problems() ([]Problem, error) {
	rows, err := s.db.Query(`SELECT path, status, reason FROM files WHERE status <> ? OR reason <> '' ORDER BY path`, StatusOK)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Problem
	for rows.Next() {
		var p Problem
		if err := rows.Scan(&p.Path, &p.Status, &p.Reason); err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// Hit is a chunk with everything needed to cite it and to open its source.
// Path is relative to the indexed folder, with forward slashes.
type Hit struct {
	ChunkID     int64
	Path        string
	Kind        string
	Text        string
	HeadingPath string
	CodeLangs   string
	FirstLine   int
	LastLine    int
	Page        int
	CharStart   int
	CharEnd     int
	FileHash    string
	Pages       int
	// SectionID names the section the passage was cut from: one heading's
	// text of a Markdown or HTML file, one page of a PDF, one paragraph of a
	// Word document, one chapter of an EPUB, or the whole of a text file. It is 0 for a passage
	// that names no section, and the other Section fields are then zero too.
	// The section's lines, page, and character range are the union of its
	// passages'.
	SectionID        int64
	SectionHeading   string
	SectionFirstLine int
	SectionLastLine  int
	SectionPage      int
	SectionCharStart int
	SectionCharEnd   int
}

// HasSection reports whether the passage names a section.
func (h Hit) HasSection() bool { return h.SectionID > 0 }

// Place is where the passage sits in its file, in the fields a locator is
// written from.
func (h Hit) Place() locator.Place {
	return locator.Place{Kind: h.Kind, Heading: h.HeadingPath, FirstLine: h.FirstLine, LastLine: h.LastLine,
		Page: h.Page, CharStart: h.CharStart, CharEnd: h.CharEnd}
}

// SectionPlace is where the passage's section sits in its file. It is only
// meaningful for a passage that names a section.
func (h Hit) SectionPlace() locator.Place {
	return locator.Place{Kind: h.Kind, Heading: h.SectionHeading, FirstLine: h.SectionFirstLine, LastLine: h.SectionLastLine,
		Page: h.SectionPage, CharStart: h.SectionCharStart, CharEnd: h.SectionCharEnd}
}

// SectionLocator names where the passage's section sits in its file, in the
// form of Locator. It is "" for a passage that names no section.
func (h Hit) SectionLocator() string {
	if !h.HasSection() {
		return ""
	}
	return h.SectionPlace().String()
}

// Locator names where the chunk sits in its file, by the kind of the file:
// "line 14" or "lines 14-38" for Markdown and text, "page 12" for PDF,
// "Guide / Install, characters 1-200" for HTML, "paragraph 7, characters
// 120-180" for a Word document, and "chapter 3, characters 1-900" for an
// EPUB. No line numbers are invented for a PDF. A range is written with a
// plain hyphen; DisplayLocator is the form for a screen.
func (h Hit) Locator() string { return h.Place().String() }

// DisplayLocator is Locator with an en dash in a range of lines.
func (h Hit) DisplayLocator() string { return h.Place().Display() }

// hitColumns are the columns of a Hit, and hitJoins the tables they come
// from, for a query that names the passage table c. The section is joined
// from the left: a passage that names no section, or names one that is not
// there or belongs to another file, is still a hit, with no section.
const (
	hitColumns = `c.id, c.path, f.kind, c.text, c.heading_path, c.code_langs,
	c.first_line, c.last_line, c.page, c.char_start, c.char_end, f.content_hash, f.pages,
	sec.id, sec.heading_path, sec.first_line, sec.last_line, sec.page, sec.char_start, sec.char_end`
	hitJoins = `JOIN files f ON f.id = c.file_id
		LEFT JOIN chunk_sections sec ON sec.id = c.section_id AND sec.file_id = c.file_id`
)

func scanHit(rows *sql.Rows) (Hit, error) {
	var (
		h                              Hit
		id, first, last, page, cs, end sql.NullInt64
		heading                        sql.NullString
	)
	err := rows.Scan(&h.ChunkID, &h.Path, &h.Kind, &h.Text, &h.HeadingPath, &h.CodeLangs,
		&h.FirstLine, &h.LastLine, &h.Page, &h.CharStart, &h.CharEnd, &h.FileHash, &h.Pages,
		&id, &heading, &first, &last, &page, &cs, &end)
	if err != nil {
		return h, err
	}
	// A section is used whole or not at all: an id that is not a positive
	// number, or a range that is not one, is no section.
	if id.Valid && id.Int64 > 0 && cs.Valid && end.Valid && cs.Int64 >= 0 && end.Int64 >= cs.Int64 {
		h.SectionID = id.Int64
		h.SectionHeading = heading.String
		h.SectionFirstLine, h.SectionLastLine = int(first.Int64), int(last.Int64)
		h.SectionPage = int(page.Int64)
		h.SectionCharStart, h.SectionCharEnd = int(cs.Int64), int(end.Int64)
	}
	return h, nil
}

// SearchKeyword runs an FTS5 MATCH expression and returns the best chunks by
// BM25. The expression must come from search.BuildMatch, which quotes every
// term; it is bound as a parameter either way.
func (s *Store) SearchKeyword(ctx context.Context, match string, limit int) ([]Hit, error) {
	return searchKeyword(ctx, s.db, match, limit, Filter{})
}

// SearchKeywordFor searches with an expression built for the tokenizer the
// index records. build is given that tokenizer and returns the expression,
// or false when the question has no searchable word, which finds nothing.
//
// The record is read and the table is searched in one read transaction, so
// the expression always fits the table it runs against: a keyword rebuild
// that commits meanwhile is seen whole or not at all. A recorded value that
// is not a tokenizer returns a *TokenizerError and nothing is searched.
func (s *Store) SearchKeywordFor(ctx context.Context, limit int, build func(tokenizer.Type) (match string, ok bool)) ([]Hit, error) {
	return s.SearchKeywordForFiltered(ctx, limit, Filter{}, build)
}

// searchKeyword runs the expression match over the passages f matches. The
// full-text match and the filter are combined with AND, and every value is a
// bound parameter.
func searchKeyword(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, match string, limit int, f Filter) ([]Hit, error) {
	pred, fargs := f.and()
	return searchKeywordWhere(ctx, q, match, limit, pred, fargs)
}

// searchKeywordWhere is searchKeyword with the condition already compiled:
// pred is "" or starts with " AND ", names the passage table c and the file
// table f, and takes fargs as its bound parameters.
func searchKeywordWhere(ctx context.Context, q interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}, match string, limit int, pred string, fargs []any) ([]Hit, error) {
	args := make([]any, 0, len(fargs)+2)
	args = append(args, match)
	args = append(args, fargs...)
	args = append(args, limit)
	rows, err := q.QueryContext(ctx, `
		SELECT `+hitColumns+`
		FROM chunks_fts
		JOIN chunks c ON c.id = chunks_fts.rowid
		`+hitJoins+`
		WHERE chunks_fts MATCH ?`+pred+`
		ORDER BY bm25(chunks_fts, 1.0, 0.3), c.id
		LIMIT ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Hit
	for rows.Next() {
		h, err := scanHit(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, h)
	}
	return out, rows.Err()
}

// HitsByID loads chunks by id, in the order given. Unknown ids are skipped.
func (s *Store) HitsByID(ctx context.Context, ids []int64) ([]Hit, error) {
	return s.hitsByID(ctx, ids, Filter{})
}

func (s *Store) hitsByID(ctx context.Context, ids []int64, f Filter) ([]Hit, error) {
	pred, fargs := f.and()
	return s.hitsByIDWhere(ctx, ids, pred, fargs)
}

// hitsByIDWhere is hitsByID with the condition already compiled, as
// searchKeywordWhere takes it.
func (s *Store) hitsByIDWhere(ctx context.Context, ids []int64, pred string, fargs []any) ([]Hit, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, 0, len(ids)+len(fargs))
	for _, id := range ids {
		args = append(args, id)
	}
	args = append(args, fargs...)
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+hitColumns+`
		FROM chunks c `+hitJoins+`
		WHERE c.id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`+pred, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	byID := map[int64]Hit{}
	for rows.Next() {
		h, err := scanHit(rows)
		if err != nil {
			return nil, err
		}
		byID[h.ChunkID] = h
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]Hit, 0, len(ids))
	for _, id := range ids {
		if h, ok := byID[id]; ok {
			out = append(out, h)
		}
	}
	return out, nil
}

// EmbeddingState describes the vectors in the index.
type EmbeddingState struct {
	Model   string
	Backend string
	Dims    int
	Vectors int
	Chunks  int
}

// Embedding returns the recorded embedding model and how much is embedded.
func (s *Store) Embedding() (EmbeddingState, error) {
	var st EmbeddingState
	var err error
	if st.Model, err = s.Meta(MetaEmbeddingModel); err != nil {
		return st, err
	}
	if st.Backend, err = s.Meta(MetaEmbeddingBackend); err != nil {
		return st, err
	}
	dims, err := s.Meta(MetaEmbeddingDims)
	if err != nil {
		return st, err
	}
	st.Dims, _ = strconv.Atoi(dims)
	err = s.db.QueryRow(`SELECT (SELECT count(*) FROM vectors), (SELECT count(*) FROM chunks)`).Scan(&st.Vectors, &st.Chunks)
	return st, err
}

// Vectors loads every stored vector of the recorded size into memory.
func (s *Store) Vectors(ctx context.Context) (*vec.Set, error) {
	st, err := s.Embedding()
	if err != nil {
		return nil, err
	}
	set := &vec.Set{Dims: st.Dims}
	if st.Dims <= 0 || st.Dims > vec.MaxDims {
		return set, nil
	}
	rows, err := s.db.QueryContext(ctx, `SELECT chunk_id, dims, scale, blob FROM vectors ORDER BY chunk_id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var (
			id    int64
			dims  int
			scale float64
			blob  []byte
		)
		if err := rows.Scan(&id, &dims, &scale, &blob); err != nil {
			return nil, err
		}
		if dims != st.Dims || len(blob) != dims {
			continue // a row of another size cannot be compared; skip it
		}
		q := make([]int8, dims)
		for i, b := range blob {
			q[i] = int8(b)
		}
		set.Add(id, q, float32(scale))
	}
	return set, rows.Err()
}

func vectorBlob(q []int8) []byte {
	b := make([]byte, len(q))
	for i, x := range q {
		b[i] = byte(x)
	}
	return b
}

// integrity is used by tests: it asks SQLite to verify the full-text index
// against the chunks table.
func (s *Store) integrity() error {
	_, err := s.db.Exec(`INSERT INTO chunks_fts(chunks_fts, rank) VALUES ('integrity-check', 1)`)
	return err
}
