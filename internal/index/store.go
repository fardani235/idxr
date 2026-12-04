// Package index stores files, chunks, the full-text index, and vectors in one
// SQLite file, and keeps it current as the folder changes.
package index

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	_ "modernc.org/sqlite" // pure-Go driver, so the binary builds without cgo

	"idxr/internal/vec"
)

// SchemaVersion is written to meta. An index of an older version is upgraded
// in place or rebuilt, and one of a newer version is refused; see OpenUpgrade.
const SchemaVersion = "2"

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
)

// File statuses.
const (
	StatusOK         = "ok"
	StatusNoText     = "no_text"
	StatusUnreadable = "unreadable"
	StatusTooLarge   = "too_large"
)

const schema = `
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
  pages        INTEGER NOT NULL DEFAULT 0
);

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
  char_end     INTEGER NOT NULL
);
CREATE INDEX chunks_file ON chunks(file_id, ordinal);

CREATE VIRTUAL TABLE chunks_fts USING fts5(
  text, path,
  content='chunks', content_rowid='id',
  tokenize='porter unicode61 remove_diacritics 2'
);
CREATE TRIGGER chunks_ai AFTER INSERT ON chunks BEGIN
  INSERT INTO chunks_fts(rowid, text, path) VALUES (new.id, new.text, new.path);
END;
CREATE TRIGGER chunks_ad AFTER DELETE ON chunks BEGIN
  INSERT INTO chunks_fts(chunks_fts, rowid, text, path) VALUES ('delete', old.id, old.text, old.path);
END;

CREATE TABLE vectors(
  chunk_id INTEGER PRIMARY KEY REFERENCES chunks(id) ON DELETE CASCADE,
  dims     INTEGER NOT NULL,
  scale    REAL NOT NULL,
  blob     BLOB NOT NULL
);
` + vectorIndexSchema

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
}

// Open opens the index at path, creating it with the current schema when the
// file does not exist. Opening an existing index of the current version
// writes nothing. An index of another version returns a *SchemaError and is
// left untouched: Open never upgrades, so a run that may not write the index
// cannot migrate it. OpenUpgrade is the open for a run that may.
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
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create index directory: %w", err)
	}
	unlock, err = lockFile(context.Background(), filepath.Join(dir, openLockName))
	if err != nil {
		return nil, fmt.Errorf("lock the index: %w", err)
	}
	return unlock, nil
}

// lockWrite takes the lock a run holds while it writes the index. It waits for
// another run until ctx ends.
func lockWrite(ctx context.Context, path string) (unlock func(), err error) {
	unlock, err = lockFile(ctx, filepath.Join(filepath.Dir(path), writeLockName))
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
// returns that version. It creates the file, and the schema in a database
// without tables. Nothing else is written.
//
// A file SQLite cannot read as a database, and a database without a meta
// table, return a *SchemaError. Any other failure to read, such as a busy
// database or an input error, is returned as it is: it says nothing about
// the schema, so no caller may take it as a reason to replace the index.
func openAny(path string) (*Store, string, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, "", fmt.Errorf("create index directory: %w", err)
	}
	info, err := os.Lstat(path)
	exists := err == nil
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
	if _, err := tx.Exec(schema); err != nil {
		return err
	}
	if _, err := tx.Exec(`INSERT INTO meta(key, value) VALUES (?, ?)`, MetaSchemaVersion, currentVersion()); err != nil {
		return err
	}
	return tx.Commit()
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
}

// Files returns every file record keyed by relative path.
func (s *Store) Files() (map[string]FileRecord, error) {
	rows, err := s.db.Query(`SELECT id, path, kind, size, mtime_ns, content_hash, status, reason, pages FROM files`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string]FileRecord{}
	for rows.Next() {
		var r FileRecord
		if err := rows.Scan(&r.ID, &r.Path, &r.Kind, &r.Size, &r.MTimeNS, &r.Hash, &r.Status, &r.Reason, &r.Pages); err != nil {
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
}

// Locator names where the chunk sits in its file: "line 14" or "lines 14-38"
// for Markdown, "page 12" for PDF. No line numbers are invented for a PDF.
// The range is written with a plain hyphen; a caller that wants another dash
// on screen replaces it for display.
func (h Hit) Locator() string {
	if h.Page > 0 {
		return fmt.Sprintf("page %d", h.Page)
	}
	if h.FirstLine == h.LastLine {
		return fmt.Sprintf("line %d", h.FirstLine)
	}
	return fmt.Sprintf("lines %d-%d", h.FirstLine, h.LastLine)
}

const hitColumns = `c.id, c.path, f.kind, c.text, c.heading_path, c.code_langs,
	c.first_line, c.last_line, c.page, c.char_start, c.char_end, f.content_hash, f.pages`

func scanHit(rows *sql.Rows) (Hit, error) {
	var h Hit
	err := rows.Scan(&h.ChunkID, &h.Path, &h.Kind, &h.Text, &h.HeadingPath, &h.CodeLangs,
		&h.FirstLine, &h.LastLine, &h.Page, &h.CharStart, &h.CharEnd, &h.FileHash, &h.Pages)
	return h, err
}

// SearchKeyword runs an FTS5 MATCH expression and returns the best chunks by
// BM25. The expression must come from search.BuildMatch, which quotes every
// term; it is bound as a parameter either way.
func (s *Store) SearchKeyword(ctx context.Context, match string, limit int) ([]Hit, error) {
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+hitColumns+`
		FROM chunks_fts
		JOIN chunks c ON c.id = chunks_fts.rowid
		JOIN files f ON f.id = c.file_id
		WHERE chunks_fts MATCH ?
		ORDER BY bm25(chunks_fts, 1.0, 0.3), c.id
		LIMIT ?`, match, limit)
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
	if len(ids) == 0 {
		return nil, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := s.db.QueryContext(ctx, `
		SELECT `+hitColumns+`
		FROM chunks c JOIN files f ON f.id = c.file_id
		WHERE c.id IN (?`+strings.Repeat(",?", len(ids)-1)+`)`, args...)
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
